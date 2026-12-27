package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/pairing"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/server"
)

const (
	ext      = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
	otherExt = "moz-extension://3f1c2a9e-0000-4000-8000-123456789abc"
	host     = "127.0.0.1:7333"
	setupKey = "test-setup-key"
)

// ---------------------------------------------------------------------------
// Fakes and helpers
// ---------------------------------------------------------------------------

type fakeSearch struct {
	resp    protocol.SearchResponse
	err     error
	lastReq protocol.SearchRequest
}

func (f *fakeSearch) Search(_ context.Context, req protocol.SearchRequest) (protocol.SearchResponse, error) {
	f.lastReq = req
	return f.resp, f.err
}
func (f *fakeSearch) Infos() []protocol.IndexerInfo { return nil }
func (f *fakeSearch) Default() index.Indexer        { return nil }

type fakeOpener struct {
	opened, revealed string
	err              error
}

func (f *fakeOpener) Open(path string) error   { f.opened = path; return f.err }
func (f *fakeOpener) Reveal(path string) error { f.revealed = path; return f.err }

type env struct {
	h       http.Handler
	pm      *pairing.Manager
	search  *fakeSearch
	opener  *fakeOpener
	stopped chan string

	preferred string

	latest    string
	checkErr  error
	checks    int
	installed []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pm, err := pairing.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{pm: pm, search: &fakeSearch{}, opener: &fakeOpener{}, stopped: make(chan string, 2)}
	e.h = server.New(server.Deps{
		Registry: e.search, Pairing: pm, Opener: e.opener,
		Name: "fast-travel-companion", Version: "1.0.0", OS: "linux",
		Port: 7333, SetupKey: setupKey,
		Autostart: func() bool { return true },
		Preferred: func() string { return e.preferred },
		SetPreferred: func(id string) bool {
			if id != "" && id != "plocate" {
				return false
			}
			e.preferred = id
			return true
		},
		CheckUpdate:   func(context.Context) (string, error) { e.checks++; return e.latest, e.checkErr },
		InstallUpdate: func(_ context.Context, v string) error { e.installed = append(e.installed, v); return nil },
		Stop:          func() { e.stopped <- "stop" },
		Uninstall:     func() { e.stopped <- "uninstall" },
	}).Handler()
	return e
}

type reqOpt func(*http.Request)

func origin(o string) reqOpt { return func(r *http.Request) { r.Header.Set("Origin", o) } }
func bearer(t string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+t) }
}
func hostHdr(h string) reqOpt { return func(r *http.Request) { r.Host = h } }

func (e *env) do(method, path string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case string:
		rd = bytes.NewReader([]byte(b))
	case []byte:
		rd = bytes.NewReader(b)
	default:
		data, _ := json.Marshal(b)
		rd = bytes.NewReader(data)
	}
	r := httptest.NewRequest(method, path, rd)
	r.Host = host
	for _, o := range opts {
		o(r)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e protocol.ErrorResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	return e.Error
}

// pairAs opens the setup page as the user would and pairs o with its code.
func (e *env) pairAs(t *testing.T, o string) string {
	t.Helper()
	code := e.setupCode(t)
	rec := e.do("POST", "/v1/pair", protocol.PairRequest{ClientName: "Test", Code: code}, origin(o))
	if rec.Code != 200 {
		t.Fatalf("pair: %d %s", rec.Code, rec.Body)
	}
	var resp protocol.PairResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp.Token
}

var codeRe = regexp.MustCompile(`class="code">(\d{6})<`)

func (e *env) setupCode(t *testing.T) string {
	t.Helper()
	rec := e.do("GET", "/setup?k="+setupKey, nil)
	m := codeRe.FindStringSubmatch(rec.Body.String())
	if rec.Code != 200 || m == nil {
		t.Fatalf("setup page did not show a code: %d", rec.Code)
	}
	return m[1]
}

// ---------------------------------------------------------------------------
// Host guard (DNS rebinding) and body limit
// ---------------------------------------------------------------------------

func TestHostGuard(t *testing.T) {
	e := newEnv(t)
	for h, want := range map[string]int{
		"127.0.0.1:7333":    200,
		"localhost:7333":    200,
		"evil.example:7333": 403, // a rebinding page keeps its own hostname
		"evil.example":      403,
		"127.0.0.1:9999":    403,
		"127.0.0.1":         403,
		"":                  403,
	} {
		if rec := e.do("GET", "/v1/ping", nil, hostHdr(h)); rec.Code != want {
			t.Errorf("Host %q: status=%d want %d", h, rec.Code, want)
		}
	}
	// The guard covers every route, including setup and pairing.
	for _, path := range []string{"/setup?k=" + setupKey, "/v1/pair", "/v1/search", "/v1/open", "/setup/stop"} {
		method := "POST"
		if strings.HasPrefix(path, "/setup?") {
			method = "GET"
		}
		if rec := e.do(method, path, "{}", hostHdr("evil.example:7333"), origin(ext)); rec.Code != 403 {
			t.Errorf("%s with a foreign Host: status=%d want 403", path, rec.Code)
		}
	}
}

func TestOversizedBodyIsRejected(t *testing.T) {
	e := newEnv(t)
	big := `{"clientName":"` + strings.Repeat("a", 200<<10) + `"}`
	if rec := e.do("POST", "/v1/pair", big, origin(ext)); rec.Code != 400 {
		t.Errorf("status=%d want 400 for a body over the limit", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// Ping
// ---------------------------------------------------------------------------

func TestPing_PairedIsPerOriginAndProofNeedsPairing(t *testing.T) {
	e := newEnv(t)
	token := e.pairAs(t, ext)

	ping := func(path string, opts ...reqOpt) protocol.PingResponse {
		var p protocol.PingResponse
		rec := e.do("GET", path, nil, opts...)
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := ping("/v1/ping", origin(ext)); !p.Paired || p.Name != "fast-travel-companion" || p.Indexers == nil {
		t.Errorf("paired origin: %+v", p)
	}
	if p := ping("/v1/ping", origin(otherExt)); p.Paired {
		t.Error("another extension must not be told it is paired")
	}
	if p := ping("/v1/ping"); p.Paired {
		t.Error("a caller with no Origin must not be told anything is paired")
	}

	p := ping("/v1/ping?c=abc123", origin(ext))
	if p.Proof == "" || p.Proof != e.pm.Proof(ext, "abc123") {
		t.Errorf("proof=%q", p.Proof)
	}
	// Clients ask for the proof with POST (browsers only send Origin then).
	var viaPost protocol.PingResponse
	_ = json.Unmarshal(e.do("POST", "/v1/ping?c=abc123", nil, origin(ext)).Body.Bytes(), &viaPost)
	if viaPost.Proof != p.Proof {
		t.Errorf("POST ping proof=%q want %q", viaPost.Proof, p.Proof)
	}
	if p := ping("/v1/ping?c=abc123", origin(otherExt)); p.Proof != "" {
		t.Error("no proof for an unpaired origin")
	}
	_ = token
}

// ---------------------------------------------------------------------------
// Pairing
// ---------------------------------------------------------------------------

func TestPair_NeedsExtensionOriginOpenWindowAndCode(t *testing.T) {
	e := newEnv(t)
	body := protocol.PairRequest{ClientName: "x", Code: "000000"}

	if rec := e.do("POST", "/v1/pair", body, origin(ext)); rec.Code != 403 || errCode(t, rec) != protocol.ErrPairingClosed {
		t.Errorf("no window: %d %s", rec.Code, rec.Body)
	}

	code := e.setupCode(t)
	body.Code = code
	// A web page, a rebinding page's origin and a non-browser caller all fail,
	// even with the right code.
	for _, o := range []string{"https://evil.example", "http://127.0.0.1:7333", ""} {
		opts := []reqOpt{}
		if o != "" {
			opts = append(opts, origin(o))
		}
		if rec := e.do("POST", "/v1/pair", body, opts...); rec.Code != 403 || errCode(t, rec) != protocol.ErrUnauthorized {
			t.Errorf("origin %q: %d %s", o, rec.Code, rec.Body)
		}
	}
	if !e.pm.PairingOpen() {
		t.Fatal("rejected origins must not consume the pairing window")
	}

	if rec := e.do("POST", "/v1/pair", protocol.PairRequest{Code: "999999x"}, origin(ext)); errCode(t, rec) != protocol.ErrBadCode {
		t.Errorf("wrong code: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do("POST", "/v1/pair", body, origin(ext)); rec.Code != 200 {
		t.Fatalf("right code: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do("POST", "/v1/pair", body, origin(otherExt)); errCode(t, rec) != protocol.ErrPairingClosed {
		t.Errorf("a code works once: %d %s", rec.Code, rec.Body)
	}
}

func TestPairingOpenEndpointIsGone(t *testing.T) {
	e := newEnv(t)
	if rec := e.do("POST", "/v1/pairing/open", nil); rec.Code != 404 && rec.Code != 405 {
		t.Errorf("status=%d: the unauthenticated window-open endpoint must not exist", rec.Code)
	}
	if e.pm.PairingOpen() {
		t.Error("window opened without the setup key")
	}
}

// ---------------------------------------------------------------------------
// Setup page
// ---------------------------------------------------------------------------

func TestSetup_RevealsNothingWithoutTheKey(t *testing.T) {
	e := newEnv(t)
	e.pairAs(t, ext)
	e.pm.ClosePairingWindow()
	for _, path := range []string{"/setup", "/setup?k=wrong", "/setup?k="} {
		rec := e.do("GET", path, nil)
		body := rec.Body.String()
		if rec.Code != 200 || codeRe.MatchString(body) || strings.Contains(body, ext) || strings.Contains(body, setupKey) {
			t.Errorf("%s leaked state (status %d)", path, rec.Code)
		}
		if e.pm.PairingOpen() {
			t.Errorf("%s opened a pairing window", path)
		}
	}
}

func TestSetup_WithKeyShowsCodeClientsAndIsNotFrameable(t *testing.T) {
	e := newEnv(t)
	e.pairAs(t, ext)
	rec := e.do("GET", "/setup?k="+setupKey, nil)
	body := rec.Body.String()
	if !codeRe.MatchString(body) || !strings.Contains(body, ext) {
		t.Error("keyed setup page should show a code and the paired browser")
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers: %v", rec.Header())
	}
	if strings.Contains(body, "<script") {
		t.Error("setup page must not contain scripts")
	}
}

func TestSetup_ActionsNeedTheKey(t *testing.T) {
	e := newEnv(t)
	token := e.pairAs(t, ext)
	form := func(k string) string { return "k=" + k + "&origin=" + url.QueryEscape(ext) }
	post := func(path, body string) *httptest.ResponseRecorder {
		return e.do("POST", path, body, func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") })
	}

	for _, path := range []string{"/setup/revoke", "/setup/stop", "/setup/uninstall"} {
		if rec := post(path, form("wrong")); rec.Code != 403 {
			t.Errorf("%s without the key: %d", path, rec.Code)
		}
	}
	if !e.pm.Authorize(ext, token) || len(e.stopped) != 0 {
		t.Fatal("keyless actions had an effect")
	}

	if rec := post("/setup/revoke", form(setupKey)); rec.Code != 303 {
		t.Errorf("revoke: %d", rec.Code)
	}
	if e.pm.Authorize(ext, token) {
		t.Error("revoke did not remove the client")
	}
	if rec := post("/setup/stop", form(setupKey)); rec.Code != 200 || <-e.stopped != "stop" {
		t.Errorf("stop: %d", rec.Code)
	}
	if rec := post("/setup/uninstall", form(setupKey)); rec.Code != 200 || <-e.stopped != "uninstall" {
		t.Errorf("uninstall: %d", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

func TestSearch_AuthIsPerOriginToken(t *testing.T) {
	e := newEnv(t)
	token := e.pairAs(t, ext)
	otherToken := e.pairAs(t, otherExt)
	body := protocol.SearchRequest{Query: "x", QueryMode: "simple"}

	for name, opts := range map[string][]reqOpt{
		"no credentials":         {},
		"token without origin":   {bearer(token)},
		"origin without token":   {origin(ext)},
		"another client's token": {origin(ext), bearer(otherToken)},
		"web origin":             {origin("https://evil.example"), bearer(token)},
	} {
		if rec := e.do("POST", "/v1/search", body, opts...); rec.Code != 401 {
			t.Errorf("%s: status=%d want 401", name, rec.Code)
		}
	}
	if rec := e.do("POST", "/v1/search", body, origin(ext), bearer(token)); rec.Code != 200 {
		t.Errorf("own token: %d %s", rec.Code, rec.Body)
	}
}

func TestSearch_ValidationAndLimits(t *testing.T) {
	e := newEnv(t)
	token := e.pairAs(t, ext)
	auth := []reqOpt{origin(ext), bearer(token)}

	if rec := e.do("POST", "/v1/search", "{not json", auth...); rec.Code != 400 {
		t.Errorf("malformed JSON: %d", rec.Code)
	}
	if rec := e.do("POST", "/v1/search", protocol.SearchRequest{Query: "(", QueryMode: "regex"}, auth...); rec.Code != 400 {
		t.Errorf("invalid regex: %d", rec.Code)
	}
	if rec := e.do("POST", "/v1/search", protocol.SearchRequest{Query: strings.Repeat("a", 2000), QueryMode: "simple"}, auth...); rec.Code != 400 {
		t.Errorf("oversized query: %d", rec.Code)
	}

	for _, tc := range []struct{ page, size, wantPage, wantSize int }{
		{0, 0, 0, 50}, {-3, -1, 0, 50}, {2, 100000, 2, 200}, {1, 20, 1, 20},
	} {
		e.do("POST", "/v1/search", protocol.SearchRequest{Query: "x", QueryMode: "simple", Page: tc.page, PageSize: tc.size}, auth...)
		if e.search.lastReq.Page != tc.wantPage || e.search.lastReq.PageSize != tc.wantSize {
			t.Errorf("page=%d size=%d → %d/%d want %d/%d", tc.page, tc.size, e.search.lastReq.Page, e.search.lastReq.PageSize, tc.wantPage, tc.wantSize)
		}
	}

	e.search.err = index.ErrNoIndexer
	if rec := e.do("POST", "/v1/search", protocol.SearchRequest{Query: "x", QueryMode: "simple"}, auth...); rec.Code != 503 || errCode(t, rec) != protocol.ErrIndexerUnavailable {
		t.Errorf("no indexer: %d %s", rec.Code, rec.Body)
	}
	e.search.err = index.ErrQueryTooBroad
	if rec := e.do("POST", "/v1/search", protocol.SearchRequest{Query: "x", QueryMode: "simple"}, auth...); rec.Code != 400 {
		t.Errorf("too broad: %d", rec.Code)
	}
	e.search.err = errors.New("boom")
	if rec := e.do("POST", "/v1/search", protocol.SearchRequest{Query: "x", QueryMode: "simple"}, auth...); rec.Code != 500 {
		t.Errorf("backend failure: %d", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// Open
// ---------------------------------------------------------------------------

func TestOpen_OnlyRecentSearchResults_AndNeverRunsPrograms(t *testing.T) {
	e := newEnv(t)
	token := e.pairAs(t, ext)
	auth := []reqOpt{origin(ext), bearer(token)}

	dir := t.TempDir()
	doc := filepath.Join(dir, "notes.txt")
	script := filepath.Join(dir, "install.sh")
	binary := filepath.Join(dir, "tool")
	secret := filepath.Join(dir, "never-returned.txt")
	for _, p := range []string{doc, script, secret} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(binary, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}

	open := func(path string, reveal bool) *httptest.ResponseRecorder {
		return e.do("POST", "/v1/open", protocol.OpenRequest{Path: path, Reveal: reveal}, auth...)
	}

	if rec := e.do("POST", "/v1/open", protocol.OpenRequest{Path: doc}); rec.Code != 401 {
		t.Errorf("unauthenticated open: %d", rec.Code)
	}
	// Nothing has been searched yet: even an existing file is refused.
	if rec := open(doc, false); rec.Code != 400 || e.opener.opened != "" {
		t.Errorf("open before any search: %d opened=%q", rec.Code, e.opener.opened)
	}

	e.search.resp = protocol.SearchResponse{Results: []protocol.FileResult{{Path: doc}, {Path: script}, {Path: binary}, {Path: dir}}}
	e.do("POST", "/v1/search", protocol.SearchRequest{Query: "x", QueryMode: "simple"}, auth...)

	for _, bad := range []string{secret, "", "notes.txt", "-R", `\\attacker\share\x.exe`, "//attacker/share/x", "/etc/passwd"} {
		if rec := open(bad, false); rec.Code != 400 {
			t.Errorf("open(%q): status=%d want 400", bad, rec.Code)
		}
	}
	if e.opener.opened != "" || e.opener.revealed != "" {
		t.Fatalf("a refused path reached the opener: %+v", e.opener)
	}

	if rec := open(doc, false); rec.Code != 200 || e.opener.opened != doc {
		t.Errorf("document: %d opened=%q", rec.Code, e.opener.opened)
	}
	if rec := open(doc, true); rec.Code != 200 || e.opener.revealed != doc {
		t.Errorf("reveal: %d revealed=%q", rec.Code, e.opener.revealed)
	}
	if rec := open(dir, false); rec.Code != 200 || e.opener.opened != dir {
		t.Errorf("folder: %d opened=%q", rec.Code, e.opener.opened)
	}

	// Scripts and programs are shown in their folder, not executed.
	for _, p := range []string{script, binary} {
		e.opener.opened, e.opener.revealed = "", ""
		if rec := open(p, false); rec.Code != 200 || e.opener.opened != "" || e.opener.revealed != p {
			t.Errorf("%s: status=%d opened=%q revealed=%q — want reveal only", filepath.Base(p), rec.Code, e.opener.opened, e.opener.revealed)
		}
	}

	e.opener.err = errors.New("no handler")
	if rec := open(doc, false); rec.Code != 500 {
		t.Errorf("opener failure: %d", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// Config
// ---------------------------------------------------------------------------

func TestConfig_ChoosingTheIndexNeedsAuthAndAnAvailableBackend(t *testing.T) {
	e := newEnv(t)
	token := e.pairAs(t, ext)
	auth := []reqOpt{origin(ext), bearer(token)}

	if rec := e.do("POST", "/v1/config", protocol.ConfigRequest{PreferredIndexer: "plocate"}); rec.Code != 401 {
		t.Errorf("unauthenticated: %d", rec.Code)
	}
	if rec := e.do("POST", "/v1/config", protocol.ConfigRequest{PreferredIndexer: "everything"}, auth...); rec.Code != 400 || errCode(t, rec) != protocol.ErrIndexerUnavailable {
		t.Errorf("unavailable backend: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do("POST", "/v1/config", protocol.ConfigRequest{PreferredIndexer: "plocate"}, auth...); rec.Code != 200 || e.preferred != "plocate" {
		t.Errorf("available backend: %d preferred=%q", rec.Code, e.preferred)
	}
	var p protocol.PingResponse
	_ = json.Unmarshal(e.do("GET", "/v1/ping", nil).Body.Bytes(), &p)
	if p.PreferredIndexer != "plocate" {
		t.Errorf("ping.preferredIndexer=%q", p.PreferredIndexer)
	}
	if rec := e.do("POST", "/v1/config", protocol.ConfigRequest{PreferredIndexer: ""}, auth...); rec.Code != 200 || e.preferred != "" {
		t.Errorf("back to automatic: %d preferred=%q", rec.Code, e.preferred)
	}
}

// ---------------------------------------------------------------------------
// Updates
// ---------------------------------------------------------------------------

func TestSetup_UpdateIsUserInitiatedKeyedAndTwoStep(t *testing.T) {
	e := newEnv(t)
	post := func(path, k string) *httptest.ResponseRecorder {
		return e.do("POST", path, "k="+k, func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") })
	}

	// Merely viewing the setup page never contacts the release server.
	e.do("GET", "/setup?k="+setupKey, nil)
	if e.checks != 0 {
		t.Fatal("the setup page checked for updates by itself")
	}
	for _, path := range []string{"/setup/check-update", "/setup/update"} {
		if rec := post(path, "wrong"); rec.Code != 403 {
			t.Errorf("%s without the key: %d", path, rec.Code)
		}
	}
	if e.checks != 0 || len(e.installed) != 0 {
		t.Fatal("keyless update requests had an effect")
	}

	// Installing before a check found something does nothing.
	post("/setup/update", setupKey)
	if len(e.installed) != 0 {
		t.Fatal("installed without a prior check")
	}

	// Up to date: nothing is offered.
	e.latest = "1.0.0"
	if rec := post("/setup/check-update", setupKey); rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "latest+version") {
		t.Errorf("up-to-date check: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if strings.Contains(e.do("GET", "/setup?k="+setupKey, nil).Body.String(), "Install version") {
		t.Error("an install button is shown although nothing newer exists")
	}

	// A newer version: offered, then installed on the second click.
	e.latest = "1.2.0"
	post("/setup/check-update", setupKey)
	if !strings.Contains(e.do("GET", "/setup?k="+setupKey, nil).Body.String(), "Install version 1.2.0") {
		t.Error("the newer version is not offered")
	}
	if rec := post("/setup/update", setupKey); rec.Code != 200 || len(e.installed) != 1 || e.installed[0] != "1.2.0" {
		t.Errorf("install: %d installed=%v", rec.Code, e.installed)
	}

	// A failed check says so and offers nothing.
	e.checkErr = errors.New("offline")
	if rec := post("/setup/check-update", setupKey); !strings.Contains(rec.Header().Get("Location"), "Could+not+check") {
		t.Errorf("failed check notice: %s", rec.Header().Get("Location"))
	}
}
