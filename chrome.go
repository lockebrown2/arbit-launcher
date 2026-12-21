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
	"time"
)

// findChrome returns the first installed Chrome, Edge or Chromium for this OS.
func findChrome() (string, error) {
	var names []string
	var paths []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root == "" {
				continue
			}
			paths = append(paths,
				filepath.Join(root, `Google\Chrome\Application\chrome.exe`),
				filepath.Join(root, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(root, `Chromium\Application\chrome.exe`))
		}
	case "darwin":
		paths = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
		if home, err := os.UserHomeDir(); err == nil {
			paths = append(paths, filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome"))
		}
	default:
		names = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable"}
	}
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no Chrome, Edge or Chromium found; install Chrome or pass --chrome <path>")
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Browser is the Chrome the launcher started.
type Browser struct {
	Cmd  *exec.Cmd
	Port int
	Done chan struct{} // closed when Chrome exits
	CDP  *pipeCDP      // the launcher's own DevTools pipe (installs the side panel); nil if Chrome has none
	pipe []*os.File    // kept open for Chrome's lifetime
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

// Close stops Chrome (asks politely first where the OS has a way to).
func (b *Browser) Close() {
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
