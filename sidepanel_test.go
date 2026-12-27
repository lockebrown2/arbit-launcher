package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPanelKeyHeader(t *testing.T) {
	var gotKey, gotAuth string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotAuth = r.Header.Get("X-Arbit-Panel-Key"), r.Header.Get("Authorization")
		w.Write([]byte(`[]`))
	})
	srv := httptest.NewServer(api)
	defer srv.Close()
	p, err := NewPanel(srv.URL, NewLogin("lt-token"), &State{})
	if err != nil {
		t.Fatal(err)
	}
	link, err := p.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	base := link[:strings.Index(link, "/open")]
	get := func(path, key string) int {
		req, _ := http.NewRequest("GET", base+path, nil)
		if key != "" {
			req.Header.Set("X-Arbit-Panel-Key", key)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode
	}
	if c := get("/api/tasks", "wrong"); c != 403 {
		t.Fatalf("wrong key: %d", c)
	}
	if c := get("/api/tasks", p.Secret()); c != 200 || gotKey != "" || gotAuth != "Bearer lt-token" {
		t.Fatalf("right key: %d key forwarded=%q auth=%q", c, gotKey, gotAuth)
	}
	if c := get("/panel.js", p.Secret()); c != 200 {
		t.Fatalf("panel.js: %d", c)
	}
}

func TestWriteExtension(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ext")
	if err := writeExtension(dir, 47821, "k123"); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	b, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err := json.Unmarshal(b, &m); err != nil || m["side_panel"] == nil {
		t.Fatalf("manifest: %v %s", err, b)
	}
	cfg, _ := os.ReadFile(filepath.Join(dir, "config.js"))
	if string(cfg) != `window.ARBIT = {"base":"http://127.0.0.1:47821","key":"k123"};`+"\n" {
		t.Fatalf("config.js: %s", cfg)
	}
	for _, n := range []string{"panel.html", "panel.js", "sw.js"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	html, _ := os.ReadFile(filepath.Join(dir, "panel.html"))
	if strings.Contains(string(html), "<script>") {
		t.Fatal("inline script: extension pages refuse it")
	}
}

func TestHideExtensionPages(t *testing.T) {
	in := `[{"id":"a","type":"page","url":"https://x.test/"},{"id":"b","type":"page","url":"chrome-extension://abc/panel.html"}]`
	var out []map[string]any
	if err := json.Unmarshal(hideExtensionPages([]byte(in)), &out); err != nil || len(out) != 1 || out[0]["id"] != "a" {
		t.Fatalf("got %v %v", out, err)
	}
	if v := `{"Browser":"Chrome"}`; string(hideExtensionPages([]byte(v))) != v {
		t.Fatal("non-list changed")
	}
}
