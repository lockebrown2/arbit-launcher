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

// activePortFile is where Chrome writes its DevTools address when remote debugging is turned on: the port on line 1,
// the browser websocket's path on line 2.
const activePortFile = "DevToolsActivePort"

type endpoint struct {
	WS   string // ws://127.0.0.1:<port>/devtools/browser/<id>
	Asks bool   // Chrome asks the user to allow the connection
}

// userDataDir is where one of the user's browsers keeps its profiles.
type userDataDir struct{ Name, Dir string }

var (
	errNoDiscovery = errors.New("/json/version answers 404")
	errNotAllowed  = errors.New("the connection was not allowed in Chrome")
)

// attachExisting connects to a Chrome the user already has open: one that wrote DevToolsActivePort in dirs, best first,
// else one on 127.0.0.1:port. It returns nil when there is none to use, and logs why.
func attachExisting(port int, dirs []userDataDir) *Browser {
	const fallback = "opening a separate profile instead"
	try := func(name string, ep endpoint) (br *Browser, stop bool) {
		logf("found %s at %s", name, ep.WS)
		if ep.Asks {
			logf("click Allow in %s (\"Allow remote debugging?\") to let Arbit use it", name)
		}
		br, product, err := attachChrome(ep)
		if err == nil {
			logf("attached to existing Chrome (%s, your own window and logins)", product)
			return br, true
		}
		var ne net.Error
		if ep.Asks && (errors.Is(err, errNotAllowed) || errors.As(err, &ne) && ne.Timeout()) {
			logf("could not attach to %s (%v); %s", name, err, fallback) // the user's answer: do not ask in another browser
			return nil, true
		}
		logf("could not attach to %s (%v)", name, err)
		return nil, false
	}
	for _, d := range dirs {
		file := filepath.Join(d.Dir, activePortFile)
		ep, err := activePortEndpoint(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			logf("%s: not using %s (%v)", d.Name, file, err)
			continue
		}
		if br, stop := try(d.Name, ep); stop {
			return br
		}
	}
	if ws, err := versionEndpoint(port); err == nil {
		if br, stop := try(fmt.Sprintf("Chrome on port %d", port), endpoint{WS: ws}); stop {
			return br
		}
	}
	logf("no running Chrome with remote debugging on (checked %s in %d browser folders, and http://127.0.0.1:%d); %s",
		activePortFile, len(dirs), port, fallback)
	logf("to use your own Chrome, turn on remote debugging at chrome://inspect/#remote-debugging and start the launcher again")
	return nil
}

// versionInfo is what a browser answers on /json/version.
type versionInfo struct {
	Browser   string `json:"Browser"`
	UserAgent string `json:"User-Agent"`
	WS        string `json:"webSocketDebuggerUrl"`
}

// discover asks 127.0.0.1:port for its browser websocket.
func discover(port int) (versionInfo, error) {
	var v versionInfo
	cl := http.Client{Timeout: 2 * time.Second}
	resp, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
	if err != nil {
		return v, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return v, errNoDiscovery
	}
	if resp.StatusCode != 200 {
		return v, fmt.Errorf("port %d answered %s", port, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&v); err != nil {
		return v, err
	}
	u, err := url.Parse(v.WS)
	if err != nil || !strings.HasPrefix(u.Path, "/devtools/browser/") {
		return v, fmt.Errorf("port %d is not a browser", port)
	}
	v.WS = fmt.Sprintf("ws://127.0.0.1:%d%s", port, u.Path)
	return v, nil
}

// versionEndpoint is discover for the user's own Chrome window, which headless browsers and Electron apps are not.
func versionEndpoint(port int) (string, error) {
	v, err := discover(port)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(v.Browser, "Chrome/") || strings.Contains(v.UserAgent, "Electron/") || strings.Contains(v.UserAgent, "HeadlessChrome") {
		return "", fmt.Errorf("port %d is not a Chrome window", port)
	}
	return v.WS, nil
}

// parseActivePort reads the two lines of DevToolsActivePort.
func parseActivePort(b []byte) (port int, path string, err error) {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		return 0, "", errors.New("it does not hold a port and a websocket path")
	}
	n, err := strconv.ParseUint(strings.TrimSpace(lines[0]), 10, 16)
	if err != nil || n == 0 {
		return 0, "", fmt.Errorf("line 1 is not a port: %q", lines[0])
	}
	path = strings.TrimSpace(lines[1])
	if !strings.HasPrefix(path, "/devtools/browser/") || strings.ContainsAny(path, " ?#") {
		return 0, "", fmt.Errorf("line 2 is not a browser websocket path: %q", path)
	}
	return int(n), path, nil
}

// activePortEndpoint is the address in a DevToolsActivePort file. Chrome can leave the file behind when it quits, so
// the port must answer like a Chrome too. That is asked over HTTP: a websocket would already prompt the user.
func activePortEndpoint(file string) (endpoint, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return endpoint{}, err
	}
	port, path, err := parseActivePort(b)
	if err != nil {
		return endpoint{}, err
	}
	ep := endpoint{WS: fmt.Sprintf("ws://127.0.0.1:%d%s", port, path)}
	switch ws, err := versionEndpoint(port); {
	case errors.Is(err, errNoDiscovery): // turned on at chrome://inspect
		ep.Asks = true
	case err != nil:
		return endpoint{}, fmt.Errorf("no Chrome there now: %w", err)
	case ws != ep.WS:
		return endpoint{}, fmt.Errorf("left over: port %d now belongs to another browser", port)
	}
	return ep, nil
}

// userDataDirs lists the default User Data folders of the user's browsers, best first.
func userDataDirs() []userDataDir {
	base, err := os.UserConfigDir() // ~/Library/Application Support on macOS, ~/.config on Linux
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
	}
	if err != nil || base == "" {
		return nil
	}
	return userDataDirsIn(runtime.GOOS, base)
}

func userDataDirsIn(goos, base string) []userDataDir {
	dir := func(name string, elem ...string) userDataDir {
		return userDataDir{name, filepath.Join(append([]string{base}, elem...)...)}
	}
	switch goos {
	case "windows":
		return []userDataDir{
			dir("Google Chrome", "Google", "Chrome", "User Data"),
			dir("Chrome Beta", "Google", "Chrome Beta", "User Data"),
			dir("Chrome Dev", "Google", "Chrome Dev", "User Data"),
			dir("Chrome Canary", "Google", "Chrome SxS", "User Data"),
			dir("Chromium", "Chromium", "User Data"),
		}
	case "darwin":
		return []userDataDir{
			dir("Google Chrome", "Google", "Chrome"),
			dir("Chrome Beta", "Google", "Chrome Beta"),
			dir("Chrome Dev", "Google", "Chrome Dev"),
			dir("Chrome Canary", "Google", "Chrome Canary"),
			dir("Chromium", "Chromium"),
		}
	}
	return []userDataDir{
		dir("Google Chrome", "google-chrome"),
		dir("Chrome Beta", "google-chrome-beta"),
		dir("Chrome Dev", "google-chrome-unstable"),
		dir("Chrome Canary", "google-chrome-canary"),
		dir("Chromium", "chromium"),
	}
}

// attachChrome connects to a running Chrome and checks that it answers commands. With ep.Asks it blocks until the user
// answers Chrome's prompt. product is what Chrome calls itself, like Chrome/144.0.0.0.
func attachChrome(ep endpoint) (b *Browser, product string, err error) {
	d := websocket.Dialer{HandshakeTimeout: allowTimeout}
	ws, resp, err := d.Dial(ep.WS, nil)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusForbidden {
			return nil, "", errNotAllowed
		}
		return nil, "", err
	}
	b = &Browser{Attached: true, Done: make(chan struct{}), ws: ws}
	b.CDP = newCDP(func(msg []byte) error { return ws.WriteMessage(websocket.TextMessage, msg) })
	b.Shared = newSharedChrome(b.CDP, ep.WS)
	go func() {
		readCDP(ws, b.CDP)
		close(b.Done)
	}()
	var v struct {
		Product string `json:"product"`
	}
	if err := b.CDP.call("Browser.getVersion", map[string]any{}, &v); err != nil {
		b.Close()
		return nil, "", err
	}
	return b, v.Product, nil
}

// readCDP hands Chrome's messages to c until the websocket closes.
func readCDP(ws *websocket.Conn, c *cdpClient) {
	for {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			break
		}
		c.handle(msg)
	}
	ws.Close()
	c.fail()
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
