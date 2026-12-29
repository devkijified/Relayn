#!/usr/bin/env bash
# Build the side-by-side BETA Host.
# A raw ./cmd/mover build is the Mover. This script compiles with
# -tags hostbuild and appends a role=host overlay.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
STAMP="${BETA_HOST_STAMP:-202612291910}"
OUT="$ROOT/dist-beta"
mkdir -p "$OUT"
cd "$ROOT/relayn-mover"
if [[ ! -s cmd/mover/deskchild.exe ]]; then
  printf 'MZ-BETA-PLACEHOLDER-DESKCHILD' > cmd/mover/deskchild.exe
fi
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -tags hostbuild \
  -ldflags "-X main.buildStamp=${STAMP} -H=windowsgui" \
  -o "$OUT/RelaynHostBeta.exe" ./cmd/mover
python3 "$ROOT/scripts/stamp-beta-host-overlay.py" "$OUT/RelaynHostBeta.exe" "$STAMP"
python3 - "$OUT/RelaynHostBeta.exe" <<'PY'
import json, struct, sys
from pathlib import Path
data = Path(sys.argv[1]).read_bytes()
magic = b"RLNMCFG1"
idx = data.rfind(magic)
if idx < 4:
    raise SystemExit("BETA Host has no config overlay")
n = struct.unpack_from("<I", data, idx - 4)[0]
blob = data[idx - 4 - n:idx - 4]
cfg = json.loads(blob)
if cfg.get("role") != "host":
    raise SystemExit(f"BETA Host overlay role is {cfg.get('role')!r}, want host")
if b"Move this laptop, keep everything" in data and cfg.get("role") != "host":
    raise SystemExit("BETA Host still looks like the Mover")
print("proof: overlay role=host brand=%s stamp=%s" % (cfg.get("brand", {}).get("name"), cfg.get("beta", {}).get("stamp")))
PY
cat > "$OUT/BETA-HOST.txt" <<EOF
Relayn Host BETA
role: host
stamp: ${STAMP}
label: BETA
live stamp left untouched: 202611291612
plant: RelaynHostBeta.exe --plant-beta
run:   double-click or RelaynHostBeta.exe backstage
home:  %ProgramData%\\Relayn\\HostBeta
service: RelaynHostBeta

If you see Relayn Mover UI, you have the wrong binary — discard it.
EOF
echo "Wrote $OUT/RelaynHostBeta.exe role=host stamp ${STAMP}"
