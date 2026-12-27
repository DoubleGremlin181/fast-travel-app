// Package pairing decides which browser extensions may use the companion.
//
// Pairing needs two things an attacker on the same machine or in the same
// browser does not have at once: an extension origin, and a short code that is
// only shown on the companion's setup page — a page that itself can only be
// opened with a key stored in the user's config directory.
//
// Each paired extension gets its own token, so one can be revoked without
// affecting the others.
package pairing

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrPairingClosed: no pairing window is open (never opened, expired, used,
	// or closed after too many wrong codes).
	ErrPairingClosed = errors.New("pairing closed")
	// ErrBadCode: the pairing code does not match the one on the setup page.
	ErrBadCode = errors.New("wrong pairing code")
	// ErrBadOrigin: the caller is not a browser extension.
	ErrBadOrigin = errors.New("origin is not a browser extension")
)

// maxCodeAttempts is how many wrong codes close the pairing window. With a
// six-digit code this leaves a guesser a 5-in-a-million chance per window.
const maxCodeAttempts = 5

const stateFile = "pairing.json"

// Client is one paired browser extension.
type Client struct {
	Origin   string `json:"origin"`
	Name     string `json:"name"`
	Token    string `json:"token"`
	PairedAt int64  `json:"pairedAt"` // epoch ms
}

type persistedState struct {
	Clients []Client `json:"clients"`
}

// Manager holds the paired clients and the pairing window. Safe for concurrent use.
type Manager struct {
	mu        sync.Mutex
	configDir string
	now       func() time.Time

	clients      []Client
	windowExpiry time.Time // zero → closed
	code         string
	badAttempts  int
}

// New loads the paired clients from configDir.
func New(configDir string) (*Manager, error) {
	return NewWithClock(configDir, time.Now)
}

// NewWithClock is New with an injectable clock for tests.
func NewWithClock(configDir string, now func() time.Time) (*Manager, error) {
	m := &Manager{configDir: configDir, now: now}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

// IsExtensionOrigin reports whether origin is a browser-extension origin. Web
// pages and non-browser callers can never pair or be authorized.
func IsExtensionOrigin(origin string) bool {
	for _, scheme := range []string{"chrome-extension://", "moz-extension://"} {
		if strings.HasPrefix(origin, scheme) && len(origin) > len(scheme) {
			return true
		}
	}
	return false
}

// Paired reports whether any client is paired.
func (m *Manager) Paired() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.clients) > 0
}

// IsPaired reports whether origin is a paired client.
func (m *Manager) IsPaired(origin string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.find(origin) >= 0
}

// Clients returns the paired clients, oldest first, without their tokens.
func (m *Manager) Clients() []Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Client, len(m.clients))
	for i, c := range m.clients {
		c.Token = ""
		out[i] = c
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PairedAt < out[j].PairedAt })
	return out
}

// PairingOpen reports whether a pairing window is currently open.
func (m *Manager) PairingOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.windowOpenLocked()
}

// OpenPairingWindow opens a pairing window for d and returns its code. If a
// window is already open it is extended and keeps its code, so reloading the
// setup page does not invalidate a code the user is in the middle of typing.
func (m *Manager) OpenPairingWindow(d time.Duration) (code string, expires time.Time, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.windowOpenLocked() {
		c, err := generateCode()
		if err != nil {
			return "", time.Time{}, err
		}
		m.code = c
		m.badAttempts = 0
	}
	m.windowExpiry = m.now().Add(d)
	return m.code, m.windowExpiry, nil
}

// ClosePairingWindow closes the pairing window immediately.
func (m *Manager) ClosePairingWindow() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeWindowLocked()
}

// Pair grants origin a new token if a window is open and code matches. Pairing
// an origin again replaces its token. The window closes on success and after
// maxCodeAttempts wrong codes.
func (m *Manager) Pair(origin, clientName, code string) (string, error) {
	if !IsExtensionOrigin(origin) {
		return "", ErrBadOrigin
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.windowOpenLocked() {
		return "", ErrPairingClosed
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(m.code)) != 1 {
		m.badAttempts++
		if m.badAttempts >= maxCodeAttempts {
			m.closeWindowLocked()
		}
		return "", ErrBadCode
	}

	token, err := generateToken()
	if err != nil {
		return "", err
	}
	prev := append([]Client(nil), m.clients...)
	client := Client{Origin: origin, Name: clientName, Token: token, PairedAt: m.now().UnixMilli()}
	if i := m.find(origin); i >= 0 {
		m.clients[i] = client
	} else {
		m.clients = append(m.clients, client)
	}
	if err := m.save(); err != nil {
		m.clients = prev // a failed save must not consume the window
		return "", err
	}
	m.closeWindowLocked()
	return token, nil
}

// Authorize reports whether token is origin's token.
func (m *Manager) Authorize(origin, token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(origin)
	if i < 0 || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(m.clients[i].Token)) == 1
}

// Proof returns HMAC-SHA256(origin's token, nonce) in hex, or "" when origin
// is not paired. A client checks it before sending its token, so something
// else that has taken the companion's port cannot collect tokens.
func (m *Manager) Proof(origin, nonce string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(origin)
	if i < 0 || nonce == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(m.clients[i].Token))
	mac.Write([]byte(nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

// Revoke removes origin's pairing. Revoking an unknown origin is a no-op.
func (m *Manager) Revoke(origin string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(origin)
	if i < 0 {
		return nil
	}
	prev := append([]Client(nil), m.clients...)
	m.clients = append(m.clients[:i], m.clients[i+1:]...)
	if err := m.save(); err != nil {
		m.clients = prev
		return err
	}
	return nil
}

func (m *Manager) find(origin string) int {
	if origin == "" {
		return -1
	}
	for i, c := range m.clients {
		if c.Origin == origin {
			return i
		}
	}
	return -1
}

func (m *Manager) windowOpenLocked() bool {
	return !m.windowExpiry.IsZero() && m.now().Before(m.windowExpiry)
}

func (m *Manager) closeWindowLocked() {
	m.windowExpiry = time.Time{}
	m.code = ""
	m.badAttempts = 0
}

// load reads the state file. A missing, unreadable-as-JSON or old-format file
// means "nobody is paired"; entries that are not extension origins are dropped.
func (m *Manager) load() error {
	data, err := os.ReadFile(filepath.Join(m.configDir, stateFile))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var s persistedState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil
	}
	for _, c := range s.Clients {
		if IsExtensionOrigin(c.Origin) && c.Token != "" {
			m.clients = append(m.clients, c)
		}
	}
	return nil
}

func (m *Manager) save() error {
	if err := os.MkdirAll(m.configDir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(persistedState{Clients: m.clients})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(m.configDir, stateFile), data, 0600)
}

func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func generateCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}
