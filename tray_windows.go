//go:build windows

package main

import (
	"context"
	_ "embed"
	"time"

	"fyne.io/systray"
)

//go:embed icon.ico
var trayIcon []byte

// runTray shows a notification-area icon: Open panel, a status line, Start at login, Quit. It returns when the
// launcher is shutting down (ctx done) or the user picks Quit.
func runTray(ctx context.Context, quit context.CancelFunc, link string, setAuto func(bool) error) {
	systray.Run(func() {
		systray.SetIcon(trayIcon)
		systray.SetTitle("Arbit")
		systray.SetTooltip("Arbit launcher")
		open := systray.AddMenuItem("Open panel", "Open the control panel in your browser")
		if link == "" {
			open.Disable()
		}
		st := systray.AddMenuItem("starting…", "")
		st.Disable()
		systray.AddSeparator()
		auto := systray.AddMenuItemCheckbox("Start at login", "Start the launcher when you sign in", autostartEnabled())
		systray.AddSeparator()
		exit := systray.AddMenuItem("Quit", "Stop the launcher and close its Chrome window")

		go func() {
			tick := time.NewTicker(2 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-open.ClickedCh:
					_ = openURL(link)
				case <-auto.ClickedCh:
					want := !auto.Checked()
					if err := setAuto(want); err == nil {
						if want {
							auto.Check()
						} else {
							auto.Uncheck()
						}
					}
				case <-exit.ClickedCh:
					quit()
					systray.Quit()
					return
				case <-tick.C:
					state.mu.Lock()
					c, b := state.Connected, state.Browser
					state.mu.Unlock()
					switch {
					case c && b:
						st.SetTitle("Connected, browser open")
					case c:
						st.SetTitle("Connected, browser closed")
					default:
						st.SetTitle("Not connected, retrying")
					}
				case <-ctx.Done():
					systray.Quit()
					return
				}
			}
		}()
	}, func() {})
}
