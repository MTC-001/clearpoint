#!/usr/bin/env python3
"""Precise process helper for the ClearPoint Java indexer (Windows).

Only ever matches processes named java.exe / javaw.exe whose CommandLine contains
`clearpoint-indexer.jar`. Never kills other Java processes and never relies on
MSYS `$!` wrapper PIDs.
"""
import json
import os
import shutil
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
IDX_DIR = ROOT / "indexer"
JAR = IDX_DIR / "target" / "clearpoint-indexer.jar"
PID_FILE = IDX_DIR / "target" / "indexer.pid"
LOG_FILE = IDX_DIR / "target" / "indexer.log"
ENV_FILE = IDX_DIR / ".env"
JAR_MARKER = "clearpoint-indexer.jar"
HEALTH_URL = "http://127.0.0.1:18081/api/indexer/status"

# Proven low-commit-memory flags on hosts with pagefile=0 / tight commit charge.
JVM_OPTS = [
    "-Xmx128m", "-Xms32m", "-XX:MaxMetaspaceSize=128m",
    "-XX:ReservedCodeCacheSize=48m", "-XX:+UseSerialGC", "-Xss512k",
]


def list_indexer_processes():
    if os.name != "nt":
        out = subprocess.run(["ps", "-eo", "pid,args"], capture_output=True, text=True).stdout
        rows = []
        for line in out.splitlines()[1:]:
            parts = line.strip().split(None, 1)
            if len(parts) == 2 and JAR_MARKER in parts[1]:
                rows.append({"ProcessId": int(parts[0]), "CommandLine": parts[1]})
        return rows

    ps = ("Get-CimInstance Win32_Process -Filter \"Name='java.exe' or Name='javaw.exe'\" | "
          "Select-Object ProcessId,CommandLine | ConvertTo-Json -Compress")
    out = subprocess.run(["powershell.exe", "-NoProfile", "-Command", ps], capture_output=True, text=True, timeout=20).stdout.strip()
    if not out:
        return []
    data = json.loads(out)
    if isinstance(data, dict):
        data = [data]
    return [r for r in data if JAR_MARKER in (r.get("CommandLine") or "")]


def read_dotenv():
    env = {}
    if ENV_FILE.exists():
        for line in ENV_FILE.read_text(encoding="utf-8").splitlines():
            s = line.strip()
            if not s or s.startswith("#") or "=" not in s:
                continue
            k, v = s.split("=", 1)
            env[k.strip()] = v.strip().strip('"').strip("'")
    return env


def resolve_java(env):
    java_home = env.get("JAVA_HOME") or os.environ.get("JAVA_HOME")
    candidates = []
    if java_home:
        candidates.append(Path(java_home) / "bin" / ("java.exe" if os.name == "nt" else "java"))
    candidates.append(Path(r"E:\app\java\jdk21\bin\java.exe"))
    which_java = shutil.which("java")
    if which_java:
        candidates.append(Path(which_java))
    for c in candidates:
        if c.exists():
            return c
    raise SystemExit("JDK 17+ java not found. Set JAVA_HOME in environment (not modified globally) or install JDK 21.")


def cmd_start(args):
    if not JAR.exists():
        raise SystemExit(f"jar not found: {JAR}. Build first with scripts/start-all.sh --build (or mvn package in indexer/).")
    running = list_indexer_processes()
    if running:
        pids = [int(r["ProcessId"]) for r in running]
        PID_FILE.write_text(str(pids[0]), encoding="utf-8")
        print(f"indexer already running (PID={pids[0]}), reusing existing process (no duplicate started)")
        return

    PID_FILE.parent.mkdir(parents=True, exist_ok=True)
    env = os.environ.copy()
    env.update(read_dotenv())
    java_exe = resolve_java(env)
    env["JAVA_HOME"] = str(java_exe.parent.parent)

    logf = open(LOG_FILE, "ab")
    flags = (subprocess.DETACHED_PROCESS | subprocess.CREATE_NEW_PROCESS_GROUP) if os.name == "nt" else 0
    p = subprocess.Popen(
        [str(java_exe)] + JVM_OPTS + ["-jar", str(JAR)],
        cwd=str(IDX_DIR), env=env, stdin=subprocess.DEVNULL, stdout=logf,
        stderr=subprocess.STDOUT, creationflags=flags, close_fds=True,
    )
    logf.close()
    PID_FILE.write_text(str(p.pid), encoding="utf-8")
    time.sleep(1.5)
    still = [int(r["ProcessId"]) for r in list_indexer_processes()]
    if p.pid not in still:
        print(f"indexer process {p.pid} exited during startup; inspect {LOG_FILE}", file=sys.stderr)
        sys.exit(1)
    print(f"started indexer -> PID={p.pid} (real Windows PID), port=18081, log={LOG_FILE}")


def cmd_stop(args):
    pids = {int(r["ProcessId"]) for r in list_indexer_processes()}
    # Also verify pid file matches an indexer process before including it.
    if PID_FILE.exists():
        try:
            fpid = int(PID_FILE.read_text().strip())
            for r in list_indexer_processes():
                if int(r["ProcessId"]) == fpid:
                    pids.add(fpid)
        except ValueError:
            pass

    for pid in sorted(pids):
        print(f"stopping indexer PID={pid} (verified command line contains {JAR_MARKER})")
        if os.name == "nt":
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(pid)], capture_output=True)
        else:
            subprocess.run(["kill", "-9", str(pid)], capture_output=True)

    deadline = time.time() + 15
    while time.time() < deadline:
        if not list_indexer_processes():
            break
        time.sleep(0.5)

    left = list_indexer_processes()
    if left:
        print(f"ERROR: indexer processes still alive: {[r['ProcessId'] for r in left]}", file=sys.stderr)
        sys.exit(1)
    if PID_FILE.exists():
        PID_FILE.unlink()
    print("OK: indexer stopped (0 matching java processes remaining)")


def cmd_status(args):
    procs = list_indexer_processes()
    info = None
    code = 0
    try:
        with urllib.request.urlopen(HEALTH_URL, timeout=3) as r:
            code = r.status
            info = json.load(r)
    except Exception:
        pass
    out = {
        "running": bool(procs),
        "pids": [int(r["ProcessId"]) for r in procs],
        "http_status": code,
        "info": info,
        "url": "http://127.0.0.1:18081/",
    }
    print(json.dumps(out, ensure_ascii=False))


def main():
    import argparse
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("start").set_defaults(fn=cmd_start)
    sub.add_parser("stop").set_defaults(fn=cmd_stop)
    sub.add_parser("status").set_defaults(fn=cmd_status)
    a = ap.parse_args()
    a.fn(a)


if __name__ == "__main__":
    main()
