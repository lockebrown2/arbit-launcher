package main

import (
	"encoding/json"
	"strings"
)

// hideWebdriverJS runs in every page before the page's own scripts. --disable-blink-features=AutomationControlled
// already makes navigator.webdriver false, as in a Chrome nobody automates; this is the fallback for a Chrome where
// the flag does not take, so a page never sees navigator.webdriver === true.
const hideWebdriverJS = `(() => { try { if (navigator.webdriver) Object.defineProperty(Navigator.prototype, 'webdriver', { get: () => undefined, configurable: true }); } catch (e) {} })();`

// hideAutomation attaches the launcher's DevTools pipe to every page, now and as they open (new tabs, popups), and
// adds hideWebdriverJS to each before it runs anything (Page.addScriptToEvaluateOnNewDocument). The pipe's sessions
// stay attached: a script added through a session is dropped when that session detaches.
func hideAutomation(c *pipeCDP) error {
	c.mu.Lock()
	c.onEvent = func(method, _ string, params json.RawMessage) {
		if method != "Target.attachedToTarget" {
			return
		}
		var p struct {
			SessionID  string     `json:"sessionId"`
			TargetInfo targetInfo `json:"targetInfo"`
			Waiting    bool       `json:"waitingForDebugger"`
		}
		if json.Unmarshal(params, &p) != nil || p.SessionID == "" {
			return
		}
		go func() {
			if p.TargetInfo.Type == "page" && !strings.HasPrefix(p.TargetInfo.URL, "chrome-extension://") {
				// Chrome only runs new-document scripts in a session that has the Page domain enabled.
				_ = c.callSession(p.SessionID, "Page.enable", map[string]any{}, nil)
				_ = c.callSession(p.SessionID, "Page.addScriptToEvaluateOnNewDocument",
					map[string]any{"source": hideWebdriverJS, "runImmediately": true}, nil)
				_ = c.callSession(p.SessionID, "Runtime.evaluate", map[string]any{"expression": hideWebdriverJS}, nil)
			}
			if p.Waiting { // a page that is opening waits for this before it loads anything
				_ = c.callSession(p.SessionID, "Runtime.runIfWaitingForDebugger", map[string]any{}, nil)
			}
		}()
	}
	c.mu.Unlock()
	return c.call("Target.setAutoAttach", map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
		"filter": []map[string]any{{"type": "page", "exclude": false}},
	}, nil)
}
