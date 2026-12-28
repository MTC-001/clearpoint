# ClearPoint 清分链（ClearPoint Chain）

> **一句话定位**：为多个平台各自发行的独立数字积分提供公开挂牌交换与原子清结算的专用应用链（Cosmos SDK 主权 L1）——积分分币种原生记账、原生币 ZL 计价、撮合写进链上原生状态机 `x/orderbook`，零运行期增发、用户私钥自托管。

- GitHub：<https://github.com/MTC-001/clearpoint>
- Go module：`github.com/MTC-001/clearpoint`｜链二进制：`clearpointd`｜Bech32 前缀：`clear`
- 开发链 ID：`clearpoint-dev-1`｜原生币：`ZL`（最小单位 `uzl`，1 ZL = 10^6 uzl，总供应量固定 **10^15 uzl**）
- 积分资产：10 个创世固定总量的原生 `denom`（`ugame`、`umile`、`umall`、`uasset04`…`uasset10`），每个总量固定 **10^11** 个最小单位
- 白皮书与实现契约：`WHITEPAPER.md`（v0.2.1，含文末附录 C 实测记录）、`SPEC/SPEC-02-orderbook.md`

---

## 1. 为什么 ERC-20 不够，原生订单簿解决什么问题

白皮书第 1 节的结论：**发币、转账、锁仓、防超发本身 ERC-20 都能做，这些不是建链理由；真正的瓶颈在订单簿执行层。**

- 公开工程经验中，EVM 冷存储写入约 22,100 gas，未深度优化的链上订单簿单笔成交约 142,000 gas（即便压到约 28,000 gas 的方案，也已改用非标准内部账本绕开标准 ERC-20 划转）。若区块 gas 预算按 30,000,000、2 秒出块估算，单笔成交约 142k gas 时每块只能容纳约 211 笔（约 105 笔成交/秒），且还没算挂单/撤单——真实盘口里挂撤单量可达最终成交量的百倍以上。
- **AMM 不能替代订单簿**：自动做市曲线替代表格化报价队列，自带滑点与价格冲击，无法表达“在某个精确价位排队挂单”的意愿。
- **链下撮合 + 链上结算**：把价格优先、时间优先的簿子放回单一运营方手里，重新引入篡改挂单顺序、审查撤单和挪用托管的信任问题。
- **ClearPoint 的做法**：不用 EVM 合约模拟订单簿，而是在 Cosmos SDK 原生模块 `x/orderbook` 中用 KV 前缀迭代器直接实现价格时间优先队列、整数定点撮合与托管账户原子划转。交易由 CometBFT BFT 共识达成即时终局，不依赖桥或多签托管中介。

**边界声明（诚实原则）**：

1. `ZL` 是原生计价尺与 gas/质押币，**不是美元稳定币**，无储备兑付承诺、价格自由浮动。
2. 链上成交保证**资产所有权的安全交割**，不承诺积分发行平台一定认可该用户回平台兑换商品权益（核销取决于平台商业规则）。
3. 项目为协议学习原型，未接 IBC、跨链桥、EVM，不交易真实外部链原生 BTC/ETH，不做法币出入金；测试网代码未经第三方审计。

---

## 2. 核心架构

```text
                       ┌─────────────────────────────────────────────────┐
                       │              客户端与展示层（纯只读）             │
                       │  clearpointd CLI  │  浏览器看盘页 /index.html     │
                       └─────────┬───────────────────┬───────────────────┘
                                 │ tx / query         │ HTTP GET (18081)
                                 ▼                    ▼
      ┌──────────────────────────────────────────┐   ┌────────────────────────────┐
      │   4 节点 CometBFT BFT 验证者集群           │   │  Java 链外索引服务           │
      │   node0..node3  各 25% 投票权             │◀──│  Spring Boot 3.3.5           │
      │   RPC: 26657 / 26659 / 26661 / 26663      │   │  BlockSyncService (单线程)   │
      │   P2P: 26656 / 26658 / 26660 / 26662      │   │  拉 /status /block_results   │
      │   ┌──────────────────────────────────┐   │   │      /block (SHA256 txhash)  │
      │   │ Cosmos SDK v0.55.2 状态机         │   │   └────────────┬───────────────┘
      │   │ x/bank x/staking x/gov           │   │                │ TransactionTemplate
      │   │ x/slashing(本地关罚没) x/authz    │   │                │ 单块事务提交
      │   │ x/orderbook（自研多市场撮合）     │   │                ▼
      │   │  · KV 价格降序+FIFO 簿子         │   │   ┌────────────────────────────┐
      │   │  · 分币种托管模块账户 M_escrow   │   │   │ PostgreSQL 16 (Docker)     │
      │   │  · 固定挂单费 + 差额即时退还     │   │   │ 端口 15432 -> 5432         │
      │   └──────────────────────────────────┘   │   │  · indexer_checkpoint      │
      └──────────────────────────────────────────┘   │  · trades (只增不改)       │
              ▲ 零 mint / 无 minter 权限             │  · orders (位置门控投影)   │
              └──────────────────────────────────────┴────────────────────────────┘
```

### 核心机制说明

#### ① 零铸币硬约束与恒定总供应量

- `app/app.go` 模块注册中**彻底移除 `x/mint`**；`maccPerms` 不为任何模块授予 `"minter"` 权限（保留代码级“出现 minter 权限即 panic”的启动硬检查）；`x/orderbook` 模块账户权限为**空**（无 `minter`、无 `burner`）；不启用已废弃的 `x/crisis`。
- 原生币 `uzl` 总量 `10^15`；10 个积分 `denom` 创世一次性生成、各 `10^11`，全部列入 `x/orderbook` 白名单 `allowed_base_denoms`（不含 `uzl`）。
- 新平台接入不铸新币：通过治理提案用一条普通 `bank.MsgSend` 把 gov 模块账户中的预留积分库存划拨给平台库存地址，总供应量永远不变。

#### ② 多市场分币种托管与确定性撮合

- **确定性纪律**：撮合顺序只来自 KV 前缀正序迭代器，严禁 `range` Go map 决定顺序；金额只用 `math.Int` 并检查 `uint64` 溢出，严禁 `float64`。买簿键用 `uint64be(MaxUint64 - price)` 反转编码，配合统一正序迭代器实现“价格降序 + 同价 `order_id` 升序 FIFO”。
- **活跃索引与历史不膨胀**：`0x04` 九字节活跃订单定位索引在入簿时写入、完全成交或撤单时同步删除；`0x06` 计数器在 `BeginBlock` 重置，单块全市场新订单超过 `max_new_orders_per_block`（2000）显式报错拒绝而非跨块排队。历史订单不在 KV 归档，成交历史由 `order_matched` 事件承载（含 `taker_side` 等字段）。
- **撮合与资金规则**：仅限价 `GTC`、taker 成交后余量按 taker 挂单价留簿；成交价取 **maker 挂单价**，跨档价差 `(price_taker - price_maker) * fill_qty` 立即退回买家；`min_order_qty` 只约束新下单入口（已入簿部分成交后的零碎余量、Genesis 存量订单不受此限制），`enabled=false` 只禁新单、照常允许撤单退款。
- **分币种托管等式（INV-1）**：托管模块账户 `M_escrow` 的 `uzl` 余额 ≥ 全部未成交买单锁定负债 `Σ(price×rem_qty)`；每个积分 `d` 的 `M_escrow[d]` 余额 ≥ 该币种全部未成交卖单剩余量之和，不同 `denom` 分开核算绝不冲抵（链上 `check-invariants` 查询可随时验证）。

#### ③ BFT >2/3 容错：安全优先于活性

- 4 个创世验证者各质押 `10^14 uzl`（1 亿 ZL），各占 25% 投票权，满足 `n = 4 = 3f + 1`（可容忍 `f = 1` 个拜占庭/离线节点）。
- **停 1 节点（剩 75% > 2/3）**：网络继续出块并成交；**停 2 节点（剩 50%，离线 > 1/3）**：网络在 15 秒观测窗口内高度与区块哈希完全停滞在 `H_stop`，**停链而不分叉**；恢复两节点后自动追块、4 节点账本与区块哈希重新完全一致。
- 所有节点重启复用原 `--home`，不做 `unsafe-reset-all` 或重新 init，保证账本连续性。
- **确定性配置加固（M5 结项状态）**：`app/app.go` 已移除 `SetOptimisticExecution()`（关闭乐观执行 OE，消除后台提前执行区块与块钩子共享上下文的并发交错边界），并将 AccountKeeper 设为 `authkeeper.WithUnorderedTransactions(false)`（关闭无序交易，严格按账户 `sequence` 执行）。因此当前链客户端发单使用常规有序 `sequence`（压测脚本默认以 `--offline` 本地维护序号 + 每线程独立账户发送，不带 `--unordered`）。

#### ④ 链上治理接入新平台与参数管理

- `MsgRegisterMarket` 与 `MsgUpdateParams` 的 `authority` 必须是 gov 模块账户地址（普通账户调用在链上执行失败返回 `ErrInvalidAuthority`，市场列表不变）；同一 `base_denom` 只能开一个主市场、必须命中白名单且不等于 `uzl`。
- G1 已实测：单个提案打包 `bank.MsgSend`（gov 模块账户向新平台地址转全部 `10^11` 个 `uasset04`）+ `MsgRegisterMarket`（注册 `ASSET04_ZL`），4 个验证者投 YES 后在 120s 投票期结束自动执行，库存到账、第 4 个市场自动开通并完成真实交易；第二个独立提案通过 `MsgUpdateParams` 将 `order_place_fee_uzl` 从 1000 改为 2000 且保留完整 10 项白名单。

#### ⑤ 链外索引器的幂等门控与单块事务

- **解析实测口径**：CometBFT v0.40 `/block_results` 的事件 `key/value` 是**明文字符串**（非 base64）；`event_index` 取事件在该笔交易 `events` 数组中的**原始下标**（例如第 493 块锚点 `order_matched` 在 `event_index=24`）；`tx_hash = 大写hex(SHA256(/block 的原始交易字节))`；跳过 `code != 0` 交易。
- **严格方向推导**：`taker_side=BUY` → `buyer=taker, seller=maker`；`SELL` → `buyer=maker, seller=taker`；缺失或非法 `taker_side` 直接抛异常回滚，绝不猜测。
- **三层幂等防线**：
  1. 每个高度的 `trades` 插入、`orders` 更新、`indexer_checkpoint.last_height` 推进全部包在 `TransactionTemplate` 编程式事务中提交，异常整体回滚；HTTP 拉块在事务外执行，避免拉长 DB 事务。
  2. `trades` 只增不改，数据库唯一约束 `UNIQUE(chain_id, tx_hash, event_index)` + SQL `ON CONFLICT DO NOTHING` 双保险。
  3. `orders` 只保存唯一数量真源 `rem_qty`（已成交量 = `original_qty - rem_qty`），更新带位置游标门控 `P=(block_height, tx_index, event_index)` 严格大于已存 `(last_height, last_tx_index, last_event_index)` 才生效——重放任意历史区块都不会重复扣减或回退状态。
- 金额/价格/数量统一 Java `BigInteger` 与 PostgreSQL `NUMERIC(38,0)`，全链路零浮点。

---

## 3. 版本锁定与目录结构

锁定版本组合（与官方兼容矩阵一致，避开 SDK v0.45–v0.47 旧教程的 `tendermint` 包名与旧提案接口）：

- Cosmos SDK `v0.55.2` + CometBFT `v0.40.0`（`go.mod` 锁定）
- `go.mod` 声明 `go 1.26.11`（本机实测 `go1.27.5` 编译通过）
- Java 17+（本机使用 JDK 21.0.10）+ Spring Boot `3.3.5` + Flyway（含 `flyway-database-postgresql`）+ Maven 3.9 / Maven Wrapper
- Docker `postgres:16`

```text
clearpoint/
├── app/                           # 应用装配：模块挂载、maccPerms（无 minter）、orderbook keeper 与 BeginBlocker
├── cmd/clearpointd/               # clearpointd 可执行入口
├── proto/orderbook/v1/            # orderbook.proto / query.proto / tx.proto（参数、市场、订单、消息与查询定义）
├── x/orderbook/                   # 自研多市场订单簿模块
│   ├── module.go                  # AppModule 注册（含 BeginBlock）
│   ├── keeper/                    # 撮合与托管状态机、MsgServer、Query、Genesis、CheckInvariants
│   │   ├── msg_server.go          # 5 个消息：RegisterMarket/SetMarketEnabled/UpdateParams/PlaceOrder/CancelOrder
│   │   ├── query.go               # 7 个查询方法（params/market/markets/orderbook/order/orders-by-owner/check-invariants）
│   │   ├── invariants.go          # 分币种托管与供应不变量纯查询检查
│   │   ├── orderbook_t01_t30_test.go  # SPEC-02 规定的 T-01~T-30 全部单测
│   │   └── random_sim_test.go     # TestOrderbookRandomSimulation 随机仿真测试
│   ├── types/                     # keys、params、errors（错误码 2~22）、codec、expected_keepers、proto 生成代码
│   └── client/                    # CLI tx / query 子命令封装
├── indexer/                       # 纯链外 Java 索引与看盘服务（独立 Maven 工程，不依赖链代码）
│   ├── pom.xml                    # Spring Boot 3.3.5、Java 17 目标、surefire 低内存 SerialGC 配置
│   ├── settings.xml               # 阿里云 Maven 公开镜像（可选 -s settings.xml 加速）
│   ├── docker-compose.yml         # postgres:16，宿主机 15432:5432，容器名 clearpoint-indexer-postgres
│   ├── .env                       # 本地数据库密码（已 gitignore，严禁提交）
│   ├── mvnw / mvnw.cmd / .mvn/    # Maven Wrapper
│   └── src/main/                  # Java 源码、V1__init.sql Flyway 迁移、application.yml、static/index.html 看盘页
├── start-all.bat / stop-all.bat   # Windows 双击一键启动/停止入口（CRLF 批处理，转发到 scripts/*.sh）
├── scripts/                       # 运维、创世补丁、校验与压测脚本
│   ├── start-all.sh               # 一键幂等启动全栈（4 节点链 + Docker PG + Java 服务；支持 --build / --reinit）
│   ├── stop-all.sh                # 一键精准停止全栈（保留链数据与 PG 数据卷）
│   ├── status-all.sh              # 一键打印三类组件健康状态
│   ├── indexer_proc.py            # 按命令行精确识别/启动/停止 Java indexer（写真实 Windows PID）
│   ├── init-devnet.sh             # 初始化 devnet（参数 N=1 或 4；支持 SKIP_BUILD=1；重建会重置 build/devnet 状态）
│   ├── patch_genesis.py           # 创世补丁（supply 重算、10 个积分分配、slashing 参数、orderbook 初始 3 市场）
│   ├── start-4nodes.sh            # 按 PID 文件与独立端口启动 4 节点或指定节点（复用原 --home，绝不重新 init）
│   ├── stop-node.sh               # 按 PID 精准停止单个节点（不按进程名全杀）
│   ├── stop-all-4nodes.sh         # 按 PID 精准停止全部 4 节点
│   ├── devnet_proc.py             # 以 Windows 分离进程启动节点并记录真实 Windows PID
│   ├── verify_indexer.py          # M4 独立交叉校验脚本（只读 RPC + psql + CLI，不调 Java 代码）
│   ├── bench_orderbook.py         # M5 压测/回归脚本（默认常规有序 sequence、每线程独立账户、限速限线程与提交内存底线）
│   └── proposals/                 # G1 真实治理提案 JSON 模板（无私钥）
├── SPEC/SPEC-02-orderbook.md      # 订单簿实现契约（键布局、错误码、T-01~T-30 规格）
├── WHITEPAPER.md                  # 白皮书 v0.2.1（含附录 C 的 M5 实测记录）
├── M1-VERIFICATION.md             # 各里程碑真实终端验收报告（M1~M4、G1，见第 6 节索引）
├── PERFORMANCE-REPORT.md          # M5 受控压测与过载边界完整报告
└── README.md                      # 本文档
```

---

## 4. 一键复现步骤

> 环境：Windows Git Bash（脚本按本机 `.exe` 与 bash 兼容写法编写）+ Python 3 + Go + JDK 17+ + Maven 3.9+（或 `indexer/mvnw`）+ Docker Desktop。
> MinGit 用户可先执行 `export PATH="/c/Users/86181/tools/mingit/cmd:$PATH"`。以下命令默认在项目根目录执行（另注明的除外）。

### 4.0 一键启动 / 一键停止（最省事方式，推荐）

脚本已把整个栈（4 节点链 → Docker PostgreSQL → Java 索引与看盘服务）串成幂等流程，无需手动分步执行：

```bash
# Git Bash：一键启动（如当前已有服务在运行，会自动复用而不重复启动）
./scripts/start-all.sh

# 一键查看所有组件健康状态（节点高度/peer、PG 健康、Java lag_blocks 与网页地址）
./scripts/status-all.sh

# 一键停止全部服务（保留链数据与 PostgreSQL 数据卷，绝不删除账本/索引数据）
./scripts/stop-all.sh
```

Windows 资源管理器 / CMD 下也可以直接双击根目录的 **`start-all.bat`** 与 **`stop-all.bat`**（批处理以 CRLF 编写，内部定位 bash 并 `pushd` 到项目根目录调用对应 `.sh`，执行完停住窗口方便查看结果）。

可选参数与内置安全细节：

- `./scripts/start-all.sh --build`：强制先精准停止旧 Java 服务，跑 Maven 单测 + 打包（`package -DforkCount=0`，单测失败则不启动），再用低内存 SerialGC 参数启动新 jar。jar 不存在时首次启动也会自动构建。
- `./scripts/start-all.sh --reinit`：**显式**重建 4 节点创世（会清空 `build/devnet` 链数据重置回创世分配，仅在你确实要重开新链时使用）。不加该参数时，检测到已有配置一律复用原 `--home` 续跑，绝不重新 `init`。
- Docker Desktop 未运行时会自动拉起并等待引擎就绪；本地无 `postgres:16` 镜像时先尝试官方镜像、失败自动走镜像代理；`indexer/.env` 不存在时自动生成随机本地密码（已 gitignore）；自动识别已运行的 Java indexer 进程（按命令行含 `clearpoint-indexer.jar` 匹配，不误杀其他 Java 进程）并写入真实 Windows PID 到 `indexer/target/indexer.pid`。
- 实测记录（2026-12-28 本机真实跑通）：
  - 在线状态下重复执行 `start-all.sh`：4 节点 PID 与 Java PID 全部不变，无重复进程，PG 未重启。
  - 执行 `stop-all.bat` 全停后核验：`clearpointd.exe` 残留 0、18081 端口关闭、PG 容器停止（卷保留）。随后 `start-all.bat` 从全停冷启动耗时 **32.5 秒**全部就绪（链高度从 2268 续跑、`trades` 275 行历史成交保留、Java 追平 `lag_blocks=0`），随后 `verify_indexer.py full-check` 全链 **275 == DB 275** 通过。
  - `start-all.sh --build` 分支实测 `Tests run: 9, Failures: 0` + `BUILD SUCCESS` 并成功拉起新 Java 进程。

### 4.1 编译并运行 Go 单元测试

```bash
mkdir -p build
CGO_ENABLED=0 go build -p 2 -trimpath -o build/clearpointd.exe ./cmd/clearpointd
./build/clearpointd.exe version

go test ./x/orderbook/...
```

### 4.2 生成 4 节点创世并启动 BFT 集群

```bash
# 生成 node0~node3 独立验证者目录、各 1 亿 ZL 自质押、相同 genesis.json 与 devnet 参数（会重置 build/devnet 旧链数据）
./scripts/init-devnet.sh 4

# 校验 4 份创世（也可单独执行）
for i in 0 1 2 3; do ./build/clearpointd.exe validate-genesis --home build/devnet/node$i; done

# 启动全部 4 节点并查看状态
./scripts/start-4nodes.sh
for p in 26657 26659 26661 26663; do
  curl -s http://127.0.0.1:$p/status | python -c "import sys,json; d=json.load(sys.stdin)['result']['sync_info']; print(d['chain_id'], d['latest_block_height'], d['catching_up'])"
done

# 常用单节点容错演练：精准停 node3（其余节点继续出块）/ 恢复 node3（复用原数据目录）
./scripts/stop-node.sh node3
./scripts/start-4nodes.sh node3
```

若只想起单机开发网：执行 `./scripts/init-devnet.sh 1`（在 `build/devnet` 下生成单节点配置），启动对应 `clearpointd start --home <dir>`（M1 报告中有完整命令）。M2 的 4 节点固定占用 RPC `26657/26659/26661/26663`、P2P `26656/26658/26660/26662`、gRPC `9090/9091/9092/9093`。

### 4.3 启动 PostgreSQL 与 Java 索引服务（含看盘网页）

```bash
cd indexer
# 首次运行创建 .env（.env 已被 .gitignore 排除；密码自定，仅本地使用）
printf 'POSTGRES_USER=clearpoint\nPOSTGRES_PASSWORD=<你的本地开发密码>\nPOSTGRES_DB=clearpoint_indexer\n' > .env

# 若 Docker Hub 直连慢，可先通过镜像代理拉取并打本地标签：docker pull docker.m.daocloud.io/library/postgres:16 && docker tag docker.m.daocloud.io/library/postgres:16 postgres:16
docker compose -f docker-compose.yml --env-file .env up -d
```

打包与启动（Windows 分页文件较小机器推荐保持以下低内存 JVM 参数）：

```bash
# 在 indexer/ 目录下；JAVA_HOME 指向本机 JDK 17+ 安装目录（仅在当前 shell 设置，不改系统 JAVA_HOME）
export JAVA_HOME=/e/app/java/jdk21
export MAVEN_OPTS="-Xmx256m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC"
# 任选其一：本地 mvn 或 ./mvnw
mvn -s settings.xml -B test
mvn -s settings.xml -B package

# 加载 .env 到环境变量并后台启动（端口 18081）
set -a; source .env; set +a
nohup "$JAVA_HOME/bin/java" -Xmx192m -Xms32m -XX:MaxMetaspaceSize=160m -XX:ReservedCodeCacheSize=64m -XX:+UseSerialGC \
  -jar target/clearpoint-indexer.jar > target/indexer.log 2>&1 &
```

启动后浏览器打开 **<http://127.0.0.1:18081/>** 即可看到实时看盘网页（深色金融风、1.2 秒轮询、买卖盘口深度条与累计量、最新价差、实时成交流、账户挂单/成交查询；纯内联 CSS/JS、零外部 CDN，断网可用）。首次从高度 1 全量追平历史块后顶部指示灯变绿（`lag_blocks <= 2` 显示“已追平”）。

### 4.4 运行独立交叉校验与受控压测

```bash
# 回到项目根目录
cd ..

# M4 链上事件 vs PostgreSQL 独立交叉比对（不使用 Java 代码）
python scripts/verify_indexer.py full-check
python scripts/verify_indexer.py compare-orderbook GAME_ZL

# M5 受控压测（默认会先给 6 个压测账户注资；复用已注资账户可加 --no-prefund）
python -u scripts/bench_orderbook.py --duration 75 --threads 4 --rate 5 \
  --commit-min-free-mb 180 --out build/m5-bench-result.json
```

### 4.5 REST 与页面接口一览（端口 18081）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/` | 实时看盘单页 HTML（Spring `static/index.html`） |
| GET | `/api/indexer/status` | `chain_id`、`synced_height`、`chain_latest_height`、`lag_blocks` |
| GET | `/api/markets` | 数据库中已知市场列表（页面固定合并 4 个预置市场 Tab） |
| GET | `/api/markets/{marketId}/trades?limit=50&offset=0` | 市场成交记录（按区块与事件位置倒序） |
| GET | `/api/markets/{marketId}/orderbook?depth=20` | 本地聚合盘口（`bids` 买价降序、`asks` 卖价升序） |
| GET | `/api/accounts/{address}/orders?market_id=...` | 地址订单（`market_id` 可选，不传查全部市场） |
| GET | `/api/accounts/{address}/trades?limit=50` | 地址作为买方或卖方参与的成交列表 |

---

## 5. 治理提案与只读/写入示例

- 下单/撤单 CLI（以 test keyring 为例）：
  ```bash
  ./build/clearpointd.exe tx orderbook place-order --market GAME_ZL --side BUY --price 10000 --qty 1000 \
    --from buyer --keyring-backend test --keyring-dir build/devnet/keyring \
    --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 5000uzl --gas 500000 --yes --output json
  ./build/clearpointd.exe query orderbook orderbook GAME_ZL --node tcp://127.0.0.1:26657 --output json
  ./build/clearpointd.exe query orderbook check-invariants --node tcp://127.0.0.1:26657 --output json
  ```
  提示：SDK v0.55 默认 `sync` 广播返回 `height=0` 仅表示 CheckTx 通过，需用 `query tx <txhash>` 查 DeliverTx `code`。本链加固后已关闭无序交易（带 `--unordered` 会被拒绝，返回 `code=37`）；同一账户连续发单建议像压测脚本那样用 `--offline --account-number <n> --sequence <s>` 本地维护严格递增序号（或不同线程分别使用各自独立账户），避免同序号并发冲突。
- 治理提案 JSON 实例（不含私钥，可直接 `tx gov submit-proposal <file>` 提交）：`scripts/proposals/g1-proposal-1-onboard-uasset04.json`（新平台接入 + 划拨 `uasset04`）、`scripts/proposals/g1-proposal-2-update-order-fee.json`（改挂单费参数）。devnet 治理参数 `voting_period=120s`、`quorum=0.334`——单验证者只有 25% 投票权，须至少 **2 个**验证者账户投 `yes` 才能达到法定人数。

---

## 6. 里程碑实测报告索引

| 里程碑 | 报告文件 | 核心实测内容 | 证明了什么原理 |
| --- | --- | --- | --- |
| M1 单机起链与原生多资产 | `M1-VERIFICATION.md` | `clearpointd version`、`validate-genesis`、RPC 高度 5s 间隔连续增长、`uzl=10^15` 与各积分 `10^11` 供应、2.5 ZL 与 5 万积分两笔独立转账、重启续块余额不变 | 移除 `x/mint`、无 `minter` 下多 `denom` 固定供应可独立清结算、持久化重启不丢账 |
| M2 四节点 BFT 容错与停链边界 | `M2-VERIFICATION.md` | 4 节点同 genesis；停 1（25%）继续出块成交；再停 1（累计 50% 离线）15s 高度与 hash 停滞不分叉；恢复后追平、区块哈希一致、供应量守恒、4 验证者全部归位 | `n ≥ 3f+1` 下 BFT >1/3 离线即停链保安全（安全优先于活性），恢复后状态收敛且无分叉 |
| M3-A 订单簿模块与单节点集成 | `M3A-VERIFICATION.md` | SPEC-02 T-01~T-30 逐条 PASS、5 种子×200 块随机仿真、无 minter panic 检查、创世 3 市场加载、挂单/撮合/撤单退款与费扣核对、供应守恒 | 原生模块 KV 队列撮合与托管会计的正确性、不变量在随机序列下成立 |
| M3-B 多市场 4 节点撮合与状态恢复 | `M3B-VERIFICATION.md` | 跨档撮合价格优先与差额退还精确对账、非 tick 拒单、跨市场隔离与非治理注册权限拒绝、带挂单停全节点导出 genesis 校验、重启挂单无损恢复与撤单退款 | 多市场分币种托管等式在真实多节点与停机/导出恢复下始终成立 |
| G1 链上治理闭环实战 | `G1-GOV-VERIFICATION.md` | 两消息提案（gov 模块账户普通转账划拨 `uasset04` 全部 `10^11` + 注册 `ASSET04_ZL`）多验证者投票通过、新市场交易；第二提案改挂单费 1000→2000 且白名单不丢 | 新平台“零铸币”接入与参数变更完全由链上治理驱动，无私有管理员后门 |
| M4 Java 链下索引与 PostgreSQL | `M4-VERIFICATION.md` | 高度 1 全量同步与链上事件双向集合差为 0、G1 第 493 块锚点精确命中、盘口与链 CLI 1:1、停机期间 16 笔交易追块不丢不重、checkpoint 回退 40 块重放 0 diff、REST 全 200 | 单块事务 + 唯一约束 + 位置门控三重幂等机制能抵御断线续传与历史重放 |
| M5 看盘网页、受控压测与结项 | `PERFORMANCE-REPORT.md`、`WHITEPAPER.md` 附录 C（截图本地 `build/m5-dashboard.png`，按约定不入库） | 内联看盘页 HTTP 200、Edge headless 渲染截图与 0 console 报错；75s 受控压测 365/365 成功、241 笔成交、延迟 P95 3.20s、压测后 full-check 275=275；如实记录 8 线程激进压测过载与恢复过程 | 只读链下可视化与受控吞吐测量方法；同时暴露单机无分页文件下激进压测的资源安全边界 |

历史回溯点：Git 标签 `g1-done`（G1 完成安全快照）与收官标签 `m5-done`（M5 完成）。

---

## 7. 真实踩坑与排障记录摘要（工程实战教训）

以下均为各阶段真实遇到并解决的坑（细节与原始日志见对应报告）：

1. **Proposer 轮空超时导致出块抖动（M2）**
   - 现象：停 1 节点时 0/5/10/15 秒高度序列曾出现 `[25, 27, 27, 29]`，短窗口看似停滞 5 秒。
   - 原因：高度 28 的 Round 0 指定 proposer 恰好是离线节点，CometBFT 必须等 `timeout_propose`（3s）超时后进入 Round 1 由在线节点提案成功。这是 BFT 正常机制，窗口总高度仍持续上涨，不能把个别槽位拉长误判为停链。同理 `timeout_commit=2s` 加上通信耗时使正常平均块间隔约 2.24s。

2. **`allow_duplicate_ip` 默认 false 导致同机 4 节点网络分裂（M2）**
   - 现象：4 个节点都跑在 `127.0.0.1` 上互拨时，默认 `allow_duplicate_ip = false` 把来自同一 IP 的连接判为 `duplicate CONN` 拒绝，网络分裂成 `{node0,node1}` 与 `{node2,node3}` 两个孤立对（各只有 1 个 peer、高度卡在 0）。
   - 修复：在 `patch_genesis.py` 写 `config.toml` 时设 `allow_duplicate_ip = true` 并配好 `persistent_peers`，4 节点才两两全互联（每个 `n_peers = 3`）。

3. **Slashing 离线监禁（jailing）改变投票权拓扑与销毁干扰对账（M1/M2）**
   - 现象：默认 slashing 在验证者持续离线超过签名窗口后会将其 jailed，投票权拓扑不再固定为 4×25%，离线节点可能变成“同步区块但不参与投票”；罚没销毁与押金销毁还会让 `TotalSupply` 在杀节点/提案实验中被烧毁，干扰严格对账。
   - 处理（仅本地 devnet）：保留 `x/slashing` 模块挂载，将 `slash_fraction_double_sign`、`slash_fraction_downtime`、`min_signed_per_window` 均设为 `"0.000000000000000000"`（签名比例不可能 < 0，永不触发离线 jailing），治理 burn 开关关闭；`staking.bond_denom` 保持 `uzl`。**公开测试网或主网严禁关闭 slashing 安全机制。**

4. **Git Bash/MSYS 下 `$!` 是包装进程 PID（M2）**
   - 现象：在 Git Bash 用 `clearpointd start ... & echo $!` 写 PID 文件，`taskkill //PID` 只杀掉 MSYS bash 包装进程，真正的 Windows `clearpointd.exe` 残留运行，导致端口占用、重启后读到旧进程。
   - 修复：`scripts/devnet_proc.py` 直接以 Windows 分离进程方式创建进程并把**真实 Windows PID** 写入 `build/devnet/node<i>.pid`；`stop-node.sh` 只按指定节点 PID 文件精准 `taskkill //PID <pid> //F`，绝不在多节点实验中按进程名全杀。

5. **链事件解析：`event_index` 必须取原始下标、key/value 实测为明文（M4）**
   - 实测第 493 块 `events` 数组里 `order_matched` 在下标 **24**，`order_placed` 在下标 **25**（前面夹着大量 `transfer`/`coin_spent` 等 SDK 事件）。若只给订单簿事件重新从 0 编号，会改变事件身份；唯一键 `(chain_id, tx_hash, event_index)` 里的 `event_index` 必须用原数组整数下标。
   - 另一个经验陷阱是以为旧版 CometBFT 事件属性一定 base64 编码——实测 v0.40 返回明文；另外 `/block` 的 `data.txs` base64 解码后做 SHA-256 大写 hex 得到的 `tx_hash` 必须与 CLI 报告的哈希核对一致（第 493 块 270 字节算出 `36A19744...` 完全吻合）。

6. **索引断点回退重放与状态门控（M4）**
   - 若只把 `trades` 设唯一约束而 `orders` 直接做 `rem_qty -= fill_qty` 累加，回退 checkpoint 重扫 40 个区块就会把订单余量扣成负数甚至状态回退。
   - 本项目对 `orders` 所有写操作强制带 `WHERE (last_height, last_tx_index, last_event_index) < P` 条件更新（SQL 原子门控），`rem_qty` 按事件语义设置/扣减而非盲目累加；实测 `UPDATE indexer_checkpoint SET last_height = last_height - 40` 后重放，`orders` 22 行全部 12 个字段 diff=0、`trades` 行数不变。
   - 相关小坑：Spring 同类内部自调用 `@Transactional` 会绕过 AOP 代理，故使用显式注入的 `TransactionTemplate`；`market_id` 可选参数传 `null` 时 PostgreSQL 无法推断类型导致 HTTP 500，改为在 Java 侧按 `null` 分支拼不同 SQL。

7. **Windows 分页文件为 0 下的 Commit Limit 安全余量（M4 与 M5 两次实测教训）**
   - **现象 A（M4）**：物理内存还有 6 GB 空闲，但因 pagefile=0，Commit Limit 等于物理内存，WSL2/Docker 启动后剩余提交额度仅约 150 MB，导致链节点 Go 运行时 OOM、JVM 报 `G1 virtual space` 申请 264 MB 失败或“页面文件太小”。
   - **处理**：限制 WSL2 内存（用户目录 `.wslconfig` 设 `memory=1GB`）；Maven 与 Java 服务改用 `-XX:+UseSerialGC` 并收紧堆/元空间/代码缓存（如 `-Xmx128m -XX:MaxMetaspaceSize=128m`），测试用 `-DforkCount=0` 单 JVM 跑；不杀用户 IDE 或其他非项目进程来腾内存；跑 headless Edge 时用独立临时 `--user-data-dir` 并在结束后按 `Name='msedge.exe'` + profile 路径精确清理进程树（排除 PowerShell 查询自身匹配自己的坑）。
   - **现象 B（M5 压测过载与非确定性停链案例）**：用 8 线程、目标 40 tx/s 并发 spawn `clearpointd` CLI 做激进预试，系统资源耗尽导致 node1 写共识 WAL 报 `Insufficient system resources` 触发 `CONSENSUS FAILURE`（停在 1912）；同时 node3 在第 1913 高度的 `auth` 存储多出一条空地址 `BaseAccount`（`account_number=18262410611666325525` 可被 `GenerateID` 在 `height=1913, header.AppHash=1912后提交根, TxIndex=-1, address=空` 精确反推，说明是经 `NewAccount` 路径的确定性代码写入而非随机损坏），导致与 node0/2 **同区块哈希、同 `txs_results`（gas/事件逐字节一致）却 AppHash 不同**，第 1914 块头 `app_hash` 随之分歧、验证者报 `wrong Block.Header.AppHash` 互投 nil，链安全停住而不分叉。纯只读源码调查（详见 `PERFORMANCE-REPORT.md` 5.3 节）证明 `x/orderbook` 从未调用 `NewAccount`/`SetAccount`（grep 为 0），写入属于 `FinalizeBlock` 块级钩子（`PreBlock`/`BeginBlock`/`EndBlock` 默认 `TxIndex=-1`）直写 `finalizeState` 并入 `app.cms` 且不进 `txs_results` 的特征；`NewAccount`/`SetAddress` 均无空地址校验，CheckTx/Prepare/Process 的 Ante 缓存分支虽然成功时也执行 `msCache.Write()` 但不会写回 `app.cms`。单节点差异触发条件未完全确定（疑似 SDK v0.55.2 在该边界下的缓存上下文隔离问题，本链 `app.go:190` 还启用了 `SetOptimisticExecution()`），规避建议为压测避免 `--unordered`、保持温和速率、测试网评估 `WithUnorderedTransactions(false)` 或升级 SDK。随后重启又因各节点 `priv_validator_state` 记到未提交的第 1914 高度第 15 轮而触发防双签 `round regression`（这是 CometBFT 正确的保护行为）。
   - **最终加固闭环**：按结项要求已在 `app/app.go` 正式移除 `SetOptimisticExecution()` 并将 `WithUnorderedTransactions` 设为 `false`，4 节点在原 home 数据上换同一新二进制续跑（链实测拒绝 `--unordered`），随后跑了 30 秒常规有序回归（144/144 笔上链成功、79 笔成交、21 次共同高度 AppHash 采样与事后多高度抽查全部一致、`check-invariants` 通过、Java 追平且 `full-check` 354==354 通过），把这次非确定性隐患在本地链上闭环消除（详见 `PERFORMANCE-REPORT.md` 第 8 节与白皮书附录 C.5）。
   - **恢复与防范**：备份现场 DB 后清理未提交高度 `cs.wal`、签名游标回置到最后已提交高度 1913（无已提交 1914 区块，不会双签），用无分歧 node0 的离线数据目录恢复分歧的 node3（保留各自密钥），链从 1914 立即恢复 4 节点同步出块且无分叉。正式压测改用 4 线程限速 5 tx/s 并加 ctypes 实时剩余提交内存底线监控（<180 MB 自动停发），75 秒 0 过载跑完。压测探索还验证了 SDK v0.55 `--broadcast-mode` 只支持 `sync|async`（无 `block`）；有序并发同账户发单可通过本地显式递增 `sequence` 消除竞争（无序交易 `--unordered` 虽能绕过序号竞争但会引入额外状态边界，故本链最终加固已将其关闭）。

---

## 8. 安全、密钥与进程运维说明

- `.gitignore` 已排除：`build/`（含节点数据、pid 文件、`m5-dashboard.png` 截图与本地恢复备份）、`indexer/target/`、`indexer/.env`、`priv_validator_key.json`、`node_key.json`、keyring 目录、JVM `hs_err_pid*.log` / `replay_pid*.log`。仓库只提交代码、脚本、文档和不含私钥的治理提案 JSON。
- 测试账户一律使用 `--keyring-backend test --keyring-dir build/devnet/keyring`，仅限本地开发网。`scripts/bench_orderbook.py` 与看盘页都不接触私钥（看盘页只发 HTTP GET）。

常用一键停止命令（在项目根目录 Git Bash 执行）：

```bash
# 1. 停止 Java 索引与看盘服务（PID 以 indexer/target/indexer.pid 实际内容为准）
taskkill //F //PID $(cat indexer/target/indexer.pid)

# 2. 停止 Docker PostgreSQL（不带 -v 保留数据卷；加 -v 才会清空所有索引表数据）
docker compose -f indexer/docker-compose.yml down

# 3. 停止链 4 节点（按各节点 PID 文件精准停止）
./scripts/stop-all-4nodes.sh
```
