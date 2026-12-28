//go:build windows || linux

// Package tray shows the companion in the system tray, so there is something
// to see and click for a program that otherwise has no window.
//
// It is available on Windows and Linux. macOS needs Objective-C (cgo), which
// would end cross-compiling the companion from Linux; there, and wherever the
// desktop has no tray, the setup page is the interface.
package tray

import (
	_ "embed"
	"log"

	"fyne.io/systray"
)

//go:embed icon.png
var iconPNG []byte

// Supported reports whether this build can show a tray icon.
const Supported = true

// Actions are what the tray menu can do.
type Actions struct {
	Version   string
	OpenSetup func()
	Stop      func()
}

// Start shows the tray icon and returns a function that removes it.
//
// It never blocks and never fails the companion: on a desktop without a tray
// (or without a session bus) the icon simply does not appear.
func Start(a Actions) (stop func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("tray: unavailable (%v)", r)
			stop = func() {}
		}
	}()

	start, end := systray.RunWithExternalLoop(func() {
		systray.SetIcon(icon())
		systray.SetTitle("")
		systray.SetTooltip("Fast Travel Companion")

		title := systray.AddMenuItem("Fast Travel Companion "+a.Version, "")
		title.Disable()
		systray.AddSeparator()
		open := systray.AddMenuItem("Open setup page…", "Pair a browser, see connected browsers, update or remove")
		quit := systray.AddMenuItem("Stop", "Stop until the next login")

		go func() {
			for {
				select {
				case <-open.ClickedCh:
					if a.OpenSetup != nil {
						a.OpenSetup()
					}
				case <-quit.ClickedCh:
					if a.Stop != nil {
						a.Stop()
					}
					return
				}
			}
		}()
	}, nil)
	start()
	return end
}
