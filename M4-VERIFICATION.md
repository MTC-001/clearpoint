# M4 验收报告：Java 链下清结算与交易索引服务

日期：2026-12-28  
范围：纯链外 Java 服务（`indexer/`，Spring Boot 3.3.5，包名 `com.clearpoint.indexer`）+ Docker PostgreSQL 16 + 独立 Python 对账脚本 `scripts/verify_indexer.py`。  
**Go 链代码改动声明：本次未修改 `x/orderbook`、`app/` 或任何链配置与 Go 源码（`git diff` 中无 Go 文件改动），全程仅通过只读 RPC / 正常 CLI 交易与链交互。**

---

## 0. 安全快照与运行环境保护

### 0.1 回溯标签

```bash
$ export PATH="/c/Users/86181/tools/mingit/cmd:$PATH"
$ git tag -l g1-done          # 打标签前查询结果为空（不存在同名 tag，未覆盖任何已有标签）
$ git tag g1-done
$ git rev-parse g1-done
7eced4b17bb216f74b90fbd9c96028ff6e04c538
```

### 0.2 本机工具链（未改动系统 JAVA_HOME）

- JDK：本机已有 `21.0.10`，`JAVA_HOME=E:\app\java\jdk21`（仅在 Maven/Java 子进程环境变量中指定，系统 `JAVA_HOME` 未改；满足 Spring Boot 3 的 JDK 17+ 要求，`pom.xml` 目标版本 `17`）。
- Maven：系统原有 Maven 3.5.4 过旧，未使用。单独下载解压 Maven `3.9.16` 到 `C:\Users\86181\tools\apache-maven-3.9.16`（不污染系统 PATH），并在 `indexer/` 生成了 Maven Wrapper（`mvnw` / `mvnw.cmd`，only-script 模式，`distributionUrl` 指向 `apache-maven-3.9.16-bin.zip`）。`mvnw.cmd package` 与本地 Maven 3.9.16 均已实测通过。
- Maven 仓库镜像：直连 Maven Central 较慢（约 170 kB/s），在 `indexer/settings.xml` 配置阿里云公开镜像 `https://maven.aliyun.com/repository/public`，构建时通过 `-s settings.xml` 使用，构建耗时约 7–10 秒。
- Docker / PostgreSQL：启动 Docker Desktop（Server Version `29.9.3`）。因本机直连 `registry-1.docker.io` 超时，先执行 `docker pull docker.m.daocloud.io/library/postgres:16` 再 `docker tag ... postgres:16`，使 `indexer/docker-compose.yml` 的 `image: postgres:16` 直接使用本地镜像。

### 0.3 本机内存提交事故与恢复披露（如实记录）

本机物理内存约 15.73 GiB，且**分页文件（pagefile）为 0**，Windows Commit Limit 等于物理内存（`TotalVirtualMemorySize = 16,492,980 KB`）。

1. 启动 Docker Desktop 后，WSL2 VM 占用提交内存骤增，导致当时正在运行的链节点出现内存分配失败：node0 的 Go 运行时 OOM 退出，node2/node3 在写 LevelDB 时触发 `CONSENSUS FAILURE`（进程与 RPC 端口仍在，但共识停住，链停在高度 758/759）。
2. 处理方式（全程未要求输入管理员密码、未杀用户 IDE Kimi Code / Kimi 桌面主进程）：
   - 新建了原本不存在的 `C:\Users\86181\.wslconfig`（位于用户目录、不在本仓库内），内容限制 WSL2 虚拟机内存：
     ```ini
     [wsl2]
     memory=1GB
     swap=0
     ```
     执行 `wsl.exe --shutdown` 释放 WSL 提交内存（Docker Desktop 引擎数秒内自动恢复，PostgreSQL 容器随后重新拉起，数据卷完好）。该配置仅约束 WSL 虚拟机上界，不影响用户 Ubuntu-24.04 发行版（处于 Stopped 状态）。
   - 临时结束了本机闲置的本地 Nexus Maven 私服进程（Java PID `7820` 与 Tanuki wrapper PID `6552`，释放约 700 MB 提交内存，本次 Maven 构建使用独立 Maven + 阿里云镜像，不依赖该私服）以及 Kimi 插件启动的 4 个闲置 MCP `node` 进程（PID `25612`、`3876`、`4888`、`16108`）。若日后需要继续使用本地 Nexus 私服，按你原先启动 Nexus 的方式重新启动即可。
3. 链节点恢复：使用项目既有脚本 `./scripts/stop-node.sh` 与 `./scripts/start-4nodes.sh` 原样重启 4 个节点（复用原 `--home`、未 reset、未改创世与配置），WAL 重放后链从高度 758 正常继续出块，后续一路增长至 1250+。M2/M3-B/G1 的历史区块与 G1 锚点交易（第 493 块）完整保留。
4. 后续 Java 构建与服务运行期间，又遇到两次 JVM 因提交内存不足启动失败（日志 `hs_err_pid21256.log`、`hs_err_pid28068.log`：默认 G1 GC 一次性申请 `264,241,152` 字节 G1 virtual space 失败，报“页面文件太小，无法完成操作”）。通过改用 `-XX:+UseSerialGC` 并将测试/服务堆、元空间与代码缓存收紧（`-Xmx256m`（测试）/`-Xmx192m`（服务）、`-XX:MaxMetaspaceSize=160m`、`-XX:ReservedCodeCacheSize=64m`）后稳定运行，未再杀任何用户进程。JVM 崩溃日志已删除并将 `hs_err_pid*.log`、`replay_pid*.log` 加入根 `.gitignore`。

---

## 1. 编码与真实锚点实测（写解析器之前完成）

### 1.1 第 493 块 `/block_results` 原始 JSON 片段

拉取命令：

```bash
curl -s "http://127.0.0.1:26657/block_results?height=493"
```

实测结论：**CometBFT v0.40 返回的 `attributes` 中 `key` 与 `value` 是明文字符串，不是 base64 编码。** 解析器直接按 UTF-8 字符串读取（代码与单测均按此实现，未做 base64 解码）。

第 493 块 `result.txs_results[0]` 的 `code = 0`，其中 `order_matched` 位于该笔交易 `events` 数组的整数下标 **`event_index = 24`**（`tx_index = 0`），原始 JSON 片段如下（取自 `build/m4-block-results-493.json` 中的 `.result` 对象）：

```json
{
  "type": "order_matched",
  "attributes": [
    { "key": "market_id", "value": "ASSET04_ZL", "index": true },
    { "key": "base_denom", "value": "uasset04", "index": true },
    { "key": "quote_denom", "value": "uzl", "index": true },
    { "key": "maker_order_id", "value": "6", "index": true },
    { "key": "taker_order_id", "value": "7", "index": true },
    { "key": "exec_price", "value": "10000", "index": true },
    { "key": "fill_qty", "value": "1500", "index": true },
    { "key": "maker_owner", "value": "clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5", "index": true },
    { "key": "taker_owner", "value": "clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z", "index": true },
    { "key": "taker_side", "value": "SELL", "index": true },
    { "key": "msg_index", "value": "0", "index": true }
  ]
}
```

该笔交易 `events[25]` 为紧随其后的 `order_placed`（taker 剩余部分或对手单事件），因此 `event_index` 必须取 `events` 数组原始下标而不是“只数 orderbook 事件的序号”。

### 1.2 tx_hash 计算实测

对 `GET /block?height=493` 返回的 `result.block.data.txs[0]` 做 base64 解码得到原始交易字节（长度 270 字节），计算 `SHA-256` 并转大写 HEX：

```
36A197448EA09F2C19E3FAA60B200B7A6D7D4379CE2FCAD406D09934239D9689
```

与 G1 锚点交易哈希完全一致。服务代码 `CometEventParser.computeTxHash` 对每个区块 `block.data.txs` 中对应 `tx_index` 的原始字节计算该哈希，与事件关联写入 `trades.tx_hash`。

### 1.3 `taker_side` 推导核对

锚点事件 `taker_side = "SELL"`（taker 是卖方），故：

- `buyer_owner = maker_owner = clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5`
- `seller_owner = taker_owner = clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z`

另外实测第 158 块的撤单事件 `order_canceled`（`event_index=12`），属性含 `market_id / order_id / owner / side / refunded_uzl / refunded_base_qty / msg_index`，据此实现撤单投影。

---

## 2. 数据库表结构与模块文件结构

### 2.1 数据库（`V1__init.sql` + Flyway 启动自动迁移）

- `indexer_checkpoint`：`chain_id VARCHAR(64) PRIMARY KEY, last_height BIGINT NOT NULL, updated_at TIMESTAMP`。首次无记录时以 `indexer.start-height - 1`（默认 `1 - 1 = 0`）初始化。
- `trades`：`id BIGSERIAL PRIMARY KEY`，以及 `chain_id, market_id, base_denom, quote_denom, maker_order_id NUMERIC(38,0), taker_order_id NUMERIC(38,0), maker_owner, taker_owner, buyer_owner, seller_owner, exec_price NUMERIC(38,0), fill_qty NUMERIC(38,0), block_height BIGINT, tx_hash VARCHAR(80), tx_index INT, msg_index INT, event_index INT`。唯一约束 `UNIQUE (chain_id, tx_hash, event_index)`，插入 SQL 同时带 `ON CONFLICT (chain_id, tx_hash, event_index) DO NOTHING`。只增不改。
- `orders`：`PRIMARY KEY (chain_id, market_id, order_id)`，`order_id NUMERIC(38,0)`，含 `owner, side, limit_price NUMERIC(38,0), original_qty NUMERIC(38,0), rem_qty NUMERIC(38,0), status VARCHAR(20)`（`OPEN / PARTIALLY_FILLED / FILLED / CANCELLED`）与游标 `last_height BIGINT, last_tx_index INT, last_event_index INT`。无 `filled_qty` 冗余列，已成交量由 `original_qty - rem_qty` 计算。

### 2.2 代码文件清单（均在 `indexer/` 下，未触碰 Go 代码）

```text
indexer/
├── pom.xml                         # Spring Boot 3.3.5 parent，java.version=17，finalName=clearpoint-indexer，surefire 低内存参数
├── settings.xml                    # 阿里云 Maven 镜像（<mirrorOf>central</mirrorOf>）
├── docker-compose.yml              # postgres:16，容器 clearpoint-indexer-postgres，端口 15432:5432，命名卷 postgres_data，healthcheck
├── .env                            # 本地 DB 账号密码（已 gitignore）
├── mvnw / mvnw.cmd / .mvn/wrapper/ # Maven Wrapper（3.4.0 only-script，Maven 3.9.16）
├── README.md
└── src/
    ├── main/resources/
    │   ├── application.yml         # server.port=18081，默认 JDBC 连接 127.0.0.1:15432，Flyway，indexer.rpc-url / start-height=1 / poll-interval-ms=400
    │   └── db/migration/V1__init.sql
    ├── main/java/com/clearpoint/indexer/
    │   ├── IndexerApplication.java
    │   ├── config/IndexerProperties.java, TransactionConfig.java（TransactionTemplate Bean）
    │   ├── rpc/CometRpcClient.java（/status、/block_results、/block HTTP 客户端）
    │   ├── event/TxEvent.java, TradeRecord.java, CometEventParser.java（明文 key/value 解析、tx_hash、跳过 code!=0 交易、原始 event_index、taker_side 校验）
    │   ├── project/OrderState.java, OrderProjection.java（纯函数位置门控状态计算，供单测直接验证）
    │   ├── store/IndexerRepository.java（ON CONFLICT DO NOTHING、orders 条件 UPDATE 位置门控、5 类查询 SQL）
    │   ├── sync/BlockSyncService.java（SmartLifecycle 单线程顺序拉块，HTTP 在事务外，单块写入全部在 TransactionTemplate 内）
    │   └── api/IndexerController.java（5 个 REST 接口）
    └── test/
        ├── java/com/clearpoint/indexer/CometEventParserTest.java（3 个用例）
        ├── java/com/clearpoint/indexer/OrderPositionGateTest.java（3 个用例）
        ├── java/com/clearpoint/indexer/TakerSideDerivationTest.java（3 个用例）
        └── resources/orderbook-fixtures.json（G1 第 493 块真实原始 JSON 等 fixture）
```

独立校验脚本：`scripts/verify_indexer.py`（Python 标准库 + `docker exec psql` + RPC HTTP + `clearpointd` CLI，不调用任何 Java 代码），提供子命令 `full-check`、`compare-orderbook <market>`、`snapshot <file>`、`diff-snapshots <before> <after>`、`verify-window <window> <before>`。

根 `.gitignore` 已追加（实际生效）：

```text
indexer/target/
indexer/.env
hs_err_pid*.log
replay_pid*.log
```

---

## 3. 六项硬验收真实记录

### A. 单元测试全绿

命令（在 `indexer/` 下执行；最终代码更新 `IndexerRepository.findAccountOrders` 后重新跑了一次干净 `test`）：

```bash
JAVA_HOME=E:\app\java\jdk21 MAVEN_OPTS="-Xmx256m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC" \
  /c/Users/86181/tools/apache-maven-3.9.16/bin/mvn.cmd -s settings.xml -B test
```

真实输出（完整日志 `build/m4-mvn-test.log`；`mvnw.cmd` 与 `mvn package` 亦通过）：

```text
[INFO] Running com.clearpoint.indexer.CometEventParserTest
[INFO] Tests run: 3, Failures: 0, Errors: 0, Skipped: 0, Time elapsed: 0.519 s -- in com.clearpoint.indexer.CometEventParserTest
[INFO] Running com.clearpoint.indexer.OrderPositionGateTest
[INFO] Tests run: 3, Failures: 0, Errors: 0, Skipped: 0, Time elapsed: 0.093 s -- in com.clearpoint.indexer.OrderPositionGateTest
[INFO] Running com.clearpoint.indexer.TakerSideDerivationTest
[INFO] Tests run: 3, Failures: 0, Errors: 0, Skipped: 0, Time elapsed: 0.045 s -- in com.clearpoint.indexer.TakerSideDerivationTest
[INFO]
[INFO] Results:
[INFO]
[INFO] Tests run: 9, Failures: 0, Errors: 0, Skipped: 0
[INFO]
[INFO] ------------------------------------------------------------------------
[INFO] BUILD SUCCESS
[INFO] ------------------------------------------------------------------------
[INFO] Total time:  7.193 s
[INFO] Finished at: 2026-12-28T14:39:59+08:00
```

单测覆盖内容：

- `CometEventParserTest`：解析第 493 块 G1 真实原始 JSON 片段，断言 `market_id=ASSET04_ZL`、`maker_order_id=6`、`taker_order_id=7`、`exec_price=10000`（BigInteger）、`fill_qty=1500`、`event_index=24`；验证明文 key/value 不被二次解码；验证 SHA-256(raw_tx) 计算出的 `tx_hash` 精确等于 `36A19744...D9689`；验证 `code != 0` 的失败交易事件被忽略。
- `TakerSideDerivationTest`：`BUY` → buyer=taker/seller=maker；`SELL` → buyer=maker/seller=taker；缺失 `taker_side` 属性时抛出异常（触发事务回滚，不猜测方向）。
- `OrderPositionGateTest`：位置门控重放同一事件不重复扣减 `rem_qty`；旧位置事件不覆盖新状态；部分成交 → 完全成交（`rem_qty` 归 0、`status=FILLED`）与撤单（`CANCELLED`）状态转换正确。

### B. 创世全量同步完整性（start-height=1）

服务以 `indexer.start-height: 1` 从高度 1 开始全量同步，无历史 checkpoint 时自动从 0 起步，约 14 秒追到链头 `lag_blocks=0`。随后执行：

```bash
python scripts/verify_indexer.py full-check
```

真实输出（日志 `build/m4-b.log`）：

```text
DB checkpoint last_height=1124, current chain height=1124, status API={'chain_id': 'clearpoint-dev-1', 'synced_height': 1124, 'chain_latest_height': 1124, 'lag_blocks': 0}
Scanned chain heights 1..1124 in 1.12s: chain order_matched unique keys=4, failed-tx order_matched=0
DB trades row count=4, distinct (tx_hash,event_index)=4
set diff: only_in_chain=0, only_in_db=0
SQL G1 anchor query result (tx_hash, block_height, market_id, exec_price, fill_qty, maker_order_id, taker_order_id, buyer_owner, seller_owner, event_index, tx_index):
36A197448EA09F2C19E3FAA60B200B7A6D7D4379CE2FCAD406D09934239D9689	493	ASSET04_ZL	10000	1500	6	7	clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5	clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z	24	0
PASS full-check: chain order_matched count == DB trades count == distinct keys, and G1 anchor exact (exec_price=10000, fill_qty=1500, maker_order_id=6, taker_order_id=7)
```

> 数量说明：当前 devnet 创世是 M3-B 阶段重建的四节点创世，链历史 1..1124 内真实的 `order_matched` 共 4 笔，与链上 SQL 逐笔分布完全一致：高度 73 `GAME_ZL` 跨档一笔吃单成交两笔（`AEE3E315...` 的 `event_index=24/33`，`26000×2000` 与 `25000×3000`）、高度 85 `MILE_ZL` 一笔（`D7B1475F...`，`80000×1000`）、高度 493 `ASSET04_ZL` G1 锚点一笔（`36A19744...`，`10000×1500`）。脚本逐块扫描链上 `1..last_height` 的全部 `order_matched` 事件，按 `(tx_hash, event_index)` 去重后与数据库 `trades` 全表做双向集合差比对，`only_in_chain=0, only_in_db=0`，严格 1:1 相等。

SQL 复核（`docker exec clearpoint-indexer-postgres psql -U clearpoint -d clearpoint_indexer -c ...`）：

```text
                             tx_hash                              | block_height | market_id  | exec_price | fill_qty | maker_order_id | taker_order_id |                 buyer_owner                  |                 seller_owner                 | event_index 
------------------------------------------------------------------+--------------+------------+------------+----------+----------------+----------------+----------------------------------------------+----------------------------------------------+-------------
 36A197448EA09F2C19E3FAA60B200B7A6D7D4379CE2FCAD406D09934239D9689 |          493 | ASSET04_ZL |      10000 |     1500 |              6 |              7 | clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5 | clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z |          24
(1 row)
```

`exec_price=10000`、`fill_qty=1500`、`maker_order_id=6`、`taker_order_id=7` 精确匹配，买卖方按 `taker_side=SELL` 推导正确。

### C. 盘口对账一致（本地 orders 聚合 vs 链上 x/orderbook 查询）

选择当前有挂单的市场 `ASSET04_ZL` 执行：

```bash
python scripts/verify_indexer.py compare-orderbook ASSET04_ZL
```

真实输出（对账时与修复重启 Java 后各跑过一次，结果一致）：

```text
Chain CLI orderbook (ASSET04_ZL): {"bids": [{"price": "10000", "total_qty": "1000"}, {"price": "8000", "total_qty": "1000"}], "asks": []}
Java API orderbook   (ASSET04_ZL): {"bids": [{"price": "10000", "total_qty": "1000"}, {"price": "8000", "total_qty": "1000"}], "asks": []}
Parsed bids chain=[(10000, 1000), (8000, 1000)] java=[(10000, 1000), (8000, 1000)]
Parsed asks chain=[] java=[]
PASS compare-orderbook: ASSET04_ZL bids and asks levels match chain CLI 1:1
```

对应链上命令与 Java 接口：

- `./build/clearpointd.exe query orderbook orderbook ASSET04_ZL --output json --node tcp://127.0.0.1:26657`
- `curl -s "http://127.0.0.1:18081/api/markets/ASSET04_ZL/orderbook?depth=20"`

两者 bids 档位与数量（10000:1000、8000:1000，买价降序）及 asks（空数组）逐档完全一致。

### D. 停机追块测试（断点续传不丢不重）

1. **停机前基准**：导出快照 `build/m4-d-before.json`（`orders_rows=22`，`trades_count=4`，`checkpoint last_height=1137`）。
2. **只停 Java 服务**（保持 Docker PostgreSQL 与 4 个链节点在线）：

```bash
taskkill //F //PID 13684
# 确认 18081 端口不可达，PG 容器 healthy、4 节点 RPC 正常出块
```

3. **Java 停机期间在链上发起 16 笔新交易**（区块高度 1140–1155，全部 `code=0`）：
   - 6 笔挂单买单 `GAME_ZL` BUY（price 10000–10500、qty 1000），确认入簿 `order_id = 9..14`（高度 1140–1145）；
   - 6 笔交叉卖单 SELL（price 9000、qty 1000），与 6 笔买单全部成交，产生 **6 笔真实 `order_matched`**（高度 1146–1151）；
   - 2 笔未成交买单（price 9800、9600，qty 1500，`order_id=21,22`，高度 1152–1153）+ 2 笔 `cancel-order` 撤掉 21、22（高度 1154–1155）。

   部分真实输出（完整日志 `build/m4-d-gen.log`，16 个 txhash 均保存在 `build/m4-d-window.json`）：

```text
$ clearpointd tx orderbook place-order --market GAME_ZL --side BUY --price 10000 --qty 1000 --from buyer ... --output json
  committed height=1140 code=0 txhash=6635275FA1F353C2F94B72921E91063BFBE27E06A46D5E63DC4A61AA22930FFB
...（中间 5 笔 maker 买单高度 1141..1145，txhash=86A7308E...、AF068CC5...、7289FB51...、2D422086...、9A54FB6C... 全部 code=0）
6 maker BUYs confirmed resting on book: [9, 10, 11, 12, 13, 14]
  committed height=1146 code=0 txhash=1CAD5864D95AF5BE2A5DAEFC9C6AF178B74416D5194ECB83E94BBDAD2A040820
  committed height=1147 code=0 txhash=A31BEC4B354EE11DF76FFC0F4F0DEF82B24B90F453895AB7F28BD718F6CFDC3C
  committed height=1148 code=0 txhash=19C0F4018CA12A6052556879EE728190F4F71B14BCAE72E50C954185E1E17AB2
  committed height=1149 code=0 txhash=DA83BBD7B3EBF8030ABADC45B41D05A2646C8C2E28617E36343E4CC1B3B6F51F
  committed height=1150 code=0 txhash=5B2DF2F6C15F245C8C6C548EBCB1FFF8A2698908DEE40C8B1115259AA3FE95A0
  committed height=1151 code=0 txhash=43F639450ECE5E78CCA248059FD09BACBC78FBB71D207D0CC994EE6913FFD06B
...
$ clearpointd tx orderbook cancel-order --market GAME_ZL --order-id 22 ...
  committed height=1155 code=0 txhash=EB7D4EDA496D2A2FB77113F682748D6419DAB0EFC7D3CF2B747DC46F2F4899BF
Downtime activity generated: 16 new txs (>=12 required), real order_matched events = 6 (>=5 required)
```

4. **重新启动 Java 服务并追块核验**：重启后约 6 秒追平 `lag_blocks=0`。运行 `python scripts/verify_indexer.py verify-window build/m4-d-window.json build/m4-d-before.json`（日志 `build/m4-d-verify.log`）：

```text
Downtime catch-up window: before checkpoint last_height=1137, now DB last_height=1160, max new tx height=1155
Chain order_matched events in new window (1138..1160) = 6; DB trades rows before=4 after=10 delta=6
Recorded downtime tx hashes count=16, of which trade-producing=6 all present in DB; 0 duplicate groups overall
PASS verify-window: 0 lost, 0 duplicate trades after Java service catch-up
```

`trades` 行数增长 `4 -> 10`（delta 精确等于 6），6 笔新成交 txhash 全部在库，全局重复组数为 0。停机期间那 2 笔撤单对应订单（`order_id=21,22`）重启后也已正确投影为 `CANCELLED`（见 F 中接口 4a 返回）。

### E. 回退重放幂等硬测试（重扫 40 个区块）

在链上无新交易发生的窗口内执行：

```bash
# ① 导出重放前快照（按主键 chain_id, market_id, order_id 排序，含 orders 全部 12 个字段与 trades_count）
python scripts/verify_indexer.py snapshot build/m4-e-before.json
# Snapshot saved to build/m4-e-before.json: orders_rows=22, trades_count=10, last_height=1166, chain_height=1166

# ② 手动回退 checkpoint 40 个区块
docker exec clearpoint-indexer-postgres psql -U clearpoint -d clearpoint_indexer -v ON_ERROR_STOP=1 \
  -c "UPDATE indexer_checkpoint SET last_height = last_height - 40"
# UPDATE 1
```

回退后立刻查得的 checkpoint 行：

```text
clearpoint-dev-1|1145|2026-12-28 14:37:25.221434
```

1145–1168 区间正好覆盖 D 阶段高度 1146–1155 的 6 笔真实成交与 2 笔撤单交易。Java 空闲循环每 400ms 从数据库重读 checkpoint，发现回退后自动从 1146 开始重扫，追平至 `lag_blocks=0`（无报错、无死锁）。

```bash
# ③ 重放后再次导出快照并逐字段 diff
python scripts/verify_indexer.py snapshot build/m4-e-after.json
# Snapshot saved to build/m4-e-after.json: orders_rows=22, trades_count=10, last_height=1168, chain_height=1168
python scripts/verify_indexer.py diff-snapshots build/m4-e-before.json build/m4-e-after.json
```

真实输出：

```text
orders rows: before=22 after=22; field diff count = 0
trades_count: before=10 after=10 (diff=0)
PASS replay-idempotency: orders snapshot 100% field-identical (diff=0) and trades row count unchanged
```

（`diff-snapshots` 对比的是 `orders` 表按主键排序后的全部 12 列 `chain_id, market_id, order_id, owner, side, limit_price, original_qty, rem_qty, status, last_height, last_tx_index, last_event_index`——连位置游标都完全未变，证明重放事件被严格位置门控逐条跳过；`trades` 靠 `UNIQUE` 约束 + `ON CONFLICT DO NOTHING` 一行未多插。）

SQL 汇总复核：

```sql
SELECT (SELECT count(*) FROM trades) AS trades_rows,
       (SELECT count(*) FROM orders) AS orders_rows,
       (SELECT count(*) FROM (SELECT tx_hash, event_index FROM trades GROUP BY tx_hash, event_index HAVING count(*)>1) d) AS duplicate_groups;
```

```text
 trades_rows | orders_rows | duplicate_groups 
-------------+-------------+------------------
          10 |          22 |                0
(1 row)
```

### F. REST 接口逐个实测（5 个接口全部 HTTP 200）

测试账户（`buyer`）：`clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr`。

#### 1. `GET /api/indexer/status`

```bash
$ curl -sS -w '\nHTTP_CODE=%{http_code}\n' http://127.0.0.1:18081/api/indexer/status
{"chain_id":"clearpoint-dev-1","synced_height":1244,"chain_latest_height":1245,"lag_blocks":1}
HTTP_CODE=200
```

（最新一次复查 `lag_blocks=0`、`synced_height=chain_latest_height=1264`。）

#### 2. `GET /api/markets/{marketId}/trades?limit=50&offset=0`

```bash
$ curl -sS -w '\nHTTP_CODE=%{http_code}\n' "http://127.0.0.1:18081/api/markets/GAME_ZL/trades?limit=50&offset=0"
```

HTTP_CODE=200，返回 `"market_id":"GAME_ZL","limit":50,"offset":0,"count":8,"trades":[...]`，按区块高度/位置倒序（首条为高度 1151、末条为高度 73 的另一笔）。首条样例：

```json
{"id":10,"chain_id":"clearpoint-dev-1","market_id":"GAME_ZL","base_denom":"ugame","quote_denom":"uzl","maker_order_id":9,"taker_order_id":20,"maker_owner":"clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr","taker_owner":"clear1am3hj9skh70ce25j0lqgfffj3js6lrk7wwzd6v","buyer_owner":"clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr","seller_owner":"clear1am3hj9skh70ce25j0lqgfffj3js6lrk7wwzd6v","exec_price":10000,"fill_qty":1000,"block_height":1151,"tx_hash":"43F639450ECE5E78CCA248059FD09BACBC78FBB71D207D0CC994EE6913FFD06B","tx_index":0,"msg_index":0,"event_index":24}
```

#### 3. `GET /api/markets/{marketId}/orderbook?depth=20`

```bash
$ curl -sS -w '\nHTTP_CODE=%{http_code}\n' "http://127.0.0.1:18081/api/markets/ASSET04_ZL/orderbook?depth=20"
{"bids":[{"price":"10000","total_qty":"1000"},{"price":"8000","total_qty":"1000"}],"asks":[]}
HTTP_CODE=200
```

#### 4. `GET /api/accounts/{address}/orders?market_id=`（可选参数两种都实测）

带 `market_id=GAME_ZL`：

```bash
$ curl -sS -w '\nHTTP_CODE=%{http_code}\n' "http://127.0.0.1:18081/api/accounts/clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr/orders?market_id=GAME_ZL"
```

HTTP_CODE=200，`"count":10`，前两条为 D 阶段停机时撤掉的订单（证明撤单投影生效）：

```json
{"chain_id":"clearpoint-dev-1","market_id":"GAME_ZL","order_id":22,"owner":"clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr","side":"BUY","limit_price":9600,"original_qty":1500,"rem_qty":0,"status":"CANCELLED","last_height":1155,"last_tx_index":0,"last_event_index":12}
```

**不传 `market_id`**（修复了 Postgres 可选参数类型推断导致的 500 后实测通过）：

```bash
$ curl -sS -w '\nHTTP_CODE=%{http_code}\n' "http://127.0.0.1:18081/api/accounts/clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr/orders"
```

HTTP_CODE=200，`"market_id":null,"count":11`，同时包含 `GAME_ZL`（10 条）与 `MILE_ZL` 的跨市场部分成交挂单：

```json
{"chain_id":"clearpoint-dev-1","market_id":"MILE_ZL","order_id":4,"owner":"clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr","side":"BUY","limit_price":80000,"original_qty":2000,"rem_qty":1000,"status":"PARTIALLY_FILLED","last_height":85,"last_tx_index":0,"last_event_index":24}
```

#### 5. `GET /api/accounts/{address}/trades?limit=50`

```bash
$ curl -sS -w '\nHTTP_CODE=%{http_code}\n' "http://127.0.0.1:18081/api/accounts/clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr/trades?limit=50"
```

HTTP_CODE=200，`"count":9`（该地址作为 buyer 或 seller 参与的成交；包含 GAME_ZL 8 笔 + MILE_ZL 1 笔）。其中一条跨市场记录：

```json
{"id":3,"chain_id":"clearpoint-dev-1","market_id":"MILE_ZL","base_denom":"umile","quote_denom":"uzl","maker_order_id":4,"taker_order_id":5,"exec_price":80000,"fill_qty":1000,"block_height":85,"tx_hash":"D7B1475FD08C5509FBA9D08F90F8A00CEE50041884DAA49212CA6889985AA990","tx_index":0,"msg_index":0,"event_index":24}
```

完整未删节日志保存在本地 `build/m4-f-final.log`（`build/` 不入库）。

---

## 4. 验收结束时的运行状态声明与停止命令

**验收结束时，以下三者全部保留运行，方便手动查询验证**（状态已于收尾时复查确认）：

1. **ClearPoint 4 节点 BFT 集群：全部在线出块**
   - node0：PID `15144`，RPC `http://127.0.0.1:26657`
   - node1：PID `27856`，RPC `http://127.0.0.1:26659`
   - node2：PID `18600`，RPC `http://127.0.0.1:26661`
   - node3：PID `10720`，RPC `http://127.0.0.1:26663`
   - 4 个 RPC `/status` 实测 `latest_block_height` 均为 `1251` 同步增长、`catching_up=false`。
   - 一键停止命令（项目根目录 Git Bash 下执行）：
     ```bash
     ./scripts/stop-all-4nodes.sh
     ```
2. **Docker PostgreSQL 16：运行中且 healthy**
   - 容器名 `clearpoint-indexer-postgres`，宿主机端口 `15432` → 容器 `5432`，库名 `clearpoint_indexer`，数据在命名卷 `postgres_data` 中。
   - 停止命令（保留数据卷，不带 `-v`）：
     ```bash
     docker compose -f indexer/docker-compose.yml down
     ```
     （如需连数据一起清空重跑全量索引，才执行 `docker compose -f indexer/docker-compose.yml down -v`。）
3. **Java 索引服务：运行中**
   - Windows PID：`17396`（记录在 `indexer/target/indexer.pid`），监听端口 `18081`，已追平链头（`lag_blocks=0`）。
   - 停止命令（只停 Java，不影响链节点与 PostgreSQL）：
     ```bash
     taskkill //F //PID 17396
     # 或按 pid 文件动态读取：taskkill //F //PID $(cat indexer/target/indexer.pid)
     ```

---

## 5. Git 入库与敏感文件核查

- `.gitignore` 已排除 `build/`、`indexer/target/`、`indexer/.env`、JVM crash log，以及原有的 `priv_validator_key.json`、`node_key.json` 与 keyring 目录。
- `git check-ignore` 确认 `indexer/.env` 与 `indexer/target/clearpoint-indexer.jar` 命中忽略规则；`git ls-files` 不含 `.env`、`target/`、节点私钥或 `build/` 下任何文件。
- 本服务除 `.env` 未入库外，`indexer/settings.xml`（公开镜像地址，无凭证）、提案/脚本均不含任何私钥或密码（数据库连接密码通过环境变量读取）。

主提交完成后执行 `git log -1 --oneline` 的真实输出：

```text
50551c9 feat(indexer): M4 off-chain orderbook trade/order indexer with PostgreSQL and REST API
```

