// Package server is the companion's loopback HTTP API and setup page.
package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/pairing"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
)

// Limits on what one request may ask for.
const (
	maxBodyBytes   = 64 << 10 // request bodies are small JSON objects
	maxQueryBytes  = 1024
	maxPageSize    = 200
	defaultPage    = 50
	searchTimeout  = 10 * time.Second
	pairingWindow  = 5 * time.Minute
	maxRecentPaths = 5000
)

// SearchProvider is the interface the server calls on the file-indexer registry.
type SearchProvider interface {
	Search(ctx context.Context, req protocol.SearchRequest) (protocol.SearchResponse, error)
	Infos() []protocol.IndexerInfo
	Default() index.Indexer // nil when no indexer is available
}

// Authorizer is the interface the server calls on the pairing manager.
type Authorizer interface {
	IsPaired(origin string) bool
	PairingOpen() bool
	OpenPairingWindow(d time.Duration) (code string, expires time.Time, err error)
	Pair(origin, clientName, code string) (string, error)
	Authorize(origin, token string) bool
	Proof(origin, nonce string) string
	Clients() []pairing.Client
	Revoke(origin string) error
}

// Deps groups all injectable dependencies for the server.
type Deps struct {
	Registry SearchProvider
	Pairing  Authorizer
	Opener   Opener
	Name     string // e.g. "fast-travel-companion"
	Version  string
	OS       protocol.OS
	// Port is the listen port. Requests whose Host header names another port
	// are refused; 0 (tests) accepts any loopback port.
	Port int
	// SetupKey unlocks the setup page. It lives only in the user's config
	// directory, so the page's pairing code and controls are reachable by the
	// user who runs the companion and nobody else.
	SetupKey string
	// Preferred returns the user's chosen backend ("" = automatic), and
	// SetPreferred changes it, reporting false for an unavailable one.
	// Optional: without them the choice cannot be changed from a client.
	Preferred    func() string
	SetPreferred func(id string) bool
	// Autostart reports whether the companion starts at login. Optional.
	Autostart func() bool
	// CheckUpdate asks the release list for the newest version; InstallUpdate
	// downloads, verifies and installs it, then restarts the companion. Both
	// run only when the user clicks them on the setup page. Optional.
	CheckUpdate   func(ctx context.Context) (latest string, err error)
	InstallUpdate func(ctx context.Context, version string) error
	// Stop shuts the companion down; Uninstall also removes its autostart
	// entry and settings. Optional: the buttons are hidden when nil.
	Stop      func()
	Uninstall func()
}

// Server is the companion HTTP server.
type Server struct {
	deps Deps

	// recent holds the paths returned by recent searches. /v1/open only acts
	// on these, so a stolen token cannot be used to launch arbitrary files.
	recentMu    sync.Mutex
	recent      map[string]struct{}
	recentOrder []string

	// available is the newer version found by the last update check, if any.
	updateMu  sync.Mutex
	available string
}

// New creates a Server with the given dependencies.
func New(d Deps) *Server {
	return &Server{deps: d, recent: make(map[string]struct{})}
}

// Handler returns the HTTP handler with all routes, wrapped in the Host check
// and the body-size limit.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ping", s.handlePing)
	// Browsers omit the Origin header on an extension's GET requests but send
	// it on POST, and the proof is per Origin — so a client that wants a proof
	// pings with POST.
	mux.HandleFunc("POST /v1/ping", s.handlePing)
	mux.HandleFunc("POST /v1/pair", s.handlePair)
	mux.HandleFunc("POST /v1/search", s.handleSearch)
	mux.HandleFunc("POST /v1/open", s.handleOpen)
	mux.HandleFunc("POST /v1/config", s.handleConfig)
	mux.HandleFunc("GET /setup", s.handleSetup)
	mux.HandleFunc("POST /setup/revoke", s.handleSetupRevoke)
	mux.HandleFunc("POST /setup/stop", s.handleSetupStop)
	mux.HandleFunc("POST /setup/check-update", s.handleSetupCheckUpdate)
	mux.HandleFunc("POST /setup/update", s.handleSetupUpdate)
	mux.HandleFunc("POST /setup/uninstall", s.handleSetupUninstall)
	return s.guard(mux)
}

// guard rejects requests that did not address the companion by its loopback
// name, and caps request bodies.
//
// The Host check is what stops DNS rebinding: a web page whose hostname has
// been re-pointed at 127.0.0.1 is same-origin with the companion as far as the
// browser is concerned, but its requests still carry its own hostname in Host.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hostAllowed(r.Host) {
			writeErr(w, http.StatusForbidden, protocol.ErrUnauthorized, "unexpected Host header")
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) hostAllowed(hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return false
	}
	if host != "127.0.0.1" && host != "localhost" {
		return false
	}
	return s.deps.Port == 0 || port == strconv.Itoa(s.deps.Port)
}

// rememberResults records paths the client was shown, for /v1/open.
func (s *Server) rememberResults(results []protocol.FileResult) {
	s.recentMu.Lock()
	defer s.recentMu.Unlock()
	for _, r := range results {
		if _, ok := s.recent[r.Path]; ok {
			continue
		}
		s.recent[r.Path] = struct{}{}
		s.recentOrder = append(s.recentOrder, r.Path)
	}
	for len(s.recentOrder) > maxRecentPaths {
		delete(s.recent, s.recentOrder[0])
		s.recentOrder = s.recentOrder[1:]
	}
}

func (s *Server) wasReturned(path string) bool {
	s.recentMu.Lock()
	defer s.recentMu.Unlock()
	_, ok := s.recent[path]
	return ok
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// writeJSON writes v encoded as JSON with the given HTTP status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr writes an ErrorResponse JSON body with the given HTTP status.
func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, protocol.ErrorResponse{Error: code, Message: msg})
}

// bearerToken extracts the token from "Authorization: Bearer <token>".
// The token value is never logged.
func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, prefix) {
		return ""
	}
	return auth[len(prefix):]
}

// requireAuth checks that the request carries the bearer token belonging to
// its Origin. It writes a 401 response and returns false on failure.
func (s *Server) requireAuth(w http.ResponseWriter, r *http.Request) bool {
	if !s.deps.Pairing.Authorize(r.Header.Get("Origin"), bearerToken(r)) {
		writeErr(w, http.StatusUnauthorized, protocol.ErrUnauthorized, "invalid or missing credentials")
		return false
	}
	return true
}

// decodeJSON reads a JSON body into v, writing a 400 on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, "invalid JSON body")
		return false
	}
	return true
}
