package server

import (
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/proc"
)

// Opener opens or reveals a file using the host OS's default mechanism.
// It is injectable so tests can supply a fake without spawning real processes.
type Opener interface {
	Open(path string) error   // open the file in its default application
	Reveal(path string) error // show the file's parent directory in the file manager
}

// openCommand returns the name and args to open (reveal=false) or reveal
// (reveal=true) path on goos. It is a pure function — no side effects — so
// it can be tested on any platform.
func openCommand(goos, path string, reveal bool) (name string, args []string) {
	switch goos {
	case "windows":
		if reveal {
			// explorer /select,<path> highlights the file in Explorer.
			return "explorer", []string{"/select," + path}
		}
		// Hand the path to the shell's file-association handler directly.
		// Going through `cmd /c start` would let cmd.exe interpret & | ^ %
		// in a file name as commands.
		return "rundll32", []string{"url.dll,FileProtocolHandler", path}
	case "darwin":
		if reveal {
			// open -R reveals (selects) the file in Finder.
			return "open", []string{"-R", path}
		}
		return "open", []string{path}
	default: // linux and unknown OSes
		if reveal {
			// xdg-open the parent directory (closest Linux equivalent).
			return "xdg-open", []string{filepath.Dir(path)}
		}
		return "xdg-open", []string{path}
	}
}

// OSOpener is an Opener that dispatches on runtime.GOOS.
type OSOpener struct{}

var _ Opener = (*OSOpener)(nil)

// Open opens path in its default application for the current OS.
func (o *OSOpener) Open(path string) error {
	name, args := openCommand(runtime.GOOS, path, false)
	return run(name, args)
}

// Reveal shows path's location in the host file manager for the current OS.
func (o *OSOpener) Reveal(path string) error {
	name, args := openCommand(runtime.GOOS, path, true)
	return run(name, args)
}

// run starts the opener without waiting for it to finish.
//
// xdg-open stays in the foreground for as long as the program it launched
// runs when that program was not already open (the first browser window, an
// image viewer), so waiting would block the caller — at first run, before the
// companion had even started serving. Only a failure to start is an error;
// exit statuses are ignored (explorer.exe, for one, exits 1 on success).
func run(name string, args []string) error {
	cmd := exec.Command(name, args...)
	proc.Hide(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() //nolint:errcheck // reap the child
	return nil
}

// NewOpener returns an Opener appropriate for the current OS.
func NewOpener() Opener {
	return &OSOpener{}
}
