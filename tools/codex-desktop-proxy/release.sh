#!/bin/bash
set -euo pipefail

tool_dir="$(cd "$(dirname "$0")" && pwd)"
if [[ -z "${RUNNER_TEMP:-}" ]]; then
  echo "RUNNER_TEMP is required" >&2
  exit 1
fi
output_dir="$RUNNER_TEMP/codex-desktop-proxy-dist"
work_dir="$(mktemp -d "$RUNNER_TEMP/codex-desktop-proxy-work.XXXXXX")"
keychain_path="$work_dir/signing.keychain-db"
certificate_path="$work_dir/signing.p12"
notary_key_path="$work_dir/notary-key.p8"
keychain_password="$(openssl rand -hex 32)"
app_path="$work_dir/AixLauCodexDesktopSetup.app"
pre_notary_zip="$work_dir/AixLauCodexDesktopSetup-pre-notary.zip"
windows_stage="$work_dir/windows"
relay_stage="$work_dir/relay"
mac_verify_dir="$work_dir/mac-verify"
keychain_created=false

cleanup() {
  if [[ "$keychain_created" == true ]]; then
    security delete-keychain "$keychain_path" >/dev/null 2>&1 || true
  fi
  rm -rf "$work_dir"
}
trap cleanup EXIT

for name in \
  APPLE_DEVELOPER_ID_P12_BASE64 \
  APPLE_DEVELOPER_ID_P12_PASSWORD \
  APPLE_DEVELOPER_ID_APPLICATION \
  APPLE_NOTARY_KEY_BASE64 \
  APPLE_NOTARY_KEY_ID \
  APPLE_NOTARY_ISSUER_ID \
  RELEASE_TAG \
  RUNNER_TEMP; do
  if [[ -z "${!name:-}" ]]; then
    echo "Required release setting is empty: $name" >&2
    exit 1
  fi
done

security create-keychain -p "$keychain_password" "$keychain_path"
keychain_created=true
security set-keychain-settings -lut 21600 "$keychain_path"
security unlock-keychain -p "$keychain_password" "$keychain_path"
printf '%s' "$APPLE_DEVELOPER_ID_P12_BASE64" | base64 --decode > "$certificate_path"
printf '%s' "$APPLE_NOTARY_KEY_BASE64" | base64 --decode > "$notary_key_path"
chmod 0600 "$certificate_path" "$notary_key_path"
security import "$certificate_path" \
  -k "$keychain_path" \
  -P "$APPLE_DEVELOPER_ID_P12_PASSWORD" \
  -T /usr/bin/codesign
security set-key-partition-list \
  -S apple-tool:,apple:,codesign: \
  -s \
  -k "$keychain_password" \
  "$keychain_path" >/dev/null
security find-identity -v -p codesigning "$keychain_path" |
  grep -Fq "$APPLE_DEVELOPER_ID_APPLICATION" || {
    echo "The imported keychain does not contain APPLE_DEVELOPER_ID_APPLICATION" >&2
    exit 1
  }

if [[ -e "$output_dir" ]]; then
  echo "Release output directory already exists: $output_dir" >&2
  exit 1
fi
mkdir -m 0700 "$output_dir"
cd "$tool_dir"

export MACOSX_DEPLOYMENT_TARGET=14.0
export CGO_CFLAGS="-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
export CGO_LDFLAGS="-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
  go build -trimpath -o "$RUNNER_TEMP/AixLauCodexDesktopSetup-arm64" .
CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 \
  go build -trimpath -o "$RUNNER_TEMP/AixLauCodexDesktopSetup-amd64" .
xcrun lipo -create \
  "$RUNNER_TEMP/AixLauCodexDesktopSetup-arm64" \
  "$RUNNER_TEMP/AixLauCodexDesktopSetup-amd64" \
  -output "$RUNNER_TEMP/AixLauCodexDesktopSetup"

mkdir -p "$app_path/Contents/MacOS"
cp "$RUNNER_TEMP/AixLauCodexDesktopSetup" \
  "$app_path/Contents/MacOS/AixLauCodexDesktopSetup"
python3 - "$app_path/Contents/Info.plist" "$RELEASE_TAG" <<'PY'
import plistlib
import sys

path, release_tag = sys.argv[1:]
version = release_tag.removeprefix("codex-desktop-")
info = {
    "CFBundleInfoDictionaryVersion": "6.0",
    "CFBundleExecutable": "AixLauCodexDesktopSetup",
    "CFBundleIdentifier": "me.aixlau.codex-desktop-proxy.setup",
    "CFBundleName": "AixLau Codex Desktop Setup",
    "CFBundlePackageType": "APPL",
    "CFBundleShortVersionString": version + ".0",
    "CFBundleVersion": version,
    "LSMinimumSystemVersion": "14.0",
}
with open(path, "wb") as plist:
    plistlib.dump(info, plist, fmt=plistlib.FMT_XML, sort_keys=True)
PY

codesign \
  --force \
  --options runtime \
  --timestamp \
  --sign "$APPLE_DEVELOPER_ID_APPLICATION" \
  --keychain "$keychain_path" \
  --identifier me.aixlau.codex-desktop-proxy.setup \
  "$app_path"
codesign --verify --strict --deep --verbose=2 "$app_path"
codesign -dv --verbose=2 "$app_path" 2>&1 | grep -Fq "Authority=$APPLE_DEVELOPER_ID_APPLICATION"

ditto -c -k --sequesterRsrc --keepParent "$app_path" "$pre_notary_zip"
notary_result="$work_dir/notary-result.json"
xcrun notarytool submit "$pre_notary_zip" \
  --key "$notary_key_path" \
  --key-id "$APPLE_NOTARY_KEY_ID" \
  --issuer "$APPLE_NOTARY_ISSUER_ID" \
  --wait \
  --output-format json > "$notary_result"
submission_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$notary_result")"
notary_status="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["status"])' "$notary_result")"
if [[ "$notary_status" != Accepted ]]; then
  xcrun notarytool log "$submission_id" \
    --key "$notary_key_path" \
    --key-id "$APPLE_NOTARY_KEY_ID" \
    --issuer "$APPLE_NOTARY_ISSUER_ID" \
    "$work_dir/notary-log.json"
  cat "$work_dir/notary-log.json" >&2
  exit 1
fi

xcrun stapler staple --verbose "$app_path"
xcrun stapler validate --verbose "$app_path"
codesign --verify --strict --deep --verbose=2 "$app_path"
spctl --assess --type execute --verbose=2 "$app_path"

ditto -c -k --sequesterRsrc --keepParent \
  "$app_path" \
  "$output_dir/AixLau-Codex-Desktop-macOS-universal.zip"
(
  cd "$tool_dir"
  zip -q "$output_dir/AixLau-Codex-Desktop-macOS-universal.zip" README.md
)

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -o "$output_dir/AixLauCodexDesktopSetup.exe" .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags=-H=windowsgui \
  -o "$output_dir/AixLauCodexForwarder.exe" .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -o "$output_dir/aixlau-codex-desktop-relay" .

mkdir -p "$windows_stage" "$relay_stage"
cp \
  "$output_dir/AixLauCodexDesktopSetup.exe" \
  "$output_dir/AixLauCodexForwarder.exe" \
  "$tool_dir/Status.cmd" \
  "$tool_dir/Uninstall.cmd" \
  "$tool_dir/README.md" \
  "$windows_stage/"
cp \
  "$output_dir/aixlau-codex-desktop-relay" \
  "$tool_dir/aixlau-codex-desktop-relay.service" \
  "$tool_dir/aixlau-codex-desktop-tls.service" \
  "$tool_dir/stunnel.conf.example" \
  "$tool_dir/README.md" \
  "$relay_stage/"
ditto -c -k "$windows_stage" "$output_dir/AixLau-Codex-Desktop-Windows-x64.zip"
ditto -c -k "$relay_stage" "$output_dir/AixLau-Codex-Desktop-Relay-Linux-x64.zip"

mkdir -m 0700 "$mac_verify_dir"
ditto -x -k \
  "$output_dir/AixLau-Codex-Desktop-macOS-universal.zip" \
  "$mac_verify_dir"
packaged_app="$mac_verify_dir/AixLauCodexDesktopSetup.app"
codesign --verify --strict --deep --verbose=2 "$packaged_app"
xcrun stapler validate --verbose "$packaged_app"
spctl --assess --type execute --verbose=2 "$packaged_app"

(
  cd "$output_dir"
  shasum -a 256 \
    AixLau-Codex-Desktop-macOS-universal.zip \
    AixLau-Codex-Desktop-Windows-x64.zip \
    AixLau-Codex-Desktop-Relay-Linux-x64.zip > SHA256SUMS.txt
  for archive in AixLau-Codex-Desktop-*.zip; do
    unzip -tq "$archive"
  done
  shasum -a 256 -c SHA256SUMS.txt
)
