//go:build !windows

package main

import "context"

// runTray: the tray icon is Windows-only for now (macOS needs cgo, Linux desktops differ). Elsewhere the launcher
// runs in the terminal or in the background, and the panel is the control surface.
func runTray(ctx context.Context, quit context.CancelFunc, link string, setAuto func(bool) error) {}
