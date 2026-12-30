package main

import (
	"os"
	"os/exec"
)

// openInTerminal starts the launcher again in a Terminal window when it was opened as an app (double-click), which has
// no terminal of its own: pairing asks there, and Ctrl+C ends it. It reports whether it did.
func openInTerminal() bool {
	exe, err := exePath()
	if err != nil || !openedAsApp(exe, len(os.Args) > 1, os.Getenv("TERM")) {
		return false
	}
	return exec.Command("open", "-a", "Terminal", exe).Run() == nil
}
