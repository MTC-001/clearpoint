#!/usr/bin/env python3
"""Independent cross-verification for ClearPoint M4 indexer.

Pure Python stdlib + docker exec psql + CometBFT HTTP RPC + clearpointd CLI.
Never imports or invokes Java indexer code.
"""
import argparse
import base64
import hashlib
import json
import subprocess
import sys
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ANCHOR_TX = "36A197448EA09F2C19E3FAA60B200B7A6D7D4379CE2FCAD406D09934239D9689"


class Verifier:
    def __init__(self, args):
        self.rpc = args.rpc.rstrip("/")
        self.api = args.api.rstrip("/")
        self.container = args.psql_container
        self.db_user = args.db_user
        self.db_name = args.db_name
        self.chain_id = args.chain_id
        self.bin = str(ROOT / "build" / ("clearpointd.exe" if sys.platform.startswith("win") else "clearpointd"))

    def http_json(self, url, timeout=15):
        with urllib.request.urlopen(url, timeout=timeout) as r:
            return json.load(r)

    def rpc_result(self, path):
        return self.http_json(f"{self.rpc}{path}", timeout=20)["result"]

    def api_get(self, path):
        return self.http_json(f"{self.api}{path}", timeout=10)

    def psql(self, sql):
        cp = subprocess.run([
            "docker", "exec", self.container, "psql", "-U", self.db_user, "-d", self.db_name,
            "-v", "ON_ERROR_STOP=1", "-t", "-A", "-F", "\t", "-c", sql,
        ], capture_output=True, text=True, timeout=30)
        if cp.returncode != 0:
            raise RuntimeError(f"psql failed: {cp.stderr}")
        return [line.split("\t") for line in cp.stdout.splitlines() if line != ""]

    def checkpoint_height(self):
        rows = self.psql(f"SELECT last_height FROM indexer_checkpoint WHERE chain_id = '{self.chain_id}'")
        return int(rows[0][0]) if rows else 0

    def trades_count(self):
        rows = self.psql(f"SELECT COUNT(*) FROM trades WHERE chain_id = '{self.chain_id}'")
        return int(rows[0][0])

    def chain_latest_height(self):
        return int(self.rpc_result("/status")["sync_info"]["latest_block_height"])

    def wait_lag_zero(self, timeout_s=120):
        t0 = time.time()
        last = None
        while time.time() - t0 < timeout_s:
            try:
                s = self.api_get("/api/indexer/status")
                last = s
                if int(s["lag_blocks"]) == 0 and int(s["synced_height"]) >= int(s["chain_latest_height"]) - 1:
                    return s
            except Exception:
                pass
            time.sleep(2)
        raise TimeoutError(f"lag did not reach 0 in time, last status={last}")

    def order_matches_in_block(self, height):
        br = self.rpc_result(f"/block_results?height={height}")
        txs_results = br.get("txs_results") or []
        if not txs_results:
            return height, []
        # Find tx indices containing order_matched events on successful txs
        cand_ti = set()
        for ti, tr in enumerate(txs_results):
            if int(tr.get("code", 0)) != 0:
                continue
            for ev in tr.get("events") or []:
                if ev.get("type") == "order_matched":
                    cand_ti.add(ti)
                    break
        if not cand_ti:
            return height, []
        # Fetch raw txs from /block to compute exact SHA-256 tx_hash
        blk = self.rpc_result(f"/block?height={height}")
        txs = blk["block"]["data"].get("txs") or []
        tx_hashes = []
        for tb64 in txs:
            raw = base64.b64decode(tb64)
            tx_hashes.append(hashlib.sha256(raw).hexdigest().upper())
        keys = []
        for ti, tr in enumerate(txs_results):
            if ti not in cand_ti:
                continue
            for ei, ev in enumerate(tr.get("events") or []):
                if ev.get("type") == "order_matched":
                    keys.append((tx_hashes[ti], ti, ei, int(tr.get("code", 0))))
        return height, keys

    def cmd_full_check(self, _):
        st = self.wait_lag_zero()
        h_end = self.checkpoint_height()
        chain_h_now = self.chain_latest_height()
        print(f"DB checkpoint last_height={h_end}, current chain height={chain_h_now}, status API={st}", flush=True)

        t0 = time.time()
        all_keys = set()
        failed_tx_keys = set()
        heights = list(range(1, h_end + 1))
        # Parallel read-only HTTP fetch, deterministic set aggregation afterwards
        with ThreadPoolExecutor(max_workers=8) as ex:
            for h, keys in ex.map(self.order_matches_in_block, heights):
                for txh, ti, ei, code in keys:
                    if code == 0:
                        all_keys.add((txh, ei))
                    else:
                        failed_tx_keys.add((txh, ei))
        elapsed = round(time.time() - t0, 2)
        db_rows = self.psql(f"SELECT tx_hash, event_index FROM trades WHERE chain_id = '{self.chain_id}'")
        db_keys = {(r[0], int(r[1])) for r in db_rows}
        db_count = self.trades_count()
        print(f"Scanned chain heights 1..{h_end} in {elapsed}s: chain order_matched unique keys={len(all_keys)}, failed-tx order_matched={len(failed_tx_keys)}")
        print(f"DB trades row count={db_count}, distinct (tx_hash,event_index)={len(db_keys)}")
        only_chain = all_keys - db_keys
        only_db = db_keys - all_keys
        print(f"set diff: only_in_chain={len(only_chain)}, only_in_db={len(only_db)}")
        if only_chain or only_db:
            print("sample only_chain:", list(only_chain)[:3], "sample only_db:", list(only_db)[:3])
        assert not failed_tx_keys, f"unexpected order_matched events in failed txs: {len(failed_tx_keys)}"
        assert len(db_keys) == db_count, "duplicate trade rows exist in DB"
        assert all_keys == db_keys and len(all_keys) == db_count

        anchor_rows = self.psql(
            "SELECT tx_hash, block_height, market_id, exec_price, fill_qty, maker_order_id, taker_order_id, "
            "buyer_owner, seller_owner, event_index, tx_index FROM trades "
            f"WHERE tx_hash = '{ANCHOR_TX}'"
        )
        print("SQL G1 anchor query result (tx_hash, block_height, market_id, exec_price, fill_qty, maker_order_id, taker_order_id, buyer_owner, seller_owner, event_index, tx_index):")
        for r in anchor_rows:
            print("\t".join(r))
        assert len(anchor_rows) == 1, f"expected exactly 1 anchor row, got {len(anchor_rows)}"
        r = anchor_rows[0]
        assert int(r[3]) == 10000 and int(r[4]) == 1500 and int(r[5]) == 6 and int(r[6]) == 7, r
        assert int(r[1]) == 493 and int(r[9]) == 24, r
        print("PASS full-check: chain order_matched count == DB trades count == distinct keys, and G1 anchor exact (exec_price=10000, fill_qty=1500, maker_order_id=6, taker_order_id=7)")

    def cmd_compare_orderbook(self, args):
        self.wait_lag_zero()
        m = args.market
        cp = subprocess.run([self.bin, "query", "orderbook", "orderbook", m, "--output", "json", "--node", "tcp://127.0.0.1:26657"], capture_output=True, text=True, timeout=30)
        if cp.returncode != 0:
            raise RuntimeError(cp.stderr)
        chain_ob = json.loads(cp.stdout[cp.stdout.find("{"):])
        api_ob = self.api_get(f"/api/markets/{m}/orderbook?depth=500")
        c_bids = [(int(x["price"]), int(x["total_qty"])) for x in (chain_ob.get("bids") or [])]
        c_asks = [(int(x["price"]), int(x["total_qty"])) for x in (chain_ob.get("asks") or [])]
        a_bids = [(int(x["price"]), int(x["total_qty"])) for x in (api_ob.get("bids") or [])]
        a_asks = [(int(x["price"]), int(x["total_qty"])) for x in (api_ob.get("asks") or [])]
        print(f"Chain CLI orderbook ({m}): {json.dumps(chain_ob)}")
        print(f"Java API orderbook   ({m}): {json.dumps(api_ob)}")
        print(f"Parsed bids chain={c_bids} java={a_bids}")
        print(f"Parsed asks chain={c_asks} java={a_asks}")
        assert c_bids == a_bids and c_asks == a_asks, "orderbook levels mismatch between Java API and chain CLI"
        print(f"PASS compare-orderbook: {m} bids and asks levels match chain CLI 1:1")

    def cmd_snapshot(self, args):
        out_path = Path(args.out)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        rows = self.psql(
            "SELECT chain_id, market_id, order_id, owner, side, limit_price, original_qty, rem_qty, status, "
            "last_height, last_tx_index, last_event_index FROM orders "
            f"WHERE chain_id = '{self.chain_id}' ORDER BY chain_id, market_id, order_id"
        )
        doc = {
            "rows": rows,
            "trades_count": self.trades_count(),
            "last_height": self.checkpoint_height(),
            "chain_height": self.chain_latest_height(),
        }
        out_path.write_text(json.dumps(doc, indent=2), encoding="utf-8")
        print(f"Snapshot saved to {out_path}: orders_rows={len(rows)}, trades_count={doc['trades_count']}, last_height={doc['last_height']}, chain_height={doc['chain_height']}")

    def cmd_diff_snapshots(self, args):
        a = json.loads(Path(args.before).read_text(encoding="utf-8"))
        b = json.loads(Path(args.after).read_text(encoding="utf-8"))
        ra, rb = a["rows"], b["rows"]
        diffs = []
        if len(ra) != len(rb):
            diffs.append(f"row_count {len(ra)} != {len(rb)}")
        else:
            for i, (x, y) in enumerate(zip(ra, rb)):
                if x != y:
                    diffs.append((i, x, y))
        print(f"orders rows: before={len(ra)} after={len(rb)}; field diff count = {len(diffs)}")
        if diffs[:5]:
            print("sample diffs:", diffs[:5])
        print(f"trades_count: before={a['trades_count']} after={b['trades_count']} (diff={b['trades_count']-a['trades_count']})")
        assert not diffs, f"orders snapshot differs after replay: {len(diffs)} diffs"
        assert a["trades_count"] == b["trades_count"], "trades count changed during replay!"
        print("PASS replay-idempotency: orders snapshot 100% field-identical (diff=0) and trades row count unchanged")

    def cmd_verify_window(self, args):
        win = json.loads(Path(args.window).read_text(encoding="utf-8"))
        before = json.loads(Path(args.before).read_text(encoding="utf-8"))
        self.wait_lag_zero()
        h0 = int(before["last_height"])
        h1 = self.checkpoint_height()
        max_tx_h = max(int(h) for h in win["tx_heights"])
        print(f"Downtime catch-up window: before checkpoint last_height={h0}, now DB last_height={h1}, max new tx height={max_tx_h}")
        assert h1 >= max_tx_h, f"indexer checkpoint {h1} has not covered max new tx height {max_tx_h}"

        keys = set()
        heights = list(range(h0 + 1, h1 + 1))
        with ThreadPoolExecutor(max_workers=8) as ex:
            for _, klist in ex.map(self.order_matches_in_block, heights):
                for txh, ti, ei, code in klist:
                    if code == 0:
                        keys.add((txh, ei))
        n_before = int(before["trades_count"])
        n_after = self.trades_count()
        print(f"Chain order_matched events in new window ({h0+1}..{h1}) = {len(keys)}; DB trades rows before={n_before} after={n_after} delta={n_after-n_before}")
        assert n_after - n_before == len(keys), "trades table total delta != new chain matches count (loss or duplication!)"

        new_tx_hashes = sorted(set(win["txhashes"]))
        # Verify distinct trade-producing tx hashes from recorded downtime txs appear in DB
        rows = self.psql(f"SELECT tx_hash, COUNT(*) FROM trades WHERE chain_id = '{self.chain_id}' AND tx_hash IN ({','.join(repr(h) for h in new_tx_hashes)}) GROUP BY tx_hash")
        db_matched_txs = {r[0]: int(r[1]) for r in rows}
        expected_matched_txs = {txh for (txh, ei) in keys if txh in set(new_tx_hashes)}
        assert set(db_matched_txs.keys()) == expected_matched_txs, f"recorded downtime trade tx hashes missing in DB: {expected_matched_txs - set(db_matched_txs)}"
        print(f"Recorded downtime tx hashes count={len(new_tx_hashes)}, of which trade-producing={len(expected_matched_txs)} all present in DB; 0 duplicate groups overall")
        # Also verify duplicate constraint not violated globally
        dups = self.psql(f"SELECT COUNT(*) FROM (SELECT chain_id, tx_hash, event_index FROM trades GROUP BY 1,2,3 HAVING COUNT(*) > 1) t")
        assert int(dups[0][0]) == 0
        print("PASS verify-window: 0 lost, 0 duplicate trades after Java service catch-up")

    def run(self, args):
        if args.cmd == "full-check":
            self.cmd_full_check(args)
        elif args.cmd == "compare-orderbook":
            self.cmd_compare_orderbook(args)
        elif args.cmd == "snapshot":
            self.cmd_snapshot(args)
        elif args.cmd == "diff-snapshots":
            self.cmd_diff_snapshots(args)
        elif args.cmd == "verify-window":
            self.cmd_verify_window(args)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rpc", default="http://127.0.0.1:26657")
    ap.add_argument("--api", default="http://127.0.0.1:18081")
    ap.add_argument("--psql-container", default="clearpoint-indexer-postgres")
    ap.add_argument("--db-user", default="clearpoint")
    ap.add_argument("--db-name", default="clearpoint_indexer")
    ap.add_argument("--chain-id", default="clearpoint-dev-1")
    sub = ap.add_subparsers(dest="cmd", required=True)

    sub.add_parser("full-check")
    p = sub.add_parser("compare-orderbook")
    p.add_argument("market")
    p = sub.add_parser("snapshot")
    p.add_argument("out")
    p = sub.add_parser("diff-snapshots")
    p.add_argument("before")
    p.add_argument("after")
    p = sub.add_parser("verify-window")
    p.add_argument("window")
    p.add_argument("before")

    args = ap.parse_args()
    Verifier(args).run(args)


if __name__ == "__main__":
    main()
