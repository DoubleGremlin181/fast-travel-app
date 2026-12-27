package pairing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	chromeExt  = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
	firefoxExt = "moz-extension://3f1c2a9e-0000-4000-8000-123456789abc"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newManager(t *testing.T) (*Manager, *clock, string) {
	t.Helper()
	dir := t.TempDir()
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	m, err := NewWithClock(dir, c.now)
	if err != nil {
		t.Fatal(err)
	}
	return m, c, dir
}

func open(t *testing.T, m *Manager) string {
	t.Helper()
	code, _, err := m.OpenPairingWindow(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestIsExtensionOrigin(t *testing.T) {
	for origin, want := range map[string]bool{
		chromeExt:                 true,
		firefoxExt:                true,
		"":                        false,
		"null":                    false,
		"https://evil.example":    false,
		"http://127.0.0.1:7333":   false,
		"chrome-extension://":     false,
		"xchrome-extension://abc": false,
	} {
		if got := IsExtensionOrigin(origin); got != want {
			t.Errorf("IsExtensionOrigin(%q)=%v want %v", origin, got, want)
		}
	}
}

func TestPair_RequiresOpenWindowCodeAndExtensionOrigin(t *testing.T) {
	m, _, _ := newManager(t)

	if _, err := m.Pair(chromeExt, "c", "000000"); !errors.Is(err, ErrPairingClosed) {
		t.Errorf("closed window: err=%v want ErrPairingClosed", err)
	}

	code := open(t, m)
	if len(code) != 6 {
		t.Fatalf("code=%q want 6 digits", code)
	}
	for _, origin := range []string{"", "https://evil.example", "http://evil.example:7333"} {
		if _, err := m.Pair(origin, "c", code); !errors.Is(err, ErrBadOrigin) {
			t.Errorf("origin %q: err=%v want ErrBadOrigin", origin, err)
		}
	}
	if _, err := m.Pair(chromeExt, "c", "not-it"); !errors.Is(err, ErrBadCode) {
		t.Errorf("wrong code: err=%v want ErrBadCode", err)
	}
	if !m.PairingOpen() {
		t.Fatal("one wrong code must not close the window")
	}

	token, err := m.Pair(chromeExt, "Chrome", code)
	if err != nil || len(token) != 64 {
		t.Fatalf("Pair: token=%q err=%v", token, err)
	}
	if m.PairingOpen() {
		t.Error("window must close after a successful pairing")
	}
	if _, err := m.Pair(firefoxExt, "f", code); !errors.Is(err, ErrPairingClosed) {
		t.Errorf("code reuse: err=%v want ErrPairingClosed", err)
	}
}

func TestPair_WindowClosesAfterTooManyWrongCodes(t *testing.T) {
	m, _, _ := newManager(t)
	code := open(t, m)
	for i := 0; i < maxCodeAttempts; i++ {
		if _, err := m.Pair(chromeExt, "c", "xxxxxx"); !errors.Is(err, ErrBadCode) {
			t.Fatalf("attempt %d: err=%v", i, err)
		}
	}
	if _, err := m.Pair(chromeExt, "c", code); !errors.Is(err, ErrPairingClosed) {
		t.Errorf("after lockout: err=%v want ErrPairingClosed even with the right code", err)
	}
}

func TestPairingWindow_ExpiresAndKeepsCodeWhileOpen(t *testing.T) {
	m, c, _ := newManager(t)
	code := open(t, m)
	if again := open(t, m); again != code {
		t.Errorf("reopening an open window changed the code: %q → %q", code, again)
	}
	c.t = c.t.Add(6 * time.Minute)
	if m.PairingOpen() {
		t.Error("window should have expired")
	}
	if _, err := m.Pair(chromeExt, "c", code); !errors.Is(err, ErrPairingClosed) {
		t.Errorf("expired: err=%v", err)
	}
	if fresh := open(t, m); fresh == code {
		t.Error("a new window must get a new code")
	}
}

func TestTokensArePerClientAndRevocable(t *testing.T) {
	m, _, dir := newManager(t)
	chromeTok, err := m.Pair(chromeExt, "Chrome", open(t, m))
	if err != nil {
		t.Fatal(err)
	}
	firefoxTok, err := m.Pair(firefoxExt, "Firefox", open(t, m))
	if err != nil {
		t.Fatal(err)
	}
	if chromeTok == firefoxTok {
		t.Fatal("each client must get its own token")
	}
	if !m.Authorize(chromeExt, chromeTok) || !m.Authorize(firefoxExt, firefoxTok) {
		t.Fatal("own tokens must authorize")
	}
	for _, tc := range []struct{ origin, token string }{
		{chromeExt, firefoxTok}, {firefoxExt, chromeTok}, {"", chromeTok}, {chromeExt, ""}, {"https://evil.example", chromeTok},
	} {
		if m.Authorize(tc.origin, tc.token) {
			t.Errorf("Authorize(%q, …) must be false", tc.origin)
		}
	}

	// Persisted with tight permissions, and survives a restart.
	info, err := os.Stat(filepath.Join(dir, stateFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("state file: %v mode=%v", err, info.Mode().Perm())
	}
	m2, err := New(dir)
	if err != nil || !m2.Authorize(chromeExt, chromeTok) {
		t.Fatalf("reload lost the pairing: %v", err)
	}

	if err := m.Revoke(chromeExt); err != nil {
		t.Fatal(err)
	}
	if m.Authorize(chromeExt, chromeTok) {
		t.Error("revoked client still authorized")
	}
	if !m.Authorize(firefoxExt, firefoxTok) {
		t.Error("revoking one client must not affect the other")
	}
	if cs := m.Clients(); len(cs) != 1 || cs[0].Origin != firefoxExt || cs[0].Token != "" {
		t.Errorf("Clients()=%+v want only Firefox, without its token", cs)
	}

	// Pairing again replaces the token.
	newTok, err := m.Pair(firefoxExt, "Firefox", open(t, m))
	if err != nil || newTok == firefoxTok {
		t.Fatalf("re-pair: token reused or err=%v", err)
	}
	if m.Authorize(firefoxExt, firefoxTok) {
		t.Error("old token must stop working after re-pairing")
	}
}

func TestProof(t *testing.T) {
	m, _, _ := newManager(t)
	token, err := m.Pair(chromeExt, "c", open(t, m))
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("nonce-1"))
	if got, want := m.Proof(chromeExt, "nonce-1"), hex.EncodeToString(mac.Sum(nil)); got != want {
		t.Errorf("Proof=%q want %q", got, want)
	}
	if m.Proof(firefoxExt, "nonce-1") != "" || m.Proof(chromeExt, "") != "" {
		t.Error("no proof for an unpaired origin or an empty nonce")
	}
}

func TestLoad_IgnoresOldFormatAndNonExtensionEntries(t *testing.T) {
	dir := t.TempDir()
	old := `{"token":"abc","allowedOrigins":["","https://evil.example"],"clientName":"x"}`
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := New(dir)
	if err != nil || m.Paired() {
		t.Fatalf("old format must load as unpaired: paired=%v err=%v", m.Paired(), err)
	}

	mixed := `{"clients":[{"origin":"https://evil.example","token":"t"},{"origin":"` + chromeExt + `","token":"good"}]}`
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte(mixed), 0600); err != nil {
		t.Fatal(err)
	}
	m, err = New(dir)
	if err != nil || !m.Authorize(chromeExt, "good") || m.Authorize("https://evil.example", "t") {
		t.Fatalf("mixed file: extension entry must load, web origin must not (err=%v)", err)
	}
}
