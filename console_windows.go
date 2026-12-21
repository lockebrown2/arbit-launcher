//go:build windows

package main

import "syscall"

// hideConsole detaches from the console window so start at login leaves nothing on screen.
func hideConsole() {
	_, _, _ = syscall.NewLazyDLL("kernel32.dll").NewProc("FreeConsole").Call()
}
