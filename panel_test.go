package main

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPanelGuardAndProxy(t *testing.T) {
	var gotAuth, gotCookie, gotPath string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotCookie, gotPath = r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.URL.Path
		w.Write([]byte(`[]`))
	}))
	defer api.Close()
	st := &State{Server: api.URL}
	p, err := NewPanel(api.URL, "lt-secret-token", st)
	if err != nil {
		t.Fatal(err)
	}
	link, err := p.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	base := link[:strings.Index(link, "/open")]
	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// no cookie: refused
	if r, _ := plain.Get(base + "/api/tasks"); r.StatusCode != 403 {
		t.Fatalf("no cookie: %d", r.StatusCode)
	}
	// wrong secret in the open link
	if r, _ := plain.Get(base + "/open?k=nope"); r.StatusCode != 403 {
		t.Fatalf("bad link: %d", r.StatusCode)
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	r, err := c.Get(link)
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("open: %v %v", err, r)
	}
	page, _ := io.ReadAll(r.Body)
	if !strings.Contains(string(page), "Arbit on this computer") || strings.Contains(string(page), "lt-secret-token") {
		t.Fatal("page wrong or leaks the token")
	}
	// proxied with the token added, cookie not forwarded
	r, _ = c.Get(base + "/api/tasks")
	if r.StatusCode != 200 || gotAuth != "Bearer lt-secret-token" || gotCookie != "" || gotPath != "/api/tasks" {
		t.Fatalf("proxy: %d auth=%q cookie=%q path=%q", r.StatusCode, gotAuth, gotCookie, gotPath)
	}
	// only task and session endpoints
	if r, _ := c.Get(base + "/api/pair"); r.StatusCode != 404 {
		t.Fatalf("api/pair: %d", r.StatusCode)
	}
	// a write without the panel header is refused (a cross-site form post could not add it)
	if r, _ := c.Post(base+"/api/tasks", "application/json", strings.NewReader(`{}`)); r.StatusCode != 403 {
		t.Fatalf("post without header: %d", r.StatusCode)
	}
	req, _ := http.NewRequest("POST", base+"/api/tasks", strings.NewReader(`{}`))
	req.Header.Set("X-Arbit-Panel", "1")
	if r, _ := c.Do(req); r.StatusCode != 200 {
		t.Fatalf("post with header: %d", r.StatusCode)
	}
	// DNS rebinding: another Host name pointing at 127.0.0.1 is refused
	req, _ = http.NewRequest("GET", base+"/local/status", nil)
	req.Host = "evil.example:" + base[strings.LastIndex(base, ":")+1:]
	if r, _ := c.Do(req); r.StatusCode != 403 {
		t.Fatalf("rebinding host: %d", r.StatusCode)
	}
	if r, _ := c.Get(base + "/local/status"); r.StatusCode != 200 {
		t.Fatalf("status: %d", r.StatusCode)
	}
}

func TestAPIAllowed(t *testing.T) {
	for p, want := range map[string]bool{"/api/tasks": true, "/api/tasks/abc/stop": true, "/api/sessions/x": true,
		"/api/pair": false, "/api/admin/keys": false, "/api/tasks/../pair": false, "/": false} {
		if apiAllowed(p) != want {
			t.Errorf("apiAllowed(%q) = %v", p, !want)
		}
	}
}
