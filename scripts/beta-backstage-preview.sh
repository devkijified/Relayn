#!/usr/bin/env bash
# Start a local BETA Relayn cloud for the backstage lane.
# This script never talks to relayn.evanceo.online, never writes the
# live Host exe, and never uses the production data directory.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORT="${BETA_PORT:-8788}"
DATA_DIR="${BETA_DATA_DIR:-$ROOT/beta-data}"
CONSOLE_KEY="${MOVER_CONSOLE_KEY:-beta-console-key}"
ACCOUNT_ID="${BETA_ACCOUNT_ID:-acctBackstageBeta}"
MACHINE_ID="${BETA_MACHINE_ID:-machine-beta-preview}"
FAKE_HELPER="${BETA_FAKE_HELPER:-1}"

if [[ "$PORT" == "4000" ]]; then
  echo "Refusing port 4000: that is the documented production listen port." >&2
  exit 1
fi
if [[ "${RELAYN_ALLOW_LIVE:-}" == "1" ]]; then
  echo "This beta script will not run with RELAYN_ALLOW_LIVE=1." >&2
  exit 1
fi

mkdir -p "$DATA_DIR"
cd "$ROOT/services/server"

export RELAYN_BETA=1
export HOST=0.0.0.0
export PORT
export MOVER_DATA_DIR="$DATA_DIR"
export MOVER_CONSOLE_KEY="$CONSOLE_KEY"
export CORS_ORIGIN="${CORS_ORIGIN:-*}"

echo "Starting Relayn Backstage BETA on 0.0.0.0:${PORT}"
echo "Data dir: ${DATA_DIR}"
echo "This is not live Relayn."

pnpm exec tsx src/index.ts &
SERVER_PID=$!
cleanup() {
  kill "$SERVER_PID" 2>/dev/null || true
  if [[ -n "${HELPER_PID:-}" ]]; then kill "$HELPER_PID" 2>/dev/null || true; fi
}
trap cleanup EXIT

for _ in $(seq 1 40); do
  if curl -sf "http://127.0.0.1:${PORT}/health" >/dev/null; then
    break
  fi
  sleep 0.25
done

ENROLL="$(curl -sS -X POST "http://127.0.0.1:${PORT}/api/headless/enroll" \
  -H "content-type: application/json" \
  -H "x-account-id: ${ACCOUNT_ID}" \
  -d "{\"machineId\":\"${MACHINE_ID}\",\"name\":\"BETA-PREVIEW\",\"os\":\"linux\",\"profiles\":[],\"capabilities\":{\"desktop\":true}}")"
SECRET="$(python3 -c "import json,sys; print(json.loads(sys.argv[1]).get('machineSecret',''))" "$ENROLL")"
if [[ -z "$SECRET" ]]; then
  echo "Enroll failed: $ENROLL" >&2
  exit 1
fi

if [[ "$FAKE_HELPER" == "1" ]]; then
  HELPER_BIN="${BETA_HELPER_BIN:-}"
  if [[ -z "$HELPER_BIN" ]]; then
    HELPER_BIN="$ROOT/dist-beta/relayn-backstage"
    mkdir -p "$ROOT/dist-beta"
    (cd "$ROOT/host/backstage" && go build -o "$HELPER_BIN" ./cmd/relayn-backstage)
  fi
  RELAYN_BETA=1 \
  RELAYN_SERVER_URL="http://127.0.0.1:${PORT}" \
  RELAYN_ACCOUNT_ID="$ACCOUNT_ID" \
  RELAYN_MACHINE_ID="$MACHINE_ID" \
  RELAYN_MACHINE_SECRET="$SECRET" \
  "$HELPER_BIN" &
  HELPER_PID=$!
fi

VIEWER="http://127.0.0.1:${PORT}/mover/console/backstage/${MACHINE_ID}?key=${CONSOLE_KEY}&accountId=${ACCOUNT_ID}"
echo
echo "BETA health:  http://127.0.0.1:${PORT}/health"
echo "BETA landing: http://127.0.0.1:${PORT}/beta"
echo "Viewer:       ${VIEWER}"
echo "Account:      ${ACCOUNT_ID}"
echo "Machine:      ${MACHINE_ID}"
echo "Console key:  ${CONSOLE_KEY}"
echo
echo "Phone test: open the Viewer URL with this host's LAN address, not relayn.evanceo.online."
echo "Ctrl-C stops the beta server and helper."
wait "$SERVER_PID"
