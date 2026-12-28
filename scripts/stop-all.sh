#!/usr/bin/env bash
# One-click stop for ClearPoint devnet stack:
#   1. Stop Java indexer/dashboard precisely (verified by command line)
#   2. Stop Docker PostgreSQL container (keeps named volume; NEVER uses down -v)
#   3. Stop 4 chain validator processes precisely by PID files
set -u
cd "$(dirname "$0")/.."

echo "============================================================"
echo " ClearPoint 一键停止（保留链数据与 PostgreSQL 数据卷）"
echo "============================================================"

echo "[1/3] 停止 Java 索引与看盘服务（精确匹配 clearpoint-indexer.jar 进程）..."
python scripts/indexer_proc.py stop

echo "[2/3] 停止 Docker PostgreSQL 容器（docker compose down，不带 -v，保留 postgres_data 卷）..."
if command -v docker >/dev/null 2>&1 && docker info --format '{{.ServerVersion}}' >/dev/null 2>&1; then
  if docker ps -a --format '{{.Names}}' | grep -qx 'clearpoint-indexer-postgres'; then
    (cd indexer && docker compose -f docker-compose.yml --env-file .env down)
  else
    echo "  PostgreSQL 容器不存在，无需停止。"
  fi
else
  echo "  Docker 未运行，跳过容器停止。"
fi

echo "[3/3] 按 PID 文件精准停止 4 个链节点进程..."
./scripts/stop-all-4nodes.sh

echo "============================================================"
python - <<'PY'
import json, subprocess, urllib.request

ps = "Get-CimInstance Win32_Process -Filter \"Name='clearpointd.exe'\" | Select-Object -ExpandProperty ProcessId"
out = subprocess.run(["powershell.exe", "-NoProfile", "-Command", ps], capture_output=True, text=True).stdout.strip()
cp_pids = [x.strip() for x in out.splitlines() if x.strip().isdigit()]

try:
    urllib.request.urlopen("http://127.0.0.1:18081/api/indexer/status", timeout=2)
    java_18081 = True
except Exception:
    java_18081 = False

pg = subprocess.run(["docker", "inspect", "-f", "{{.State.Status}}", "clearpoint-indexer-postgres"],
                    capture_output=True, text=True).stdout.strip()

print(f"核验结果：残留 clearpointd.exe 进程数 = {len(cp_pids)}；18081 端口仍可达 = {java_18081}；PG 容器状态 = {pg or '已移除(未运行)'}")
if cp_pids or java_18081 or pg == "running":
    raise SystemExit("WARN: 仍有组件未完全停止，请查看上方提示。")
print("OK：Java、PostgreSQL、链 4 节点均已停止。数据全部保留，可随时运行 ./scripts/start-all.sh 恢复。")
PY
