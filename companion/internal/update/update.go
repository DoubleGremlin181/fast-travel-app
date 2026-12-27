// Package update finds and installs newer companion releases.
//
// Nothing here runs by itself: the companion only contacts GitHub when the
// user asks it to check for or install an update.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	repo      = "DoubleGremlin181/fast-travel-app"
	tagPrefix = "companion-v"
	// TeamID is the signing team release binaries are checked against on
	// macOS. Keep in step with TEAM_ID in companion/install.sh.
	TeamID = "MJNX467U93"

	maxBinaryBytes = 100 << 20
)

// Source says where releases are listed and downloaded from. The zero value
// is GitHub; tests and FT_COMPANION_* overrides point elsewhere.
type Source struct {
	// APIURL lists releases as GitHub's /releases endpoint does.
	APIURL string
	// BaseURL, when set, is where assets are fetched from (BaseURL/<asset>),
	// instead of the release's download URL.
	BaseURL string
	Client  *http.Client
}

func (s Source) apiURL() string {
	if s.APIURL != "" {
		return s.APIURL
	}
	return "https://api.github.com/repos/" + repo + "/releases?per_page=100"
}

func (s Source) assetURL(version, asset string) string {
	if s.BaseURL != "" {
		return strings.TrimRight(s.BaseURL, "/") + "/" + asset
	}
	return "https://github.com/" + repo + "/releases/download/" + tagPrefix + version + "/" + asset
}

func (s Source) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return http.DefaultClient
}

// AssetName is the release file for an OS and architecture, or "" if there is
// no build for it.
func AssetName(goos, goarch string) string {
	switch {
	case goos == "darwin":
		return "fast-travel-companion-macos-universal"
	case goos == "windows" && goarch == "amd64":
		return "fast-travel-companion-windows-amd64.exe"
	case goos == "linux" && (goarch == "amd64" || goarch == "arm64"):
		return "fast-travel-companion-linux-" + goarch
	}
	return ""
}

// Latest returns the newest companion version published. Companion releases
// share the repository's release list with the app, so this is the highest
// companion-v* tag, not GitHub's "latest" release. Drafts and prereleases are
// ignored.
func Latest(ctx context.Context, src Source) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.apiURL(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := src.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release list: HTTP %d", resp.StatusCode)
	}
	var releases []struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&releases); err != nil {
		return "", fmt.Errorf("release list: %w", err)
	}
	best := ""
	for _, r := range releases {
		if r.Draft || r.Prerelease || !strings.HasPrefix(r.TagName, tagPrefix) {
			continue
		}
		v := strings.TrimPrefix(r.TagName, tagPrefix)
		if _, ok := parse(v); !ok {
			continue
		}
		if best == "" || Compare(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		return "", errors.New("no companion release found")
	}
	return best, nil
}

// parse reads "1.2.3" (ignoring any "-suffix") into its numeric parts.
func parse(v string) ([3]int, bool) {
	var out [3]int
	core, _, _ := strings.Cut(strings.TrimPrefix(v, "v"), "-")
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// Compare orders two versions: negative, zero or positive as a is older than,
// the same as, or newer than b. A version that cannot be read ("dev") is older
// than any that can.
func Compare(a, b string) int {
	pa, okA := parse(a)
	pb, okB := parse(b)
	switch {
	case !okA && !okB:
		return 0
	case !okA:
		return -1
	case !okB:
		return 1
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] - pb[i]
		}
	}
	return 0
}

// Install downloads version's build for goos/goarch, verifies it, and puts it
// in place of the program at exePath. The running process keeps running the
// old code; the caller restarts.
//
// Verification: the SHA-256 must match the release's SHA256SUMS, and on macOS a
// build that carries a real signature must be signed by TeamID. Nothing is
// replaced unless both hold.
func Install(ctx context.Context, src Source, version, goos, goarch, exePath string) error {
	asset := AssetName(goos, goarch)
	if asset == "" {
		return fmt.Errorf("no companion build for %s/%s", goos, goarch)
	}
	sums, err := fetch(ctx, src, src.assetURL(version, "SHA256SUMS"), 1<<20)
	if err != nil {
		return fmt.Errorf("checksums: %w", err)
	}
	want := checksumFor(string(sums), asset)
	if want == "" {
		return fmt.Errorf("SHA256SUMS has no entry for %s", asset)
	}
	data, err := fetch(ctx, src, src.assetURL(version, asset), maxBinaryBytes)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, want) {
		return errors.New("the download does not match its published checksum")
	}

	// Same directory as the target, so the final rename cannot cross devices.
	staged := exePath + ".new"
	if err := os.WriteFile(staged, data, 0o755); err != nil {
		return err
	}
	defer os.Remove(staged)
	if goos == "darwin" {
		if err := verifyMacSignature(ctx, staged); err != nil {
			return err
		}
	}
	return replace(staged, exePath, goos)
}

func fetch(ctx context.Context, src Source, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := src.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response is larger than expected")
	}
	return data, nil
}

// checksumFor finds asset's hash in sha256sum output ("<hash>  <name>" or
// "<hash> *<name>").
func checksumFor(sums, asset string) string {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset {
			return fields[0]
		}
	}
	return ""
}

// verifyMacSignature accepts an ad-hoc signed build (the checksum already
// matched) and otherwise requires the project's signing team.
func verifyMacSignature(ctx context.Context, path string) error {
	info, _ := exec.CommandContext(ctx, "codesign", "-dv", path).CombinedOutput()
	if strings.Contains(string(info), "Signature=adhoc") {
		return nil
	}
	requirement := `anchor apple generic and certificate leaf[subject.OU] = "` + TeamID + `"`
	if err := exec.CommandContext(ctx, "codesign", "--verify", "--strict", "-R="+requirement, path).Run(); err != nil {
		return errors.New("the download is not signed by the project's signing team")
	}
	return nil
}

// replace moves staged over target. Windows cannot overwrite or delete a
// program that is running, but it can rename one: the old file is moved aside
// (and cleaned up on a later update) so the new one can take its name.
func replace(staged, target, goos string) error {
	if goos == "windows" {
		old := target + ".old"
		os.Remove(old)
		if err := os.Rename(target, old); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(staged, target); err != nil {
			os.Rename(old, target) // put the working program back
			return err
		}
		return nil
	}
	return os.Rename(staged, target)
}

// SourceFromEnv builds a Source from the same overrides the install scripts
// honour, so a test server can stand in for GitHub.
func SourceFromEnv() Source {
	return Source{
		APIURL:  os.Getenv("FT_COMPANION_API_URL"),
		BaseURL: os.Getenv("FT_COMPANION_BASE_URL"),
		Client:  &http.Client{Timeout: 0},
	}
}

// ExePath returns the real path of the running program, following symlinks so
// the file that is replaced is the program itself and not a link to it.
func ExePath() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return p, nil
}
