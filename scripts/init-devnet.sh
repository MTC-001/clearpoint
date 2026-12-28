#!/usr/bin/env bash
# Repeatable devnet initializer for ClearPoint (M1).
# Usage: ./scripts/init-devnet.sh [N]   where N=1 (default) or N=4.
set -euo pipefail

cd "$(dirname "$0")/.."

N="${1:-1}"
if [[ "$N" != "1" && "$N" != "4" ]]; then
  echo "error: N must be 1 or 4 (got: $N)" >&2
  exit 1
fi

CHAIN_ID="clearpoint-dev-1"
DEVNET_DIR="build/devnet"
KEYRING_DIR="$DEVNET_DIR/keyring"
BIN="./build/clearpointd.exe"
if [[ ! -f "$BIN" ]]; then
  BIN="./build/clearpointd"
fi

if [[ "${SKIP_BUILD:-0}" != "1" || ! -f "$BIN" ]]; then
  echo "==> Building clearpointd"
  export CGO_ENABLED=0
  export GOGC="${GOGC:-20}"
  mkdir -p build
  go build -p 2 -trimpath \
    -ldflags "-s -w -X github.com/cosmos/cosmos-sdk/version.Version=0.1.0-m1" \
    -o build/clearpointd.exe ./cmd/clearpointd
  BIN="./build/clearpointd.exe"
fi

command -v python >/dev/null 2>&1 || { echo "error: python is required" >&2; exit 1; }

# Release any running devnet binary before deleting chain data (Windows file locks).
if command -v taskkill.exe >/dev/null 2>&1; then
  taskkill.exe //F //IM clearpointd.exe >/dev/null 2>&1 || true
fi

case "$DEVNET_DIR" in
  build/devnet) rm -rf "$DEVNET_DIR" ;;
  *) echo "refusing to remove unexpected path: $DEVNET_DIR" >&2; exit 1 ;;
esac
mkdir -p "$KEYRING_DIR"

add_key() {
  local name="$1"
  "$BIN" keys add "$name" --keyring-backend test --keyring-dir "$KEYRING_DIR" --output json >/dev/null 2>&1
}

addr_of() {
  "$BIN" keys show "$1" -a --keyring-backend test --keyring-dir "$KEYRING_DIR"
}

echo "==> Initializing $N node home(s), chain-id=$CHAIN_ID"
for ((i=0; i<N; i++)); do
  HOME_DIR="$DEVNET_DIR/node$i"
  "$BIN" init "node$i" --chain-id "$CHAIN_ID" --default-denom uzl --home "$HOME_DIR" --overwrite >/dev/null 2>&1
  add_key "validator$i"
done

for k in validator-reserve multisig-reserve faucet platform-inventory user-a user-b; do
  add_key "$k"
done

GOV_ADDR="$("$BIN" debug module-address gov)"
RESERVE_ADDR="$(addr_of validator-reserve)"
MULTISIG_ADDR="$(addr_of multisig-reserve)"
FAUCET_ADDR="$(addr_of faucet)"
INVENTORY_ADDR="$(addr_of platform-inventory)"
USER_A_ADDR="$(addr_of user-a)"
USER_B_ADDR="$(addr_of user-b)"

BAL_ARGS=()
for ((i=0; i<N; i++)); do
  VADDR="$(addr_of "validator$i")"
  BAL_ARGS+=(--validator-addr "$VADDR")
done

python scripts/patch_genesis.py balances \
  --genesis "$DEVNET_DIR/node0/config/genesis.json" \
  --n "$N" \
  --gov-addr "$GOV_ADDR" \
  "${BAL_ARGS[@]}" \
  --reserve-addr "$RESERVE_ADDR" \
  --multisig-addr "$MULTISIG_ADDR" \
  --faucet-addr "$FAUCET_ADDR" \
  --inventory-addr "$INVENTORY_ADDR"

echo "==> Generating $N gentx(s), self-stake = 100000000000000uzl each"
for ((i=0; i<N; i++)); do
  if (( i > 0 )); then
    cp "$DEVNET_DIR/node0/config/genesis.json" "$DEVNET_DIR/node$i/config/genesis.json"
  fi
  "$BIN" genesis gentx "validator$i" 100000000000000uzl \
    --chain-id "$CHAIN_ID" \
    --home "$DEVNET_DIR/node$i" \
    --keyring-backend test \
    --keyring-dir "$KEYRING_DIR" \
    --moniker "node$i" \
    --ip 127.0.0.1 \
    --p2p-port $((26656 + i*2)) \
    --commission-rate 0.05 \
    --commission-max-rate 0.2 \
    --commission-max-change-rate 0.01 \
    --min-self-delegation 1 >/dev/null
done

mkdir -p "$DEVNET_DIR/all-gentxs"
for ((i=0; i<N; i++)); do
  cp "$DEVNET_DIR"/node"$i"/config/gentx/*.json "$DEVNET_DIR/all-gentxs/"
done

"$BIN" genesis collect-gentxs --gentx-dir "$DEVNET_DIR/all-gentxs" --home "$DEVNET_DIR/node0" >/dev/null 2>&1
python scripts/patch_genesis.py sync-supply --genesis "$DEVNET_DIR/node0/config/genesis.json"

python - "$DEVNET_DIR/node0/config/genesis.json" "$N" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
expected = int(sys.argv[2])
gentxs = doc["app_state"]["genutil"]["gen_txs"]
assert len(gentxs) == expected, f"expected {expected} gentxs, got {len(gentxs)}"
assert "mint" not in doc["app_state"], "x/mint found in genesis app_state"
assert "crisis" not in doc["app_state"], "x/crisis found in genesis app_state"
# 本地 devnet 为隔离测试纯 BFT 网络容错已关闭 slashing 罚没与离线监禁，公开测试网或主网严禁关闭该安全机制
sl_p = doc["app_state"]["slashing"]["params"]
for k in ("slash_fraction_double_sign", "slash_fraction_downtime", "min_signed_per_window"):
    assert sl_p[k] == "0.000000000000000000", f"{k} must be 0 on devnet, got {sl_p[k]}"
gov_p = doc["app_state"]["gov"]["params"]
assert gov_p["burn_vote_quorum"] is False and gov_p["burn_proposal_deposit_prevote"] is False and gov_p["burn_vote_veto"] is False, "gov deposit burn flags must all be false"
assert float(gov_p["proposal_cancel_ratio"]) == 0.0, "proposal cancel burn ratio must be 0"
assert doc["app_state"]["staking"]["params"]["bond_denom"] == "uzl"
assert doc["app_state"]["staking"]["params"]["unbonding_time"] == "300s"
print(f"[init-devnet] verified gen_txs={len(gentxs)}, no mint/crisis, zero slashing & zero deposit-burn params")
for k in ("slash_fraction_double_sign", "slash_fraction_downtime", "min_signed_per_window"):
    print(f"[init-devnet] genesis slashing.params.{k} = {sl_p[k]}")
PY

for ((i=1; i<N; i++)); do
  cp "$DEVNET_DIR/node0/config/genesis.json" "$DEVNET_DIR/node$i/config/genesis.json"
done

echo "==> Configuring node ports and persistent peers"
NODE_IDS=()
for ((i=0; i<N; i++)); do
  NODE_IDS+=("$("$BIN" comet show-node-id --home "$DEVNET_DIR/node$i")")
done

for ((i=0; i<N; i++)); do
  P2P_PORT=$((26656 + i*2))
  RPC_PORT=$((26657 + i*2))
  GRPC_PORT=$((9090 + i))
  API_PORT=$((1317 + i))
  PEERS=""
  for ((j=0; j<N; j++)); do
    if [[ "$i" != "$j" ]]; then
      PEER="${NODE_IDS[$j]}@127.0.0.1:$((26656 + j*2))"
      PEERS="${PEERS:+$PEERS,}$PEER"
    fi
  done
  python scripts/patch_genesis.py node-config \
    --home "$DEVNET_DIR/node$i" \
    --moniker "node$i" \
    --chain-id "$CHAIN_ID" \
    --p2p-port "$P2P_PORT" \
    --rpc-port "$RPC_PORT" \
    --grpc-port "$GRPC_PORT" \
    --api-port "$API_PORT" \
    --peers "$PEERS"
done

echo "==> Validating genesis"
for ((i=0; i<N; i++)); do
  "$BIN" validate-genesis --home "$DEVNET_DIR/node$i"
  "$BIN" genesis validate --home "$DEVNET_DIR/node$i"
done

python - "$DEVNET_DIR" "$N" "$GOV_ADDR" "$CHAIN_ID" "$INVENTORY_ADDR" <<'PY'
import json, sys
from pathlib import Path

devnet = Path(sys.argv[1])
n = int(sys.argv[2])
manifest = {
    "chain_id": sys.argv[4],
    "n": n,
    "gov_module_address": sys.argv[3],
    "platform_inventory_address": sys.argv[5],
    "nodes": [],
}
for i in range(n):
    h = devnet / f"node{i}"
    manifest["nodes"].append({
        "index": i,
        "home": h.as_posix(),
        "p2p_port": 26656 + i * 2,
        "rpc_port": 26657 + i * 2,
        "grpc_port": 9090 + i,
    })
(devnet / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
PY

cat <<EOF

Devnet initialization complete (N=$N).
  Node 0 home : $DEVNET_DIR/node0 (chain-id: $CHAIN_ID)
  RPC status  : http://127.0.0.1:26657/status
  Gov module  : $GOV_ADDR
  Inventory   : $INVENTORY_ADDR

Start node 0 (foreground):
  $BIN start --home $DEVNET_DIR/node0
EOF
