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
	var gotAuth, gotCookie, gotPath, gotClient string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotCookie, gotPath = r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.URL.Path
		gotClient = r.Header.Get("X-Arbit-Client")
		w.Write([]byte(`[]`))
	}))
	defer api.Close()
	st := &State{Server: api.URL}
	p, err := NewPanel(api.URL, NewLogin("lt-secret-token"), st)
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
	if r.StatusCode != 200 || gotAuth != "Bearer lt-secret-token" || gotCookie != "" || gotPath != "/api/tasks" || gotClient != "launcher" {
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

func TestPanelOpensOnlyTheAgentPagesLinks(t *testing.T) {
	st := &State{}
	p, err := NewPanel("wss://agent.example.com", NewLogin("lt-secret-token"), st)
	if err != nil {
		t.Fatal(err)
	}
	var opened []string
	p.Open = func(u string) error { opened = append(opened, u); return nil }
	p.Port = 1
	post := func(body, key, guard string) int {
		req := httptest.NewRequest("POST", "http://127.0.0.1:1/local/open", strings.NewReader(body))
		req.Header.Set("X-Arbit-Panel-Key", key)
		req.Header.Set("X-Arbit-Panel", guard)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		return w.Code
	}
	for page, want := range map[string]int{"agent": 200, "account": 200, "https://evil.example": 400, "": 400} {
		if got := post(`{"page":"`+page+`"}`, p.Secret(), "1"); got != want {
			t.Errorf("open %q: %d", page, got)
		}
	}
	if post(`{"page":"agent"}`, "wrong", "1") != 403 || post(`{"page":"agent"}`, p.Secret(), "") != 403 {
		t.Error("opened a link without the panel's key or header")
	}
	if len(opened) != 2 || st.Site != "https://agent.example.com" {
		t.Fatalf("opened %v, site %q", opened, st.Site)
	}
	for _, u := range opened {
		if !strings.HasPrefix(u, "https://agent.example.com/") || strings.Contains(u, "lt-secret") {
			t.Errorf("opened %s", u)
		}
	}
}

func TestAPIAllowed(t *testing.T) {
	for p, want := range map[string]bool{"GET /api/tasks": true, "POST /api/tasks/abc/stop": true, "GET /api/sessions/x": true,
		"POST /api/recipes/rcp_1/batch": true, "GET /api/batches/bat_1": true, "GET /api/config": true, "GET /api/trial": true,
		"POST /api/trial": false, "POST /api/config": false, "GET /api/tasksx": false, "GET /api/recipes/../billing": false,
		"POST /api/billing/checkout": false, "GET /api/keys": false, "POST /api/pair": false, "GET /api/admin/keys": false,
		"GET /api/tasks/../pair": false, "GET /": false} {
		if m, path, _ := strings.Cut(p, " "); apiAllowed(m, path) != want {
			t.Errorf("apiAllowed(%q) = %v", p, !want)
		}
	}
}
