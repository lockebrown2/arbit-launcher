package main

import (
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

func TestFindEndpoint(t *testing.T) {
	// chrome://inspect's server answers 404 on /json/version
	toggled := httptest.NewServer(http.NotFoundHandler())
	defer toggled.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	dead := portOf(t, gone)
	gone.Close()

	dir := t.TempDir()
	file := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "DevToolsActivePort"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := findEndpoint(dead, dir); ok {
		t.Fatal("found a Chrome with neither a port nor a file")
	}
	file(fmt.Sprintf("%d\n/devtools/browser/xyz", portOf(t, toggled)))
	want := fmt.Sprintf("ws://127.0.0.1:%d/devtools/browser/xyz", portOf(t, toggled))
	if ep, ok := findEndpoint(portOf(t, toggled), dir); !ok || ep.WS != want || !ep.Asks {
		t.Fatalf("from the file: %+v %v", ep, ok)
	}
	port := versionServer(t, "Chrome/159.0.0.0", "Mozilla/5.0 Chrome/159.0.0.0")
	if ep, ok := findEndpoint(port, dir); !ok || ep.Asks || ep.WS != fmt.Sprintf("ws://127.0.0.1:%d/devtools/browser/abc", port) {
		t.Fatalf("the port comes first: %+v %v", ep, ok)
	}
	for _, bad := range []string{fmt.Sprintf("%d\n/devtools/browser/xyz", dead), "", "x\n/devtools/browser/a", "99999\n/devtools/browser/a", "80\n/elsewhere"} {
		file(bad)
		if ep, ok := findEndpoint(dead, dir); ok {
			t.Errorf("file %q gave %+v", bad, ep)
		}
	}
	if _, err := versionEndpoint(versionServer(t, "Chrome/159.0.0.0", "Slack Chrome/159 Electron/30")); err == nil {
		t.Error("attached to an Electron app")
	}
	if _, err := versionEndpoint(versionServer(t, "HeadlessChrome/159.0.0.0", "HeadlessChrome/159")); err == nil {
		t.Error("attached to a headless Chrome")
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
	br, err := attachChrome(endpoint{WS: ws})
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
