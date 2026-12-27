package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoginSetWakesTheTunnel(t *testing.T) {
	l := NewLogin("a")
	s, changed := l.Get()
	ctx, cancel := until(context.Background(), changed)
	defer cancel()
	if s != "a" || ctx.Err() != nil {
		t.Fatal("changed too early")
	}
	l.Set("b")
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("the connection kept the old login")
	}
	if s, c := l.Get(); s != "b" || until1(c) {
		t.Fatal("the new login is not in place")
	}
}

func until1(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// A refused login does not end a launcher that has a panel: it waits, and connects with the login it is given.
func TestRefusedLoginWaitsForPairing(t *testing.T) {
	seen := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	ep, _ := relayURL(srv.URL)
	if err := runTunnel(context.Background(), ep, NewLogin("lt-old"), &Browser{}, false); err != errRefused {
		t.Fatalf("without a panel: %v", err)
	}
	<-seen
	l := NewLogin("lt-old")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runTunnel(ctx, ep, l, &Browser{}, true) }()
	if got := <-seen; got != "Bearer lt-old" {
		t.Fatal(got)
	}
	time.Sleep(50 * time.Millisecond)
	if len(seen) != 0 || !strings.Contains(string(state.json()), `"rejected":true`) {
		t.Fatal("it should wait to be paired again")
	}
	l.Set("lt-new")
	if got := <-seen; got != "Bearer lt-new" {
		t.Fatal(got)
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPanelPairsAgain(t *testing.T) {
	var auth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { auth = r.Header.Get("Authorization") }))
	defer api.Close()
	l := NewLogin("lt-old")
	p, err := NewPanel(api.URL, l, &State{})
	if err != nil {
		t.Fatal(err)
	}
	p.Pair = func(code string) error { l.Set("lt-" + code); return nil }
	p.Port = 47821
	do := func(method, path, body string, own bool) (int, string) {
		r := httptest.NewRequest(method, "http://127.0.0.1:47821"+path, strings.NewReader(body))
		r.Header.Set("X-Arbit-Panel-Key", p.Secret())
		if own {
			r.Header.Set("X-Arbit-Panel", "1")
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		b, _ := io.ReadAll(w.Body)
		return w.Code, string(b)
	}
	if c, _ := do("POST", "/local/pair", `{"code":"ABCD-2345"}`, false); c != 403 {
		t.Fatal("another page could pair the launcher", c)
	}
	if c, b := do("POST", "/local/pair", `{"code":"nope"}`, true); c != 400 || !json.Valid([]byte(b)) {
		t.Fatal(c, b)
	}
	if c, b := do("POST", "/local/pair", `{"code":" ABCD-2345 "}`, true); c != 200 || strings.Contains(b, "lt-") {
		t.Fatal(c, b)
	}
	do("GET", "/api/tasks", "", true)
	if auth != "Bearer lt-ABCD-2345" {
		t.Fatal("the panel still uses the old login:", auth)
	}
}
