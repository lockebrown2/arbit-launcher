package main

import (
	"encoding/json"
	"strings"
)

// hideWebdriverJS runs in every page and frame before its own scripts. The DevTools pipe makes navigator.webdriver
// true, and Google's sign-in refuses such a browser. The flag that prevents it puts a warning bar in the window, so
// this is what hides it.
const hideWebdriverJS = `(() => { try { Object.defineProperty(navigator, 'webdriver', { get: () => undefined, configurable: true }); } catch (e) {} })();`

// frameTargets: frames from other sites run in processes of their own, which a page's scripts do not reach.
var frameTargets = map[string]any{
	"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
	"filter": []map[string]any{{"type": "iframe", "exclude": false}},
}

// hideAutomation is for a Chrome the launcher started. One the user started has no pipe, so navigator.webdriver is
// already false there. It attaches the launcher's DevTools pipe to every page, now and as they open (new tabs, popups), and
// adds hideWebdriverJS to each before it runs anything (Page.addScriptToEvaluateOnNewDocument). The pipe's sessions
// stay attached: a script added through a session is dropped when that session detaches.
func hideAutomation(c *cdpClient) error {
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
			// Sent in order without waiting for replies: a page that is still opening is paused and answers some of them
			// only once it runs, so waiting would hold it up (popups hung for 10 s) or let its scripts run first.
			if t := p.TargetInfo.Type; (t == "page" || t == "iframe") && !strings.HasPrefix(p.TargetInfo.URL, "chrome-extension://") {
				// Chrome only runs new-document scripts in a session that has the Page domain enabled.
				c.post(p.SessionID, "Page.enable", map[string]any{})
				c.post(p.SessionID, "Page.addScriptToEvaluateOnNewDocument",
					map[string]any{"source": hideWebdriverJS, "runImmediately": true})
				c.post(p.SessionID, "Target.setAutoAttach", frameTargets)
			}
			if p.Waiting { // a page that is opening waits for this before it loads anything
				c.post(p.SessionID, "Runtime.runIfWaitingForDebugger", map[string]any{})
			}
		}()
	}
	c.mu.Unlock()
	return c.call("Target.setAutoAttach", map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
		"filter": []map[string]any{{"type": "page", "exclude": false}},
	}, nil)
}
