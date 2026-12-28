#!/usr/bin/env bash
# One-click start for ClearPoint devnet stack:
#   4-validator chain -> Docker PostgreSQL -> Java indexer & dashboard (port 18081)
# Idempotent: already-running services are detected and reused, never duplicated or reset.
# Usage: ./scripts/start-all.sh [--build] [--reinit]
set -euo pipefail
cd "$(dirname "$0")/.."

DO_BUILD=0
DO_REINIT=0
for arg in "$@"; do
  case "$arg" in
    --build) DO_BUILD=1 ;;
    --reinit) DO_REINIT=1 ;;
    -h|--help)
      echo "usage: ./scripts/start-all.sh [--build] [--reinit]"
      echo "  --build   force Maven test+package rebuild of indexer jar (restarts Java service)"
      echo "  --reinit  re-run init-devnet.sh 4 from scratch (WARNING: resets build/devnet chain data to genesis)"
      exit 0 ;;
    *) echo "unknown option: $arg (use --help)" >&2; exit 1 ;;
  esac
done

echo "============================================================"
echo " ClearPoint 一键启动 (4 链节点 + Docker PG + Java 看盘/索引)"
echo "============================================================"

echo "[1/4] 检查 clearpointd 二进制与 4 节点配置，并启动链集群..."
BIN="build/clearpointd.exe"
[ -f "$BIN" ] || BIN="build/clearpointd"
if [ ! -f "$BIN" ]; then
  echo "clearpointd 二进制不存在，开始编译（CGO_ENABLED=0 go build -p 2）..."
  mkdir -p build
  OUT="build/clearpointd.exe"; [ "$(uname -s | cut -c1-5)" = "MINGW" ] || OUT="build/clearpointd"
  CGO_ENABLED=0 go build -p 2 -trimpath -o "$OUT" ./cmd/clearpointd
fi

if [ "$DO_REINIT" -eq 1 ] || [ ! -f build/devnet/node3/config/genesis.json ] || [ ! -f build/devnet/node0/config/genesis.json ]; then
  if [ "$DO_REINIT" -eq 1 ]; then
    echo "提示：指定了 --reinit，将重新生成 devnet 创世并清空 build/devnet 下旧链数据（重置回创世分配）。"
  else
    echo "提示：未检测到完整的 4 节点配置，首次运行 init-devnet.sh 4 初始化创世。"
  fi
  SKIP_BUILD=1 ./scripts/init-devnet.sh 4
else
  echo "检测到已有 4 节点目录与创世文件，保留原链数据继续启动（不重新 init、不清空数据）。"
fi

./scripts/start-4nodes.sh

python - <<'PY'
import json, sys, time, urllib.request
ports = [26657, 26659, 26661, 26663]
deadline = time.time() + 120
while time.time() < deadline:
    ok = True
    summary = []
    for p in ports:
        try:
            st = json.load(urllib.request.urlopen(f"http://127.0.0.1:{p}/status", timeout=3))["result"]["sync_info"]
            h = int(st["latest_block_height"])
            cu = bool(st["catching_up"])
            summary.append(f"{p}:{h}(cu={cu})")
            if cu or h <= 0:
                ok = False
        except Exception:
            ok = False
            summary.append(f"{p}:unreachable")
    print("  chain wait:", " ".join(summary), flush=True)
    if ok:
        break
    time.sleep(2)
else:
    raise SystemExit("ERROR: 4 chain RPC endpoints not all ready/caught_up within 120s; check build/devnet/node*/node.log")
PY

echo "[2/4] 检查 Docker 与 PostgreSQL 16 容器..."
python - <<'PY'
import os, secrets, subprocess, sys, time
from pathlib import Path

idx = Path("indexer")
env_file = idx / ".env"
if not env_file.exists():
    pw = "CpDev" + secrets.token_hex(10)
    env_file.write_text(f"POSTGRES_USER=clearpoint\nPOSTGRES_PASSWORD={pw}\nPOSTGRES_DB=clearpoint_indexer\n", encoding="utf-8")
    print("已自动生成本地 indexer/.env（随机本地密码，已被 .gitignore 排除，不会入库）。")

def docker_ok():
    r = subprocess.run(["docker", "info", "--format", "{{.ServerVersion}}"], capture_output=True, text=True, timeout=15)
    return r.returncode == 0 and bool(r.stdout.strip())

if not docker_ok():
    dd = Path(r"C:\Program Files\Docker\Docker\Docker Desktop.exe")
    if not dd.exists():
        raise SystemExit("Docker Desktop 未运行且未找到默认安装路径，请手动启动 Docker Desktop 后重试。")
    print("Docker Desktop 未运行，正在启动 Docker Desktop（最多等待 150 秒）...")
    subprocess.Popen([str(dd)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    deadline = time.time() + 150
    while time.time() < deadline and not docker_ok():
        time.sleep(3)
    if not docker_ok():
        raise SystemExit("Docker Desktop 启动超时，请手动确认 Docker Desktop 引擎已就绪。")
print("Docker 引擎就绪。")
PY

(
  cd indexer
  if ! docker image inspect postgres:16 >/dev/null 2>&1; then
    echo "本地缺少 postgres:16 镜像，尝试拉取..."
    if ! docker pull postgres:16; then
      echo "Docker Hub 直连失败，改用 DaoCloud 镜像代理拉取并打本地标签..."
      docker pull docker.m.daocloud.io/library/postgres:16
      docker tag docker.m.daocloud.io/library/postgres:16 postgres:16
    fi
  fi
  docker compose -f docker-compose.yml --env-file .env up -d
)

python - <<'PY'
import subprocess, time
deadline = time.time() + 90
while time.time() < deadline:
    r = subprocess.run(["docker", "inspect", "-f", "{{.State.Status}} {{.State.Health.Status}}", "clearpoint-indexer-postgres"],
                       capture_output=True, text=True)
    s = r.stdout.strip()
    print("  postgres container:", s, flush=True)
    if s == "running healthy":
        break
    time.sleep(2)
else:
    raise SystemExit("PostgreSQL container did not become healthy within 90s")
PY

echo "[3/4] 检查并启动 Java 索引与看盘服务（端口 18081）..."
if [ "$DO_BUILD" -eq 1 ] || [ ! -f indexer/target/clearpoint-indexer.jar ]; then
  if [ "$DO_BUILD" -eq 1 ]; then
    echo "指定了 --build，先精准停止旧 Java 服务以便覆盖 jar 包..."
    python scripts/indexer_proc.py stop
  else
    echo "indexer jar 不存在，先执行 Maven 测试与打包..."
  fi
  python - <<'PY'
import os, shutil, subprocess
from pathlib import Path

idx = Path("indexer").resolve()
env = os.environ.copy()
jh = env.get("JAVA_HOME", "")
if not (Path(jh) / "bin" / ("java.exe" if os.name == "nt" else "java")).exists():
    for cand in [r"E:\app\java\jdk21"]:
        if (Path(cand) / "bin" / "java.exe").exists():
            env["JAVA_HOME"] = cand
            break
    else:
        wj = shutil.which("java")
        if wj:
            env["JAVA_HOME"] = str(Path(wj).parent.parent)
env["MAVEN_OPTS"] = "-Xmx256m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC -Xss512k"

cands = [
    Path(r"C:\Users\86181\tools\apache-maven-3.9.16\bin\mvn.cmd"),
    idx / "mvnw.cmd",
    Path(shutil.which("mvn.cmd") or shutil.which("mvn") or ""),
]
mvn = next((c for c in cands if str(c) and c.exists()), None)
if mvn is None:
    raise SystemExit("Maven not found (checked local Maven 3.9.16, mvnw.cmd and PATH).")

cmd = ["cmd.exe", "/c", str(mvn)]
if (idx / "settings.xml").exists():
    cmd += ["-s", "settings.xml"]
cmd += ["-B", "package", "-DforkCount=0"]
print("running:", " ".join(cmd), flush=True)
r = subprocess.run(cmd, cwd=str(idx), env=env)
if r.returncode != 0:
    raise SystemExit(f"Maven package failed with exit code {r.returncode}")
PY
fi

python scripts/indexer_proc.py start

python - <<'PY'
import json, time, urllib.request
deadline = time.time() + 60
while time.time() < deadline:
    try:
        d = json.load(urllib.request.urlopen("http://127.0.0.1:18081/api/indexer/status", timeout=3))
        print(f"  java indexer ready: synced_height={d['synced_height']} chain_latest_height={d['chain_latest_height']} lag_blocks={d['lag_blocks']}")
        break
    except Exception:
        time.sleep(1.5)
else:
    raise SystemExit("ERROR: Java indexer HTTP API 18081 did not become ready in 60s; check indexer/target/indexer.log")
PY

echo "[4/4] 全部组件启动完成，当前状态汇总："
./scripts/status-all.sh

cat <<'EOF'

------------------------------------------------------------
 看盘网页地址： http://127.0.0.1:18081/
 一键停止全部： ./scripts/stop-all.sh
 （或双击根目录 stop-all.bat；数据卷与链数据均会保留）
------------------------------------------------------------
EOF
