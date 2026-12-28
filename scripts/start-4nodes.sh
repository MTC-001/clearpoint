#!/usr/bin/env bash
# Start all 4 devnet nodes, or specific ones passed as args (e.g. node2 node3 or 2 3).
# Always reuses the node's existing --home directory; NEVER runs init or resets data.
# Does NOT depend on git. Writes real Windows PIDs to build/devnet/node<i>.pid.
set -euo pipefail
cd "$(dirname "$0")/.."

NORM_NODES=()
if [ "$#" -eq 0 ]; then
  NORM_NODES=(node0 node1 node2 node3)
else
  for arg in "$@"; do
    n="$arg"
    case "$n" in node0|0) n=node0;; node1|1) n=node1;; node2|2) n=node2;; node3|3) n=node3;;
      *) echo "error: invalid node '$arg' (use node0..node3 or 0..3)" >&2; exit 1;; esac
    NORM_NODES+=("$n")
  done
fi

for NODE in "${NORM_NODES[@]}"; do
  IDX="${NODE#node}"
  PID_FILE="build/devnet/${NODE}.pid"
  RPC_PORT=$((26657 + IDX*2))

  if [ -f "$PID_FILE" ]; then
    OLD_PID="$(cat "$PID_FILE" | tr -d '[:space:]')"
    if [ -n "$OLD_PID" ] && python scripts/devnet_proc.py check-pid "$OLD_PID" "$NODE" >/dev/null 2>&1; then
      echo "$NODE already running (PID=$OLD_PID, RPC=$RPC_PORT) — skipping"
      continue
    fi
  fi

  if [ ! -f "build/devnet/${NODE}/config/genesis.json" ] || [ ! -f "build/devnet/${NODE}/config/priv_validator_key.json" ]; then
    echo "error: build/devnet/${NODE} not initialized properly. Run init-devnet.sh first (refusing to auto-init)." >&2
    exit 1
  fi

  PID="$(python scripts/devnet_proc.py spawn "$NODE")"
  PID="$(echo "$PID" | tr -d '[:space:]')"
  echo "$PID" > "$PID_FILE"
  echo "started $NODE -> PID=$PID (real Windows PID), home=build/devnet/${NODE}, RPC=127.0.0.1:${RPC_PORT}, pid_file=$PID_FILE"
done
