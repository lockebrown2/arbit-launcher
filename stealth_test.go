package main

import (
	"strings"
	"testing"
)

func TestChromeArgsHideAutomation(t *testing.T) {
	args := strings.Join(chromeArgs(9222, "/tmp/p"), " ")
	if !strings.Contains(args, "--disable-blink-features=AutomationControlled") {
		t.Fatal("missing --disable-blink-features=AutomationControlled")
	}
	if strings.Contains(args, "--enable-automation") {
		t.Fatal("--enable-automation must not be passed")
	}
}

func TestGoogleChromeFirst(t *testing.T) {
	c := chromeCandidates()
	if len(c) != 3 || len(c[0]) == 0 {
		t.Fatalf("candidates: %v", c)
	}
	for _, p := range c[0] {
		if !strings.Contains(strings.ToLower(p), "chrome") || strings.Contains(strings.ToLower(p), "chromium") {
			t.Fatalf("first group is not Google Chrome: %v", c[0])
		}
	}
}

func TestIsGoogleChrome(t *testing.T) {
	for p, want := range map[string]bool{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`:                         true,
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome":                  true,
		"/usr/bin/google-chrome-stable":                                                 true,
		"/opt/google/chrome/chrome":                                                     true,
		"/root/.cache/ms-playwright/chromium-1255/chrome-linux64/chrome":                false,
		"/usr/bin/chromium":                                                             false,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`:                  false,
		"/Applications/Google Chrome for Testing.app/Contents/MacOS/chrome-for-testing": false,
	} {
		if got := isGoogleChrome(p); got != want {
			t.Errorf("isGoogleChrome(%q) = %v", p, got)
		}
	}
}
