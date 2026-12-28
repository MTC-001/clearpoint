#!/usr/bin/env python3
"""Deterministic genesis/config patcher for clearpointd devnet (M1).

All amounts use Python arbitrary-precision ints; bank.supply is always
recomputed from bank.balances after merging duplicate addresses.
"""
import argparse
import json
import re
from pathlib import Path

UZL = "uzl"
TOTAL_UZL = 10**15
SELF_STAKE_UZL = 100_000_000 * 10**6  # 1 亿 ZL = 10^14 uzl
VALIDATOR_BUDGET_UZL = 400_000_000 * 10**6  # 40% = 4 亿 ZL
POINT_DENOMS_FIRST = ["ugame", "umile", "umall"]
POINT_DENOMS_REST = [f"uasset{i:02d}" for i in range(4, 11)]
ALL_POINT_DENOMS = POINT_DENOMS_FIRST + POINT_DENOMS_REST
POINT_TOTAL = 10**11


def merge_balances(balances):
    merged = {}
    for entry in balances:
        addr = entry["address"]
        dst = merged.setdefault(addr, {})
        for coin in entry["coins"]:
            amt = int(coin["amount"])
            if amt == 0:
                continue
            dst[coin["denom"]] = dst.get(coin["denom"], 0) + amt
    out = []
    supply = {}
    for addr in sorted(merged):
        coins = []
        for denom in sorted(merged[addr]):
            amt = merged[addr][denom]
            assert amt > 0, f"non-positive balance for {addr} {denom}: {amt}"
            coins.append({"denom": denom, "amount": str(amt)})
            supply[denom] = supply.get(denom, 0) + amt
        if coins:
            out.append({"address": addr, "coins": coins})
    return out, supply


def apply_balances(balances, additions):
    out = list(balances)
    for addr, denom, amount in additions:
        if amount > 0:
            out.append({"address": addr, "coins": [{"denom": denom, "amount": str(amount)}]})
    return merge_balances(out)


def sync_auth_base_accounts(app_state, exclude_addrs):
    auth = app_state["auth"]
    accounts = auth.get("accounts", [])
    seen = set()
    for acc in accounts:
        if acc.get("@type") == "/cosmos.auth.v1beta1.BaseAccount":
            seen.add(acc["address"])
    for entry in app_state["bank"]["balances"]:
        addr = entry["address"]
        if addr in seen or addr in exclude_addrs:
            continue
        accounts.append({
            "@type": "/cosmos.auth.v1beta1.BaseAccount",
            "address": addr,
            "pub_key": None,
            "account_number": "0",
            "sequence": "0",
        })
        seen.add(addr)
    auth["accounts"] = accounts


def write_json(path, data):
    path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


def cmd_balances(args):
    gpath = Path(args.genesis)
    doc = json.loads(gpath.read_text(encoding="utf-8"))
    assert len(args.validator_addr) == args.n, "validator count mismatch"
    assert args.n in (1, 4), "N must be 1 or 4"

    gov_uzl = TOTAL_UZL * 30 // 100
    multisig_uzl = TOTAL_UZL * 20 // 100
    faucet_uzl = TOTAL_UZL * 10 // 100
    bonded_uzl = SELF_STAKE_UZL * args.n
    reserve_uzl = TOTAL_UZL - bonded_uzl - gov_uzl - multisig_uzl - faucet_uzl

    assert bonded_uzl + reserve_uzl == VALIDATOR_BUDGET_UZL, "40% validator budget mismatch"
    assert reserve_uzl == (3 * SELF_STAKE_UZL if args.n == 1 else 0)
    if args.n == 1:
        assert args.reserve_addr, "reserve address required for N=1"
    assert gov_uzl + multisig_uzl + faucet_uzl == TOTAL_UZL - VALIDATOR_BUDGET_UZL

    additions = []
    for vaddr in args.validator_addr:
        additions.append((vaddr, UZL, SELF_STAKE_UZL))
    if reserve_uzl > 0:
        additions.append((args.reserve_addr, UZL, reserve_uzl))
    additions.extend([
        (args.gov_addr, UZL, gov_uzl),
        (args.multisig_addr, UZL, multisig_uzl),
        (args.faucet_addr, UZL, faucet_uzl),
    ])

    for denom in POINT_DENOMS_FIRST:
        inv_amt = POINT_TOTAL * 80 // 100
        gov_amt = POINT_TOTAL - inv_amt
        additions.append((args.inventory_addr, denom, inv_amt))
        additions.append((args.gov_addr, denom, gov_amt))
    for denom in POINT_DENOMS_REST:
        additions.append((args.gov_addr, denom, POINT_TOTAL))

    app_state = doc["app_state"]
    bank = app_state["bank"]
    balances, supply = apply_balances(bank["balances"], additions)
    bank["balances"] = balances
    bank["supply"] = [{"denom": d, "amount": str(supply[d])} for d in sorted(supply)]
    sync_auth_base_accounts(app_state, {args.gov_addr})

    bank["denom_metadata"] = [m for m in bank.get("denom_metadata", []) if m.get("base") != UZL]
    bank["denom_metadata"].append({
        "description": "ClearPoint native coin ZL (1 ZL = 10^6 uzl)",
        "denom_units": [
            {"denom": "uzl", "exponent": 0, "aliases": []},
        ],
        "base": "uzl",
        "display": "uzl",
        "name": "ClearPoint ZL",
        "symbol": "ZL",
        "uri": "",
        "uri_hash": "",
    })

    staking_params = app_state["staking"]["params"]
    staking_params["bond_denom"] = UZL
    staking_params["unbonding_time"] = "300s"
    staking_params["max_validators"] = 10
    # 本地 devnet 为隔离测试纯 BFT 网络容错已关闭 slashing 罚没与离线监禁，公开测试网或主网严禁关闭该安全机制
    slashing_params = app_state["slashing"]["params"]
    slashing_params["slash_fraction_double_sign"] = "0.000000000000000000"
    slashing_params["slash_fraction_downtime"] = "0.000000000000000000"
    slashing_params["min_signed_per_window"] = "0.000000000000000000"
    if isinstance(staking_params.get("key_rotation_fee"), dict):
        staking_params["key_rotation_fee"]["denom"] = UZL

    gov_params = app_state["gov"]["params"]
    gov_params["min_deposit"] = [{"denom": UZL, "amount": str(100 * 10**6)}]
    gov_params["expedited_min_deposit"] = [{"denom": UZL, "amount": str(500 * 10**6)}]
    gov_params["voting_period"] = "120s"
    gov_params["expedited_voting_period"] = "60s"
    gov_params["quorum"] = "0.334"
    gov_params["threshold"] = "0.5"
    gov_params["burn_vote_quorum"] = False
    gov_params["burn_proposal_deposit_prevote"] = False
    gov_params["burn_vote_veto"] = False
    gov_params["proposal_cancel_ratio"] = "0.000000000000000000"

    app_state["orderbook"] = {
        "params": {
            "order_place_fee_uzl": "1000",
            "max_new_orders_per_block": 2000,
            "allowed_base_denoms": list(ALL_POINT_DENOMS),
        },
        "markets": [
            {
                "market_id": "GAME_ZL", "base_denom": "ugame", "quote_denom": "uzl",
                "tick_size": "100", "min_order_qty": "1000", "max_order_qty": "10000000",
                "enabled": True,
            },
            {
                "market_id": "MILE_ZL", "base_denom": "umile", "quote_denom": "uzl",
                "tick_size": "100", "min_order_qty": "1000", "max_order_qty": "10000000",
                "enabled": True,
            },
            {
                "market_id": "MALL_ZL", "base_denom": "umall", "quote_denom": "uzl",
                "tick_size": "100", "min_order_qty": "1000", "max_order_qty": "10000000",
                "enabled": True,
            },
        ],
        "orders": [],
        "next_order_id": "1",
    }

    doc.setdefault("consensus", {}).setdefault("params", {}).setdefault("block", {})["max_gas"] = "100000000"
    assert supply.get(UZL) == TOTAL_UZL
    for d in ALL_POINT_DENOMS:
        assert supply.get(d) == POINT_TOTAL, f"{d} supply {supply.get(d)} != {POINT_TOTAL}"
    assert len(supply) == 11, f"unexpected extra denoms in supply: {sorted(supply)}"

    write_json(gpath, doc)
    print(f"[patch_genesis] wrote initial balances + 10 point denoms to {gpath}")
    print(f"[patch_genesis] N={args.n} self_stake_each={SELF_STAKE_UZL} reserve_uzl={reserve_uzl} gov_uzl={gov_uzl} multisig_uzl={multisig_uzl} faucet_uzl={faucet_uzl}")


def cmd_sync_supply(args):
    gpath = Path(args.genesis)
    doc = json.loads(gpath.read_text(encoding="utf-8"))
    bank = doc["app_state"]["bank"]
    balances, supply = merge_balances(bank["balances"])
    bank["balances"] = balances
    bank["supply"] = [{"denom": d, "amount": str(supply[d])} for d in sorted(supply)]

    assert supply.get(UZL) == TOTAL_UZL, f"uzl total {supply.get(UZL)} != {TOTAL_UZL}"
    for d in ALL_POINT_DENOMS:
        assert supply.get(d) == POINT_TOTAL, f"{d} total {supply.get(d)} != {POINT_TOTAL}"
    assert len(supply) == 11, f"unexpected denoms in supply: {sorted(supply)}"

    gentxs = doc["app_state"].get("genutil", {}).get("gen_txs", [])
    write_json(gpath, doc)
    print(f"[patch_genesis] synced supply in {gpath}: uzl={supply[UZL]}, 10 point denoms each={POINT_TOTAL}, gentxs={len(gentxs)}")


def set_toml_value(text, section, key, value_literal):
    lines = text.splitlines()
    start = 0
    end = len(lines)
    if section:
        sec_re = re.compile(r"^\s*\[" + re.escape(section) + r"\]\s*$")
        any_sec_re = re.compile(r"^\s*\[.*\]\s*$")
        for idx, line in enumerate(lines):
            if sec_re.match(line):
                start = idx + 1
                for j in range(start, len(lines)):
                    if any_sec_re.match(lines[j]):
                        end = j
                        break
                break
        else:
            raise RuntimeError(f"section [{section}] not found in TOML")
    else:
        for idx, line in enumerate(lines):
            if re.match(r"^\s*\[.*\]\s*$", line):
                end = idx
                break

    key_re = re.compile(r"^\s*" + re.escape(key) + r"\s*=")
    for i in range(start, end):
        if key_re.match(lines[i]):
            lines[i] = f"{key} = {value_literal}"
            return "\n".join(lines) + "\n"
    lines.insert(start, f"{key} = {value_literal}")
    return "\n".join(lines) + "\n"


def patch_toml(path, updates):
    p = Path(path)
    text = p.read_text(encoding="utf-8")
    for section, key, literal in updates:
        text = set_toml_value(text, section, key, literal)
    p.write_text(text, encoding="utf-8")


def cmd_toml(args):
    patch_toml(args.file, json.loads(args.updates))
    print(f"[patch_genesis] patched TOML {args.file}")


def cmd_node_config(args):
    home = Path(args.home)
    patch_toml(home / "config" / "config.toml", [
        ("", "moniker", json.dumps(args.moniker)),
        ("rpc", "laddr", json.dumps(f"tcp://127.0.0.1:{args.rpc_port}")),
        ("p2p", "laddr", json.dumps(f"tcp://0.0.0.0:{args.p2p_port}")),
        ("p2p", "addr_book_strict", "false"),
        # 4 local nodes all dial from 127.0.0.1; CometBFT otherwise rejects them as duplicate-IP conns
        ("p2p", "allow_duplicate_ip", "true"),
        ("p2p", "persistent_peers", json.dumps(args.peers)),
        ("consensus", "timeout_commit", json.dumps("2s")),
    ])
    p = home / "config" / "config.toml"
    import re as _re
    txt = p.read_text(encoding="utf-8")
    txt = _re.sub(r'(?m)^pprof_laddr\s*=\s*.*$', 'pprof_laddr = ""', txt, count=1)
    p.write_text(txt, encoding="utf-8")
    patch_toml(home / "config" / "app.toml", [
        ("", "minimum-gas-prices", json.dumps("0.005uzl")),
        ("api", "enable", "true"),
        ("api", "address", json.dumps(f"tcp://127.0.0.1:{args.api_port}")),
        ("grpc", "address", json.dumps(f"127.0.0.1:{args.grpc_port}")),
        ("grpc-web", "enable", "false"),
    ])
    patch_toml(home / "config" / "client.toml", [
        ("", "chain-id", json.dumps(args.chain_id)),
        ("", "keyring-backend", json.dumps("test")),
        ("", "node", json.dumps(f"tcp://127.0.0.1:{args.rpc_port}")),
    ])
    print(f"[patch_genesis] configured node TOML files in {home}")


def main():
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest="cmd", required=True)

    b = sub.add_parser("balances")
    b.add_argument("--genesis", required=True)
    b.add_argument("--n", type=int, required=True)
    b.add_argument("--gov-addr", required=True)
    b.add_argument("--validator-addr", action="append", default=[], required=True)
    b.add_argument("--reserve-addr", default="")
    b.add_argument("--multisig-addr", required=True)
    b.add_argument("--faucet-addr", required=True)
    b.add_argument("--inventory-addr", required=True)
    b.set_defaults(func=cmd_balances)

    s = sub.add_parser("sync-supply")
    s.add_argument("--genesis", required=True)
    s.set_defaults(func=cmd_sync_supply)

    t = sub.add_parser("toml")
    t.add_argument("--file", required=True)
    t.add_argument("--updates", required=True)
    t.set_defaults(func=cmd_toml)

    n = sub.add_parser("node-config")
    n.add_argument("--home", required=True)
    n.add_argument("--moniker", required=True)
    n.add_argument("--chain-id", required=True)
    n.add_argument("--p2p-port", type=int, required=True)
    n.add_argument("--rpc-port", type=int, required=True)
    n.add_argument("--grpc-port", type=int, required=True)
    n.add_argument("--api-port", type=int, required=True)
    n.add_argument("--peers", default="")
    n.set_defaults(func=cmd_node_config)

    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
