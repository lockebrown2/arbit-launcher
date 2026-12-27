package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
)

func portOf(t *testing.T, s *httptest.Server) int {
	t.Helper()
	u, _ := url.Parse(s.URL)
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func versionServer(t *testing.T, browser, agent string) int {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"Browser":%q,"User-Agent":%q,"webSocketDebuggerUrl":"ws://%s/devtools/browser/abc"}`, browser, agent, r.Host)
	}))
	t.Cleanup(s.Close)
	return portOf(t, s)
}

func writeActivePort(t *testing.T, s string) userDataDir {
	t.Helper()
	d := userDataDir{"Test Chrome", t.TempDir()}
	if err := os.WriteFile(filepath.Join(d.Dir, activePortFile), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return d
}

func closedPort(t *testing.T) int {
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	return portOf(t, s)
}

// activePortText is what the Chrome behind ws writes to DevToolsActivePort.
func activePortText(t *testing.T, ws string) string {
	u, err := url.Parse(ws)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port() + "\n" + u.Path
}

func captureLog(t *testing.T) *bytes.Buffer {
	var b bytes.Buffer
	old := logOut
	logOut = &b
	t.Cleanup(func() { logOut = old })
	return &b
}

func TestParseActivePort(t *testing.T) {
	for _, s := range []string{"51234\n/devtools/browser/a-b", "51234\n/devtools/browser/a-b\n", "51234\r\n/devtools/browser/a-b\r\n"} {
		if port, path, err := parseActivePort([]byte(s)); err != nil || port != 51234 || path != "/devtools/browser/a-b" {
			t.Errorf("%q: %d %q %v", s, port, path, err)
		}
	}
	for _, s := range []string{"", "51234", "x\n/devtools/browser/a", "0\n/devtools/browser/a", "99999\n/devtools/browser/a", "80\n/elsewhere", "80\n@evil.test/devtools/browser/a"} {
		if _, _, err := parseActivePort([]byte(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestActivePortEndpoint(t *testing.T) {
	get := func(s string) (endpoint, error) {
		return activePortEndpoint(filepath.Join(writeActivePort(t, s).Dir, activePortFile))
	}
	// chrome://inspect's server answers 404 on /json/version
	toggled := httptest.NewServer(http.NotFoundHandler())
	defer toggled.Close()
	want := fmt.Sprintf("ws://127.0.0.1:%d/devtools/browser/xyz", portOf(t, toggled))
	if ep, err := get(fmt.Sprintf("%d\n/devtools/browser/xyz", portOf(t, toggled))); err != nil || ep.WS != want || !ep.Asks {
		t.Errorf("toggled on: %+v %v", ep, err)
	}
	port := versionServer(t, "Chrome/159.0.0.0", "Mozilla/5.0 Chrome/159.0.0.0")
	if ep, err := get(fmt.Sprintf("%d\n/devtools/browser/abc", port)); err != nil || ep.Asks {
		t.Errorf("with a debugging port: %+v %v", ep, err)
	}
	if ep, err := get(fmt.Sprintf("%d\n/devtools/browser/old", port)); err == nil {
		t.Errorf("left-over file, port reused: %+v", ep)
	}
	if ep, err := get(fmt.Sprintf("%d\n/devtools/browser/xyz", closedPort(t))); err == nil {
		t.Errorf("left-over file, Chrome closed: %+v", ep)
	}
	if _, err := versionEndpoint(versionServer(t, "Chrome/159.0.0.0", "Slack Chrome/159 Electron/30")); err == nil {
		t.Error("attached to an Electron app")
	}
	if _, err := versionEndpoint(versionServer(t, "HeadlessChrome/159.0.0.0", "HeadlessChrome/159")); err == nil {
		t.Error("attached to a headless Chrome")
	}
}

func TestAttachExisting(t *testing.T) {
	log := captureLog(t)
	ws, _, _ := fakeUserChrome(t)
	live := writeActivePort(t, activePortText(t, ws))
	stale := writeActivePort(t, fmt.Sprintf("%d\n/devtools/browser/gone", closedPort(t)))
	broken := httptest.NewServer(http.NotFoundHandler()) // answers 404 to the websocket too
	defer broken.Close()
	notChrome := writeActivePort(t, fmt.Sprintf("%d\n/devtools/browser/x", portOf(t, broken)))
	other := versionServer(t, "Chrome/159.0.0.0", "Mozilla/5.0 Chrome/159.0.0.0")

	// the file wins over another Chrome on the usual port, and dead candidates before it are passed over
	br := attachExisting(other, []userDataDir{{"None", t.TempDir()}, stale, notChrome, live})
	if br == nil {
		t.Fatalf("did not attach:\n%s", log)
	}
	br.Close()
	for _, want := range []string{"no Chrome there now", "bad handshake", "found Test Chrome at " + ws, "attached to existing Chrome (Chrome/159"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	log.Reset()
	if br := attachExisting(closedPort(t), []userDataDir{stale}); br != nil {
		t.Fatal("attached to nothing")
	}
	if !strings.Contains(log.String(), "opening a separate profile instead") || !strings.Contains(log.String(), "chrome://inspect/#remote-debugging") {
		t.Errorf("the fallback is not explained:\n%s", log)
	}

	// Cancel in Chrome is the answer: no other browser is asked
	no := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/json") {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer no.Close()
	denied := writeActivePort(t, fmt.Sprintf("%d\n/devtools/browser/x", portOf(t, no)))
	if br := attachExisting(closedPort(t), []userDataDir{denied, live}); br != nil {
		t.Fatal("asked again after Cancel")
	}
}

func TestUserDataDirs(t *testing.T) {
	for goos, want := range map[string][]string{
		"windows": {"Google/Chrome/User Data", "Google/Chrome Beta/User Data", "Google/Chrome SxS/User Data", "Chromium/User Data"},
		"darwin":  {"Google/Chrome", "Google/Chrome Beta", "Google/Chrome Canary", "Chromium"},
		"linux":   {"google-chrome", "google-chrome-beta", "google-chrome-canary", "chromium"},
	} {
		got := map[string]bool{}
		dirs := userDataDirsIn(goos, "base")
		for _, d := range dirs {
			got[d.Dir] = true
		}
		for _, w := range want {
			if !got[filepath.Join("base", filepath.FromSlash(w))] {
				t.Errorf("%s: %s is not checked", goos, w)
			}
		}
		if dirs[0].Name != "Google Chrome" {
			t.Errorf("%s: %s comes first", goos, dirs[0].Name)
		}
	}
}

// fakeUserChrome is a Chrome with the chrome://inspect toggle on: one websocket path and no /json.
func fakeUserChrome(t *testing.T) (ws string, dials, closes *atomic.Int32) {
	dials, closes = &atomic.Int32{}, &atomic.Int32{}
	up := websocket.Upgrader{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/devtools/browser/u" {
			http.NotFound(w, r)
			return
		}
		dials.Add(1)
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		n := 0
		for {
			var m struct {
				ID        int            `json:"id"`
				Method    string         `json:"method"`
				SessionID string         `json:"sessionId"`
				Params    map[string]any `json:"params"`
			}
			if c.ReadJSON(&m) != nil {
				return
			}
			var res any = map[string]any{}
			switch m.Method {
			case "Target.attachToBrowserTarget", "Target.attachToTarget":
				n++
				sid := fmt.Sprintf("S%d", n)
				id, _ := m.Params["targetId"].(string)
				_ = c.WriteJSON(map[string]any{"method": "Target.attachedToTarget", "sessionId": m.SessionID,
					"params": map[string]any{"sessionId": sid, "targetInfo": map[string]string{"targetId": id, "type": "page"}}})
				res = map[string]string{"sessionId": sid}
			case "Target.getTargets":
				res = map[string]any{"targetInfos": []map[string]string{{"targetId": "mail", "type": "page", "url": "https://mail.test/"},
					{"targetId": "agent", "type": "page", "url": "https://x.test/"}}}
			case "Browser.getVersion":
				res = map[string]string{"product": "Chrome/159"}
			case "Browser.close":
				closes.Add(1)
			case "Where":
				res = map[string]string{"session": m.SessionID}
			}
			out := map[string]any{"id": m.ID, "result": res}
			if m.SessionID != "" {
				out["sessionId"] = m.SessionID
			}
			_ = c.WriteJSON(out)
		}
	}))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http") + "/devtools/browser/u", dials, closes
}

func TestAttachSharesOneConnection(t *testing.T) {
	ws, dials, closes := fakeUserChrome(t)
	br, _, err := attachChrome(endpoint{WS: ws})
	if err != nil {
		t.Fatal(err)
	}
	s := newSink()
	m := NewMux(0, s.send, nil)
	m.Shared = br.Shared

	m.Handle(Frame{Conn: 1, Op: "http", Path: "/json/version"})
	if f := s.next(t); f.Status != 200 || !strings.Contains(f.Data, `"Arbit-Mode":"attached"`) || !strings.Contains(f.Data, `"webSocketDebuggerUrl":"`+ws+`"`) {
		t.Fatalf("version: %+v", f)
	}
	ask := func(conn int, msg string) map[string]any {
		t.Helper()
		m.Handle(Frame{Conn: conn, Op: "msg", Data: msg})
		for {
			f := s.next(t)
			var r map[string]any
			if f.Conn != conn || f.Op != "msg" || json.Unmarshal([]byte(f.Data), &r) != nil {
				t.Fatalf("reply to %s: %+v", msg, f)
			}
			if r["id"] != nil {
				return r
			}
		}
	}
	// two connections, the same command id: each gets its own answer, without the launcher's session id
	seen := map[any]bool{}
	for _, conn := range []int{2, 3} {
		m.Handle(Frame{Conn: conn, Op: "open", Path: "/devtools/browser/u"})
		if f := s.next(t); f.Op != "open" || f.Status != 200 {
			t.Fatalf("open: %+v", f)
		}
		r := ask(conn, `{"id":1,"method":"Where"}`)
		if r["sessionId"] != nil {
			t.Fatalf("leaked session id: %v", r)
		}
		seen[r["result"].(map[string]any)["session"]] = true
	}
	if len(seen) != 2 {
		t.Fatalf("connections share a session: %v", seen)
	}
	// a session one connection opens is its own
	sid := ask(2, `{"id":2,"method":"Target.attachToTarget","params":{"targetId":"agent","flatten":true}}`)["result"].(map[string]any)["sessionId"].(string)
	if r := ask(2, `{"id":3,"method":"Where","sessionId":"`+sid+`"}`); r["sessionId"] != sid {
		t.Fatalf("child session: %v", r)
	}
	if r := ask(3, `{"id":3,"method":"Where","sessionId":"`+sid+`"}`); r["error"] == nil {
		t.Fatalf("used another connection's session: %v", r)
	}
	// the user's Chrome cannot be closed by the server
	if r := ask(2, `{"id":4,"method":"Browser.close"}`); r["error"] == nil || closes.Load() != 0 {
		t.Fatalf("Browser.close: %v", r)
	}
	// the agent's tab is listed before the user's
	m.Handle(Frame{Conn: 9, Op: "http", Path: "/json/list"})
	var list []map[string]string
	if f := s.next(t); json.Unmarshal([]byte(f.Data), &list) != nil || len(list) != 2 || list[0]["id"] != "agent" {
		t.Fatalf("list: %+v", f)
	}
	if n := dials.Load(); n != 1 {
		t.Fatalf("%d websockets to Chrome; each one asks the user", n)
	}
	br.Close()
	if closes.Load() != 0 {
		t.Fatal("Close closed the user's Chrome")
	}
}
