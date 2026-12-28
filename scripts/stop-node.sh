#!/usr/bin/env bash
# Precisely stop ONE node by its own PID file ONLY (never taskkill by image name).
# Usage: ./scripts/stop-node.sh node3   (or: ./scripts/stop-node.sh 3)
set -euo pipefail
cd "$(dirname "$0")/.."

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <node0|node1|node2|node3|0|1|2|3>" >&2
  exit 1
fi

case "$1" in
  node0|0) NODE=node0; IDX=0 ;;
  node1|1) NODE=node1; IDX=1 ;;
  node2|2) NODE=node2; IDX=2 ;;
  node3|3) NODE=node3; IDX=3 ;;
  *) echo "error: invalid node '$1'" >&2; exit 1 ;;
esac

PID_FILE="build/devnet/${NODE}.pid"
RPC_PORT=$((26657 + IDX*2))

if [ ! -f "$PID_FILE" ]; then
  if curl -s -m 2 "http://127.0.0.1:${RPC_PORT}/status" >/dev/null 2>&1; then
    echo "ERROR: $NODE pid file missing but RPC $RPC_PORT is still responding; refusing blind kill" >&2
    exit 1
  fi
  echo "$NODE has no pid file and RPC $RPC_PORT is already unreachable (already stopped)"
  exit 0
fi

PID="$(cat "$PID_FILE" | tr -d '[:space:]')"
if [ -z "$PID" ]; then
  rm -f "$PID_FILE"
  echo "$NODE pid file was empty (removed); nothing to kill"
  exit 0
fi

if python scripts/devnet_proc.py check-pid "$PID" "$NODE"; then
  echo "stopping $NODE only: taskkill //PID $PID //F (RPC port $RPC_PORT)"
  taskkill.exe //PID "$PID" //F
  rm -f "$PID_FILE"
else
  rc=$?
  if [ "$rc" = "1" ]; then
    echo "$NODE PID $PID is already exited; cleaning pid file"
    rm -f "$PID_FILE"
  else
    echo "ERROR: check-pid failed with unexpected exit code $rc for $NODE (PID $PID); aborting without killing or deleting pid file" >&2
    exit "$rc"
  fi
fi

# Confirm target process is gone and its RPC port is unreachable
for i in $(seq 1 15); do
  if ! curl -s -m 1 "http://127.0.0.1:${RPC_PORT}/status" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
if curl -s -m 1 "http://127.0.0.1:${RPC_PORT}/status" >/dev/null 2>&1; then
  echo "ERROR: $NODE RPC $RPC_PORT still reachable after stop" >&2
  exit 1
fi
if tasklist.exe //FI "PID eq $PID" 2>/dev/null | grep -q "clearpointd.exe"; then
  echo "ERROR: PID $PID still present after taskkill" >&2
  exit 1
fi

echo "OK: $NODE stopped (PID $PID gone, RPC $RPC_PORT unreachable)"
echo "Remaining clearpointd processes (must NOT include $NODE):"
python scripts/devnet_proc.py list
