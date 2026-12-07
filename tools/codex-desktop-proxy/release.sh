#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")"
: "${RUNNER_TEMP:?RUNNER_TEMP is required}"
output_dir="$RUNNER_TEMP/codex-desktop-proxy-dist"
work_dir="$(mktemp -d "$RUNNER_TEMP/codex-desktop-proxy-work.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT
mkdir -m 0700 "$output_dir"

windows_stage="$work_dir/windows"
relay_stage="$work_dir/relay"
mkdir "$windows_stage" "$relay_stage"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -o "$windows_stage/AixLauCodexDesktopSetup.exe" .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags=-H=windowsgui -o "$windows_stage/AixLauCodexForwarder.exe" .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -o "$relay_stage/aixlau-codex-desktop-relay" .
cp Status.cmd Uninstall.cmd README.md "$windows_stage/"
cp aixlau-codex-desktop-relay.service aixlau-codex-desktop-tls.service stunnel.conf.example README.md "$relay_stage/"
(cd "$windows_stage" && zip -q "$output_dir/AixLau-Codex-Desktop-Windows-x64.zip" ./*)
(cd "$relay_stage" && zip -q "$output_dir/AixLau-Codex-Desktop-Relay-Linux-x64.zip" ./*)

(
  cd "$output_dir"
  for archive in AixLau-Codex-Desktop-*.zip; do
    unzip -tq "$archive"
  done
  shasum -a 256 AixLau-Codex-Desktop-*.zip > SHA256SUMS.txt
  shasum -a 256 -c SHA256SUMS.txt
)
