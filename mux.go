package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Frame is one message on the tunnel. The server and the launcher share one websocket and tell the
// browser connections it carries apart by Conn.
//
//	http:  server asks for GET <Path>; the launcher answers with Status and the body in Data.
//	open:  server asks to dial ws://127.0.0.1:<port><Path>; the launcher answers op "open" (Status 200) or "close".
//	msg:   one websocket message in either direction (Data; base64 when B is set, for binary messages).
//	close: either side ended the connection.
//	task:  the server tells the launcher a task is starting (Data is its text); nothing is sent back.
//	hello, ack: see session.go.
type Frame struct {
	Conn   int    `json:"conn"`
	Op     string `json:"op"`
	Path   string `json:"path,omitempty"`
	Data   string `json:"data,omitempty"`
	B      bool   `json:"b,omitempty"`
	Status int    `json:"status,omitempty"`
	Seq    int    `json:"seq,omitempty"` // numbers the frames of a session (session.go)
}

// allowed is the whole surface the tunnel exposes: the DevTools discovery endpoints and the DevTools sockets.
func allowed(path string) bool {
	p := path
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		return false
	}
	return p == "/json" || strings.HasPrefix(p, "/json/") || strings.HasPrefix(p, "/devtools/")
}

// Mux answers the server's frames from the Chrome listening on 127.0.0.1:Port.
type Mux struct {
	Port   int
	Shared *sharedChrome     // set when attached to the user's own Chrome; used instead of Port
	Send   func(Frame) error // writes a frame to the tunnel; must be safe to call concurrently
	OnTask func(text string)

	mu    sync.Mutex
	conns map[int]*conn
}

type conn struct {
	write func(wsMsg) error
	close func()
	out   chan wsMsg
}

type wsMsg struct {
	typ  int
	data []byte
}

func NewMux(port int, send func(Frame) error, onTask func(string)) *Mux {
	return &Mux{Port: port, Send: send, OnTask: onTask, conns: map[int]*conn{}}
}

func (m *Mux) base() string { return "127.0.0.1:" + itoa(m.Port) }

// Handle processes one frame from the server. It never blocks on the browser.
func (m *Mux) Handle(f Frame) {
	switch f.Op {
	case "http":
		go m.doHTTP(f)
	case "open":
		go m.doOpen(f)
	case "msg":
		msg := wsMsg{typ: websocket.TextMessage, data: []byte(f.Data)}
		if f.B {
			b, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				return
			}
			msg = wsMsg{typ: websocket.BinaryMessage, data: b}
		}
		m.mu.Lock() // held over the send: closeConn takes the connection out of conns before it closes out
		c, full := m.conns[f.Conn], false
		if c != nil {
			select {
			case c.out <- msg:
			default:
				full = true
			}
		}
		m.mu.Unlock()
		if full { // the writer is far behind; drop the connection rather than grow without bound
			m.closeConn(f.Conn, true)
		}
	case "close":
		m.closeConn(f.Conn, false)
	case "task":
		if m.OnTask != nil {
			m.OnTask(f.Data)
		}
	}
}

func (m *Mux) doHTTP(f Frame) {
	reply := Frame{Conn: f.Conn, Op: "http"}
	if !allowed(f.Path) {
		reply.Status = 403
		_ = m.Send(reply)
		return
	}
	status, body := m.fetch(f.Path)
	if p := strings.SplitN(f.Path, "?", 2)[0]; p == "/json" || p == "/json/list" {
		body = hideExtensionPages(body)
	}
	reply.Status = status
	reply.Data = string(body)
	_ = m.Send(reply)
}

func (m *Mux) fetch(path string) (int, []byte) {
	if m.Shared != nil {
		return m.Shared.http(path)
	}
	cl := http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Get("http://" + m.base() + path)
	if err != nil {
		return http.StatusBadGateway, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return resp.StatusCode, body
}

// hideExtensionPages drops chrome-extension:// pages (the launcher's own side panel) from a /json/list reply, so the
// agent and the live view never pick the control panel as a tab to work in or show.
func hideExtensionPages(body []byte) []byte {
	var list []map[string]any
	if json.Unmarshal(body, &list) != nil {
		return body
	}
	kept := list[:0]
	for _, t := range list {
		if u, _ := t["url"].(string); strings.HasPrefix(u, "chrome-extension://") {
			continue
		}
		kept = append(kept, t)
	}
	if len(kept) == len(list) {
		return body
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return body
	}
	return out
}

func (m *Mux) doOpen(f Frame) {
	if !allowed(f.Path) || !strings.HasPrefix(f.Path, "/devtools/") {
		_ = m.Send(Frame{Conn: f.Conn, Op: "close"})
		return
	}
	if m.Shared != nil {
		v, err := m.Shared.open(f.Path,
			func(b []byte) { _ = m.Send(Frame{Conn: f.Conn, Op: "msg", Data: string(b)}) },
			func() { m.closeConn(f.Conn, true) })
		if err != nil {
			_ = m.Send(Frame{Conn: f.Conn, Op: "close"})
			return
		}
		m.start(f.Conn, &conn{write: func(w wsMsg) error { return v.send(w.data) }, close: v.close})
		return
	}
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, _, err := d.Dial("ws://"+m.base()+f.Path, nil) // no Origin header, which Chrome requires for non-browser clients
	if err != nil {
		_ = m.Send(Frame{Conn: f.Conn, Op: "close"})
		return
	}
	ws.SetReadLimit(64 << 20)
	m.start(f.Conn, &conn{write: func(w wsMsg) error { return ws.WriteMessage(w.typ, w.data) }, close: func() { ws.Close() }})
	go func() { // browser -> server
		for {
			typ, data, err := ws.ReadMessage()
			if err != nil {
				break
			}
			fr := Frame{Conn: f.Conn, Op: "msg"}
			if typ == websocket.BinaryMessage {
				fr.Data, fr.B = base64.StdEncoding.EncodeToString(data), true
			} else {
				fr.Data = string(data)
			}
			if m.Send(fr) != nil {
				break
			}
		}
		m.closeConn(f.Conn, true)
	}()
}

// start registers an open browser connection, tells the server, and passes on what the server sends.
func (m *Mux) start(id int, c *conn) {
	c.out = make(chan wsMsg, 1024)
	m.mu.Lock()
	m.conns[id] = c
	m.mu.Unlock()
	_ = m.Send(Frame{Conn: id, Op: "open", Status: 200})
	go func() {
		for msg := range c.out {
			if c.write(msg) != nil {
				break
			}
		}
		c.close()
	}()
}

// closeConn ends a browser connection; tell is set when the server should hear about it.
func (m *Mux) closeConn(id int, tell bool) {
	m.mu.Lock()
	c := m.conns[id]
	delete(m.conns, id)
	m.mu.Unlock()
	if c == nil {
		return
	}
	close(c.out)
	c.close()
	if tell {
		_ = m.Send(Frame{Conn: id, Op: "close"})
	}
}

// CloseAll drops every open browser connection (the tunnel went away).
func (m *Mux) CloseAll() {
	m.mu.Lock()
	ids := make([]int, 0, len(m.conns))
	for id := range m.conns {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.closeConn(id, false)
	}
}

// Open is the number of browser connections currently open.
func (m *Mux) Open() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.conns)
}

func parseFrame(b []byte) (Frame, error) {
	var f Frame
	err := json.Unmarshal(b, &f)
	return f, err
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
