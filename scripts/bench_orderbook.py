#!/usr/bin/env python3
"""ClearPoint M5 controlled orderbook throughput benchmark.

Uses local test keyring key NAMES only (never reads, prints or stores private keys
or mnemonics). Sends sync-broadcast txs via clearpointd CLI with --unordered so
concurrent txs from the same account do not race on account sequence numbers, and
confirms inclusion over CometBFT HTTP RPC /tx (lightweight GET, no process spawn).
"""
import argparse
import ctypes
import json
import math
import queue
import random
import statistics
import subprocess
import sys
import threading
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
BIN = str(ROOT / "build" / ("clearpointd.exe" if sys.platform.startswith("win") else "clearpointd"))
KEYRING_DIR = str(ROOT / "build" / "devnet" / "keyring")
DENOMS_10 = ["ugame", "umile", "umall"] + [f"uasset{i:02d}" for i in range(4, 11)]
RPC_PORTS = [26657, 26659, 26661, 26663]


def http_json(url, timeout=10):
    with urllib.request.urlopen(url, timeout=timeout) as r:
        return json.load(r)


def parse_iso(s):
    s = s.strip()
    if s.endswith("Z"):
        s = s[:-1] + "+00:00"
    if "." in s:
        head, tail = s.split(".", 1)
        frac, tz = tail[:6], tail[6:]
        tz_pos = tz.find("+")
        if tz_pos == -1:
            tz_part = "+00:00"
        else:
            tz_part = tz[tz_pos:]
        frac_part = tz[:tz_pos].rstrip("Z") if tz_pos != -1 else tz.rstrip("Z")
        digits = "".join(ch for ch in frac_part if ch.isdigit())[:6].ljust(6, "0")
        return datetime.fromisoformat(f"{head}.{digits}{tz_part}")
    return datetime.fromisoformat(s)


def commit_free_mb():
    class MEMORYSTATUSEX(ctypes.Structure):
        _fields_ = [
            ("dwLength", ctypes.c_ulong), ("dwMemoryLoad", ctypes.c_ulong),
            ("ullTotalPhys", ctypes.c_ulonglong), ("ullAvailPhys", ctypes.c_ulonglong),
            ("ullTotalPageFile", ctypes.c_ulonglong), ("ullAvailPageFile", ctypes.c_ulonglong),
            ("ullTotalVirtual", ctypes.c_ulonglong), ("ullAvailVirtual", ctypes.c_ulonglong),
            ("ullAvailExtendedVirtual", ctypes.c_ulonglong),
        ]
    st = MEMORYSTATUSEX()
    st.dwLength = ctypes.sizeof(MEMORYSTATUSEX)
    ctypes.windll.kernel32.GlobalMemoryStatusEx(ctypes.byref(st))
    return round(st.ullAvailPageFile / (1024 * 1024), 1)


def run_cli(args, timeout=30):
    p = subprocess.run([BIN] + args, capture_output=True, text=True, timeout=timeout)
    raw = p.stdout or ""
    idx = raw.find("{")
    if idx == -1:
        raise RuntimeError(f"no json in CLI stdout (rc={p.returncode}): {raw[:120]} {p.stderr[:200]}")
    return json.loads(raw[idx:])


def percentile(sorted_vals, p):
    if not sorted_vals:
        return 0.0
    pos = (len(sorted_vals) - 1) * (p / 100.0)
    lo = int(math.floor(pos))
    hi = int(math.ceil(pos))
    if lo == hi:
        return float(sorted_vals[lo])
    return float(sorted_vals[lo] + (sorted_vals[hi] - sorted_vals[lo]) * (pos - lo))


class Bench:
    def __init__(self, args):
        if args.threads < 1 or args.threads > 8:
            raise SystemExit("threads must be in 1..8 (safety cap 8)")
        self.args = args
        self.chain_id = args.chain_id
        self.rpc = f"http://127.0.0.1:{args.rpc_port}"
        self.lock = threading.Lock()
        self.sent_total = 0
        self.checktx_ok = 0
        self.checktx_fail = 0
        self.checktx_fail_codes = {}
        self.broadcast_wall = []
        self.latencies = []
        self.confirmed_code0 = 0
        self.deliver_fail = 0
        self.deliver_fail_codes = {}
        self.confirm_timeouts = 0
        self.om_from_tx = 0
        self.confirmed_hashes = set()
        self.confirmed_max_height = 0
        self.tx_heights = {}
        self.overload_events = []
        self.recent_outcomes = []
        self.current_rate = float(args.rate)
        self.next_slot = 0.0
        self.h_start = 0
        self.h_end = 0
        self.t_chain_start = None
        self.t_chain_end = None
        self.t_wall_start = 0.0
        self.t_wall_end = 0.0
        self.t_submit_start = 0.0
        self.t_submit_end = 0.0
        self.node_samples = {p: [] for p in RPC_PORTS}
        self.stop_monitor = threading.Event()
        self.confirmed_event_q = queue.Queue()
        self.pending = {}
        self.stop_poller = threading.Event()
        self.stop_submit = threading.Event()
        self.commit_samples = []
        self.acct_seq = {}
        self.acct_num = {}
        self.apphash_samples = []
        self.trades_count_before = None
        self.trades_count_after_indexer = None

    def status(self, port=None):
        url = (f"http://127.0.0.1:{port}" if port else self.rpc) + "/status"
        return http_json(url, timeout=8)["result"]["sync_info"]

    def latest_height(self, port=None):
        return int(self.status(port)["latest_block_height"])

    def block_time(self, h):
        d = http_json(f"{self.rpc}/block?height={h}", timeout=10)["result"]["block"]["header"]
        return parse_iso(d["time"])

    def tx_lookup(self, txhash):
        try:
            d = http_json(f"{self.rpc}/tx?hash=0x{txhash}", timeout=6)
            res = d.get("result") or {}
            h = int(res.get("height") or 0)
            if h <= 0:
                return None
            tr = res.get("tx_result") or {}
            return h, int(tr.get("code") or 0), tr.get("raw_log") or "", tr.get("events") or []
        except Exception:
            return None

    def wait_tx_confirm(self, txhash, timeout_s=40):
        t0 = time.time()
        deadline = t0 + timeout_s
        while time.time() < deadline and not self.stop_monitor.is_set():
            r = self.tx_lookup(txhash)
            if r is not None:
                h, code, raw_log, events = r
                return h, code, raw_log, events
            time.sleep(0.15)
        return None

    def record_confirm_once(self, txhash):
        with self.lock:
            t_submit = self.pending.get(txhash)
        if t_submit is None:
            return
        r = self.tx_lookup(txhash)
        now = time.time()
        with self.lock:
            if txhash not in self.pending:
                return
            if r is None:
                if now - t_submit > self.args.confirm_timeout:
                    self.confirm_timeouts += 1
                    self.pending.pop(txhash, None)
                    self.note_rate_pressure("confirm_timeout")
            else:
                self.pending.pop(txhash, None)
                h, code, raw_log, events = r
                if code == 0:
                    self.confirmed_code0 += 1
                    self.latencies.append(now - t_submit)
                    self.confirmed_hashes.add(txhash)
                    self.confirmed_max_height = max(self.confirmed_max_height, h)
                    om = sum(1 for ev in events if ev.get("type") == "order_matched")
                    self.om_from_tx += om
                    self.tx_heights[txhash] = h
                else:
                    self.deliver_fail += 1
                    key = f"code={code}:{raw_log[:80]}"
                    self.deliver_fail_codes[key] = self.deliver_fail_codes.get(key, 0) + 1
                    self.note_rate_pressure("deliver_fail")

    def poller_loop(self):
        i = 0
        while not self.stop_poller.is_set():
            with self.lock:
                keys = list(self.pending.keys())
            if not keys:
                time.sleep(0.1)
                continue
            batch = keys[i % len(keys): (i % len(keys)) + 35] or keys[:35]
            i += 35
            for txhash in batch:
                if self.stop_poller.is_set():
                    break
                self.record_confirm_once(txhash)
            time.sleep(0.04)

    def note_rate_pressure(self, reason):
        # Called under self.lock. Adaptive slowdown if recent submit/confirm pressure rises.
        if self.current_rate > 4.0 and len(self.overload_events) >= 0:
            # Only trigger cooldown if failures are sustained in recent outcomes window.
            recent = self.recent_outcomes[-30:]
            if len(recent) >= 20 and sum(1 for ok in recent if not ok) / len(recent) > 0.15:
                old = self.current_rate
                self.current_rate = max(4.0, round(self.current_rate * 0.7, 2))
                self.overload_events.append({
                    "wall_time": datetime.now(timezone.utc).isoformat(),
                    "reason": reason,
                    "rate_before": old,
                    "rate_after": self.current_rate,
                    "sample_fail_ratio": round(sum(1 for ok in recent if not ok) / len(recent), 3),
                })
                self.recent_outcomes.clear()

    def rate_acquire(self):
        with self.lock:
            now = time.monotonic()
            if self.next_slot < now:
                self.next_slot = now
            slot = self.next_slot
            self.next_slot += 1.0 / max(0.5, self.current_rate)
        wait = slot - time.monotonic()
        if wait > 0:
            time.sleep(wait)

    def key_address(self, name):
        p = subprocess.run([BIN, "keys", "show", name, "-a", "--keyring-backend", "test", "--keyring-dir", KEYRING_DIR],
                           capture_output=True, text=True, timeout=15)
        if p.returncode == 0 and p.stdout.strip():
            return p.stdout.strip()
        p2 = subprocess.run([BIN, "keys", "add", name, "--keyring-backend", "test", "--keyring-dir", KEYRING_DIR, "--output", "json"],
                            capture_output=True, text=True, timeout=15)
        d = json.loads(p2.stdout[p2.stdout.find("{"):])
        return d["address"]

    def account_balance(self, addr, denom):
        d = run_cli(["query", "bank", "balance", addr, denom, "--node", f"tcp://127.0.0.1:{self.args.rpc_port}", "--output", "json"])
        return int((d.get("balance") or {}).get("amount") or 0)

    def account_auth_info(self, addr):
        d = run_cli(["query", "auth", "account", addr, "--node", f"tcp://127.0.0.1:{self.args.rpc_port}", "--output", "json"])
        a = d.get("account") or {}
        v = a.get("value") if isinstance(a.get("value"), dict) else a
        return int(v.get("account_number", 0)), int(v.get("sequence", 0))

    def init_ordered_sequences(self, names):
        for n in names:
            addr = self.addr_map[n]
            an, seq = self.account_auth_info(addr)
            self.acct_num[addr] = an
            self.acct_seq[addr] = seq
        print(f"[ordered] initialized on-chain account_number/sequence for {len(names)} bench accounts")

    def place_one(self, name, side, price, qty):
        addr = self.addr_map[name]
        args = ["tx", "orderbook", "place-order", "--market", self.args.market, "--side", side,
                "--price", str(price), "--qty", str(qty), "--from", name,
                "--keyring-backend", "test", "--keyring-dir", KEYRING_DIR,
                "--chain-id", self.chain_id, "--node", f"tcp://127.0.0.1:{self.args.rpc_port}",
                "--fees", self.args.fees, "--gas", str(self.args.gas), "--yes", "--output", "json"]
        if self.args.unordered:
            args += ["--unordered", "--timeout-duration", self.args.timeout_duration]
        else:
            seq = self.acct_seq[addr]
            args += ["--offline", "--account-number", str(self.acct_num[addr]), "--sequence", str(seq)]
        t0 = time.time()
        try:
            d = run_cli(args, timeout=25)
        except Exception as ex:
            with self.lock:
                self.checktx_fail += 1
                self.recent_outcomes.append(False)
                self.checktx_fail_codes["client_exception"] = self.checktx_fail_codes.get("client_exception", 0) + 1
            return None
        t_ret = time.time()
        with self.lock:
            self.broadcast_wall.append(t_ret - t0)
            self.sent_total += 1
            code = int(d.get("code") or 0)
            txhash = d.get("txhash") or ""
            if code == 0 and txhash:
                self.checktx_ok += 1
                self.recent_outcomes.append(True)
                self.pending[txhash] = t0
                if not self.args.unordered:
                    self.acct_seq[addr] += 1
                item = txhash
            else:
                self.checktx_fail += 1
                self.recent_outcomes.append(False)
                raw_log = str(d.get('raw_log') or '')
                key = f"code={code}:{raw_log[:70]}"
                self.checktx_fail_codes[key] = self.checktx_fail_codes.get(key, 0) + 1
                item = None
                if not self.args.unordered and ("sequence" in raw_log or code == 32):
                    need_resync = True
                else:
                    need_resync = False
            self.note_rate_pressure("checktx_fail")
        if not self.args.unordered and 'need_resync' in locals() and need_resync:
            try:
                self.acct_seq[addr] = self.account_auth_info(addr)[1]
            except Exception:
                pass
        return item

    def prefund(self, names):
        faucet = "faucet"
        inventory = "platform-inventory"
        tasks = []
        for n in names:
            addr = self.addr_map[n]
            tasks.append((faucet, addr, f"{self.args.prefund_uzl}uzl", "uzl"))
            tasks.append((inventory, addr, f"{self.args.prefund_base}{self.args.base_denom}", self.args.base_denom))
        print(f"[prefund] sending {len(tasks)} funding transfers (uzl from faucet, {self.args.base_denom} from platform-inventory, strict ordered sequence)...")
        items = []
        senders = [faucet, inventory]
        sender_addr = {s: self.key_address(s) for s in senders}
        sender_an, sender_seq = {}, {}
        for s in senders:
            an, sq = self.account_auth_info(sender_addr[s])
            sender_an[s], sender_seq[s] = an, sq

        def send_group(src):
            group = [t for t in tasks if t[0] == src]
            out_items = []
            for _, dst, coin, _ in group:
                args = ["tx", "bank", "send", src, dst, coin, "--keyring-backend", "test",
                        "--keyring-dir", KEYRING_DIR, "--chain-id", self.chain_id,
                        "--node", f"tcp://127.0.0.1:{self.args.rpc_port}",
                        "--fees", "5000uzl", "--gas", "500000", "--yes",
                        "--offline", "--account-number", str(sender_an[src]),
                        "--sequence", str(sender_seq[src]), "--output", "json"]
                if self.args.unordered:
                    args = ["tx", "bank", "send", src, dst, coin, "--keyring-backend", "test",
                            "--keyring-dir", KEYRING_DIR, "--chain-id", self.chain_id,
                            "--node", f"tcp://127.0.0.1:{self.args.rpc_port}",
                            "--fees", "5000uzl", "--gas", "500000", "--yes",
                            "--unordered", "--timeout-duration", "60s", "--output", "json"]
                d = run_cli(args, 30)
                assert int(d.get("code") or 0) == 0, f"prefund CheckTx failed: {d}"
                sender_seq[src] += 1
                out_items.append((d["txhash"], time.time()))
            return out_items

        with ThreadPoolExecutor(max_workers=2) as ex:
            futs = [ex.submit(send_group, s) for s in senders]
            for f in futs:
                items.extend(f.result())
        with ThreadPoolExecutor(max_workers=6) as ex:
            results = list(ex.map(lambda it: self.wait_tx_confirm(it[0], timeout_s=40), items))
        for r in results:
            assert r is not None and r[1] == 0, f"prefund DeliverTx failed: {r[:3] if r else 'timeout'}"
        bal_table = {}
        for n in names:
            addr = self.addr_map[n]
            uzl = self.account_balance(addr, "uzl")
            base = self.account_balance(addr, self.args.base_denom)
            assert uzl >= self.args.prefund_uzl and base >= self.args.prefund_base, f"balance insufficient on {n}"
            bal_table[n] = {"address": addr, "uzl": uzl, self.args.base_denom: base}
        print(f"[prefund] all {len(tasks)} transfers confirmed code=0; each account now holds uzl>= {self.args.prefund_uzl} and {self.args.base_denom}>= {self.args.prefund_base}")
        return bal_table

    def monitor_loop(self):
        ports = RPC_PORTS
        i = 0
        while not self.stop_monitor.is_set():
            p = ports[i % len(ports)]
            try:
                self.node_samples[p].append((time.time(), self.latest_height(p)))
            except Exception:
                pass
            try:
                hs = []
                ok_h = True
                for rp in ports:
                    try:
                        hs.append(self.latest_height(rp))
                    except Exception:
                        ok_h = False
                if ok_h and hs:
                    hc = min(hs) - 2
                    ahs = []
                    for rp in ports:
                        r = http_json(f"http://127.0.0.1:{rp}/block_results?height={hc}", timeout=5)
                        ahs.append(str(r["result"].get("app_hash")))
                    self.apphash_samples.append({"height": hc, "all_equal": len(set(ahs)) == 1})
            except Exception:
                pass
            try:
                cm = commit_free_mb()
                self.commit_samples.append(cm)
                if cm < self.args.commit_min_free_mb and not self.stop_submit.is_set():
                    self.stop_submit.set()
                    self.overload_events.append({
                        "wall_time": datetime.now(timezone.utc).isoformat(),
                        "reason": "commit_headroom_below_floor_auto_stop_submit",
                        "avail_commit_mb": cm,
                        "floor_mb": self.args.commit_min_free_mb,
                    })
                    print(f"[SAFETY] avail commit memory {cm} MB < floor {self.args.commit_min_free_mb} MB; stopping new submissions!", flush=True)
            except Exception:
                pass
            i += 1
            time.sleep(1.5)

    def trades_db_count(self):
        out = subprocess.run(["docker", "exec", self.args.pg_container, "psql", "-U", "clearpoint", "-d", "clearpoint_indexer",
                              "-t", "-A", "-c", "SELECT count(*) FROM trades"], capture_output=True, text=True, timeout=15)
        return int(out.stdout.strip())

    def post_checks(self):
        samples_a = {str(p): self.latest_height(p) for p in RPC_PORTS}
        time.sleep(3.0)
        samples_b = {str(p): self.latest_height(p) for p in RPC_PORTS}
        invariants = {}
        for p in RPC_PORTS:
            d = run_cli(["query", "orderbook", "check-invariants", "--node", f"tcp://127.0.0.1:{p}", "--output", "json"])
            invariants[str(p)] = d
        supply_by_rpc = {}
        for p in RPC_PORTS:
            d = run_cli(["query", "bank", "total-supply", "--node", f"tcp://127.0.0.1:{p}", "--output", "json"])
            supply_by_rpc[str(p)] = {x["denom"]: int(x["amount"]) for x in d["supply"]}
        for p in RPC_PORTS:
            s = supply_by_rpc[str(p)]
            assert s.get("uzl") == 10**15, f"uzl supply wrong on {p}: {s.get('uzl')}"
            for dn in DENOMS_10:
                assert s.get(dn) == 10**11, f"{dn} supply wrong on {p}: {s.get(dn)}"
            assert invariants[str(p)].get("ok") is True, f"invariants failed on {p}: {invariants[str(p)]}"
        assert all(samples_b[str(p)] > samples_a[str(p)] for p in RPC_PORTS), "some node height did not advance in 3s"
        vd = run_cli(["query", "staking", "validators", "--node", f"tcp://127.0.0.1:{self.args.rpc_port}", "--output", "json"])
        vals = vd["validators"]
        assert len(vals) == 4 and all(v["status"] == "BOND_STATUS_BONDED" and not v.get("jailed", False) and v["tokens"] == "100000000000000" for v in vals), "validator set not fully bonded/jailed=false"
        return {
            "status_heights_t0": samples_a,
            "status_heights_t3s": samples_b,
            "check_invariants_all_4_ok": True,
            "total_supply_per_rpc": supply_by_rpc,
            "uzl_exact_1e15": True,
            "all_10_points_exact_1e11": True,
            "validators_4_all_bonded_not_jailed_1e14_tokens": True,
        }

    def wait_indexer_and_check_trades_delta(self):
        try:
            before = self.trades_count_before
            deadline = time.time() + 120
            last = None
            while time.time() < deadline:
                try:
                    last = http_json(f"{self.args.api_url}/api/indexer/status", timeout=5)
                    if int(last["lag_blocks"]) == 0 and int(last["synced_height"]) >= self.h_end:
                        break
                except Exception:
                    pass
                time.sleep(1.0)
            after = self.trades_db_count()
            return {
                "indexer_status": last,
                "trades_count_before_bench": before,
                "trades_count_after_catchup": after,
                "db_trades_delta": (after - before) if before is not None else None,
                "expected_new_order_matched_from_block_results": self._om_block_results,
                "indexer_trades_delta_matches_chain_om": (before is not None and after - before == self._om_block_results),
            }
        except Exception as ex:
            return {"indexer_check_error": str(ex)}

    def process_memory_snapshot(self):
        ps = ("Get-Process clearpointd -ErrorAction SilentlyContinue | "
              "Select-Object Id,@{N='WS_MB';E={[int]($_.WorkingSet64/1MB)}},@{N='Private_MB';E={[int]($_.PrivateMemorySize64/1MB)}} | "
              "ConvertTo-Json -Compress")
        out = subprocess.run(["powershell", "-NoProfile", "-Command", ps], capture_output=True, text=True).stdout.strip()
        return json.loads(out) if out else []


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--duration", type=float, default=75.0)
    ap.add_argument("--threads", type=int, default=6)
    ap.add_argument("--rate", type=float, default=25.0, help="target max submitted tx/s (rate limited)")
    ap.add_argument("--market", default="GAME_ZL")
    ap.add_argument("--base-denom", default="ugame")
    ap.add_argument("--tick", type=int, default=100)
    ap.add_argument("--min-qty", type=int, default=1000)
    ap.add_argument("--accounts", type=int, default=6)
    ap.add_argument("--prefund", action="store_true", default=True)
    ap.add_argument("--no-prefund", action="store_false", dest="prefund")
    ap.add_argument("--prefund-uzl", type=int, default=3000000000000, help="3e12 uzl per bench account")
    ap.add_argument("--prefund-base", type=int, default=5000000000, help="5e9 base denom per bench account")
    ap.add_argument("--fees", default="5000uzl")
    ap.add_argument("--gas", type=int, default=500000)
    ap.add_argument("--confirm-timeout", type=float, default=30.0)
    ap.add_argument("--rpc-port", type=int, default=26657)
    ap.add_argument("--chain-id", default="clearpoint-dev-1")
    ap.add_argument("--out", default="build/m5-bench-result.json")
    ap.add_argument("--timeout-duration", default="20s")
    ap.add_argument("--unordered", action="store_true", default=False,
                    help="legacy opt-in only; hardened chain disables unordered txs, so default is ordered sequence mode")
    ap.add_argument("--commit-min-free-mb", type=float, default=180.0)
    ap.add_argument("--api-url", default="http://127.0.0.1:18081")
    ap.add_argument("--pg-container", default="clearpoint-indexer-postgres")
    args = ap.parse_args()

    b = Bench(args)
    print(f"[preflight] chain={args.chain_id} market={args.market} duration={args.duration}s threads={args.threads} target_rate={args.rate}/s")
    h0 = b.latest_height()
    print(f"[preflight] node0 height={h0}, check-invariants={run_cli(['query', 'orderbook', 'check-invariants', '--node', b.rpc, '--output', 'json'])}")

    num_accounts = max(args.accounts, args.threads)
    names = [f"bench-u{i}" for i in range(num_accounts)]
    b.addr_map = {n: b.key_address(n) for n in names}
    print("[keys] bench accounts ready (names only, no private material read):", {n: b.addr_map[n] for n in names})
    mem_before = b.process_memory_snapshot()

    funding_balances = b.prefund(names) if args.prefund else {}
    b.init_ordered_sequences(names)
    try:
        b.trades_count_before = b.trades_db_count()
    except Exception as ex:
        print("note: could not read initial PG trades count:", ex)

    mon = threading.Thread(target=b.monitor_loop, daemon=True)
    mon.start()

    b.h_start = b.latest_height()
    b.t_chain_start = b.block_time(b.h_start)
    b.t_wall_start = time.time()
    b.t_submit_start = time.monotonic()
    submit_deadline = b.t_submit_start + args.duration
    print(f"[bench] starting at block height {b.h_start} (block time {b.t_chain_start.isoformat()})")

    pollers = [threading.Thread(target=b.poller_loop, daemon=True) for _ in range(6)]
    for t in pollers:
        t.start()

    def worker(idx):
        rnd = random.Random(1009 + idx * 7919)
        while time.monotonic() < submit_deadline and not b.stop_submit.is_set():
            b.rate_acquire()
            if time.monotonic() > submit_deadline or b.stop_submit.is_set():
                break
            side = "BUY" if rnd.random() < 0.5 else "SELL"
            mid = rnd.randint(95, 125) * args.tick
            if side == "BUY":
                price = mid + args.tick
            else:
                price = mid - args.tick
            qty = args.min_qty * rnd.choice([1, 1, 1, 2, 2, 3])
            name = names[idx % len(names)] if not args.unordered else names[(idx + rnd.randint(0, len(names) - 1)) % len(names)]
            b.place_one(name, side, price, qty)
            # confirmation handled by background HTTP poller threads via self.pending

    with ThreadPoolExecutor(max_workers=args.threads) as submit_pool:
        futs = [submit_pool.submit(worker, i) for i in range(args.threads)]
        for f in futs:
            f.result()
    b.t_submit_end = time.monotonic()
    submit_loop_s = b.t_submit_end - b.t_submit_start
    print(f"[bench] submit loop done in {submit_loop_s:.2f}s: sent={b.sent_total}, checktx_ok={b.checktx_ok}, checktx_fail={b.checktx_fail}; draining confirmations...")

    drain_deadline = time.time() + max(args.confirm_timeout + 10.0, 45.0)
    while time.time() < drain_deadline:
        with b.lock:
            left = len(b.pending)
        if left == 0:
            break
        time.sleep(0.3)
    b.stop_poller.set()
    for t in pollers:
        t.join(timeout=5)

    deadline_quiet = time.time() + 30
    while time.time() < deadline_quiet:
        h_now = b.latest_height()
        target = max(b.confirmed_max_height, b.h_start) + 1
        if h_now >= target:
            b.h_end = h_now
            break
        time.sleep(1.0)
    else:
        b.h_end = b.latest_height()

    b.t_chain_end = b.block_time(b.h_end)
    b.t_wall_end = time.time()
    b.stop_monitor.set()

    print(f"[bench] window: h_start={b.h_start} h_end={b.h_end} chain_window_s={(b.t_chain_end - b.t_chain_start).total_seconds():.3f}")

    print(f"[scan] fetching /block_results for {b.h_end - b.h_start} blocks to independently cross-check order_matched...")
    def fetch_om(h):
        d = http_json(f"{b.rpc}/block_results?height={h}", timeout=15)
        trs = (d.get("result") or {}).get("txs_results") or []
        total_om = 0
        for tr in trs:
            if int(tr.get("code") or 0) != 0:
                continue
            total_om += sum(1 for ev in (tr.get("events") or []) if ev.get("type") == "order_matched")
        return total_om, total_om

    with ThreadPoolExecutor(max_workers=6) as ex:
        om_pairs = list(ex.map(fetch_om, range(b.h_start + 1, b.h_end + 1)))
    om_block_results = sum(x[0] for x in om_pairs)

    b._om_block_results = om_block_results
    indexer_check = b.wait_indexer_and_check_trades_delta()
    post = b.post_checks()
    mem_after = b.process_memory_snapshot()
    lats = sorted(b.latencies)
    chain_win_s = (b.t_chain_end - b.t_chain_start).total_seconds()
    wall_win_s = b.t_wall_end - b.t_wall_start

    per_node_progress = {}
    for p, arr in b.node_samples.items():
        if arr:
            hs = [x[1] for x in arr]
            per_node_progress[str(p)] = {"samples": len(hs), "first_h": hs[0], "last_h": hs[-1], "min_h": min(hs), "max_h": max(hs)}

    result = {
        "config": {
            "duration_target_s": args.duration, "threads": args.threads, "target_rate_tx_per_s": args.rate,
            "market": args.market, "tick": args.tick, "min_qty": args.min_qty, "fees": args.fees, "gas": args.gas,
            "broadcast_mode": ("legacy sync --unordered" if args.unordered else "sync ordered (--offline account_number+sequence via CLI) + HTTP /tx polling"),
            "unordered_tx": bool(args.unordered),
            "timeout_duration": args.timeout_duration, "commit_min_free_mb_floor": args.commit_min_free_mb,
            "bench_account_names": names, "bench_accounts_count": num_accounts,
            "prefund_uzl_each": args.prefund_uzl, "prefund_base_each": args.prefund_base,
        },
        "window": {
            "h_start": b.h_start, "h_end": b.h_end, "height_span": b.h_end - b.h_start,
            "chain_t_start": b.t_chain_start.isoformat(), "chain_t_end": b.t_chain_end.isoformat(),
            "chain_window_s": round(chain_win_s, 3), "wall_window_s": round(wall_win_s, 3),
            "submit_loop_wall_s": round(submit_loop_s, 3),
        },
        "tx_metrics": {
            "sent_total": b.sent_total, "checktx_ok": b.checktx_ok, "checktx_fail": b.checktx_fail,
            "confirmed_code0": b.confirmed_code0, "deliver_fail": b.deliver_fail, "confirm_timeouts": b.confirm_timeouts,
            "checktx_fail_codes": b.checktx_fail_codes, "deliver_fail_codes": b.deliver_fail_codes,
            "unconfirmed_after_drain": b.checktx_ok - b.confirmed_code0 - b.deliver_fail,
        },
        "match_metrics": {
            "order_matched_via_tx_events": b.om_from_tx,
            "order_matched_via_block_results_window": om_block_results,
            "match_counts_consistent": b.om_from_tx == om_block_results,
        },
        "throughput": {
            "matched_tx_per_chain_s": round(b.om_from_tx / chain_win_s, 3) if chain_win_s else 0,
            "matched_tx_per_wall_s": round(b.om_from_tx / wall_win_s, 3) if wall_win_s else 0,
            "success_tx_per_chain_s": round(b.confirmed_code0 / chain_win_s, 3) if chain_win_s else 0,
            "success_tx_per_wall_s": round(b.confirmed_code0 / wall_win_s, 3) if wall_win_s else 0,
            "avg_block_time_s": round(chain_win_s / max(1, b.h_end - b.h_start), 3),
        },
        "confirm_latency_s": {
            "count": len(lats),
            "avg": round(statistics.fmean(lats), 4) if lats else 0,
            "p50": round(percentile(lats, 50), 4),
            "p95": round(percentile(lats, 95), 4),
            "min": round(lats[0], 4) if lats else 0,
            "max": round(lats[-1], 4) if lats else 0,
            "broadcast_cli_roundtrip_avg_s": round(statistics.fmean(b.broadcast_wall), 4) if b.broadcast_wall else 0,
        },
        "overload_events": b.overload_events,
        "apphash_consistency_during_run": {
            "samples": len(b.apphash_samples),
            "all_equal_all_samples": all(x["all_equal"] for x in b.apphash_samples) and len(b.apphash_samples) > 0,
            "heights_sampled": [x["height"] for x in b.apphash_samples[:5]] + (["..."] if len(b.apphash_samples) > 10 else []) + [x["height"] for x in b.apphash_samples[-5:]] if b.apphash_samples else [],
        },
        "commit_free_memory_mb_samples": {
            "count": len(b.commit_samples),
            "initial": b.commit_samples[0] if b.commit_samples else None,
            "min": min(b.commit_samples) if b.commit_samples else None,
            "median": statistics.median(b.commit_samples) if b.commit_samples else None,
            "final": b.commit_samples[-1] if b.commit_samples else None,
        },
        "node_progress_monitor": per_node_progress,
        "indexer_trades_verification": indexer_check,
        "post_checks": post,
        "funding_balances": funding_balances,
        "clearpointd_process_memory_mb": {"before": mem_before, "after": mem_after},
    }
    Path(args.out).parent.mkdir(parents=True, exist_ok=True)
    Path(args.out).write_text(json.dumps(result, indent=2, ensure_ascii=False), encoding="utf-8")
    print("=== BENCH SUMMARY ===")
    print(json.dumps({k: result[k] for k in ("window", "tx_metrics", "match_metrics", "throughput", "confirm_latency_s", "overload_events", "apphash_consistency_during_run")}, indent=2, ensure_ascii=False))
    print(f"Saved full result JSON to {args.out}")


if __name__ == "__main__":
    main()
