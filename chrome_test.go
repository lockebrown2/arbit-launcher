package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChromeArgsAreMinimal(t *testing.T) {
	got := strings.Join(chromeArgs(9555, "/tmp/p"), " ")
	if want := "--remote-debugging-port=9555 --user-data-dir=/tmp/p --no-first-run --no-default-browser-check"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestDefaultProfile(t *testing.T) {
	home, old := t.TempDir(), filepath.Join(t.TempDir(), "arbit-agent-profile")
	want := filepath.Join(home, ".arbit", "chrome-profile")
	if p := defaultProfile(home, old); p != want {
		t.Fatalf("new user: %s", p)
	}
	lock := filepath.Join(old, "SingletonLock")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{lock, filepath.Join(old, "Cookies")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if p := defaultProfile(home, old); p != old {
		t.Fatalf("moved a profile that is open: %s", p)
	}
	os.Remove(lock)
	for i := 0; i < 2; i++ {
		if p := defaultProfile(home, old); p != want {
			t.Fatalf("not moved: %s", p)
		}
	}
	if _, err := os.Stat(filepath.Join(want, "Cookies")); err != nil {
		t.Fatal("logins lost in the move")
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
