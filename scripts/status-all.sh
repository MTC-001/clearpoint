#!/usr/bin/env bash
# Print consolidated health status of chain nodes, Docker PostgreSQL and Java indexer/dashboard.
set -u
cd "$(dirname "$0")/.."

echo "=== [1/3] Chain 4 nodes (chain-id clearpoint-dev-1) ==="
python scripts/devnet_proc.py list 2>/dev/null || true
python - <<'PY'
import json, urllib.request
for p in (26657, 26659, 26661, 26663):
    try:
        st = json.load(urllib.request.urlopen(f"http://127.0.0.1:{p}/status", timeout=3))["result"]["sync_info"]
        peers = json.load(urllib.request.urlopen(f"http://127.0.0.1:{p}/net_info", timeout=3))["result"]["n_peers"]
        print(f"  RPC {p}: height={st['latest_block_height']} catching_up={st['catching_up']} n_peers={peers}")
    except Exception:
        print(f"  RPC {p}: UNREACHABLE")
PY

echo "=== [2/3] Docker PostgreSQL (container clearpoint-indexer-postgres, host port 15432) ==="
if command -v docker >/dev/null 2>&1; then
  docker ps -a --filter name=clearpoint-indexer-postgres --format '  container={{.Names}} status={{.Status}} ports={{.Ports}}' 2>/dev/null || echo "  docker query failed (Docker Desktop not running?)"
else
  echo "  docker CLI not found on PATH"
fi

echo "=== [3/3] Java indexer & dashboard (http://127.0.0.1:18081/) ==="
python scripts/indexer_proc.py status | python -c "
import sys, json
d = json.load(sys.stdin)
print(f\"  running={d['running']} pids={d['pids']} http_status={d['http_status']}\")
info = d.get('info') or {}
if info:
    print(f\"  chain_id={info.get('chain_id')} synced_height={info.get('synced_height')} chain_latest={info.get('chain_latest_height')} lag_blocks={info.get('lag_blocks')}\")
print(f\"  dashboard: {d['url']}\")
"
