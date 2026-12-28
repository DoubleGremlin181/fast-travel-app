package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/pairing"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// handlePing serves GET or POST /v1/ping[?c=<nonce>].
//
// No authentication. "paired" describes the caller's own Origin, so nothing is
// revealed about other clients. With a nonce, a paired caller also gets a
// proof (see protocol.PingResponse.Proof).
func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	defaultID := ""
	if d := s.deps.Registry.Default(); d != nil {
		defaultID = d.ID()
	}
	indexers := s.deps.Registry.Infos()
	if indexers == nil {
		indexers = []protocol.IndexerInfo{}
	}
	origin := r.Header.Get("Origin")
	nonce := r.URL.Query().Get("c")
	if len(nonce) > 128 {
		nonce = ""
	}

	resp := protocol.PingResponse{
		Name:            s.deps.Name,
		Version:         s.deps.Version,
		ProtocolVersion: protocol.ProtocolVersion,
		OS:              s.deps.OS,
		Paired:          s.deps.Pairing.IsPaired(origin),
		PairingOpen:     s.deps.Pairing.PairingOpen(),
		DefaultIndexer:  defaultID,
		Indexers:        indexers,
		Proof:           s.deps.Pairing.Proof(origin, nonce),
	}
	if s.deps.Preferred != nil {
		resp.PreferredIndexer = s.deps.Preferred()
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleConfig serves POST /v1/config. Auth required.
//
// The only setting a client can change is which index answers searches: an
// available indexer id, or "" to let the companion choose.
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	var req protocol.ConfigRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if s.deps.SetPreferred == nil {
		writeErr(w, http.StatusNotImplemented, protocol.ErrInternal, "this companion cannot change its index")
		return
	}
	if !s.deps.SetPreferred(req.PreferredIndexer) {
		writeErr(w, http.StatusBadRequest, protocol.ErrIndexerUnavailable, "that index is not available on this computer")
		return
	}
	writeJSON(w, http.StatusOK, protocol.OpenResponse{OK: true})
}

// handlePair serves POST /v1/pair with {clientName, code}.
//
// The caller must be a browser extension (by Origin) and must present the code
// from the setup page while the pairing window is open.
//
//	not an extension → 403 unauthorized
//	window closed    → 403 pairing_closed
//	wrong code       → 403 bad_code
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if !pairing.IsExtensionOrigin(origin) {
		writeErr(w, http.StatusForbidden, protocol.ErrUnauthorized, "only a browser extension can pair")
		return
	}
	var req protocol.PairRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.ClientName) > 100 {
		req.ClientName = req.ClientName[:100]
	}

	token, err := s.deps.Pairing.Pair(origin, req.ClientName, strings.TrimSpace(req.Code))
	switch {
	case err == nil:
		// The token is returned only in the response body — never logged.
		writeJSON(w, http.StatusOK, protocol.PairResponse{Token: token})
	case errors.Is(err, pairing.ErrPairingClosed):
		writeErr(w, http.StatusForbidden, protocol.ErrPairingClosed, "pairing is not open; open the companion's setup page to get a code")
	case errors.Is(err, pairing.ErrBadCode):
		writeErr(w, http.StatusForbidden, protocol.ErrBadCode, "that code does not match the one on the companion's setup page")
	case errors.Is(err, pairing.ErrBadOrigin):
		writeErr(w, http.StatusForbidden, protocol.ErrUnauthorized, "only a browser extension can pair")
	default:
		writeErr(w, http.StatusInternalServerError, protocol.ErrInternal, "pairing failed")
	}
}

// handleSearch serves POST /v1/search. Auth required.
//
//	oversized or unparsable query → 400 bad_request
//	no indexer                    → 503 indexer_unavailable
//	took too long                 → 504 internal
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	var req protocol.SearchRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Query) > maxQueryBytes {
		writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, "query is too long")
		return
	}
	switch req.QueryMode {
	case "":
		req.QueryMode = query.ModeSimple
	case query.ModeSimple, query.ModeWildcard, query.ModeRegex:
	default:
		writeErr(w, http.StatusBadRequest, protocol.ErrUnsupportedMode, "queryMode must be simple, wildcard or regex")
		return
	}
	// Pre-validate so a bad query is a 400, not a 500.
	if _, err := query.Parse(req.Query, req.QueryMode); err != nil {
		writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		return
	}
	if req.PageSize <= 0 {
		req.PageSize = defaultPage
	}
	if req.PageSize > maxPageSize {
		req.PageSize = maxPageSize
	}
	if req.Page < 0 {
		req.Page = 0
	}

	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	resp, err := s.deps.Registry.Search(ctx, req)
	if err != nil {
		switch {
		case errors.Is(err, index.ErrNoIndexer):
			writeErr(w, http.StatusServiceUnavailable, protocol.ErrIndexerUnavailable, "no file indexer available")
		case errors.Is(err, index.ErrQueryTooBroad):
			writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, err.Error())
		case ctx.Err() != nil:
			writeErr(w, http.StatusGatewayTimeout, protocol.ErrInternal, "search took too long")
		default:
			writeErr(w, http.StatusInternalServerError, protocol.ErrInternal, "search failed")
		}
		return
	}
	s.rememberResults(resp.Results)
	writeJSON(w, http.StatusOK, resp)
}

// handleOpen serves POST /v1/open. Auth required.
//
// Only a path this companion recently returned from a search can be opened.
// A file that would run code when opened (see isLaunchable) is revealed in the
// file manager instead, so opening a search result never executes it.
func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w, r) {
		return
	}
	var req protocol.OpenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Path == "" {
		writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, "path is required")
		return
	}
	// Checked before touching the filesystem: stat-ing a network path would
	// already contact the remote host.
	if !filepath.IsAbs(req.Path) || isNetworkPath(req.Path) || !s.wasReturned(req.Path) {
		writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, "path is not a recent search result")
		return
	}
	info, err := os.Stat(req.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, "path does not exist or is not accessible")
		return
	}

	if req.Reveal || isLaunchable(req.Path, info) {
		err = s.deps.Opener.Reveal(req.Path)
	} else {
		err = s.deps.Opener.Open(req.Path)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, protocol.ErrInternal, "open failed")
		return
	}
	writeJSON(w, http.StatusOK, protocol.OpenResponse{OK: true})
}

// isNetworkPath reports whether path is a UNC or device path.
func isNetworkPath(path string) bool {
	return strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//")
}

// launchableExts are file types whose default "open" action runs code.
var launchableExts = map[string]bool{
	// Windows
	".exe": true, ".com": true, ".bat": true, ".cmd": true, ".scr": true, ".pif": true,
	".msi": true, ".msp": true, ".lnk": true, ".url": true, ".ps1": true, ".vbs": true,
	".vbe": true, ".js": true, ".jse": true, ".wsf": true, ".wsh": true, ".hta": true,
	".cpl": true, ".reg": true, ".jar": true,
	// macOS
	".app": true, ".command": true, ".terminal": true, ".tool": true, ".workflow": true,
	".action": true, ".scpt": true, ".pkg": true, ".prefpane": true,
	// Linux
	".desktop": true, ".sh": true, ".appimage": true, ".run": true,
}

// isLaunchable reports whether opening path would execute it.
func isLaunchable(path string, info os.FileInfo) bool {
	if launchableExts[strings.ToLower(filepath.Ext(path))] {
		return true
	}
	// A Unix file with an execute bit and no extension is a program or script.
	return !info.IsDir() && filepath.Ext(path) == "" && info.Mode().Perm()&0o111 != 0 && os.PathSeparator == '/'
}
