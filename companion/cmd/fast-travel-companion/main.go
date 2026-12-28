// Command fast-travel-companion is the companion daemon for the Fast Travel
// browser extension. It serves file searches to paired extensions over a
// loopback HTTP API, using the file index the operating system already keeps.
//
// Started by the user it opens its setup page; started at login (--background)
// it stays silent. Starting it while it is already running just opens the
// setup page of the running instance.
//
// The version is injected at build time:
//
//	go build -ldflags "-X main.version=1.2.3" ./cmd/fast-travel-companion
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/autostart"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/config"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/pairing"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/proc"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/server"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/tray"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/update"
)

// version is set via -ldflags at build time; falls back to "dev".
var version = "dev"

const appName = "fast-travel-companion"

func main() {
	var (
		showVersion = flag.Bool("version", false, "print the version and exit")
		background  = flag.Bool("background", false, "start without opening the setup page (used by the login autostart entry)")
		noAutostart = flag.Bool("no-autostart", false, "do not register the companion to start at login")
		noTray      = flag.Bool("no-tray", false, "do not show a tray icon")
		stop        = flag.Bool("stop", false, "stop the running companion")
		uninstall   = flag.Bool("uninstall", false, "stop the companion, remove it from login startup and delete its settings")
		doUpdate    = flag.Bool("update", false, "download and install the newest version, then restart")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(appName, version)
		return
	}

	userCfgDir, err := os.UserConfigDir()
	if err != nil {
		log.Fatalf("%s: cannot determine user config dir: %v", appName, err)
	}
	configDir := filepath.Join(userCfgDir, appName)

	running, alive := findRunning(configDir)
	switch {
	case *doUpdate:
		os.Exit(updateFromCLI(running, alive))
	case *stop:
		if alive {
			postSetup(running, "stop")
		}
		return
	case *uninstall:
		if alive {
			postSetup(running, "uninstall")
		} else {
			removeEverything(configDir)
		}
		fmt.Println("Fast Travel Companion was removed from startup and its settings deleted. You can now delete this program file.")
		return
	case alive:
		// Already running: a second start is the user asking for the setup page.
		if !*background {
			if err := server.NewOpener().Open(setupURL(running)); err != nil {
				fmt.Println("Fast Travel Companion is already running. Setup page:", setupURL(running))
			}
		}
		return
	}

	if err := os.MkdirAll(configDir, 0700); err != nil {
		log.Fatalf("%s: cannot create %s: %v", appName, configDir, err)
	}
	logTo(configDir)

	cfg, cfgErr := config.Load(configDir)
	if cfgErr != nil {
		log.Printf("warn: could not load config (%v); using defaults", cfgErr)
	}
	cfg = cfg.WithDefaults()

	ensureUTF8Locale()
	reg := index.NewLive(index.ExecRunner{}, cfg.PreferredIndexer)

	pm, err := pairing.New(configDir)
	if err != nil {
		log.Fatalf("pairing: %v", err)
	}

	ln, port, err := server.ListenLoopback(cfg.Port)
	if err != nil {
		log.Fatalf("%v", err)
	}

	setupKey, err := randomHex(24)
	if err != nil {
		log.Fatalf("cannot generate setup key: %v", err)
	}
	self := runtimeState{Port: port, SetupKey: setupKey, PID: os.Getpid()}
	if err := writeRuntime(configDir, self); err != nil {
		log.Fatalf("cannot write runtime state: %v", err)
	}
	defer os.Remove(runtimePath(configDir))

	httpSrv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	var once sync.Once
	shutdown := func() {
		once.Do(func() {
			// Give the page that asked for the stop time to receive its reply.
			time.Sleep(300 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = httpSrv.Shutdown(ctx)
		})
	}

	opener := server.NewOpener()
	httpSrv.Handler = server.New(server.Deps{
		Registry:  reg,
		Pairing:   pm,
		Opener:    opener,
		Name:      appName,
		Version:   version,
		OS:        protocolOS(runtime.GOOS),
		Port:      port,
		SetupKey:  setupKey,
		Preferred: reg.Preferred,
		SetPreferred: func(id string) bool {
			if !reg.SetPreferred(id) {
				return false
			}
			// Remember the choice for the next start.
			saved, _ := config.Load(configDir)
			saved.PreferredIndexer = id
			if err := config.Save(configDir, saved); err != nil {
				log.Printf("warn: could not save the index choice: %v", err)
			}
			return true
		},
		Autostart: func() bool { return autostart.IsInstalled() || autostart.ManagedBySystem() },
		CheckUpdate: func(ctx context.Context) (string, error) {
			return update.Latest(ctx, update.SourceFromEnv())
		},
		InstallUpdate: func(ctx context.Context, v string) error {
			exe, err := update.ExePath()
			if err != nil {
				return err
			}
			if err := writable(exe); err != nil {
				return err
			}
			if err := update.Install(ctx, update.SourceFromEnv(), v, runtime.GOOS, runtime.GOARCH, exe); err != nil {
				return err
			}
			log.Printf("updated to %s; restarting", v)
			restartWith.Store(&exe)
			go shutdown()
			return nil
		},
		Stop: shutdown,
		Uninstall: func() {
			// Remove first: once shutdown returns, main exits and would take
			// this goroutine with it.
			removeEverything(configDir)
			shutdown()
		},
	}).Handler()

	if !*noAutostart && !autostart.ManagedBySystem() {
		if selfPath, err := os.Executable(); err != nil {
			log.Printf("warn: could not determine executable path; not registering for login startup")
		} else if err := autostart.Install(selfPath); err != nil {
			log.Printf("warn: could not register for login startup: %v", err)
		}
	}

	if !*background {
		if err := opener.Open(setupURL(self)); err != nil {
			log.Printf("warn: could not open the setup page (%v); open it by running this program again", err)
		}
	}

	if !*noTray {
		removeTray := tray.Start(tray.Actions{
			Version: version,
			OpenSetup: func() {
				if err := opener.Open(setupURL(self)); err != nil {
					log.Printf("warn: could not open the setup page: %v", err)
				}
			},
			Stop: shutdown,
		})
		defer removeTray()
	}

	sigCh := make(chan os.Signal, 1)
	// SIGHUP is ignored so closing the terminal the companion was started from
	// does not stop it.
	signal.Ignore(syscall.SIGHUP)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Printf("received %v — shutting down", sig)
		shutdown()
	}()

	log.Printf("%s v%s listening on http://127.0.0.1:%d (indexer: %s)", appName, version, port, indexerName(reg))
	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("serve error: %v", err)
	}
	log.Printf("stopped")

	// After an update the new program takes over, silently, once the port is free.
	if exe := restartWith.Load(); exe != nil {
		os.Remove(runtimePath(configDir))
		if err := startDetached(*exe); err != nil {
			log.Printf("could not start the updated companion: %v", err)
		}
	}
}

// restartWith holds the program to start after the server has stopped.
var restartWith atomic.Pointer[string]

// startDetached starts the companion as a background program that outlives
// this process.
func startDetached(exe string) error {
	cmd := exec.Command(exe, autostart.BackgroundFlag)
	proc.Detach(cmd)
	return cmd.Start()
}

// updateFromCLI implements --update: install the newest version and restart
// the running companion, if there is one. Returns the process exit code.
func updateFromCLI(running runtimeState, alive bool) int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	src := update.SourceFromEnv()
	latest, err := update.Latest(ctx, src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Could not check for updates:", err)
		return 1
	}
	if update.Compare(latest, version) <= 0 {
		fmt.Println("Fast Travel Companion", version, "is the latest version.")
		return 0
	}
	exe, err := update.ExePath()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := writable(exe); err != nil {
		fmt.Fprintln(os.Stderr, "Update failed:", err)
		return 1
	}
	if err := update.Install(ctx, src, latest, runtime.GOOS, runtime.GOARCH, exe); err != nil {
		fmt.Fprintln(os.Stderr, "Update failed:", err)
		return 1
	}
	fmt.Println("Updated Fast Travel Companion", version, "→", latest)
	if alive {
		postSetup(running, "stop")
		time.Sleep(time.Second)
		if err := startDetached(exe); err != nil {
			fmt.Fprintln(os.Stderr, "Updated, but could not restart it:", err)
			return 1
		}
	}
	return 0
}

// ---------------------------------------------------------------------------
// Runtime state: how a second start finds the running instance
// ---------------------------------------------------------------------------

// runtimeState is written to the user's config directory (mode 0600) while the
// companion runs. Being able to read it is what proves "I am this user".
type runtimeState struct {
	Port     int    `json:"port"`
	SetupKey string `json:"setupKey"`
	PID      int    `json:"pid"`
}

func runtimePath(configDir string) string { return filepath.Join(configDir, "runtime.json") }

func writeRuntime(configDir string, st runtimeState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(runtimePath(configDir), data, 0600)
}

// findRunning returns the recorded state and whether a companion is actually
// answering on that port (the file may be left over from a crash).
func findRunning(configDir string) (runtimeState, bool) {
	var st runtimeState
	data, err := os.ReadFile(runtimePath(configDir))
	if err != nil || json.Unmarshal(data, &st) != nil || st.Port == 0 {
		return st, false
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/ping", st.Port))
	if err != nil {
		return st, false
	}
	defer resp.Body.Close()
	var ping protocol.PingResponse
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ping) != nil || ping.Name != appName {
		return st, false
	}
	return st, true
}

func setupURL(st runtimeState) string {
	return fmt.Sprintf("http://127.0.0.1:%d/setup?k=%s", st.Port, url.QueryEscape(st.SetupKey))
}

// postSetup asks the running instance to stop or uninstall itself.
func postSetup(st runtimeState, action string) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(
		fmt.Sprintf("http://127.0.0.1:%d/setup/%s", st.Port, action),
		"application/x-www-form-urlencoded",
		strings.NewReader("k="+url.QueryEscape(st.SetupKey)),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not reach the running companion:", err)
		return
	}
	resp.Body.Close()
}

// removeEverything undoes what the companion put on the machine other than its
// own program file: the login-startup entry and the config directory.
func removeEverything(configDir string) {
	// Windows cannot delete a file that is open, so let go of the log first.
	if logFile != nil {
		log.SetOutput(os.Stderr)
		logFile.Close()
		logFile = nil
	}
	if err := autostart.Uninstall(); err != nil {
		log.Printf("warn: could not remove the login startup entry: %v", err)
	}
	if err := os.RemoveAll(configDir); err != nil {
		log.Printf("warn: could not delete %s: %v", configDir, err)
	}
}

// ---------------------------------------------------------------------------
// Small helpers
// ---------------------------------------------------------------------------

// logTo sends the log to companion.log in the config directory as well as
// stderr: started at login, or built as a windowless program on Windows, the
// companion has no terminal to write to. The file is restarted once it passes
// 1 MiB.
func logTo(configDir string) {
	path := filepath.Join(configDir, "companion.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return
	}
	logFile = f
	log.SetOutput(io.MultiWriter(os.Stderr, f))
}

// logFile is the open companion.log, if any.
var logFile *os.File

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func indexerName(reg *index.Live) string {
	if d := reg.Default(); d != nil {
		return d.ID()
	}
	return "none"
}

// protocolOS maps runtime.GOOS to the protocol.OS value reported in /v1/ping.
func protocolOS(goos string) protocol.OS {
	if goos == "darwin" {
		return protocol.OSMacOS
	}
	return protocol.OS(goos)
}

// ensureUTF8Locale gives the index tools a UTF-8 locale when the companion was
// started without one (a login autostart entry often has LANG unset). In the
// C locale locate rejects any non-ASCII pattern, so accented, CJK and emoji
// queries would silently find nothing.
func ensureUTF8Locale() {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return
	}
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := os.Getenv(name); v != "" {
			if !strings.Contains(strings.ToUpper(strings.ReplaceAll(v, "-", "")), "UTF8") {
				os.Setenv("LC_ALL", "C.UTF-8")
			}
			return
		}
	}
	os.Setenv("LC_ALL", "C.UTF-8")
}

// writable reports, in the user's terms, when the program cannot replace
// itself — typically because a system package installed it.
func writable(exe string) error {
	f, err := os.CreateTemp(filepath.Dir(exe), ".ftc-write-test-*")
	if err != nil {
		return fmt.Errorf("this copy was installed by a system package (it is in %s); update it with your package manager", filepath.Dir(exe))
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}
