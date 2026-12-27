#!/bin/bash
# Installs or updates the Fast Travel Companion (macOS and Linux) from the latest
# companion release, then starts it:
#
#   curl -fsSL https://raw.githubusercontent.com/DoubleGremlin181/fast-travel-app/main/companion/install.sh | bash
#
# The download is checked against the release's SHA256SUMS. On macOS the build is
# signed but not notarized (notarization needs Apple's paid Developer Program):
# curl downloads aren't quarantined, so Gatekeeper doesn't block the first launch,
# and the signature is checked against the project's signing team instead.
#
# Environment overrides:
#   FT_COMPANION_VERSION   install this version (e.g. 1.2.0) instead of the latest
#   FT_COMPANION_DIR       install directory (default ~/.local/bin)
#   FT_COMPANION_NO_START  set to skip starting the companion afterwards
#   FT_COMPANION_BASE_URL  download assets from here instead of GitHub (testing)
set -euo pipefail

REPO=DoubleGremlin181/fast-travel-app
TEAM_ID=MJNX467U93
BIN_NAME=fast-travel-companion
INSTALL_DIR=${FT_COMPANION_DIR:-$HOME/.local/bin}

fail() {
    echo "Error: $*" >&2
    exit 1
}

case "$(uname -s)" in
Darwin) asset=fast-travel-companion-macos-universal ;;
Linux)
    case "$(uname -m)" in
    x86_64 | amd64) asset=fast-travel-companion-linux-amd64 ;;
    aarch64 | arm64) asset=fast-travel-companion-linux-arm64 ;;
    *) fail "No companion build for $(uname -m). Build it from source: companion/scripts/build.sh" ;;
    esac
    ;;
*) fail "This installer supports macOS and Linux. On Windows use install.ps1." ;;
esac

command -v curl >/dev/null || fail "curl is required."

if [[ -n ${FT_COMPANION_BASE_URL:-} ]]; then
    base=$FT_COMPANION_BASE_URL
    version=${FT_COMPANION_VERSION:-custom}
else
    version=${FT_COMPANION_VERSION:-}
    if [[ -z $version ]]; then
        # Companion releases share the repository's release list with the app,
        # so "latest" is not necessarily a companion release: take the newest
        # companion-v* tag.
        version=$(curl -fsSL "https://api.github.com/repos/$REPO/releases?per_page=100" |
            grep -o '"tag_name": *"companion-v[^"]*"' | head -n 1 | sed 's/.*companion-v//; s/"$//') || true
        [[ -n $version ]] || fail "Could not find a companion release at https://github.com/$REPO/releases"
    fi
    base=https://github.com/$REPO/releases/download/companion-v$version
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "Downloading Fast Travel Companion $version…"
curl -fL --progress-bar -o "$work/$asset" "$base/$asset"
curl -fsSL -o "$work/SHA256SUMS" "$base/SHA256SUMS"

expected=$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1 }' "$work/SHA256SUMS")
[[ -n $expected ]] || fail "SHA256SUMS has no entry for $asset."
if command -v sha256sum >/dev/null; then
    actual=$(sha256sum "$work/$asset" | awk '{ print $1 }')
else
    actual=$(shasum -a 256 "$work/$asset" | awk '{ print $1 }')
fi
[[ $actual == "$expected" ]] || fail "Checksum mismatch for $asset — the download is corrupt or was tampered with."

if [[ $(uname -s) == Darwin ]]; then
    if codesign -dv "$work/$asset" 2>&1 | grep -q 'Signature=adhoc'; then
        echo "Note: this build is not signed with the project's certificate (checksum verified)."
    else
        codesign --verify --strict -R="anchor apple generic and certificate leaf[subject.OU] = \"$TEAM_ID\"" "$work/$asset" ||
            fail "The download's code signature doesn't match the project's signing team."
    fi
fi

target=$INSTALL_DIR/$BIN_NAME
mkdir -p "$INSTALL_DIR"
if [[ -x $target ]]; then
    echo "Stopping the running companion…"
    "$target" --stop >/dev/null 2>&1 || true
    sleep 1
fi
install -m 0755 "$work/$asset" "$target"
if [[ $(uname -s) == Darwin ]]; then
    xattr -d com.apple.quarantine "$target" 2>/dev/null || true
fi
echo "Installed to $target"

if [[ $(uname -s) == Linux ]] && ! command -v baloosearch6 baloosearch tracker3 tracker plocate locate >/dev/null 2>&1; then
    echo "Note: no file index found. Install plocate (e.g. 'sudo apt install plocate') for searches to return results."
fi

if [[ -z ${FT_COMPANION_NO_START:-} ]]; then
    # Started by you (not at login), so it opens its setup page with the pairing code.
    nohup "$target" >/dev/null 2>&1 &
    disown 2>/dev/null || true
    echo "Started. Its setup page shows a code: enter it in the Fast Travel extension under Settings → Local Search."
    echo "It starts automatically at login. To remove it later: $target --uninstall"
fi
