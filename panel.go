package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed panel.html
var panelHTML []byte

//go:embed panel.js
var panelJS []byte

// State is what the panel shows about the launcher itself.
type State struct {
	mu        sync.Mutex
	Connected bool   `json:"connected"`
	Browser   bool   `json:"browser"`
	Mode      string `json:"mode"` // "attached" (the user's own Chrome) or "dedicated" (the launcher's profile)
	Server    string `json:"server"`
	Site      string `json:"site"`     // the agent page, https://host
	Paired    bool   `json:"paired"`   // true: a launcher token; false: an API key
	Rejected  bool   `json:"rejected"` // the server refused the key or pairing: pair again
	Message   string `json:"message,omitempty"`
	Autostart bool   `json:"autostart"` // start at login is on
	Asked     bool   `json:"asked"`     // the user has answered the start-at-login suggestion
}

func (s *State) set(f func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *State) json() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s)
	return b
}

const panelCookie = "arbit_panel"

// Panel is the control page on 127.0.0.1. Any website the user visits can send requests to 127.0.0.1, so every
// request must carry a per-run secret cookie (set once from the URL the launcher opens, HttpOnly, SameSite=Strict)
// and the exact Host 127.0.0.1:<port> (defeats DNS rebinding). Writes also need the X-Arbit-Panel header, which a
// cross-site page cannot send without a CORS preflight this server never answers. The API key or launcher token
// stays in this process: the page talks to /api/... here and the proxy adds Authorization.
type Panel struct {
	Port   int
	secret string
	proxy  *httputil.ReverseProxy
	site   string // the agent page, https://host
	state  *State
	// SetAutostart turns start at login on or off and remembers the answer.
	SetAutostart func(on bool) error
	// Pair trades a pairing code for a new login and reconnects with it.
	Pair func(code string) error
	// Open shows a link in the user's normal browser (openURL; tests replace it).
	Open func(u string) error
}

// sitePages are the agent page's links the panel opens, by name: the page never sends an address, and none carries
// the key.
var sitePages = map[string]string{"agent": "/", "account": "/?account=1", "buy": "/?buy=1", "setup": "/?setup=1",
	"docs": "/developers"}

func NewPanel(server string, login *Login, st *State) (*Panel, error) {
	base, err := httpBase(server)
	if err != nil {
		return nil, err
	}
	target, _ := url.Parse(base)
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	p := &Panel{secret: hex.EncodeToString(b), state: st, site: base, Open: openURL}
	st.set(func(s *State) { s.Site = base })
	p.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
			r.Out.Header.Del("Cookie")
			r.Out.Header.Del("Origin")
			r.Out.Header.Del("Referer")
			r.Out.Header.Del("X-Arbit-Panel")
			r.Out.Header.Del("X-Arbit-Panel-Key")
			r.Out.Header.Set("X-Arbit-Client", "launcher") // the server marks its tasks as this panel's
			if authSecret, _ := login.Get(); authSecret != "" {
				r.Out.Header.Set("Authorization", "Bearer "+authSecret)
			}
		},
		FlushInterval: 100 * time.Millisecond,
	}
	return p, nil
}

// apiAllowed is what the page may reach on the server: tasks, sessions and recipes (the same a launcher token may
// use), the server's settings and, read only, the credits left. Billing, API keys and pairing are not reachable.
func apiAllowed(method, path string) bool {
	if strings.Contains(path, "..") {
		return false
	}
	if path == "/api/config" || path == "/api/trial" {
		return method == http.MethodGet
	}
	for _, p := range []string{"/api/tasks", "/api/sessions", "/api/recipes", "/api/batches"} {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func (p *Panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if r.Host != fmt.Sprintf("127.0.0.1:%d", p.Port) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/open" { // the launcher opens /open?k=<secret>: set the cookie, then show the page
		if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("k")), []byte(p.secret)) != 1 {
			http.Error(w, "This link is old. Use the one the launcher printed.", http.StatusForbidden)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: panelCookie, Value: p.secret, Path: "/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !p.authorized(r) {
		http.Error(w, "Open the panel from the link the launcher printed.", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Header.Get("X-Arbit-Panel") != "1" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch {
	case r.URL.Path == "/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'unsafe-inline'; img-src 'self' data: blob:")
		_, _ = w.Write(panelHTML)
	case r.URL.Path == "/panel.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(panelJS)
	case r.URL.Path == "/config.js": // the side panel's copy carries its address and key; in a tab, cookies do
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write([]byte("window.ARBIT = {};\n"))
	case r.URL.Path == "/local/status":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(p.state.json())
	case r.URL.Path == "/local/autostart" && r.Method == http.MethodPost:
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in); err != nil || p.SetAutostart == nil {
			http.Error(w, `{"detail":"bad request"}`, http.StatusBadRequest)
			return
		}
		if err := p.SetAutostart(in.Enabled); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			b, _ := json.Marshal(map[string]string{"detail": "Could not change start at login: " + err.Error()})
			_, _ = w.Write(b)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(p.state.json())
	case r.URL.Path == "/local/pair" && r.Method == http.MethodPost:
		var in struct {
			Code string `json:"code"`
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in); err != nil || p.Pair == nil || !looksLikeCode(in.Code) {
			http.Error(w, `{"detail":"A pairing code looks like ABCD-2345."}`, http.StatusBadRequest)
			return
		}
		if err := p.Pair(strings.TrimSpace(in.Code)); err != nil {
			w.WriteHeader(http.StatusBadGateway)
			b, _ := json.Marshal(map[string]string{"detail": "Could not pair: " + err.Error()})
			_, _ = w.Write(b)
			return
		}
		_, _ = w.Write(p.state.json())
	case r.URL.Path == "/local/open" && r.Method == http.MethodPost:
		var in struct {
			Page string `json:"page"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		path, ok := sitePages[in.Page]
		if !ok {
			http.Error(w, `{"detail":"bad request"}`, http.StatusBadRequest)
			return
		}
		link := p.site + path
		if err := p.Open(link); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			b, _ := json.Marshal(map[string]string{"detail": "Could not open your browser. The address is " + link})
			_, _ = w.Write(b)
			return
		}
		_, _ = w.Write([]byte("{}"))
	case apiAllowed(r.Method, r.URL.Path):
		p.proxy.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

// authorized: the cookie set by /open (a normal tab), or the X-Arbit-Panel-Key header (the Chrome side panel, an
// extension page whose config.js the launcher writes each run with this secret).
func (p *Panel) authorized(r *http.Request) bool {
	if k := r.Header.Get("X-Arbit-Panel-Key"); k != "" {
		return subtle.ConstantTimeCompare([]byte(k), []byte(p.secret)) == 1
	}
	c, err := r.Cookie(panelCookie)
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(p.secret)) == 1
}

// Secret is the per-run key the side panel sends.
func (p *Panel) Secret() string { return p.secret }

// Start listens on 127.0.0.1 (preferred port first, so a bookmark keeps working) and returns the link to open.
func (p *Panel) Start(preferred int) (string, error) {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred))
	if err != nil {
		if l, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return "", err
		}
	}
	p.Port = l.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	return fmt.Sprintf("http://127.0.0.1:%d/open?k=%s", p.Port, p.secret), nil
}

// openURL opens a link in the user's default browser (not the agent's Chrome, which the agent controls).
func openURL(u string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	case "darwin":
		return exec.Command("open", u).Start()
	default:
		return exec.Command("xdg-open", u).Start()
	}
}
