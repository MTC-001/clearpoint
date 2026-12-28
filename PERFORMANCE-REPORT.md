# PERFORMANCE-REPORT：ClearPoint M5 受控压测与真实吞吐报告

日期：2026-12-28  
范围：在本地 4 节点 BFT 集群上对 `x/orderbook` 做受控真实交易压测，核验吞吐、确认延迟、节点出块稳定性、账本不变量与 Java 索引器一致性。  
**声明：本报告所有数字均为本地开发网真实运行结果，不构成主网或任何公开网络性能承诺。** 本次未修改 `x/orderbook` 业务代码或任何 Go 链源码。

---

## 1. 运行环境与同机负载约束

| 项目 | 实测/实际配置 |
| --- | --- |
| 物理主机 | Windows（Git Bash 工具环境），物理内存 16 GB（`TotalVisibleMemorySize` ≈ 16,492,980 KB 提交上限） |
| 分页文件（pagefile） | **0**（Commit Limit ≈ 物理内存 15.73 GiB，Windows `GlobalMemoryStatusEx.ullAvailPageFile` 反映剩余提交额度） |
| Go 工具链 | `go version go1.27.5 windows/amd64`（`go.mod` 声明 `go 1.26.11`），链编译方式 `CGO_ENABLED=0 go build` |
| 链版本 | Cosmos SDK `v0.55.2` + CometBFT `v0.40.0`（`go.mod` 锁定），`chain-id = clearpoint-dev-1` |
| 链进程 | **4 个原生 Windows `clearpointd.exe` 验证者进程同机运行**（各初始投票权 25%，自质押各 `100000000000000 uzl`） |
| 出块参数 | `timeout_commit = 2s`（实测空载/低负载平均块间隔约 2.24–2.33s）；`max_new_orders_per_block = 2000` |
| 同机其它服务 | Docker Desktop（WSL2 VM 已通过 `C:\Users\86181\.wslconfig` 限制 `memory=1GB, swap=0`）中运行 `postgres:16` 容器（宿主机端口 15432）；Java Spring Boot 索引服务同机运行（低内存参数 `-Xmx128m -XX:MaxMetaspaceSize=128m -XX:+UseSerialGC`） |
| 节点资源画像 | 压测后 4 个 `clearpointd` 进程工作集 RSS 分别约 `191 / 179 / 187 / 218 MB`（Private 内存 `196–237 MB`） |

### devnet 安全说明（沿用 M2 约定）

- 本地 devnet 仅为了隔离测量纯 BFT 容错，将 `slashing` 的罚没与离线监禁阈值设为 0（`min_signed_per_window = 0`、罚没比例为 0），未卸载 `x/slashing` 模块；提案押金销毁开关关闭。
- 链上不挂载 `x/mint`，所有模块无 `minter` 权限，`orderbook` 模块账户权限为空（无 burner/minter）。

---

## 2. 测试账户准备（`test` keyring，私钥不入库）

- 压测脚本：`scripts/bench_orderbook.py`（已纳入 git，仅传 key **名称** 给 `clearpointd --from <name>`，绝不读取、打印或保存私钥/助记词）。
- Keyring：`--keyring-backend test --keyring-dir build/devnet/keyring`。
- 使用 **6 个专用压测账户** `bench-u0`…`bench-u5`（脚本不存在时自动 `keys add` 创建并复用）：

| 账户名 | clear1... 地址 | 预注资 uzl（来自 faucet） | 预注资 ugame（来自 platform-inventory） |
| --- | --- | --- | --- |
| `bench-u0` | `clear1ndskev3r2wgq9y00peu2dstc8la5857kpvfeq0` | 3,000,000,000,000（3e12） | 5,000,000,000（5e9） |
| `bench-u1` | `clear12h4d6je0d5gazu4caj7yrs42x2v2r42feq9p2n` | 3,000,000,000,000 | 5,000,000,000 |
| `bench-u2` | `clear1z4d9qea9q3589x0yrtz55rumm9wrxdvdcu0sph` | 3,000,000,000,000 | 5,000,000,000 |
| `bench-u3` | `clear1s4mpnm3tv6jkn0h50xukc39wvgc2p3zvxq532e` | 3,000,000,000,000 | 5,000,000,000 |
| `bench-u4` | `clear1jx79n2zlqw4nadtf0q2famu8phgvrwfwgwt93y` | 3,000,000,000,000 | 5,000,000,000 |
| `bench-u5` | `clear1xad2c3t8443rlserlv33hnsftee79anm9y66vj` | 3,000,000,000,000 | 5,000,000,000 |

注资通过 12 笔普通 `bank send`（使用 `--unordered --timeout-duration 60s` 避免并发 sequence 竞争）完成，逐笔 HTTP `/tx` 确认 DeliverTx `code=0` 后才允许进入压测，并断言注资后各账户余额 ≥ 目标值。压测交易手续费 `--fees 5000uzl --gas 500000`。

---

## 3. 压测脚本设计与计量口径

复用脚本 `scripts/bench_orderbook.py` 的关键设计：

1. **并发与限速**：`--threads` 强制限制在 `1..8`（用户要求 4~8 线程，超出直接拒绝运行）；全局令牌时间槽限速器 `--rate` 控制最大提交速率；内置失败率自适应降速与**系统提交内存安全底线保护**（每 1.5 秒用 Python `ctypes` 直接调用 Windows `GlobalMemoryStatusEx` 读取剩余提交内存，低于 `--commit-min-free-mb`（默认 180 MB）立即停止发送新交易并记录过载事件，防止再次压垮宿主机）。
2. **避免同账户 sequence 竞争**：使用 Cosmos SDK v0.55 原生 `--unordered --timeout-duration <t>` 无序交易（脚本先在本链实测 `--unordered` 可用后才采用），并发多线程从同一账户发单不会因 `sequence mismatch` 在 CheckTx 失败。这也替代了同步阻塞等待的压测模型，真正压的是共识与撮合而不是单账户串行序号。
3. **广播与确认**：通过 `clearpointd tx orderbook place-order` 广播（SDK v0.55 的 `--broadcast-mode` 仅支持 `sync|async`，故用 `sync` 模式做 CheckTx 广播，不把 CheckTx `height=0` 冒充上链）；确认阶段用 6 个轻量 Python HTTP 轮询线程调用 CometBFT `GET /tx?hash=0x<txhash>`（纯 HTTP GET、不额外 spawn 子进程），检查 `result.height > 0` 与 `result.tx_result.code == 0`。
4. **吞吐口径**（严格区分链上时间窗与墙钟）：
   - **链上时间窗**：`T_chain = block(h_end).header.time - block(h_start).header.time`（首尾区块头时间戳差，其中 `h_start` 为压测开始前链高度，`h_end` 为压测末笔交易全部确认后再往后至少推进 1 个区块的高度），跨区块高度差 `ΔH = h_end - h_start`。
   - **墙钟窗口**：从读取 `h_start` 到读取 `h_end` 的本地墙钟耗时（另附纯提交循环 `submit_loop_wall_s` 作对照）。
   - **撮合成交笔数**：双重独立统计——① 逐笔 `/tx` 返回 `tx_result.events` 中 `type == "order_matched"` 计数；② 对 `[h_start+1 .. h_end]` 全部区块拉 `/block_results`（排除 `code != 0` 交易）统计 `order_matched` 总数。两者必须相等。
   - **确认延迟**：从本地发起 `place-order` CLI 调用前的时间戳 `t0` 到 HTTP `/tx` 首次查到该笔 `code=0` 的时间戳之差（含 CLI 签名/广播进程往返与区块打包确认时间；另记录 `broadcast_cli_roundtrip_avg_s` 供拆解参考）。

---

## 4. 正式受控压测结果（75 秒稳定窗口）

### 4.1 执行命令

```bash
python -u scripts/bench_orderbook.py \
  --no-prefund --duration 75 --threads 4 --rate 5 \
  --timeout-duration 20s --commit-min-free-mb 180 \
  --out build/m5-bench-result.json
```

（4 个压测账户之前已完成注资，故用 `--no-prefund` 复用；脚本默认不加 `--no-prefund` 时会自动做注资步骤，同样可一键复现。）

### 4.2 真实终端输出摘要

```text
[preflight] chain=clearpoint-dev-1 market=GAME_ZL duration=75.0s threads=4 target_rate=5.0/s
[preflight] node0 height=1945, check-invariants={'ok': True, 'detail': ''}
[keys] bench accounts ready (names only, no private material read): {'bench-u0': 'clear1ndskev3r2wgq9y00peu2dstc8la5857kpvfeq0', ...}
[bench] starting at block height 1946 (block time 2026-12-28T07:15:03.300000+00:00)
[bench] submit loop done in 75.38s: sent=365, checktx_ok=365, checktx_fail=0; draining confirmations...
[bench] window: h_start=1946 h_end=1982 chain_window_s=80.800
[scan] fetching /block_results for 36 blocks to independently cross-check order_matched...
=== BENCH SUMMARY ===
{
  "window": {
    "h_start": 1946, "h_end": 1982, "height_span": 36,
    "chain_t_start": "2026-12-28T07:15:03.300000+00:00",
    "chain_t_end": "2026-12-28T07:16:24.100000+00:00",
    "chain_window_s": 80.8, "wall_window_s": 79.962, "submit_loop_wall_s": 75.375
  },
  "tx_metrics": {
    "sent_total": 365, "checktx_ok": 365, "checktx_fail": 0,
    "confirmed_code0": 365, "deliver_fail": 0, "confirm_timeouts": 0,
    "checktx_fail_codes": {}, "deliver_fail_codes": {}, "unconfirmed_after_drain": 0
  },
  "match_metrics": {
    "order_matched_via_tx_events": 241,
    "order_matched_via_block_results_window": 241,
    "match_counts_consistent": true
  },
  "throughput": {
    "matched_tx_per_chain_s": 2.983, "matched_tx_per_wall_s": 3.014,
    "success_tx_per_chain_s": 4.517, "success_tx_per_wall_s": 4.565,
    "avg_block_time_s": 2.244
  },
  "confirm_latency_s": {
    "count": 365, "avg": 2.1406, "p50": 2.1302, "p95": 3.2034,
    "min": 0.58, "max": 3.5296, "broadcast_cli_roundtrip_avg_s": 0.7164
  },
  "overload_events": []
}
```

### 4.3 指标汇总表（精确口径）

| 指标 | 数值 | 计算口径 |
| --- | --- | --- |
| 压测提交循环墙钟时长 | **75.375 s**（设定 75 s） | 4 个 worker 线程全部退出提交循环的时刻差 |
| 窗口链上高度变化 | **1946 → 1982**（`ΔH = 36` 块） | 含末笔确认后追平缓冲块 |
| 链上时间窗口秒数 | **80.800 s** | 区块 1982 头时间 `07:16:24.100Z` − 区块 1946 头时间 `07:15:03.300Z` |
| 对照墙钟窗口秒数 | **79.962 s** | 读取 `h_start` 至读取 `h_end` 本地墙钟差 |
| 发送交易总数 / CheckTx 通过数 | **365 / 365** | CheckTx 拒绝 0（`code != 0` 为 0） |
| 上链成功（DeliverTx `code=0`）交易数 | **365（成功率 100%）** | `deliver_fail = 0`、`confirm_timeouts = 0`、`unconfirmed_after_drain = 0` |
| 撮合成交笔数（`order_matched` 事件数） | **241** | `/tx` 事件统计 241，`/block_results` 窗口统计 241，完全一致 |
| 有效撮合吞吐（链上时间窗口径） | **2.983 笔成交/秒** | `241 ÷ 80.8 = 2.98267` |
| 有效撮合吞吐（墙钟口径） | **3.014 笔成交/秒** | `241 ÷ 79.962 = 3.0139` |
| 交易吞吐量（上链成功笔数/链上秒） | **4.517 tx/s** | `365 ÷ 80.8 = 4.51733` |
| 交易吞吐量（上链成功笔数/墙钟秒） | **4.565 tx/s** | `365 ÷ 79.962 = 4.5647` |
| 平均块间隔（窗口内） | **2.244 s/块** | `80.8 ÷ 36` |
| 确认延迟（本地提交至 `query tx` 确认 code=0） | **平均 2.1406 s / P50 2.1302 s / P95 3.2034 s** | 样本数 365；最小 0.5800 s、最大 3.5296 s |
| 过载/自动降速/内存底线事件 | **0 次** | `overload_events = []` |
| 压测期间剩余提交内存采样 | **最小 2612.8 MB，中位 2747.05 MB**（54 次采样） | 远高于 180 MB 安全底线，压测全程内存充裕 |

### 4.4 瓶颈分析（为什么吞吐是 4.5 tx/s 而不是链上限）

本次测得的吞吐**受链下客户端/本机资源安全约束限制，不是链协议撮合能力上限**：

1. **CLI 子进程与 keyring 访问瓶颈**：压测用真实用户路径 `clearpointd` CLI 签名广播，Windows 上多线程并发拉起 Go 可执行文件并打开 keyring 数据库时，平均单笔 CLI 往返耗时为 **0.7164 s**（单线程空载实测仅 ~0.167 s）。4 个 worker 线程的自然吞吐上限约为 `4 ÷ ~0.9s ≈ 4.4–4.8 tx/s`，本次 `4.52 tx/s` 正好贴近该客户端天花板（目标限速 5/s 略高于 4 线程实际产能）。
2. **链端远未饱和**：每区块平均只承载约 `365 ÷ 36 ≈ 10.1` 笔下单交易，远低于参数 `max_new_orders_per_block = 2000`；每单笔撮合 gas 约 9.3 万–19 万（第 1913 块实测 `gas_used` 为 `93,291 / 93,333 / 93,326 / 190,559`），按块 `max_gas` 与块间隔计算链端撮合容量远高于本次受控速率。在单机 16GB 无分页文件约束下，刻意不继续推高并发冲击链节点（见下一节真实过载边界记录）。

---

## 5. 真实过载触发记录与恢复（按要求如实披露）

在正式 75 秒压测前，我们做过一个超过本机承受能力的激进预试，真实触发了节点资源异常与停链，完整记录如下。

### 5.1 过载前的健康小规模对照点

- 参数：`--threads 4 --rate 15 --duration 8`（实际提交 37 笔，提交循环 8.47s）。
- 结果：`checktx_ok=37, checktx_fail=0, confirmed_code0=37, deliver_fail=0, confirm_timeouts=0`；成交 `order_matched = 19`（双口径一致）；链窗口 1897→1903（6 块，`14.0s`），平均确认延迟 `2.2489s`（P50 `2.3449s`、P95 `3.2654s`）。链端运行平稳，证明 4 线程低速率下完全稳定。

### 5.2 过载触发时的速率与现象

- 激进预试参数：`--threads 8 --rate 40 --duration 10`（8 线程、目标 40 tx/s，未加提交内存底线保护）。
- 现象：
  - 8 个线程同时高频 spawn `clearpointd` CLI 进程并伴随 12 路并发 HTTP `/tx` 轮询，Windows 系统提交/资源迅速紧张。原设定 10s 的提交循环拖到 **32.28s** 才返回：`88` 次下单尝试中仅 **`16` 笔 CheckTx 通过（16 笔全部 code=0），`72` 笔失败或超时**（`checktx_fail=72`）。
  - 链停止增长：4 个 RPC（26657/26659/26661/26663）`latest_block_height` 全部卡在 **1913**，连续 60 秒以上不再出块；`post_checks` 的 3 秒高度增长断言失败。

### 5.3 节点日志与离线取证根因

1. **node1 WAL 写入失败触发共识崩溃**：`node1` 日志在高度 1913 报：
   ```text
   failed writing to WAL err="write E:\project\clearpoint\build\devnet\node1\data\cs.wal\wal: Insufficient system resources exist to complete the requested service." module=consensus
   CONSENSUS FAILURE!!! err="failed to write {1913} msg to consensus WAL due to write ...: Insufficient system resources exist to complete the requested service."
   ```
   崩溃后 node1 `/abci_info` 显示状态机停在 `last_block_height = 1912`（未提交第 1913 块状态），缺少 1913 的 `/block_results`。
2. **node3 与 node0/node2 在第 1913 块 AppHash 分歧（同区块、同交易结果、不同最终根哈希）**：
   - 4 节点第 1913 区块哈希均为 `130CF90F839037C0A42FBE5FD48D9B657B08B7F1F6A6DF8A42CA8C203727245E`（区块与 4 笔交易完全相同），且 node0 与 node3 的 `block_results.txs_results`（`code`、`gas_used`、`gas_wanted`、事件、日志）**逐字节完全一致**（4 笔 gas_used 均相同）。
   - 但最终 `app_hash`：node0/node2 为 base64 `ncUTjDrKskSJ7gapeB0n28cFNJjE68c9p3mxrKJDjLY=`（hex `9DC5138C...`），node3 为 `/7CILszOb+9Hs3jrv/gZujr3zei4GYAfyVuG5Y53Zvo=`（hex `FFB0882E...`）。
   - 通过离线 `clearpointd export` 分别导出 node0 与 node3 并做规范化 JSON diff：bank、staking、slashing、orderbook、gov、distribution 等其余所有模块内容完全一致，**唯一差异是 node3 的 `auth.accounts` 多出 1 个空地址账户**：
     ```json
     {"@type": "/cosmos.auth.v1beta1.BaseAccount", "address": "", "pub_key": null, "account_number": "18262410611666325525", "sequence": "0"}
     ```
   - 按 Cosmos SDK v0.55.2 源码 `x/auth/types/account_id.go` 的 `GenerateID` 公式（`SHA256(BigEndian(height) || header.AppHash || BigEndian(TxIndex) || acc.GetAddress())` 前 8 字节并置最高位）在本地做哈希反推，`18262410611666325525` 精确匹配且仅匹配：`height=1913`、`header.AppHash`（第 1912 块后的 AppHash）、**`TxIndex=-1`（非普通交易循环索引上下文）**、`address=空（0 字节）`。
   - 事实边界说明：能确证的是「在系统资源耗尽的高压窗口，node3 在 height=1913、`TxIndex=-1` 的非交易状态上下文中写入了一条空地址 `BaseAccount` 并进入已提交 IAVL 树」，而 node0/2 未写入。由于它不在 `txs_results` 对应交易上下文内，属于链外资源异常期间的状态机外/非标准上下文写入污染；我们**不对此夸大为 `x/orderbook` 撮合确定性缺陷**（本链 `x/orderbook` 模块导出状态在所有节点间完全一致）。
3. **随后共识层分歧放大**：node0/node2（`9DC5` 组）与 node3（`FFB0` 组）对第 1914 块提案的 `Block.Header.AppHash` 互相报 `wrong Block.Header.AppHash` 而 `prevote nil`，第 1914 块始终无法达成 +2/3 预提交，链被安全地停住（BFT 安全优先于活性的体现——宁可停链也绝不提交冲突状态）。

### 5.4 恢复过程（不改 Go 代码、不改创世、不重置账户余额）

所有操作均在链已停住、4 节点进程用 `./scripts/stop-all-4nodes.sh` 安全停止后进行，并事先将原始 `application.db`、`cs.wal`、`priv_validator_state.json` 完整备份到本地 `build/m5-recovery-backup/`（位于已 gitignore 的 `build/` 下）：

1. **node1 自恢复验证**：单独拉起 node1，WAL 重放在其干净的 1912 状态上重放第 1913 块，成功将状态机推进到 `height=1913` 且 `app_hash = ncUTjDrKskSJ7gapeB0n28cFNJjE68c9p3mxrKJDjLY=`（与 node0/2 完全一致），证明 node1 的 1913 块执行结果本身与 node0/2 相同。
2. **处理 1914 未提交高度投票游标回归**：首次拉起 node0/1/2 时，因停链期间 1914 已空转到第 15 轮，`priv_validator_state.json` 记录了 `last round 15`，重启 WAL 重放回到低轮次时报 `failed signing vote: round regression at height 1914. Got 12, last round 15`（CometBFT 防双签机制正确拒绝在低轮次重签）。
3. **标准未提交高度恢复**：停止全部节点，删除未提交高度残留的 `cs.wal` 目录（各节点原 WAL 已备份），将 4 个验证者的 `priv_validator_state.json` 统一设为最后**已提交**高度：
   ```json
   {"height": "1913", "round": 0, "step": 0, "signature": "", "signbytes": ""}
   ```
   该设置不会导致双签：第 1913 块已经全网提交（链不会再对 1913 块投票），而第 1914 块从未提交（不存在已被 1914 共识确认的不同区块）。同时将 node3 的 `data/` 下状态与区块库目录（`application.db`、`blockstore.db`、`state.db`、`tx_index.db`、`evidence.db`、`snapshots`）离线复制自状态健康的 node0（`node3` 自身的 `config/node_key.json`、`config/priv_validator_key.json` 与创世配置均未改动），清除 node3 被污染的第 1913 状态机。
4. **启动与一致性复核**：`./scripts/start-4nodes.sh` 拉起全部 4 个节点，链立即从第 1914 块按约 2 秒间隔恢复出块。验证结果：

   - 4 个 RPC `/status` 高度同步增长、`catching_up=false`，`net_info` 显示 **4 节点 `n_peers` 均为 3**。
   - 第 1927 块在 4 个 RPC 上返回的区块哈希完全一致：`16226E616617761B741E6898DD43F03CC2AC3139B6315016B2D9118528D0F5A0`（无分叉）。
   - 4 个 RPC 查询 `orderbook check-invariants` 全部 `{"ok":true,"detail":""}`。
   - 恢复后立刻运行 `verify_indexer.py full-check` 通过（证明高度 1–1913 历史区块从未被改动或回滚重排，G1 锚点交易原样存在），随后正式压测再次验证全量一致。

---

## 6. 压测后的链与索引一致性核验

### 6.1 四节点高度与链上状态检查（脚本 `post_checks` 输出）

- 4 个 RPC 高度 `t0` 均为 `1982`，3 秒后 `t1` 均为 `1983`（继续增长，`catching_up=false`）。
- `check-invariants` 在 4 个 RPC 对应节点全部返回 `ok: true`。
- `query staking validators`：**4 个验证者全部 `BOND_STATUS_BONDED`、`jailed=false`（protojson 缺省 false）、`tokens = 100000000000000`**，100% 投票权归队。
- `query bank total-supply` 在 **4 个 RPC 端口分别查询**结果完全一致：
  - `uzl` 精确等于 `1000000000000000`（10^15）
  - `ugame`、`umile`、`umall`、`uasset04`…`uasset10` 共 **10 个积分 denom 各自精确等于 `100000000000`**（10^11）
  - 压测交易支付的 gas 费与挂单费仅在账户/模块间转移或注入社区池/验证者分发，未销毁任何币，供应量严格守恒。

### 6.2 索引器追平与成交笔数精确对账

1. **脚本内置 PG `trades` 增量核对**（压测前 `trades_count_before = 34` 行；压测后等 Java `lag_blocks=0`）：

```json
{
  "indexer_status": {
    "chain_id": "clearpoint-dev-1",
    "synced_height": 1982,
    "chain_latest_height": 1982,
    "lag_blocks": 0
  },
  "trades_count_before_bench": 34,
  "trades_count_after_catchup": 275,
  "db_trades_delta": 241,
  "expected_new_order_matched_from_block_results": 241,
  "indexer_trades_delta_matches_chain_om": true
}
```

`trades` 净增 `275 - 34 = 241` 行，精确等于压测窗口链上新增的 **241** 笔 `order_matched` 事件——压测新增成交 **0 丢失、0 重复**。

2. **独立脚本 `verify_indexer.py full-check`**（从高度 1 全量重扫链上 `order_matched` 与 PG `trades` 双向集合差比对）：

```bash
$ python scripts/verify_indexer.py full-check
DB checkpoint last_height=1987, current chain height=1987, status API={'chain_id': 'clearpoint-dev-1', 'synced_height': 1987, 'chain_latest_height': 1987, 'lag_blocks': 0}
Scanned chain heights 1..1987 in 1.91s: chain order_matched unique keys=275, failed-tx order_matched=0
DB trades row count=275, distinct (tx_hash,event_index)=275
set diff: only_in_chain=0, only_in_db=0
SQL G1 anchor query result (tx_hash, block_height, market_id, exec_price, fill_qty, maker_order_id, taker_order_id, buyer_owner, seller_owner, event_index, tx_index):
36A197448EA09F2C19E3FAA60B200B7A6D7D4379CE2FCAD406D09934239D9689	493	ASSET04_ZL	10000	1500	6	7	clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5	clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z	24	0
PASS full-check: chain order_matched count == DB trades count == distinct keys, and G1 anchor exact (exec_price=10000, fill_qty=1500, maker_order_id=6, taker_order_id=7)
```

3. **压测后本地聚合盘口 vs 链 CLI 对账**：`compare-orderbook GAME_ZL` 与 `compare-orderbook ASSET04_ZL` 均 `PASS`，逐档一致。其中 `GAME_ZL` 压测后盘口：

```text
Chain CLI orderbook (GAME_ZL): {"bids": [{"price": "10100", "total_qty": "9000"}, {"price": "10000", "total_qty": "9000"}, {"price": "9900", "total_qty": "9000"}, {"price": "9800", "total_qty": "11000"}, {"price": "9700", "total_qty": "14000"}, {"price": "9600", "total_qty": "4000"}], "asks": [{"price": "10900", "total_qty": "1000"}, {"price": "12200", "total_qty": "4000"}, {"price": "12300", "total_qty": "11000"}, {"price": "12400", "total_qty": "1000"}, {"price": "25000", "total_qty": "2000"}, {"price": "26000", "total_qty": "1500"}]}
Java API orderbook   (GAME_ZL): （与上行逐档完全一致）
PASS compare-orderbook: GAME_ZL bids and asks levels match chain CLI 1:1
```

---

## 7. 复现命令汇总

```bash
# 压测前确保 4 节点在线、Docker PG 与 Java 索引服务运行（或只用 --no-prefund 跳过注资/单独运行）
python -u scripts/bench_orderbook.py --duration 75 --threads 4 --rate 5 \
  --timeout-duration 20s --commit-min-free-mb 180 \
  --out build/m5-bench-result.json

# 独立交叉校验（链 RPC + SQL，不调用 Java 代码）
python scripts/verify_indexer.py full-check
python scripts/verify_indexer.py compare-orderbook GAME_ZL
python scripts/verify_indexer.py compare-orderbook ASSET04_ZL
```

安全红线建议：在本机（16GB 物理内存且分页文件为 0）不要直接以高于 4–6 个线程的无保护方式猛发 CLI 压测；脚本默认保留 `--threads` 上限 8 与 `--commit-min-free-mb 180` 自动停发保护。
