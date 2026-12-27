#!/bin/bash
# Signs the universal macOS companion binary.
#
# This follows the same approach as the DockDoor fork's release script: a
# developer certificate (not notarization, which needs Apple's paid Developer
# Program), imported into a throwaway keychain, with the hardened runtime on.
# Installing through install.sh avoids the quarantine flag, so Gatekeeper does
# not block the un-notarized binary; install.sh checks the signing team.
#
#   sign-macos.sh <path-to-binary>
#
# CI passes SIGNING_CERT_P12 (base64) and SIGNING_CERT_PASSWORD. Locally, leave
# them unset and set SIGNING_IDENTITY to an identity in your login keychain.
# With neither, the binary keeps the ad-hoc signature the Go linker gave it.
#
# A real signature matters beyond Gatekeeper: macOS ties the "may access
# Documents/Desktop/Downloads" permission to the code's designated requirement.
# Ad-hoc code is identified by its hash, so every update would ask again.
set -euo pipefail

BINARY=${1:?usage: sign-macos.sh <binary>}
IDENTIFIER=sh.kavi.fasttravel.companion
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
EXPECTED_TEAM=$(sed -n 's/^TEAM_ID=//p' "$SCRIPT_DIR/../install.sh")

if [[ -z ${SIGNING_CERT_P12:-} && -z ${SIGNING_IDENTITY:-} ]]; then
    echo "::warning::No signing certificate configured (SIGNING_CERT_P12 / SIGNING_CERT_PASSWORD). The macOS binary stays ad-hoc signed: macOS will re-ask for folder access after each update."
    codesign --verify --strict "$BINARY"
    exit 0
fi

WORK=$(mktemp -d)
codesign_args=(--force --options runtime --timestamp=none --identifier "$IDENTIFIER")

if [[ -n ${SIGNING_CERT_P12:-} ]]; then
    [[ -n ${SIGNING_CERT_PASSWORD:-} ]] || { echo "::error::SIGNING_CERT_P12 is set but SIGNING_CERT_PASSWORD is not." >&2; exit 1; }
    keychain=$WORK/signing.keychain-db
    keychain_password=$(openssl rand -hex 16)
    security create-keychain -p "$keychain_password" "$keychain"
    trap 'security delete-keychain "$keychain"; rm -rf "$WORK"' EXIT
    security set-keychain-settings -lut 21600 "$keychain"
    security unlock-keychain -p "$keychain_password" "$keychain"
    base64 --decode <<<"$SIGNING_CERT_P12" >"$WORK/signing.p12"
    security import "$WORK/signing.p12" -k "$keychain" -P "$SIGNING_CERT_PASSWORD" -T /usr/bin/codesign
    rm "$WORK/signing.p12"
    curl -fsSL https://www.apple.com/certificateauthority/AppleWWDRCAG3.cer -o "$WORK/wwdr.cer"
    security import "$WORK/wwdr.cer" -k "$keychain" || true
    security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$keychain_password" "$keychain" >/dev/null
    # codesign builds the certificate chain from the search list, so the intermediate must be on it
    security list-keychains -d user -s "$keychain" $(security list-keychains -d user | tr -d '"')
    codesign_args+=(--keychain "$keychain")
    if [[ -z ${SIGNING_IDENTITY:-} ]]; then
        SIGNING_IDENTITY=$(security find-identity -p codesigning "$keychain" | awk '/^ *1\)/ { print $2; exit }')
        [[ -n $SIGNING_IDENTITY ]] || { echo "::error::The imported certificate contains no code-signing identity." >&2; exit 1; }
    fi
else
    trap 'rm -rf "$WORK"' EXIT
fi

codesign "${codesign_args[@]}" --sign "$SIGNING_IDENTITY" "$BINARY"
codesign --verify --strict "$BINARY"

requirement=$(codesign -d -r- "$BINARY" 2>&1 | grep designated)
if [[ $requirement == *cdhash* ]]; then
    echo "Designated requirement is cdhash-based, so permissions would reset on every update: $requirement" >&2
    exit 1
fi
echo "$requirement"

team=$(codesign -dv "$BINARY" 2>&1 | sed -n 's/^TeamIdentifier=//p')
echo "Signed by team $team"
if [[ -n $EXPECTED_TEAM && $team != "$EXPECTED_TEAM" ]]; then
    echo "::error::Signed by team '$team' but companion/install.sh expects TEAM_ID=$EXPECTED_TEAM. Update install.sh or use the matching certificate." >&2
    exit 1
fi
