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
// installs it over Chrome's DevTools pipe with Extensions.loadUnpacked: Google Chrome ignores --load-extension since
// version 137, and the pipe is the supported way. The pipe is only between this process and Chrome; the agent keeps
// using the DevTools port.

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

// pipeCDP is a DevTools client on Chrome's --remote-debugging-pipe: JSON messages, each ended by a NUL byte.
type pipeCDP struct {
	w       *os.File
	mu      sync.Mutex
	next    int
	pending map[int]chan pipeReply
	onEvent func(method, sessionID string, params json.RawMessage) // called on the reader goroutine; must not block
}

type pipeReply struct {
	Result json.RawMessage
	Err    error
}

func newPipeCDP(w, r *os.File) *pipeCDP {
	c := &pipeCDP{w: w, pending: map[int]chan pipeReply{}}
	go c.read(r)
	return c
}

func (c *pipeCDP) read(r *os.File) {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		msg, err := br.ReadBytes(0)
		if err != nil {
			c.mu.Lock()
			for id, ch := range c.pending {
				ch <- pipeReply{Err: errors.New("Chrome closed the DevTools pipe")}
				delete(c.pending, id)
			}
			c.pending = nil
			c.mu.Unlock()
			return
		}
		var m struct {
			ID        int             `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
			Result    json.RawMessage `json:"result"`
			Error     *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(msg[:len(msg)-1], &m) != nil {
			continue
		}
		if m.ID == 0 {
			c.mu.Lock()
			on := c.onEvent
			c.mu.Unlock()
			if on != nil && m.Method != "" {
				on(m.Method, m.SessionID, m.Params)
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[m.ID]
		delete(c.pending, m.ID)
		c.mu.Unlock()
		if ch == nil {
			continue
		}
		if m.Error != nil {
			ch <- pipeReply{Err: errors.New(m.Error.Message)}
		} else {
			ch <- pipeReply{Result: m.Result}
		}
	}
}

// call sends one browser-level command and waits up to 10 s for its reply.
func (c *pipeCDP) call(method string, params any, out any) error {
	return c.callSession("", method, params, out)
}

// callSession sends a command to an attached target's session ("" for the browser).
func (c *pipeCDP) callSession(sessionID, method string, params any, out any) error {
	c.mu.Lock()
	if c.pending == nil {
		c.mu.Unlock()
		return errors.New("Chrome closed the DevTools pipe")
	}
	c.next++
	id := c.next
	ch := make(chan pipeReply, 1)
	c.pending[id] = ch
	m := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		m["sessionId"] = sessionID
	}
	b, _ := json.Marshal(m)
	_, err := c.w.Write(append(b, 0))
	c.mu.Unlock()
	if err != nil {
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

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	Embedder struct {
		Active bool `json:"tabActive"`
	} `json:"embedderData"`
}

func (c *pipeCDP) targets(kind string) ([]targetInfo, error) {
	var out struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	err := c.call("Target.getTargets", map[string]any{"filter": []map[string]string{{"type": kind}}}, &out)
	return out.TargetInfos, err
}

// installPanel loads the extension in dir into Chrome and returns its id.
func installPanel(c *pipeCDP, dir string) (string, error) {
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
func openSidePanel(c *pipeCDP, extID string) error {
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
		return errors.New("no DevTools pipe to Chrome")
	}
	if err := writeExtension(dir, p.Port, p.Secret()); err != nil {
		return err
	}
	id, err := installPanel(br.CDP, dir)
	if err != nil {
		return err
	}
	return openSidePanel(br.CDP, id)
}
