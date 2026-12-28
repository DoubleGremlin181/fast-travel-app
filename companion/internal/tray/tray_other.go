//go:build !windows && !linux

// Package tray shows the companion in the system tray on Windows and Linux.
// On other systems it does nothing; the setup page is the interface there.
package tray

// Supported reports whether this build can show a tray icon.
const Supported = false

// Actions are what the tray menu can do.
type Actions struct {
	Version   string
	OpenSetup func()
	Stop      func()
}

// Start does nothing on this platform.
func Start(Actions) (stop func()) { return func() {} }
