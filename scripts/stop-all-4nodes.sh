#!/usr/bin/env bash
# One-click stop of all 4 devnet nodes using per-node PID files only.
set -euo pipefail
cd "$(dirname "$0")/.."

for NODE in node0 node1 node2 node3; do
  ./scripts/stop-node.sh "$NODE" || echo "warning: stop returned non-zero for $NODE"
done

echo "=== stop-all summary ==="
tasklist.exe //FI "IMAGENAME eq clearpointd.exe"
python scripts/devnet_proc.py list
