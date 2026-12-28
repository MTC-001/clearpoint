#!/usr/bin/env python3
"""Helper for precise per-node process management on Windows (no git dependency).

Only used by start-4nodes.sh / stop-node.sh / stop-all-4nodes.sh to spawn detached
processes and inspect real Windows PIDs/command lines. Never resets node data.
"""
import json
import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DEVNET = ROOT / "build" / "devnet"


def norm_node(arg: str) -> str:
    s = str(arg)
    if s.startswith("node"):
        s = s[4:]
    if s not in ("0", "1", "2", "3"):
        raise SystemExit(f"invalid node identifier: {arg} (expected 0..3 or node0..node3)")
    return f"node{s}"


def bin_path() -> Path:
    name = "clearpointd.exe" if os.name == "nt" else "clearpointd"
    p = DEVNET.parent / name
    if not p.exists():
        raise SystemExit(f"binary not found: {p}")
    return p


def list_clearpoint_processes():
    if os.name == "nt":
        out = subprocess.run([
            "powershell.exe", "-NoProfile", "-Command",
            "Get-CimInstance Win32_Process -Filter \"Name='clearpointd.exe'\" | "
            "Select-Object ProcessId,CommandLine | ConvertTo-Json -Compress",
        ], capture_output=True, text=True).stdout.strip()
        if not out:
            return []
        data = json.loads(out)
        if isinstance(data, dict):
            data = [data]
        return data
    out = subprocess.run(["ps", "-eo", "pid,args"], capture_output=True, text=True).stdout
    rows = []
    for line in out.splitlines()[1:]:
        parts = line.strip().split(None, 1)
        if len(parts) == 2 and "clearpointd" in parts[1] and "start" in parts[1]:
            rows.append({"ProcessId": int(parts[0]), "CommandLine": parts[1]})
    return rows


def find_proc(pid: int):
    for row in list_clearpoint_processes():
        if int(row["ProcessId"]) == int(pid):
            return row
    return None


def cmd_spawn(args):
    node = norm_node(args.node)
    idx = int(node[4:])
    home = (DEVNET / node).resolve()
    if not (home / "config" / "genesis.json").exists():
        raise SystemExit(f"genesis not found in existing home: {home} (refusing to run init)")
    if not (home / "config" / "priv_validator_key.json").exists():
        raise SystemExit(f"validator key missing in home: {home} (refusing to re-init)")

    existing_pid_file = DEVNET / f"{node}.pid"
    if existing_pid_file.exists():
        old_pid = int(existing_pid_file.read_text().strip())
        if find_proc(old_pid) is not None:
            print(old_pid)
            return

    log_path = home / "node.log"
    logf = open(log_path, "ab")
    creationflags = 0
    if os.name == "nt":
        creationflags = subprocess.DETACHED_PROCESS | subprocess.CREATE_NEW_PROCESS_GROUP
    proc = subprocess.Popen(
        [str(bin_path()), "start", "--home", str(home)],
        cwd=str(ROOT),
        stdin=subprocess.DEVNULL,
        stdout=logf,
        stderr=subprocess.STDOUT,
        creationflags=creationflags,
        close_fds=True,
    )
    logf.close()
    # Brief liveness check to catch immediate startup crashes
    import time
    time.sleep(2)
    if find_proc(proc.pid) is None:
        print(f"process {proc.pid} exited immediately; check {log_path}", file=sys.stderr)
        sys.exit(1)
    print(proc.pid)


def cmd_check_pid(args):
    pid = int(args.pid)
    node = norm_node(args.node)
    row = find_proc(pid)
    if row is None:
        sys.exit(1)
    cmdline = row.get("CommandLine") or ""
    if node not in cmdline:
        print(f"refusing to kill PID {pid}: cmdline does not reference {node}: {cmdline}", file=sys.stderr)
        sys.exit(2)
    sys.exit(0)


def cmd_list(args):
    rows = list_clearpoint_processes()
    print(f"clearpointd process count = {len(rows)}")
    for row in sorted(rows, key=lambda r: int(r["ProcessId"])):
        cmd = row.get("CommandLine") or ""
        home = ""
        parts = cmd.split()
        for i, tok in enumerate(parts):
            if tok == "--home" and i + 1 < len(parts):
                home = parts[i + 1]
        print(f"  PID={row['ProcessId']} home={home}")


def main():
    import argparse
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("spawn")
    s.add_argument("node")
    s.set_defaults(fn=cmd_spawn)
    c = sub.add_parser("check-pid")
    c.add_argument("pid")
    c.add_argument("node")
    c.set_defaults(fn=cmd_check_pid)
    l = sub.add_parser("list")
    l.set_defaults(fn=cmd_list)
    args = ap.parse_args()
    args.fn(args)


if __name__ == "__main__":
    main()
