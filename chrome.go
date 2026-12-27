package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// findChrome returns the installed Google Chrome, else Edge, else Chromium. Google's sign-in refuses Chromium builds and
// Chrome for Testing ("This browser or app may not be secure"), so Google Chrome comes first on every OS, from any of
// its install locations, before any other browser.
func findChrome() (string, error) {
	for _, group := range chromeCandidates() {
		for _, p := range group {
			if filepath.IsAbs(p) {
				if st, err := os.Stat(p); err == nil && !st.IsDir() {
					return p, nil
				}
			} else if lp, err := exec.LookPath(p); err == nil {
				return lp, nil
			}
		}
	}
	return "", errors.New("no Google Chrome, Edge or Chromium found; install Google Chrome or pass --chrome <path>")
}

// chromeCandidates lists where each browser installs, best first: Google Chrome, then Edge, then Chromium.
// Absolute paths are checked as files, bare names are looked up on PATH.
func chromeCandidates() [][]string {
	var chrome, edge, chromium []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramW6432"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root == "" {
				continue
			}
			chrome = append(chrome, filepath.Join(root, `Google\Chrome\Application\chrome.exe`))
			edge = append(edge, filepath.Join(root, `Microsoft\Edge\Application\msedge.exe`))
			chromium = append(chromium, filepath.Join(root, `Chromium\Application\chrome.exe`))
		}
	case "darwin":
		chrome = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}
		if home, err := os.UserHomeDir(); err == nil {
			chrome = append(chrome, filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome"))
		}
		edge = []string{"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
		chromium = []string{"/Applications/Chromium.app/Contents/MacOS/Chromium"}
	default:
		chrome = []string{"google-chrome-stable", "google-chrome", "/opt/google/chrome/chrome"}
		edge = []string{"microsoft-edge-stable", "microsoft-edge"}
		chromium = []string{"chromium", "chromium-browser"}
	}
	return [][]string{chrome, edge, chromium}
}

// isGoogleChrome reports whether path looks like Google Chrome itself (not Chromium or Chrome for Testing).
func isGoogleChrome(path string) bool {
	p := strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	return !strings.Contains(p, "chrome-for-testing") && !strings.Contains(p, "for testing") && !strings.Contains(p, "ms-playwright") && !strings.Contains(p, "chromium") &&
		(strings.Contains(p, "google/chrome") || strings.Contains(p, "google chrome") || strings.Contains(p, "google-chrome"))
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Browser is the Chrome the agent works in: one with the launcher's own profile (Port, and Cmd if this run started it),
// or the user's own, already running, that it attached to (Attached, Shared).
type Browser struct {
	Cmd  *exec.Cmd
	Port int
	Done chan struct{}   // closed when Chrome exits or drops the connection
	CDP  *cdpClient      // the launcher's own DevTools connection (installs the side panel); nil if it has none
	ws   *websocket.Conn // carries CDP

	Attached bool
	Shared   *sharedChrome // carries the server's connections
	extID    string        // the side panel extension
}

// chromeExtraArgs is added to the command line (--background adds --start-minimized).
var chromeExtraArgs []string

// chromeArgs is the whole command line. The profile is a separate directory, never the user's own.
//
// Keep it this short. --enable-automation, --remote-debugging-pipe and --remote-debugging-port=0 each make
// navigator.webdriver true, and Google's sign-in refuses such a browser; a port that is not 0 does not.
// --disable-blink-features=AutomationControlled puts a warning bar in the window.
func chromeArgs(port int, profile string) []string {
	return append([]string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
	}, chromeExtraArgs...)
}

// defaultProfile is ~/.arbit/chrome-profile. The profile of launchers up to v0.4.0 (old) moves there once, with its
// logins; while it cannot be moved, for one because a Chrome has it open, it is used where it is.
func defaultProfile(home, old string) string {
	p := filepath.Join(home, ".arbit", "chrome-profile")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if _, err := os.Stat(old); err != nil {
		return p
	}
	if _, err := os.Lstat(filepath.Join(old, "SingletonLock")); err == nil { // macOS and Linux: open in Chrome
		return old
	}
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil || os.Rename(old, p) != nil {
		return old
	}
	return p
}

// launchedFile in the profile holds the address of the Chrome the launcher started, in DevToolsActivePort's format
// (Chrome writes that file itself only for port 0).
const launchedFile = "ArbitDevToolsPort"

// reuseChrome connects to a Chrome that an earlier launcher started with this profile and left running (it was killed,
// or its console window closed). A second Chrome on the same profile would only open a window in that one.
func reuseChrome(profile string) *Browser {
	raw, err := os.ReadFile(filepath.Join(profile, launchedFile))
	if err != nil {
		return nil
	}
	port, path, err := parseActivePort(raw)
	if err != nil {
		return nil
	}
	v, err := discover(port)
	if err != nil || v.WS != fmt.Sprintf("ws://127.0.0.1:%d%s", port, path) { // it quit; the id in path is per run
		return nil
	}
	b := &Browser{Port: port, Done: make(chan struct{})}
	if b.connect(v.WS, func() { close(b.Done) }) != nil {
		return nil
	}
	return b
}

// connect opens the launcher's own DevTools connection, to the browser only: it attaches to no page. closed is called
// when it ends.
func (b *Browser) connect(addr string, closed func()) error {
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, _, err := d.Dial(addr, nil)
	if err != nil {
		return err
	}
	b.ws = ws
	b.CDP = newCDP(func(msg []byte) error { return ws.WriteMessage(websocket.TextMessage, msg) })
	go func() {
		readCDP(ws, b.CDP)
		closed()
	}()
	return nil
}

func startChrome(path, profile string, port int) (*Browser, error) {
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}
	if port == 0 {
		p, err := freePort()
		if err != nil {
			return nil, err
		}
		port = p
	}
	cmd := exec.Command(path, chromeArgs(port, profile)...)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b := &Browser{Cmd: cmd, Port: port, Done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(b.Done) }()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-b.Done:
			return nil, errors.New("Chrome exited at start-up (is the Arbit profile already open in another Chrome window?)")
		default:
		}
		if v, err := discover(port); err == nil {
			if err := b.connect(v.WS, func() {}); err != nil {
				logf("no DevTools connection of the launcher's own: %v", err)
			}
			path := strings.TrimPrefix(v.WS, fmt.Sprintf("ws://127.0.0.1:%d", port))
			_ = os.WriteFile(filepath.Join(profile, launchedFile), []byte(fmt.Sprintf("%d\n%s", port, path)), 0o600)
			return b, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	b.Close()
	return nil, errors.New("Chrome did not open its DevTools port in 30 seconds")
}

// Close stops Chrome, politely first so that it saves its cookies. The user's own Chrome stays open: Close only takes
// the side panel out of it and disconnects.
func (b *Browser) Close() {
	if b.Attached {
		if b.extID != "" {
			_ = b.CDP.call("Extensions.uninstall", map[string]string{"id": b.extID}, nil)
		}
		b.ws.Close()
		<-b.Done
		return
	}
	if b.CDP != nil {
		_ = b.CDP.call("Browser.close", map[string]any{}, nil)
	} else {
		interrupt(b.Cmd.Process)
	}
	select {
	case <-b.Done:
	case <-time.After(5 * time.Second):
		if b.Cmd != nil {
			_ = b.Cmd.Process.Kill()
		} else {
			b.ws.Close()
		}
		<-b.Done
	}
}
