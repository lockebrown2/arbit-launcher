package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Attaching to the Chrome the user already has open, so the agent works with their logins.
//
// When remote debugging is turned on at chrome://inspect/#remote-debugging, Chrome serves only its browser websocket:
// /json/* answers 404, and every new websocket makes Chrome ask "Allow remote debugging?". The server opens a socket
// per screenshot, so sharedChrome keeps one approved socket and gives each of the server's connections a DevTools
// session of its own on it, and answers /json/version and /json/list itself.

const (
	debugPort    = 9222
	allowTimeout = 2 * time.Minute // how long to wait for the user to click Allow
)

type endpoint struct {
	WS   string // ws://127.0.0.1:<port>/devtools/browser/<id>
	Asks bool   // Chrome asks the user to allow the connection
}

// findEndpoint looks for a Chrome that already accepts DevTools connections: one started with --remote-debugging-port
// on port, else the one that wrote DevToolsActivePort in userData.
func findEndpoint(port int, userData string) (endpoint, bool) {
	if ws, err := versionEndpoint(port); err == nil {
		return endpoint{WS: ws}, true
	}
	if userData != "" {
		if ws, err := activePortEndpoint(filepath.Join(userData, "DevToolsActivePort")); err == nil {
			return endpoint{WS: ws, Asks: true}, true
		}
	}
	return endpoint{}, false
}

// versionEndpoint asks 127.0.0.1:port for its browser websocket. Headless browsers and Electron apps are not the
// user's Chrome window, so they do not count.
func versionEndpoint(port int) (string, error) {
	cl := http.Client{Timeout: time.Second}
	resp, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var v struct {
		Browser   string `json:"Browser"`
		UserAgent string `json:"User-Agent"`
		WS        string `json:"webSocketDebuggerUrl"`
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("port %d answered %s", port, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&v); err != nil {
		return "", err
	}
	u, err := url.Parse(v.WS)
	if err != nil || !strings.HasPrefix(u.Path, "/devtools/browser/") || !strings.HasPrefix(v.Browser, "Chrome/") ||
		strings.Contains(v.UserAgent, "Electron/") || strings.Contains(v.UserAgent, "HeadlessChrome") {
		return "", fmt.Errorf("port %d is not a Chrome window", port)
	}
	return fmt.Sprintf("ws://127.0.0.1:%d%s", port, u.Path), nil
}

// activePortEndpoint reads DevToolsActivePort (the port, then the websocket path). Chrome can leave the file behind
// when it quits, so the port must be listening too.
func activePortEndpoint(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(b))
	if len(f) < 2 || !strings.HasPrefix(f[1], "/devtools/browser/") {
		return "", errors.New("unexpected DevToolsActivePort")
	}
	port, err := strconv.ParseUint(f[0], 10, 16)
	if err != nil || port == 0 {
		return "", errors.New("unexpected DevToolsActivePort")
	}
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return "", err
	}
	c.Close()
	return fmt.Sprintf("ws://127.0.0.1:%d%s", port, f[1]), nil
}

// chromeUserData is Google Chrome's default User Data folder, "" when unknown.
func chromeUserData() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "Google", "Chrome", "User Data")
		}
		return ""
	}
	d, err := os.UserConfigDir() // ~/Library/Application Support on macOS, ~/.config on Linux
	if err != nil {
		return ""
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(d, "Google", "Chrome")
	}
	return filepath.Join(d, "google-chrome")
}

// attachChrome connects to a running Chrome. With ep.Asks it blocks until the user answers Chrome's prompt.
func attachChrome(ep endpoint) (*Browser, error) {
	d := websocket.Dialer{HandshakeTimeout: allowTimeout}
	ws, resp, err := d.Dial(ep.WS, nil)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusForbidden {
			return nil, errors.New("the connection was not allowed in Chrome")
		}
		return nil, err
	}
	b := &Browser{Attached: true, Done: make(chan struct{}), ws: ws}
	b.CDP = newCDP(func(msg []byte) error { return ws.WriteMessage(websocket.TextMessage, msg) })
	b.Shared = newSharedChrome(b.CDP, ep.WS)
	go func() {
		for {
			_, msg, err := ws.ReadMessage()
			if err != nil {
				break
			}
			b.CDP.handle(msg)
		}
		ws.Close()
		b.CDP.fail()
		close(b.Done)
	}()
	return b, nil
}

// sharedChrome serves the server's connections to one Chrome over the launcher's single websocket to it.
type sharedChrome struct {
	cdp  *cdpClient
	ws   string
	mu   sync.Mutex
	sess map[string]*virtualConn // session id -> the connection it belongs to
	used []string                // tabs the agent attached to, latest first
}

// virtualConn is one of the server's connections: a session on the browser or on a page. The commands it sends without
// a session id go to root; sessions it opens below root are its own too.
type virtualConn struct {
	s       *sharedChrome
	root    string
	browser bool
	recv    func([]byte)
	closed  func()
}

func newSharedChrome(c *cdpClient, ws string) *sharedChrome {
	s := &sharedChrome{cdp: c, ws: ws, sess: map[string]*virtualConn{}}
	c.route = s.route
	return s
}

// open starts a connection for path (/devtools/browser/... or /devtools/page/<target id>). recv gets each message for
// it and closed is called if Chrome ends it (the tab closed); both run on the reader goroutine.
func (s *sharedChrome) open(path string, recv func([]byte), closed func()) (*virtualConn, error) {
	v := &virtualConn{s: s, recv: recv, closed: closed}
	var out struct {
		SessionID string `json:"sessionId"`
	}
	var err error
	if strings.HasPrefix(path, "/devtools/browser/") {
		v.browser = true
		err = s.cdp.call("Target.attachToBrowserTarget", map[string]any{}, &out)
	} else if id := strings.TrimPrefix(path, "/devtools/page/"); id != path && id != "" {
		err = s.cdp.call("Target.attachToTarget", map[string]any{"targetId": id, "flatten": true}, &out)
	} else {
		err = fmt.Errorf("unknown DevTools path %q", path)
	}
	if err != nil {
		return nil, err
	}
	v.root = out.SessionID
	s.mu.Lock()
	s.sess[v.root] = v
	s.mu.Unlock()
	return v, nil
}

// quits are the commands that would end the user's own Chrome.
var quits = map[string]bool{"Browser.close": true, "Browser.crash": true, "Browser.crashGpuProcess": true}

// send passes one of the server's messages to Chrome.
func (v *virtualConn) send(msg []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(msg, &m); err != nil {
		return nil // Chrome ignores it too
	}
	var method, sid string
	_ = json.Unmarshal(m["method"], &method)
	_ = json.Unmarshal(m["sessionId"], &sid)
	refuse := func(code int, text string) {
		r := map[string]any{"id": m["id"], "error": map[string]any{"code": code, "message": text}}
		if sid != "" {
			r["sessionId"] = sid
		}
		b, _ := json.Marshal(r)
		v.recv(b)
	}
	if quits[method] {
		refuse(-32000, method+" is not allowed: this is the user's own Chrome")
		return nil
	}
	if sid == "" {
		m["sessionId"], _ = json.Marshal(v.root)
	} else {
		v.s.mu.Lock()
		own := v.s.sess[sid] == v
		v.s.mu.Unlock()
		if !own {
			refuse(-32001, "Session with given id not found.")
			return nil
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return v.s.cdp.send(b)
}

// close ends the connection. Chrome drops the sessions below root with it, and undoes what they had set.
func (v *virtualConn) close() {
	if v.s.forget(v) {
		go func() {
			_ = v.s.cdp.call("Target.detachFromTarget", map[string]string{"sessionId": v.root}, nil)
		}()
	}
}

// forget drops v's sessions; false if they were gone already.
func (s *sharedChrome) forget(v *virtualConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess[v.root] != v {
		return false
	}
	for id, o := range s.sess {
		if o == v {
			delete(s.sess, id)
		}
	}
	return true
}

// route hands a message from Chrome to the connection its session belongs to. False: it is the launcher's own.
func (s *sharedChrome) route(m cdpMessage, raw []byte) bool {
	var p struct {
		SessionID  string     `json:"sessionId"`
		TargetInfo targetInfo `json:"targetInfo"`
	}
	if m.Method == "Target.attachedToTarget" || m.Method == "Target.detachedFromTarget" {
		_ = json.Unmarshal(m.Params, &p)
	}
	s.mu.Lock()
	v := s.sess[m.SessionID]
	var ended *virtualConn
	switch {
	case m.Method == "Target.attachedToTarget" && v != nil:
		s.sess[p.SessionID] = v
		if v.browser && p.TargetInfo.Type == "page" {
			s.use(p.TargetInfo.TargetID)
		}
	case m.Method == "Target.detachedFromTarget" && v != nil:
		delete(s.sess, p.SessionID)
	case m.Method == "Target.detachedFromTarget" && m.SessionID == "":
		ended = s.sess[p.SessionID]
	}
	s.mu.Unlock()
	if ended != nil && s.forget(ended) {
		ended.closed()
	}
	if m.SessionID == "" {
		return false
	}
	if v == nil {
		return true // late message for a connection that closed
	}
	if m.SessionID == v.root {
		var o map[string]json.RawMessage
		if json.Unmarshal(raw, &o) != nil {
			return true
		}
		delete(o, "sessionId")
		raw, _ = json.Marshal(o)
	}
	v.recv(raw)
	return true
}

// use puts a tab first in used. s.mu is held.
func (s *sharedChrome) use(id string) {
	kept := []string{id}
	for _, u := range s.used {
		if u != id && len(kept) < 50 {
			kept = append(kept, u)
		}
	}
	s.used = kept
}

// http answers the DevTools discovery paths the server uses.
func (s *sharedChrome) http(path string) (int, []byte) {
	switch strings.TrimSuffix(strings.SplitN(path, "?", 2)[0], "/") {
	case "/json/version":
		var v struct {
			Protocol  string `json:"protocolVersion"`
			Product   string `json:"product"`
			UserAgent string `json:"userAgent"`
			JS        string `json:"jsVersion"`
		}
		if err := s.cdp.call("Browser.getVersion", map[string]any{}, &v); err != nil {
			return http.StatusBadGateway, nil
		}
		b, _ := json.Marshal(map[string]string{"Browser": v.Product, "Protocol-Version": v.Protocol,
			"User-Agent": v.UserAgent, "V8-Version": v.JS, "webSocketDebuggerUrl": s.ws,
			"Arbit-Mode": "attached"}) // tells the server to leave the user's tabs alone
		return http.StatusOK, b
	case "/json", "/json/list":
		pages, err := s.cdp.targets("page")
		if err != nil {
			return http.StatusBadGateway, nil
		}
		s.agentFirst(pages)
		base := s.ws[:strings.Index(s.ws, "/devtools/")]
		list := make([]map[string]string, 0, len(pages))
		for _, p := range pages {
			list = append(list, map[string]string{"id": p.TargetID, "type": p.Type, "title": p.Title, "url": p.URL,
				"webSocketDebuggerUrl": base + "/devtools/page/" + p.TargetID})
		}
		b, _ := json.Marshal(list)
		return http.StatusOK, b
	}
	return http.StatusNotFound, nil
}

// agentFirst sorts the agent's tabs before the user's own: the server takes the first one listed as the agent's for
// the live view and for clicks a person makes in it, and those must not land in, say, the user's mail.
func (s *sharedChrome) agentFirst(pages []targetInfo) {
	s.mu.Lock()
	rank := make(map[string]int, len(s.used))
	for i, id := range s.used {
		rank[id] = i
	}
	s.mu.Unlock()
	at := func(p targetInfo) int {
		if r, ok := rank[p.TargetID]; ok {
			return r
		}
		return len(rank)
	}
	sort.SliceStable(pages, func(i, j int) bool { return at(pages[i]) < at(pages[j]) })
}
