package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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

// Browser is the Chrome the agent works in: one the launcher started (Cmd, Port, pipe), or the user's own, already
// running, that it attached to (Attached, Shared, ws).
type Browser struct {
	Cmd  *exec.Cmd
	Port int
	Done chan struct{} // closed when Chrome exits or drops the connection
	CDP  *cdpClient    // the launcher's own DevTools connection (installs the side panel); nil if Chrome has none
	pipe []*os.File    // kept open for Chrome's lifetime

	Attached bool
	Shared   *sharedChrome // carries the server's connections
	ws       *websocket.Conn
	extID    string // the side panel extension
}

// chromeArgs is the whole command line. The profile is a separate directory, never the user's own.
// chromeExtraArgs is added to the command line (--background adds --start-minimized).
var chromeExtraArgs []string

func chromeArgs(port int, profile string) []string {
	return append([]string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--enable-unsafe-extension-debugging", // lets the launcher's pipe install the side panel extension
		// Never --disable-blink-features=AutomationControlled ("You are using an unsupported command-line flag" bar) or
		// --enable-automation ("controlled by automated test software" bar): hideAutomation covers navigator.webdriver.
	}, chromeExtraArgs...)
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
	toChrome, fromChrome, childEnds, perr := attachPipe(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b := &Browser{Cmd: cmd, Port: port, Done: make(chan struct{})}
	if perr == nil {
		for _, f := range childEnds {
			f.Close() // Chrome has its copies
		}
		b.pipe = []*os.File{toChrome, fromChrome}
		b.CDP = newPipeCDP(toChrome, fromChrome)
	}
	go func() { _ = cmd.Wait(); close(b.Done) }()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-b.Done:
			return nil, errors.New("Chrome exited at start-up (is the Arbit profile already open in another Chrome window?)")
		default:
		}
		if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port)); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return b, nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	b.Close()
	return nil, errors.New("Chrome did not open its DevTools port in 30 seconds")
}

// Close stops Chrome (asks politely first where the OS has a way to). The user's own Chrome stays open: Close only
// takes the side panel out of it and disconnects.
func (b *Browser) Close() {
	if b.Attached {
		if b.extID != "" {
			_ = b.CDP.call("Extensions.uninstall", map[string]string{"id": b.extID}, nil)
		}
		b.ws.Close()
		<-b.Done
		return
	}
	if b.Cmd.Process == nil {
		return
	}
	interrupt(b.Cmd.Process)
	select {
	case <-b.Done:
	case <-time.After(5 * time.Second):
		_ = b.Cmd.Process.Kill()
		<-b.Done
	}
}
