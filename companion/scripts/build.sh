#!/bin/sh
# companion/scripts/build.sh — Cross-compile the Fast Travel companion daemon.
#
# Usage: build.sh [VERSION]
#   VERSION  Optional version string (e.g. "1.2.3"). Defaults to the output of
#            `git describe --tags --always`, or "dev" if git is unavailable.
#
# Outputs static binaries into companion/dist/:
#   fast-travel-companion-linux-amd64
#   fast-travel-companion-linux-arm64
#   fast-travel-companion-windows-amd64.exe
#   fast-travel-companion-macos-universal   (Intel + Apple Silicon)
#
# Publishing is handled by .github/workflows/companion-release.yml.
set -eu

# Resolve the directory containing this script, then find the companion root
# (one level up from scripts/).
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
COMPANION_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

cd "$COMPANION_DIR"

# Determine VERSION.
if [ -n "${1:-}" ]; then
    VERSION="$1"
elif VERSION="$(git describe --tags --always 2>/dev/null)"; then :
else
    VERSION="dev"
fi

echo "Building fast-travel-companion $VERSION ..."

mkdir -p dist

LDFLAGS="-s -w -X main.version=$VERSION"
PKG="./cmd/fast-travel-companion"

# linux/amd64
echo "  -> linux/amd64"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o dist/fast-travel-companion-linux-amd64 "$PKG"

# linux/arm64
echo "  -> linux/arm64"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$LDFLAGS" -o dist/fast-travel-companion-linux-arm64 "$PKG"

# windows/amd64
echo "  -> windows/amd64"
# -H windowsgui: no console window. The companion is a background program; as
# a console program it would open a terminal that kills it when closed.
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS -H windowsgui" -o dist/fast-travel-companion-windows-amd64.exe "$PKG"

# macOS: one universal binary holding both architectures, so users never have
# to pick. The Go linker ad-hoc signs each slice, which Apple Silicon requires.
echo "  -> darwin/amd64 + darwin/arm64 (universal)"
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o dist/.darwin-amd64 "$PKG"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$LDFLAGS" -o dist/.darwin-arm64 "$PKG"
go run ./scripts/makefat dist/fast-travel-companion-macos-universal dist/.darwin-amd64 dist/.darwin-arm64
rm -f dist/.darwin-amd64 dist/.darwin-arm64

echo ""
echo "Built:"
ls -lh dist/
