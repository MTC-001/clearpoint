# ClearPoint 链外索引服务（M4）

独立于 Go 链的 Java 清结算与交易索引服务（Spring Boot 3.3.5，包名 `com.clearpoint.indexer`），从 CometBFT RPC 顺序拉取区块结果与原始交易，把 `x/orderbook` 事件实时投影到 PostgreSQL，并提供 REST 查询接口。本服务不修改链上任何代码或状态。

## 1. 前置要求

- JDK 17+（本次实测使用 JDK 21.0.10；`pom.xml` 中 `<java.version>17</java.version>`）。
- Maven 3.9+，或直接使用本目录自带的 Maven Wrapper（`mvnw` / `mvnw.cmd`，only-script 模式，首次运行自动下载 Maven 3.9.16）。
  - 若 Maven Central / Wrapper 分发包下载慢，仓库已附 `settings.xml`（阿里云公开镜像 `https://maven.aliyun.com/repository/public`），构建时加 `-s settings.xml`。
- Docker Desktop（运行 `postgres:16` 容器）。
- 4 个 ClearPoint 链节点正常出块（默认 RPC `http://127.0.0.1:26657`）。
- Python 3（仅运行独立交叉校验脚本 `../scripts/verify_indexer.py` 时需要，只用标准库）。

## 2. Docker PostgreSQL 启动与数据库配置

本地账号密码保存在 `indexer/.env`（已被 `.gitignore` 排除，严禁提交）：

```dotenv
POSTGRES_USER=clearpoint
POSTGRES_PASSWORD=<本地开发密码>
POSTGRES_DB=clearpoint_indexer
```

首次启动与检查（在 `indexer/` 目录下执行）：

```bash
docker compose -f docker-compose.yml --env-file .env up -d
docker ps --filter name=clearpoint-indexer-postgres
docker exec clearpoint-indexer-postgres pg_isready -U clearpoint -d clearpoint_indexer
```

- 容器名：`clearpoint-indexer-postgres`
- 端口映射：宿主机 `15432` → 容器 `5432`（避开本机 5432/5433）
- 数据卷：命名卷 `postgres_data`（容器重建数据不丢）
- 若本机无法直连 Docker Hub `registry-1.docker.io`，可先从镜像代理拉取再打本地标签，之后 `docker compose up -d` 直接使用本地 `postgres:16` 镜像：

```bash
docker pull docker.m.daocloud.io/library/postgres:16
docker tag docker.m.daocloud.io/library/postgres:16 postgres:16
```

数据库连接与同步参数见 `src/main/resources/application.yml`（均可通过环境变量覆盖）：

| 配置项 | 环境变量 | 默认值 |
| --- | --- | --- |
| 数据源 URL | `DB_URL` | `jdbc:postgresql://127.0.0.1:15432/clearpoint_indexer` |
| 数据源用户名 | `DB_USERNAME` / `POSTGRES_USER` | `clearpoint` |
| 数据源密码 | `DB_PASSWORD` / `POSTGRES_PASSWORD` | 读取 `.env` 注入的 `POSTGRES_PASSWORD` |
| CometBFT RPC | `INDEXER_RPC_URL` | `http://127.0.0.1:26657` |
| 首次起始高度 | `INDEXER_START_HEIGHT` | `1` |
| 轮询间隔（毫秒） | `INDEXER_POLL_INTERVAL_MS` | `400` |

表结构由 Flyway 启动时自动执行 `src/main/resources/db/migration/V1__init.sql` 创建（`indexer_checkpoint`、`trades`、`orders` 三张表）。

## 3. 打包、测试与启动

### 3.1 单元测试与打包

在 `indexer/` 目录下（将 `JAVA_HOME` 指向本机 JDK 17+ 的安装目录即可，仅影响当前 shell 会话）：

```bash
# Git Bash（本机独立 Maven 3.9.16 示例）
export JAVA_HOME=/e/app/java/jdk21
export MAVEN_OPTS="-Xmx256m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC"
/c/Users/86181/tools/apache-maven-3.9.16/bin/mvn.cmd -s settings.xml -B test
/c/Users/86181/tools/apache-maven-3.9.16/bin/mvn.cmd -s settings.xml -B package
```

或使用 Wrapper / 其他 Maven：

```bash
./mvnw -s settings.xml -B test package        # Git Bash
.\mvnw.cmd -s settings.xml -B test package    # Windows PowerShell / CMD
```

> 低内存参数说明：`pom.xml` 中 surefire 已配置 `-Xmx256m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC`。在本机分页文件为 0、提交内存紧张的 Windows 环境下，SerialGC 比默认 G1 占用更少的提交内存，可避免 JVM 申请 G1 辅助空间失败。

### 3.2 启动 Java 服务

打包产物为 `indexer/target/clearpoint-indexer.jar`，服务端口 `18081`。

Git Bash 启动（从 `.env` 读取账号密码导出为环境变量）：

```bash
cd indexer
set -a
source .env
set +a
export JAVA_HOME=/e/app/java/jdk21
nohup "$JAVA_HOME/bin/java" -Xmx192m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC \
  -jar target/clearpoint-indexer.jar > target/indexer.log 2>&1 &
echo $! > target/indexer.pid
```

PowerShell 启动：

```powershell
cd indexer
Get-Content .env | ForEach-Object {
  if ($_ -match '^([^#=]+)=(.*)$') { [Environment]::SetEnvironmentVariable($matches[1], $matches[2], 'Process') }
}
$env:JAVA_HOME = 'E:\app\java\jdk21'
& "$env:JAVA_HOME\bin\java.exe" -Xmx192m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC `
  -jar target\clearpoint-indexer.jar
```

确认同步状态（`lag_blocks` 为 0 或 1 表示已追平链头）：

```bash
curl -s http://127.0.0.1:18081/api/indexer/status
```

## 4. REST 接口示例

服务基础地址：`http://127.0.0.1:18081`。所有金额、价格、数量字段在 JSON 中均为整数或整数字符串（底层 `BigInteger` / PostgreSQL `NUMERIC(38,0)`，无浮点）。

- **实时看盘网页**：浏览器直接打开 `http://127.0.0.1:18081/`（`src/main/resources/static/index.html`，纯内联 CSS/JS、零外部 CDN，1.2 秒轮询盘口/成交/状态并提供账户查询）。截图验证（M5）console 0 报错。
- **市场列表接口**：`GET /api/markets` 返回 `{"chain_id":"...","count":...,"markets":[...]}`（数据库中已知市场列表）。

```bash
# 1. 索引同步状态
curl -s http://127.0.0.1:18081/api/indexer/status
# {"chain_id":"clearpoint-dev-1","synced_height":1250,"chain_latest_height":1250,"lag_blocks":0}

# 2. 某市场成交记录（按区块高度与事件位置倒序）
curl -s "http://127.0.0.1:18081/api/markets/GAME_ZL/trades?limit=50&offset=0"

# 3. 某市场本地聚合盘口（买价降序、卖价升序）
curl -s "http://127.0.0.1:18081/api/markets/ASSET04_ZL/orderbook?depth=20"
# {"bids":[{"price":"10000","total_qty":"1000"},{"price":"8000","total_qty":"1000"}],"asks":[]}

# 4. 某地址订单列表（market_id 可选；不传查全部市场）
curl -s "http://127.0.0.1:18081/api/accounts/<clear1...地址>/orders?market_id=GAME_ZL"
curl -s "http://127.0.0.1:18081/api/accounts/<clear1...地址>/orders"

# 5. 某地址作为买方或卖方参与的历史成交
curl -s "http://127.0.0.1:18081/api/accounts/<clear1...地址>/trades?limit=50"
```

## 5. 架构与幂等设计

1. **数据源与顺序同步**：`BlockSyncService`（`SmartLifecycle` 单守护线程）轮询 `/status` 获取链最新高度，从数据库 `indexer_checkpoint.last_height + 1` 开始逐块拉取 `/block_results?height=H` 与 `/block?height=H`，追平后按 `poll-interval-ms` 轮询新块。首次运行无 checkpoint 时用 `start-height - 1` 初始化。
2. **编码与交易哈希实测口径**：CometBFT v0.40 的 `/block_results` 中 `events[].attributes[].key/value` 为**明文字符串**（非 base64，已按第 493 块实测并写入单测 fixture）。`tx_hash` 由 `/block` 返回的 `data.txs[txIndex]`（base64 解码后的原始交易字节）计算 `SHA-256` 并转大写 HEX。`event_index` 记录事件在该笔交易 `events` 数组中的**原始下标**（即使数组中夹杂其他类型事件也不重新编号）。
3. **失败交易过滤**：仅处理 `txs_results[i].code == 0` 的交易；失败的 `MsgPlaceOrder`（如 tick 不合法）不会写入成交，也不会错误生成订单状态。
4. **买卖方向严格推导**：依据事件属性 `taker_side` 推导：
   - `taker_side=BUY`：`buyer_owner = taker_owner`，`seller_owner = maker_owner`
   - `taker_side=SELL`：`buyer_owner = maker_owner`，`seller_owner = taker_owner`
   - 缺少 `taker_side` 或取值非法时直接抛异常，整个区块事务回滚，`checkpoint` 不前进。
5. **单块事务铁律**：拉块 HTTP 请求在数据库事务之外完成；每个高度的 `trades` 插入、`orders` 投影更新与 `indexer_checkpoint.last_height=H` 更新全部包在同一个 `TransactionTemplate.execute(...)` 编程式事务内（避免同类内部自调用 `@Transactional` 导致 Spring AOP 代理失效）。任何异常整体回滚，checkpoint 不前进。
6. **双重防重**：`trades` 上有数据库唯一约束 `UNIQUE (chain_id, tx_hash, event_index)`，插入语句同时带 `ON CONFLICT (chain_id, tx_hash, event_index) DO NOTHING`。`trades` 表只增不改。
7. **订单状态投影位置门控**：`orders` 不存 `filled_qty` 冗余字段，只保存唯一数量真源 `rem_qty`（已成交量 = `original_qty - rem_qty`）。每次更新必须满足当前事件位置 `P=(block_height, tx_index, event_index)` **严格大于**已存游标 `(last_height, last_tx_index, last_event_index)`（SQL 层 `WHERE (last_height, last_tx_index, last_event_index) < (:h, :ti, :ei)` 条件更新）：
   - `order_placed`：写入 `limit_price`、`original_qty`、`rem_qty=resting_qty`，状态 `OPEN`；
   - `order_matched`：maker 订单 `rem_qty = rem_qty - fill_qty`（下限 0），余量 > 0 置 `PARTIALLY_FILLED`，余量 = 0 置 `FILLED`（`rem_qty` 保持 0）；
   - `order_canceled`：置 `rem_qty = 0`、`status = CANCELLED`。
   - 旧事件重放时位置条件不满足，0 行更新，不会重复扣减或回退状态。
8. **盘口聚合查询**：`GET /api/markets/{marketId}/orderbook` 直接从 `orders` 表筛选 `rem_qty > 0 AND status IN ('OPEN','PARTIALLY_FILLED')` 的订单按 `limit_price` 分组求和（SQL `SUM`），买价 `DESC`、卖价 `ASC` 排列。

## 6. 独立交叉校验脚本

`../scripts/verify_indexer.py` 只依赖 Python 标准库，直接读取 CometBFT RPC、`docker exec ... psql` 与 `clearpointd` CLI，不调用任何 Java 代码：

```bash
python scripts/verify_indexer.py full-check
python scripts/verify_indexer.py compare-orderbook ASSET04_ZL
python scripts/verify_indexer.py snapshot build/snap-before.json
# 手动回退 checkpoint 40 块后等待追平：
docker exec clearpoint-indexer-postgres psql -U clearpoint -d clearpoint_indexer \
  -c "UPDATE indexer_checkpoint SET last_height = last_height - 40"
python scripts/verify_indexer.py snapshot build/snap-after.json
python scripts/verify_indexer.py diff-snapshots build/snap-before.json build/snap-after.json
```

## 7. 停止与清理

- 停止 Java 服务（保留 PostgreSQL 与链节点继续运行）：

```bash
# Git Bash（PID 以 target/indexer.pid 实际内容为准）
taskkill //F //PID $(cat indexer/target/indexer.pid)
```

- 停止 PostgreSQL 容器（保留数据卷与表数据）：

```bash
docker compose -f indexer/docker-compose.yml down
# 或：docker stop clearpoint-indexer-postgres
```

- 彻底清理 PostgreSQL 数据卷（危险操作，会删除所有索引数据，下次启动从 `start-height` 重新全量同步）：

```bash
docker compose -f indexer/docker-compose.yml down -v
```

- 停止链 4 节点：`./scripts/stop-all-4nodes.sh`（从项目根目录执行）。
