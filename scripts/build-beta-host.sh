#!/usr/bin/env bash
# Build the side-by-side BETA Host. Does not write the live base exe
# and does not use stamp 202611291612.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
STAMP="${BETA_HOST_STAMP:-202612291811}"
OUT="$ROOT/dist-beta"
mkdir -p "$OUT"
cd "$ROOT/relayn-mover"
# Windows embed needs a non-empty deskchild.exe. The pack omitted the
# real helper; the placeholder only lets the beta binary link.
if [[ ! -s cmd/mover/deskchild.exe ]]; then
  printf 'MZ-BETA-PLACEHOLDER-DESKCHILD' > cmd/mover/deskchild.exe
fi
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -ldflags "-X main.buildStamp=${STAMP} -H=windowsgui" \
  -o "$OUT/RelaynHostBeta.exe" ./cmd/mover
go build -o "$OUT/relayn-host-beta" ./cmd/mover
cat > "$OUT/BETA-HOST.txt" <<EOF
Relayn Host BETA
stamp: ${STAMP}
label: BETA
live stamp left untouched: 202611291612
plant: RelaynHostBeta.exe --plant-beta
run:   RelaynHostBeta.exe backstage
home:  %ProgramData%\\Relayn\\HostBeta
service: RelaynHostBeta
EOF
echo "Wrote $OUT/RelaynHostBeta.exe stamp ${STAMP}"
