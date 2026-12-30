package main

import "testing"

func TestOpenedAsApp(t *testing.T) {
	app := "/Applications/Arbit Launcher.app/Contents/MacOS/arbit-launcher"
	for _, c := range []struct {
		exe  string
		args bool
		term string
		want bool
	}{
		{app, false, "", true},
		{app, false, "xterm-256color", false}, // the second start, in Terminal
		{app, true, "", false},                // start at login: --background
		{"/Users/a/bin/arbit-launcher", false, "", false},
	} {
		if got := openedAsApp(c.exe, c.args, c.term); got != c.want {
			t.Errorf("openedAsApp(%q, %v, %q) = %v", c.exe, c.args, c.term, got)
		}
	}
}
