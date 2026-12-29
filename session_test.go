package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeServer hands the test each tunnel the launcher opens.
type tunnel struct {
	t       *testing.T
	ws      *websocket.Conn
	resume  string
	got     string
	handler chan struct{}
}

func (u *tunnel) send(f Frame) {
	u.t.Helper()
	if err := u.ws.WriteJSON(f); err != nil {
		u.t.Fatalf("send: %v", err)
	}
}

// next is the launcher's next frame that is no ack.
func (u *tunnel) next() Frame {
	u.t.Helper()
	for {
		_ = u.ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		var f Frame
		if err := u.ws.ReadJSON(&f); err != nil {
			u.t.Fatalf("read: %v", err)
		}
		if f.Op != "ack" {
			return f
		}
	}
}

func (u *tunnel) drop() { u.ws.Close(); close(u.handler) }

func launcherAgainst(t *testing.T) (chan *tunnel, *Login) {
	port, stop := fakeChrome(t)
	t.Cleanup(stop)
	tunnels := make(chan *tunnel, 4)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		u := &tunnel{t: t, ws: ws, resume: r.Header.Get("Arbit-Resume"), got: r.Header.Get("Arbit-Got"), handler: make(chan struct{})}
		tunnels <- u
		<-u.handler
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	login := NewLogin("k")
	go func() {
		_ = runTunnel(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), login, &Browser{Port: port}, false)
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done; srv.CloseClientConnections() })
	return tunnels, login
}

func dialled(t *testing.T, c chan *tunnel) *tunnel {
	t.Helper()
	select {
	case u := <-c:
		return u
	case <-time.After(8 * time.Second):
		t.Fatal("the launcher did not connect")
		return nil
	}
}

func TestASessionGoesOnAfterADrop(t *testing.T) {
	c, _ := launcherAgainst(t)
	a := dialled(t, c)
	if len(a.resume) != 48 || a.got != "0" {
		t.Fatalf("resume %q got %q", a.resume, a.got)
	}
	a.send(Frame{Op: "hello", Status: 404})
	a.send(Frame{Conn: 1, Op: "open", Path: "/devtools/page/1", Seq: 1})
	if f := a.next(); f.Op != "open" || f.Status != 200 || f.Seq != 1 {
		t.Fatalf("open: %+v", f)
	}
	a.send(Frame{Conn: 1, Op: "msg", Data: "one", Seq: 2})
	if f := a.next(); f.Data != "echo:one" || f.Seq != 2 {
		t.Fatalf("one: %+v", f)
	}
	a.send(Frame{Conn: 1, Op: "msg", Data: "two", Seq: 3}) // answered into a tunnel that breaks
	time.Sleep(200 * time.Millisecond)
	a.drop()

	b := dialled(t, c)
	if b.resume != a.resume || b.got != "3" {
		t.Fatalf("resume %q got %q", b.resume, b.got)
	}
	b.send(Frame{Op: "hello", Status: 200, Seq: 2}) // it never got the answer to two
	if f := b.next(); f.Data != "echo:two" || f.Seq != 3 {
		t.Fatalf("two: %+v", f)
	}
	b.send(Frame{Conn: 1, Op: "msg", Data: "two", Seq: 3}) // sent again, but it was done
	b.send(Frame{Conn: 1, Op: "msg", Data: "three", Seq: 4})
	if f := b.next(); f.Data != "echo:three" || f.Seq != 4 { // on the same socket to Chrome
		t.Fatalf("three: %+v", f)
	}
	b.drop()

	// the server gave up: nothing of the old session is left
	d := dialled(t, c)
	d.send(Frame{Op: "hello", Status: 404})
	d.send(Frame{Conn: 1, Op: "msg", Data: "lost", Seq: 1})
	d.send(Frame{Conn: 2, Op: "http", Path: "/json/version", Seq: 2})
	if f := d.next(); f.Conn != 2 || f.Op != "http" || f.Seq != 1 {
		t.Fatalf("afresh: %+v", f)
	}
	defer d.drop()
}

func TestAServerWithoutSessions(t *testing.T) {
	c, _ := launcherAgainst(t)
	for i := 0; i < 2; i++ {
		a := dialled(t, c)
		a.send(Frame{Conn: 1, Op: "open", Path: "/devtools/page/1"})
		if f := a.next(); f.Op != "open" || f.Status != 200 || f.Seq != 0 {
			t.Fatalf("open: %+v", f)
		}
		a.send(Frame{Conn: 1, Op: "msg", Data: "x"})
		if f := a.next(); f.Data != "echo:x" || f.Seq != 0 {
			t.Fatalf("msg: %+v", f)
		}
		a.drop()
	}
}

func TestANewLoginEndsTheSession(t *testing.T) {
	c, login := launcherAgainst(t)
	a := dialled(t, c)
	a.send(Frame{Op: "hello", Status: 404})
	login.Set("another")
	b := dialled(t, c)
	if b.resume == a.resume {
		t.Fatal("another account goes on with this one's session")
	}
	close(a.handler)
	b.drop()
}

func TestASessionKeepsWhatTheServerHasNotGot(t *testing.T) {
	s := newSession(&Browser{}, nil)
	for i := 1; i <= 5; i++ {
		_ = s.send(Frame{Conn: i, Op: "msg"})
	}
	out := make(chan string, 20)
	write := func(b []byte) error { out <- string(b); return nil }
	seqs := func(n int) (got []int) {
		for range n {
			select {
			case raw := <-out:
				f, _ := parseFrame([]byte(raw))
				got = append(got, f.Seq)
			case <-time.After(2 * time.Second):
				t.Fatal("nothing written")
			}
		}
		return
	}
	s.start(0, write)
	if g := fmt.Sprint(seqs(5)); g != "[1 2 3 4 5]" {
		t.Fatal(g)
	}
	s.take(Frame{Op: "ack", Seq: 3})
	s.pause(time.Minute)
	s.start(3, write)
	if g := fmt.Sprint(seqs(2)); g != "[4 5]" {
		t.Fatal(g)
	}
	if s.take(Frame{Op: "msg", Seq: 2}) {
		t.Fatal("a gap went unnoticed")
	}
	// Send waits while the server is far behind, and stops waiting when the session ends
	_ = s.send(Frame{Op: "msg", Data: strings.Repeat("x", maxKept+1)})
	done := make(chan error, 1)
	go func() { done <- s.send(Frame{Op: "msg"}) }()
	select {
	case <-done:
		t.Fatal("did not wait")
	case <-time.After(100 * time.Millisecond):
	}
	s.pause(50 * time.Millisecond) // nobody comes
	if err := <-done; err != errEnded {
		t.Fatal(err)
	}
	if _, _, ok := s.resume(); ok || s.start(0, write) {
		t.Fatal("an ended session goes on")
	}
}
