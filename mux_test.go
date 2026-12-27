package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type sink struct {
	mu sync.Mutex
	ch chan Frame
}

func newSink() *sink               { return &sink{ch: make(chan Frame, 64)} }
func (s *sink) send(f Frame) error { s.ch <- f; return nil }
func (s *sink) next(t *testing.T) Frame {
	t.Helper()
	select {
	case f := <-s.ch:
		return f
	case <-time.After(3 * time.Second):
		t.Fatal("no frame")
		return Frame{}
	}
}

// fakeChrome serves /json/version and an echoing /devtools/page/1.
func fakeChrome(t *testing.T) (port int, stop func()) {
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"ok":true}`)) })
	mux.HandleFunc("/secret", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("no")) })
	up := websocket.Upgrader{}
	mux.HandleFunc("/devtools/page/1", func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			typ, m, err := c.ReadMessage()
			if err != nil {
				return
			}
			c.WriteMessage(typ, append([]byte("echo:"), m...))
		}
	})
	s := httptest.NewServer(mux)
	_, p, _ := net.SplitHostPort(s.Listener.Addr().String())
	n, _ := strconv.Atoi(p)
	return n, s.Close
}

func TestAllowed(t *testing.T) {
	for p, want := range map[string]bool{
		"/json/version": true, "/json/list?x=1": true, "/json": true, "/devtools/browser/abc": true,
		"/secret": false, "/jsonx": false, "/devtools/../x": false, "": false, "json/list": false,
	} {
		if allowed(p) != want {
			t.Errorf("allowed(%q) = %v", p, !want)
		}
	}
}

func TestHTTPFrames(t *testing.T) {
	port, stop := fakeChrome(t)
	defer stop()
	s := newSink()
	m := NewMux(port, s.send, nil)
	m.Handle(Frame{Conn: 7, Op: "http", Path: "/json/version"})
	if f := s.next(t); f.Conn != 7 || f.Op != "http" || f.Status != 200 || f.Data != `{"ok":true}` {
		t.Fatalf("got %+v", f)
	}
	m.Handle(Frame{Conn: 8, Op: "http", Path: "/secret"})
	if f := s.next(t); f.Conn != 8 || f.Status != 403 || f.Data != "" {
		t.Fatalf("a path outside /json and /devtools was served: %+v", f)
	}
}

func TestWebsocketFrames(t *testing.T) {
	port, stop := fakeChrome(t)
	defer stop()
	s := newSink()
	m := NewMux(port, s.send, nil)

	m.Handle(Frame{Conn: 1, Op: "open", Path: "/devtools/page/1"})
	if f := s.next(t); f.Conn != 1 || f.Op != "open" || f.Status != 200 {
		t.Fatalf("open: %+v", f)
	}
	m.Handle(Frame{Conn: 1, Op: "msg", Data: "hi"})
	if f := s.next(t); f.Conn != 1 || f.Op != "msg" || f.Data != "echo:hi" {
		t.Fatalf("msg: %+v", f)
	}
	// two connections do not mix
	m.Handle(Frame{Conn: 2, Op: "open", Path: "/devtools/page/1"})
	s.next(t)
	m.Handle(Frame{Conn: 2, Op: "msg", Data: "b"})
	if f := s.next(t); f.Conn != 2 || f.Data != "echo:b" {
		t.Fatalf("conn 2: %+v", f)
	}
	if m.Open() != 2 {
		t.Fatalf("open = %d", m.Open())
	}
	m.Handle(Frame{Conn: 1, Op: "close"})
	deadline := time.Now().Add(time.Second)
	for m.Open() != 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.Open() != 1 {
		t.Fatalf("close did not drop conn 1")
	}
	// a path outside /devtools/ is refused with a close frame
	m.Handle(Frame{Conn: 3, Op: "open", Path: "/json/version"})
	if f := s.next(t); f.Conn != 3 || f.Op != "close" {
		t.Fatalf("refused open: %+v", f)
	}
	m.CloseAll()
	if m.Open() != 0 {
		t.Fatal("CloseAll left connections")
	}
}

func TestTaskAndParse(t *testing.T) {
	var got string
	m := NewMux(1, newSink().send, func(s string) { got = s })
	f, err := parseFrame([]byte(`{"conn":0,"op":"task","data":"buy milk"}`))
	if err != nil {
		t.Fatal(err)
	}
	m.Handle(f)
	if got != "buy milk" {
		t.Fatalf("task text %q", got)
	}
}

func TestPairing(t *testing.T) {
	for in, want := range map[string]bool{"K7QX-92MD": true, "k7qx92md": true, "akc-abcdefgh": false, "": false, "trial-x": false} {
		if looksLikeCode(in) != want {
			t.Errorf("looksLikeCode(%q) = %v", in, !want)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		if r.URL.Path != "/api/pair/claim" || b["code"] != "K7QX-92MD" {
			w.WriteHeader(400)
			w.Write([]byte(`{"detail":"That code is wrong or expired."}`))
			return
		}
		w.Write([]byte(`{"token":"lt-abc"}`))
	}))
	defer srv.Close()
	if tok, err := claimCode(srv.URL, "K7QX-92MD"); err != nil || tok != "lt-abc" {
		t.Fatalf("claim: %q %v", tok, err)
	}
	if _, err := claimCode(srv.URL, "NOPE-NOPE"); err == nil || !strings.Contains(err.Error(), "wrong or expired") {
		t.Fatalf("bad code error: %v", err)
	}
}

func TestRelayURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://agent.arbitapi.com": "wss://agent.arbitapi.com/api/relay",
		"agent.arbitapi.com/x":       "wss://agent.arbitapi.com/api/relay",
		"ws://localhost:8080":        "ws://localhost:8080/api/relay",
		"http://localhost:8080/":     "ws://localhost:8080/api/relay",
	} {
		got, err := relayURL(in)
		if err != nil || got != want {
			t.Errorf("relayURL(%q) = %q, %v", in, got, err)
		}
	}
	if !strings.HasPrefix(strings.Join(chromeArgs(9, "/p"), " "), "--remote-debugging-port=9 --user-data-dir=/p") {
		t.Error("chrome args")
	}
}

// A tab can close (closeConn, from the browser's side) while the server still sends to it (Handle). The send must not
// reach the closed channel, which would end the launcher.
func TestCloseWhileSending(t *testing.T) {
	m := NewMux(0, func(Frame) error { return nil }, nil)
	for i := 1; i <= 5000; i++ {
		m.start(i, &conn{write: func(wsMsg) error { return nil }, close: func() {}})
		done := make(chan struct{})
		go func() { m.closeConn(i, true); close(done) }()
		for k := 0; k < 50; k++ {
			m.Handle(Frame{Conn: i, Op: "msg", Data: "{}"})
		}
		<-done
	}
	if n := m.Open(); n != 0 {
		t.Fatalf("%d connections left open", n)
	}
}
