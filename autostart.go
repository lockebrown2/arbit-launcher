package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Start at login is opt-in. Each OS has one small, user-level entry (no admin rights), always `<this binary> --background`:
//
//	Windows  HKCU\Software\Microsoft\Windows\CurrentVersion\Run  value ArbitLauncher
//	macOS    ~/Library/LaunchAgents/com.arbit.launcher.plist
//	Linux    <config dir>/autostart/arbit-launcher.desktop
const (
	runKey      = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	runValue    = "ArbitLauncher"
	plistName   = "com.arbit.launcher.plist"
	desktopName = "arbit-launcher.desktop"
)

// autostartFile is the entry's file on macOS and Linux ("" on Windows, where it is a registry value).
func autostartFile(goos, home, cfgDir string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", plistName)
	case "windows":
		return ""
	default:
		return filepath.Join(cfgDir, "autostart", desktopName)
	}
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// autostartContent is the file written for exe on macOS or Linux.
func autostartContent(goos, exe string) string {
	if goos == "darwin" {
		return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.arbit.launcher</string>
<key>ProgramArguments</key><array><string>` + xmlEsc(exe) + `</string><string>--background</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`
	}
	// .desktop Exec: quote the path, escape the characters the spec treats as special.
	q := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$", `\$`).Replace(exe)
	return "[Desktop Entry]\nType=Application\nName=Arbit launcher\nExec=\"" + q + "\" --background\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
}

func exePath() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p, nil
}

// openedAsApp: exe is inside a macOS .app and was started by Finder or the Dock, which pass no arguments and no TERM.
func openedAsApp(exe string, args bool, term string) bool {
	return strings.Contains(exe, ".app/Contents/MacOS/") && !args && term == ""
}

func autostartEnabled() bool {
	if runtime.GOOS == "windows" {
		return exec.Command("reg", "query", runKey, "/v", runValue).Run() == nil
	}
	f, ok := autostartPath()
	if !ok {
		return false
	}
	_, err := os.Stat(f)
	return err == nil
}

func autostartPath() (string, bool) {
	home, _ := os.UserHomeDir()
	cd, err := os.UserConfigDir()
	if err != nil {
		return "", false
	}
	return autostartFile(runtime.GOOS, home, cd), true
}

func setAutostart(on bool) error {
	if runtime.GOOS == "windows" {
		if !on {
			if !autostartEnabled() {
				return nil
			}
			return exec.Command("reg", "delete", runKey, "/v", runValue, "/f").Run()
		}
		exe, err := exePath()
		if err != nil {
			return err
		}
		return exec.Command("reg", "add", runKey, "/v", runValue, "/t", "REG_SZ", "/d", `"`+exe+`" --background`, "/f").Run()
	}
	f, ok := autostartPath()
	if !ok {
		return fmt.Errorf("no config folder")
	}
	if !on {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := exePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, []byte(autostartContent(runtime.GOOS, exe)), 0o644)
}
