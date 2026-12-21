package main

import (
	"runtime"
	"strings"
	"testing"
)

func TestAutostartFiles(t *testing.T) {
	if got := autostartFile("darwin", "/Users/a", "/x"); got != "/Users/a/Library/LaunchAgents/com.arbit.launcher.plist" {
		t.Fatal(got)
	}
	if got := autostartFile("linux", "/home/a", "/home/a/.config"); got != "/home/a/.config/autostart/arbit-launcher.desktop" {
		t.Fatal(got)
	}
	if autostartFile("windows", "C:\\u", "C:\\c") != "" {
		t.Fatal("windows uses the registry")
	}
	p := autostartContent("darwin", "/Apps/a&b/arbit-launcher")
	if !strings.Contains(p, "<string>/Apps/a&amp;b/arbit-launcher</string><string>--background</string>") || !strings.Contains(p, "<key>RunAtLoad</key><true/>") {
		t.Fatal(p)
	}
	d := autostartContent("linux", `/home/a/My "Apps"/arbit-launcher`)
	if !strings.Contains(d, `Exec="/home/a/My \"Apps\"/arbit-launcher" --background`) {
		t.Fatal(d)
	}
}

func TestAutostartRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("would write the real registry")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home+"/.config")
	if autostartEnabled() {
		t.Fatal("should start off")
	}
	if err := setAutostart(true); err != nil {
		t.Fatal(err)
	}
	if !autostartEnabled() {
		t.Fatal("should be on")
	}
	if err := setAutostart(false); err != nil {
		t.Fatal(err)
	}
	if autostartEnabled() {
		t.Fatal("should be off")
	}
	if err := setAutostart(false); err != nil {
		t.Fatal("turning off twice must not fail:", err)
	}
}
