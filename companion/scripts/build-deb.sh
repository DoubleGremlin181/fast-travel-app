#!/bin/sh
# Builds a Debian/Ubuntu package from an already-built Linux binary.
#
#   build-deb.sh <version> <amd64|arm64>
#
# Reads  companion/dist/fast-travel-companion-linux-<arch>
# Writes companion/dist/fast-travel-companion_<version>_<arch>.deb
#
# The package installs the program to /usr/bin, an applications-menu entry
# (starting it opens the setup page), and a system-wide autostart entry so it
# starts silently for whoever logs in. It runs as the logged-in user, never as
# root, and nothing is started at install time.
set -eu

VERSION="${1:?usage: build-deb.sh <version> <amd64|arm64>}"
ARCH="${2:?usage: build-deb.sh <version> <amd64|arm64>}"

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
DIST="$(cd "$SCRIPT_DIR/.." && pwd)/dist"
BIN="$DIST/fast-travel-companion-linux-$ARCH"
[ -f "$BIN" ] || { echo "missing $BIN — run build.sh first" >&2; exit 1; }

# Debian versions must start with a digit.
case "$VERSION" in
    [0-9]*) DEB_VERSION="$VERSION" ;;
    *) DEB_VERSION="0~$VERSION" ;;
esac

ROOT="$(mktemp -d)"
trap 'rm -rf "$ROOT"' EXIT
chmod 0755 "$ROOT" # mktemp makes it 0700, which would become the package's "./"

install -D -m 0755 "$BIN" "$ROOT/usr/bin/fast-travel-companion"

mkdir -p "$ROOT/usr/share/applications" "$ROOT/etc/xdg/autostart" "$ROOT/usr/share/doc/fast-travel-companion" "$ROOT/DEBIAN"

cat > "$ROOT/usr/share/applications/fast-travel-companion.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=Fast Travel Companion
Comment=Lets the Fast Travel browser extension search files on this computer
Exec=/usr/bin/fast-travel-companion
Icon=system-search
Terminal=false
Categories=Utility;
Keywords=search;files;fast travel;
DESKTOP

# --no-autostart: this file already is the autostart entry; the program need
# not add a per-user copy of it.
cat > "$ROOT/etc/xdg/autostart/fast-travel-companion.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=Fast Travel Companion
Exec=/usr/bin/fast-travel-companion --background --no-autostart
NoDisplay=true
Terminal=false
X-GNOME-Autostart-enabled=true
DESKTOP

cat > "$ROOT/usr/share/doc/fast-travel-companion/copyright" <<COPYRIGHT
Format: https://www.debian.org/doc/packaging-manuals/copyright-format/1.0/
Upstream-Name: fast-travel-companion
Source: https://github.com/DoubleGremlin181/fast-travel-app

Files: *
Copyright: Fast Travel contributors
License: see https://github.com/DoubleGremlin181/fast-travel-app/blob/main/LICENSE
COPYRIGHT

SIZE_KB="$(du -sk "$ROOT/usr" | cut -f1)"
cat > "$ROOT/DEBIAN/control" <<CONTROL
Package: fast-travel-companion
Version: $DEB_VERSION
Architecture: $ARCH
Maintainer: Fast Travel <noreply@users.noreply.github.com>
Installed-Size: $SIZE_KB
Section: utils
Priority: optional
Homepage: https://github.com/DoubleGremlin181/fast-travel-app
Recommends: plocate | baloo-kf5 | baloo6 | tracker
Description: File search companion for the Fast Travel browser extension
 Serves file searches to the Fast Travel browser extension on this computer,
 using the file index the system already keeps (Baloo, Tracker or plocate).
 Listens on 127.0.0.1 only and answers only browsers paired with a code.
 .
 Start "Fast Travel Companion" from the applications menu to pair a browser.
CONTROL

# Stop each user's running copy before the files go away. Removing a package
# runs as root; the companion runs as ordinary users, so ask their copies to
# stop rather than touching their settings.
cat > "$ROOT/DEBIAN/prerm" <<'PRERM'
#!/bin/sh
set -e
if [ "$1" = "remove" ] || [ "$1" = "upgrade" ]; then
    pkill -TERM -f '^/usr/bin/fast-travel-companion' 2>/dev/null || true
fi
exit 0
PRERM
chmod 0755 "$ROOT/DEBIAN/prerm"

echo "/etc/xdg/autostart/fast-travel-companion.desktop" > "$ROOT/DEBIAN/conffiles"

OUT="$DIST/fast-travel-companion_${VERSION}_${ARCH}.deb"
dpkg-deb --root-owner-group --build "$ROOT" "$OUT" >/dev/null
echo "Built $OUT"
