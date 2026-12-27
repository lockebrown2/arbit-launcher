package main

import (
	"bufio"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The control panel also runs inside the agent's Chrome, in the side panel, as a small extension. The launcher
// writes the extension to the config folder each run (with config.js holding this run's panel address and key) and
// installs it with Extensions.loadUnpacked (Google Chrome ignores --load-extension since version 137): over the
// DevTools pipe of a Chrome it started, or the websocket of one it attached to.

//go:embed extension
var extensionFS embed.FS

// writeExtension puts the extension in dir: the embedded manifest and worker, the panel page and script, and
// config.js with the panel's address and key (mode 0600 in a 0700 folder).
func writeExtension(dir string, panelPort int, key string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	files := map[string][]byte{"panel.html": panelHTML, "panel.js": panelJS}
	for _, n := range []string{"manifest.json", "sw.js"} {
		b, err := extensionFS.ReadFile("extension/" + n)
		if err != nil {
			return err
		}
		files[n] = b
	}
	cfg, _ := json.Marshal(map[string]string{"base": fmt.Sprintf("http://127.0.0.1:%d", panelPort), "key": key})
	files["config.js"] = []byte("window.ARBIT = " + string(cfg) + ";\n")
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// cdpClient is the launcher's own DevTools connection: the pipe of a Chrome it started, or the websocket of one it
// attached to.
type cdpClient struct {
	write   func([]byte) error
	wmu     sync.Mutex                          // one write at a time
	route   func(m cdpMessage, raw []byte) bool // sees each message first; true: it was not the launcher's
	mu      sync.Mutex
	next    int
	pending map[int]chan pipeReply
	onEvent func(method, sessionID string, params json.RawMessage) // called on the reader goroutine; must not block
}

type pipeReply struct {
	Result json.RawMessage
	Err    error
}

type cdpMessage struct {
	ID        int             `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	SessionID string          `json:"sessionId"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
}

var errCDPClosed = errors.New("Chrome closed the DevTools connection")

// newCDP numbers its commands from a billion, clear of the server's when both share a websocket.
func newCDP(write func([]byte) error) *cdpClient {
	return &cdpClient{write: write, next: 1e9, pending: map[int]chan pipeReply{}}
}

// newPipeCDP is a client on Chrome's --remote-debugging-pipe: JSON messages, each ended by a NUL byte.
func newPipeCDP(w, r *os.File) *cdpClient {
	c := newCDP(func(b []byte) error { _, err := w.Write(append(b, 0)); return err })
	go func() {
		br := bufio.NewReaderSize(r, 1<<16)
		for {
			msg, err := br.ReadBytes(0)
			if err != nil {
				c.fail()
				return
			}
			c.handle(msg[:len(msg)-1])
		}
	}()
	return c
}

// fail ends every waiting call, and those to come: Chrome is gone.
func (c *cdpClient) fail() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ch := range c.pending {
		ch <- pipeReply{Err: errCDPClosed}
	}
	c.pending = nil
}

func (c *cdpClient) send(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.write(b)
}

// handle takes one message from Chrome.
func (c *cdpClient) handle(msg []byte) {
	var m cdpMessage
	if json.Unmarshal(msg, &m) != nil || c.route != nil && c.route(m, msg) {
		return
	}
	if m.ID == 0 {
		c.mu.Lock()
		on := c.onEvent
		c.mu.Unlock()
		if on != nil && m.Method != "" {
			on(m.Method, m.SessionID, m.Params)
		}
		return
	}
	c.mu.Lock()
	ch := c.pending[m.ID]
	delete(c.pending, m.ID)
	c.mu.Unlock()
	if ch == nil {
		return
	}
	if m.Error != nil {
		ch <- pipeReply{Err: errors.New(m.Error.Message)}
	} else {
		ch <- pipeReply{Result: m.Result}
	}
}

// call sends one browser-level command and waits up to 10 s for its reply.
func (c *cdpClient) call(method string, params any, out any) error {
	return c.callSession("", method, params, out)
}

// callSession sends a command to an attached target's session ("" for the browser).
func (c *cdpClient) callSession(sessionID, method string, params any, out any) error {
	c.mu.Lock()
	if c.pending == nil {
		c.mu.Unlock()
		return errCDPClosed
	}
	c.next++
	id := c.next
	ch := make(chan pipeReply, 1)
	c.pending[id] = ch
	m := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		m["sessionId"] = sessionID
	}
	c.mu.Unlock()
	b, _ := json.Marshal(m)
	if err := c.send(b); err != nil {
		return err
	}
	select {
	case r := <-ch:
		if r.Err != nil {
			return fmt.Errorf("%s: %w", method, r.Err)
		}
		if out != nil {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	case <-time.After(10 * time.Second):
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("%s: no answer from Chrome", method)
	}
}

// post sends a command to a session and does not wait for the reply.
func (c *cdpClient) post(sessionID, method string, params any) {
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params, "sessionId": sessionID})
	_ = c.send(b)
}

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Embedder struct {
		Active bool `json:"tabActive"`
	} `json:"embedderData"`
}

func (c *cdpClient) targets(kind string) ([]targetInfo, error) {
	var out struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	err := c.call("Target.getTargets", map[string]any{"filter": []map[string]string{{"type": kind}}}, &out)
	return out.TargetInfos, err
}

// installPanel loads the extension in dir into Chrome and returns its id.
func installPanel(c *cdpClient, dir string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := c.call("Extensions.loadUnpacked", map[string]string{"path": dir}, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// openSidePanel clicks the extension's toolbar button on the active tab, which opens the side panel. The extension's
// worker sets that behavior when it starts, so this retries for a few seconds until the panel page exists.
func openSidePanel(c *cdpClient, extID string) error {
	prefix := "chrome-extension://" + extID + "/"
	var last error = errors.New("the side panel did not open")
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(400 * time.Millisecond) {
		tabs, err := c.targets("tab")
		if err != nil || len(tabs) == 0 {
			if err != nil {
				last = err
			}
			continue
		}
		tab := tabs[0]
		for _, t := range tabs {
			if t.Embedder.Active {
				tab = t
				break
			}
		}
		if err := c.call("Extensions.triggerAction", map[string]string{"id": extID, "targetId": tab.TargetID}, nil); err != nil {
			last = err
			continue
		}
		time.Sleep(300 * time.Millisecond)
		pages, _ := c.targets("page")
		for _, p := range pages {
			if strings.HasPrefix(p.URL, prefix) {
				return nil
			}
		}
	}
	return last
}

// sidePanel writes the extension for this run's panel, installs it and opens the side panel.
func sidePanel(br *Browser, dir string, p *Panel) error {
	if br.CDP == nil {
		return errors.New("no DevTools connection to Chrome")
	}
	if err := writeExtension(dir, p.Port, p.Secret()); err != nil {
		return err
	}
	id, err := installPanel(br.CDP, dir)
	if err != nil {
		return err
	}
	br.extID = id
	return openSidePanel(br.CDP, id)
}
