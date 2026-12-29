#!/usr/bin/env bash
# Build the one-click Windows BETA cloud. Does not deploy live.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/dist-beta"
mkdir -p "$OUT"
node "$ROOT/scripts/extract-beta-viewer.mjs"
cd "$ROOT/beta-cloud"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o "$OUT/RelaynBetaCloud.exe" .
cat > "$OUT/start-beta-cloud.bat" <<'EOF'
@echo off
cd /d "%~dp0"
start "Relayn BETA cloud" "%~dp0RelaynBetaCloud.exe"
EOF
rm -f "$OUT/RelaynBetaCloud-windows.zip"
(cd "$OUT" && zip -q RelaynBetaCloud-windows.zip RelaynBetaCloud.exe start-beta-cloud.bat)
echo "Wrote $OUT/RelaynBetaCloud.exe and $OUT/RelaynBetaCloud-windows.zip"
