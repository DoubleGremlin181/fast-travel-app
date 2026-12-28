package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0}, {"1.2.4", "1.2.3", 1}, {"1.10.0", "1.9.9", 1}, {"2.0.0", "1.99.99", 1},
		{"1.2", "1.2.0", 0}, {"v1.2.3", "1.2.3", 0}, {"1.2.3-rc1", "1.2.3", 0},
		{"dev", "0.0.1", -1}, {"0.0.1", "dev", 1}, {"dev", "ci", 0},
	} {
		got := Compare(tc.a, tc.b)
		if (got > 0) != (tc.want > 0) || (got < 0) != (tc.want < 0) {
			t.Errorf("Compare(%q,%q)=%d want sign of %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestAssetName(t *testing.T) {
	for k, want := range map[string]string{
		"darwin/arm64": "fast-travel-companion-macos-universal", "darwin/amd64": "fast-travel-companion-macos-universal",
		"windows/amd64": "fast-travel-companion-windows-amd64.exe", "linux/amd64": "fast-travel-companion-linux-amd64",
		"linux/arm64": "fast-travel-companion-linux-arm64", "linux/riscv64": "", "windows/arm64": "",
	} {
		goos, goarch, _ := strings.Cut(k, "/")
		if got := AssetName(goos, goarch); got != want {
			t.Errorf("AssetName(%s)=%q want %q", k, got, want)
		}
	}
}

func TestLatest_PicksHighestCompanionTagAmongAppReleases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[
			{"tag_name":"v2.4.0"},
			{"tag_name":"companion-v1.2.0"},
			{"tag_name":"companion-v1.10.0"},
			{"tag_name":"companion-v9.0.0","prerelease":true},
			{"tag_name":"companion-v8.0.0","draft":true},
			{"tag_name":"companion-vnext"},
			{"tag_name":"v2.3.3"}
		]`)
	}))
	defer srv.Close()
	got, err := Latest(context.Background(), Source{APIURL: srv.URL})
	if err != nil || got != "1.10.0" {
		t.Errorf("Latest=%q err=%v want 1.10.0", got, err)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[{"tag_name":"v2.4.0"}]`) }))
	defer empty.Close()
	if _, err := Latest(context.Background(), Source{APIURL: empty.URL}); err == nil {
		t.Error("want an error when no companion release exists")
	}
}

// release serves one asset and its SHA256SUMS; sums can be overridden to
// simulate tampering.
func release(t *testing.T, asset string, body []byte, sums string) *httptest.Server {
	t.Helper()
	if sums == "" {
		h := sha256.Sum256(body)
		sums = hex.EncodeToString(h[:]) + "  " + asset + "\n"
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + asset:
			w.Write(body)
		case "/SHA256SUMS":
			fmt.Fprint(w, sums)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestInstall_ReplacesTheProgramOnlyWhenTheChecksumMatches(t *testing.T) {
	asset := AssetName("linux", "amd64")
	dir := t.TempDir()
	exe := filepath.Join(dir, "fast-travel-companion")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	good := release(t, asset, []byte("new program"), "")
	defer good.Close()
	if err := Install(context.Background(), Source{BaseURL: good.URL}, "1.2.3", "linux", "amd64", exe); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(exe)
	info, _ := os.Stat(exe)
	if string(got) != "new program" || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("program not replaced correctly: %q mode=%v", got, info.Mode())
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Error("staging file left behind")
	}

	// Tampered download: the checksum file is for different bytes.
	bad := release(t, asset, []byte("evil program"), strings.Repeat("0", 64)+"  "+asset+"\n")
	defer bad.Close()
	if err := Install(context.Background(), Source{BaseURL: bad.URL}, "1.2.4", "linux", "amd64", exe); err == nil {
		t.Fatal("a checksum mismatch must fail")
	}
	// Checksums that do not mention the asset at all.
	missing := release(t, asset, []byte("evil program"), "abc  some-other-file\n")
	defer missing.Close()
	if err := Install(context.Background(), Source{BaseURL: missing.URL}, "1.2.4", "linux", "amd64", exe); err == nil {
		t.Fatal("a missing checksum entry must fail")
	}
	if got, _ := os.ReadFile(exe); string(got) != "new program" {
		t.Errorf("a failed update changed the program: %q", got)
	}
}

func TestInstall_WindowsMovesTheRunningProgramAside(t *testing.T) {
	asset := AssetName("windows", "amd64")
	dir := t.TempDir()
	exe := filepath.Join(dir, "fast-travel-companion.exe")
	os.WriteFile(exe, []byte("old"), 0o755)
	os.WriteFile(exe+".old", []byte("older"), 0o755) // left by a previous update

	srv := release(t, asset, []byte("new"), "")
	defer srv.Close()
	if err := Install(context.Background(), Source{BaseURL: srv.URL}, "1.0.1", "windows", "amd64", exe); err != nil {
		t.Fatal(err)
	}
	now, _ := os.ReadFile(exe)
	aside, _ := os.ReadFile(exe + ".old")
	if string(now) != "new" || string(aside) != "old" {
		t.Errorf("exe=%q .old=%q want new / old", now, aside)
	}
}

func TestInstall_NoBuildForPlatform(t *testing.T) {
	if err := Install(context.Background(), Source{}, "1.0.0", "linux", "riscv64", "/nonexistent"); err == nil {
		t.Error("want an error for a platform without a build")
	}
}
