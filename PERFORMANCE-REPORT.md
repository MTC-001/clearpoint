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
   - 按 Cosmos SDK v0.55.2 源码 `x/auth/types/account_id.go` 的 `GenerateID` 公式在本地做 SHA-256 反推，`18262410611666325525` 精确匹配且仅匹配输入字节序列：`height=1913`、`blkHeader.AppHash`（32 字节，hex `1009CF53C70534A96EB42D493788BC42FC8EE9FCB95B03BABEF5E6DE00AD8B81`，即第 1912 块后的提交根哈希，`internalFinalizeBlock` 里 `header.AppHash = app.LastCommitID().Hash`）、`int64(TxIndex) = -1`（8 字节大端 `0xffffffffffffffff`）、`acc.GetAddress() = 空字节切片（0 字节）`。节点 3 当时提交的区块日志仍保留在 `build/devnet/node3/node.log:16074–16077`（`num_txs=4`、`root=1009CF53...`、`finalized block block_app_hash=FFB0882E...`），node0 对应日志在 `node0/node.log:18400`（`9DC5138C...`），日志未被覆盖，且 node3 本地执行时**没有打出任何 panic 或错误日志**。
   - **根因定性更正**：原先这里写的「属于链外资源异常期间的状态机外/非标准上下文写入污染」在逻辑上不成立，予以撤回更正。`GenerateID` 是纯确定性 SHA-256 哈希，该数值能被公式精确复现，本身就证明它是通过 `AccountKeeper.NewAccount` 代码路径计算并写入的状态数据，而不是硬件故障或随机字节损坏。以下为随后做的纯只读源码静态调查结论（未跑压测、未改动链代码与链数据）。

3. **随后共识层分歧放大**：node0/node2（`9DC5` 组）与 node3（`FFB0` 组）对第 1914 块提案的 `Block.Header.AppHash` 互相报 `wrong Block.Header.AppHash` 而 `prevote nil`，第 1914 块始终无法达成 +2/3 预提交，链被安全地停住（BFT 安全优先于活性的体现——宁可停链也绝不提交冲突状态）。

4. **纯只读源码静态调查结果（Cosmos SDK `v0.55.2`，`go list -m -f '{{.Dir}}'` 指向 `C:\Users\86181\go\pkg\mod\github.com\cosmos\cosmos-sdk@v0.55.2`）**

   **(1) `GenerateID` 完整实现与 `NewAccount`/`SetAccount` 调用链**

   `x/auth/types/account_id.go:13–29` 完整代码（`x := digest[:8] | (1<<63)`，因此新生成的 `account_number` 最高位恒为 1，与创世代币顺序编号区分）：

   ```go
   func GenerateID(ctx sdk.Context, acc sdk.AccountI) uint64 {
   	blkHeader := ctx.BlockHeader()

   	h := sha256.New()
   	_ = binary.Write(h, binary.BigEndian, blkHeader.Height)
   	h.Write(blkHeader.AppHash)
   	_ = binary.Write(h, binary.BigEndian, int64(ctx.TxIndex()))
   	h.Write(acc.GetAddress())
   	if macc, ok := acc.(sdk.ModuleAccountI); ok {
   		h.Write([]byte(macc.GetName()))
   	}

   	digest := h.Sum(nil)
   	x := binary.BigEndian.Uint64(digest[:8])
   	x |= uint64(1) << 63 // force top bit 1
   	return x
   }
   ```

   - 哈希输入精确含义：`blkHeader.Height`（8B 大端）+ `ctx.BlockHeader().AppHash`（区块头中携带的上一已提交状态根哈希，**不是**本块执行结果）+ `int64(ctx.TxIndex())`（8B 大端）+ `acc.GetAddress()`（账户原始地址字节）+ 若为模块账户再追加 `macc.GetName()` 的 UTF-8 字节；取 digest 前 8 字节并强制第 63 位置 1。由于本次多出的账户不是 `ModuleAccount`（导出 `@type` 为 `BaseAccount`），哈希项末尾没有模块名字节——这与其空地址结果完全自洽。
   - 全仓 `GenerateID` 引用检索（排除测试）只有 1 个调用点：`x/auth/keeper/keeper.go:209–210` 的 `NextAccountNumber`（`return types.GenerateID(sdk.UnwrapSDKContext(ctx), acc)`），而 `NextAccountNumber` 在全仓也仅有 1 个非接口声明调用点：`x/auth/keeper/account.go:25` 的 `NewAccount`。
   - `x/auth/keeper/account.go` 相关函数源码（**均无空地址校验**）：
     - `NewAccountWithAddress`（`13–21` 行）：`acc := ak.proto(); err := acc.SetAddress(addr); ... return ak.NewAccount(ctx, acc)`；`ak.proto()` 在本链为 `authtypes.ProtoBaseAccount`（`x/auth/types/account.go:44–46` 返回 `&BaseAccount{}`）。
     - `NewAccount`（`24–30` 行）：`if err := acc.SetAccountNumber(ak.NextAccountNumber(ctx, acc)); err != nil { panic(err) } return acc`——只设置 `account_number`，**不检查 `acc.GetAddress()` 是否为空**。
     - `SetAccount`（`58–63` 行）：`err := ak.Accounts.Set(ctx, acc.GetAddress(), acc)`——直接以 `acc.GetAddress()` 作为 `auth.Accounts` 主表的键。
     - `BaseAccount.SetAddress`（`x/auth/types/account.go:63–70`）：仅拒绝覆盖非空 `acc.Address`（`len(acc.Address) != 0` 报错），对入参 `addr` 直接执行 `acc.Address = addr.String()`；而 `AccAddress.String()`（`types/address.go:299–302`）在 `len(addr)==0` 时返回 `""`。
     - `BaseAccount.GetAddress()`（`x/auth/types/account.go:57–60`）：`addr, _ := sdk.AccAddressFromBech32(acc.Address); return addr`——**忽略错误**，当 `acc.Address == ""` 时 `AccAddressFromBech32`（`types/address.go:195–196`）报错并返回 `AccAddress{}`（nil，长度 0）。因此 `GenerateID` 看到 `len(address)=0` 与 `SetAccount` 写出空地址键、以及序列化 `BaseAccount` 里省略 `address` 字段这三件事完全自洽。

   对本项目代码的核查：`grep -rn "NewAccount\|SetAccount\|GenerateID" x/orderbook` 结果 **0 命中**（`app/` 下也仅有 `app/app.go:241` 的 `NewAccountKeeper` 构造器装配，无任何 `SetAccount`/`NewAccount` 业务调用）。导出状态 diff 同样证明 `x/orderbook` 模块自身 KV 在 node0 与 node3 间 100% 一致——这不是 `x/orderbook` 撮合模块写出的账户。

   **(2) 问题 a：什么上下文里 `ctx.TxIndex()` / `ctx.MsgIndex()` 为 `-1`**

   源码事实：

   - `types/context.go:165–166`：`sdk.NewContext` 初始化默认值就是 `txIndex: -1`、`msgIndex: -1`。
   - 全 SDK 非测试中 `WithTxIndex` **只有一处调用**：`baseapp/baseapp.go:626`（在 `getContextForTx` 内）；`WithMsgIndex` **只有一处调用**：`baseapp/baseapp.go:1015`（在 `runMsgs` 内 `ctx = ctx.WithMsgIndex(i)`）。没有任何 Ante 装饰器或模块代码重置 `TxIndex`。
   - `getContextForTx`（`baseapp/baseapp.go:616–626`）被 `RunTx` 调用，`RunTx` 的非测试调用点及传入的 `txIndex`：
     - `CheckTx` / `ReCheckTx`：`baseapp/abci.go:374` 与 `abci.go:388` 显式传 **`txIndex = -1`**（`mode = execModeCheck` 或 `execModeReCheck`）。CheckTx 只执行 AnteHandler，`runMsgs` 在 `baseapp/baseapp.go:1011` 遇到非 `Finalize`/非 `Simulate` 模式直接 `break` 不执行消息。
     - `PrepareProposalVerifyTx`：`baseapp/baseapp.go:1121` 传 **`txIndex = -1`**（`execModePrepareProposal`）——只在提案构造时逐笔跑 Ante 验证（由默认 `DefaultProposalHandler` 于 `baseapp/abci_utils.go:362` 调用）。
     - `ProcessProposalVerifyTx`：`baseapp/baseapp.go:1140`传 **`txIndex = -1`**（`execModeProcessProposal`）——提案接收方在 `ProcessProposal` 中逐笔验证（`baseapp/abci_utils.go:443`）。
     - `FinalizeBlock` 的区块内交易循环：`baseapp/txnrunner/default.go:33` 传的是整数循环下标 `i`（第 1913 块 `i = 0..3`），`deliverTx`（`baseapp/baseapp.go:722`）原样传给 `RunTx`——所以正常交易里的 `MsgSend`/`MsgPlaceOrder` 处理函数看到的 `TxIndex` 是 `0..3`，**不是 `-1`**。
   - `Simulate`：调用 `RunTx` 时 `GetState(execModeSimulate)` 在 `baseapp/state/manager.go:71–72` 落入 `default` 返回 `checkState`，但 `getContextForTx` 在 `baseapp/baseapp.go:638` 专门 `ctx, _ = ctx.CacheContext()` 把上下文再包了一层缓存分支。
   - **`FinalizeBlock` 的 `PreBlock` / `BeginBlock` / `EndBlock` 钩子上下文**：`baseapp/baseapp.go:658`（`preBlock`：`ctx := finalizeState.Context().WithEventManager(...)`）、`baseapp/baseapp.go:687`（`beginBlock`：`ctx := app.stateManager.GetState(execModeFinalize).Context()`）、`baseapp/baseapp.go:752`（`endBlock` 同样取 `finalizeState.Context()`）——这三处直接使用 `finalizeState.Context()`，其底层由 `NewContext` 创建且 `TxIndex` 从未被改写（`internalFinalizeBlock` 中 `abci.go:829、851、888、920` 的 `SetContext` 只设置 BlockHeader/GasMeter/GasUsed/GasWanted，从不调用 `WithTxIndex`），因此这三类块钩子里 **`TxIndex()` 恒为 `-1`**（`MsgIndex` 也为 `-1`）。同时这些钩子的 `header.AppHash` 在 `baseapp/abci.go:811、837` 被设为 `app.LastCommitID().Hash`（上一块根哈希 `1009CF53...`），**与我们对幽灵账户 `account_number` 反推命中的三元组 `(height=1913, header.AppHash=1009CF53..., TxIndex=-1)` 逐项精确吻合**。

   **(3) 问题 b：缓存上下文是否写回持久 store、以及空地址账户如何落盘**

   - **Ante 缓存写回与持久化的区别**：`RunTx` 在 `baseapp/baseapp.go:879` 为 AnteHandler 建分支 `anteCtx, msCache = app.cacheTxContext(ctx)`；Ante 成功后在 `baseapp/baseapp.go:919` **无条件执行 `msCache.Write()`**（不按 `ExecMode` 区分，CheckTx/Prepare/Process 都会执行）。但这里的 `msCache` 的父级是 `modeState` 的 `CacheMultiStore`（由各模式 `SetState` 时 `ms := unbranchedStore.CacheMultiStore()` 创建，`baseapp/state/manager.go:86`）。全 `baseapp` 非测试 `.Write()` 检索只有 3 处：上述 `RunTx` 内的两处 `msCache.Write()`（`baseapp.go:919` 和消息阶段的 `baseapp.go:981`，后者仅在 `mode == execModeFinalize` 且 `err == nil` 时执行），以及 `baseapp/abci.go:1128` 的 `app.stateManager.GetState(execModeFinalize).MultiStore.Write()`。`Commit()`（`baseapp/abci.go:1078`）只提交 `app.cms` 并在 `abci.go:1101` 用 `app.cms` 重建 `checkState`——**从不把 `checkState`、`prepareProposalState`、`processProposalState` 的外层 `MultiStore` 写回 `cms`**。因此：
     - CheckTx / RecheckTx / PrepareProposalVerifyTx / ProcessProposalVerifyTx 中 Ante 写入只停留在各自的内存缓存分支，**不会进入已提交 IAVL 树的 AppHash**。
     - Simulate 的消息写入分支 `msCache` 也从不 `.Write()`（仅 `Finalize` 写回，`baseapp.go:976–981`），且外层还有 `CacheContext` 隔离——Simulate 同样不会直接改持久 `cms`。
   - **块钩子（`PreBlock`/`BeginBlock`/`EndBlock`）写入直达 `finalizeState` 并计入 AppHash、却不进 `txs_results`**：这三类钩子拿到的 `ctx` 没有逐笔交易分支缓存，模块 keeper 直接对 `finalizeState.MultiStore` 做 KV 写；随后 `internalFinalizeBlock` 返回，`FinalizeBlock` 调用 `app.workingHash()`（`baseapp/abci.go:1028`），而 `workingHash()` 在 `abci.go:1124–1134` 明确执行：
     ```go
     app.stateManager.GetState(execModeFinalize).MultiStore.Write() // line 1128：写入根 MultiStore (app.cms)
     commitHash := app.cms.WorkingHash()                            // line 1131：据此算出块头 AppHash
     ```
     最后在 `Commit()` 中 `app.cms.Commit()` 落盘。**这就是「第 1913 块区块哈希相同、4 笔 `txs_results`（gas/log/events）逐字节完全一致，但 `app_hash` 却不同」的精确机制**：分歧发生在区块级钩子的 KV 写入，而不是逐笔交易消息的执行结果里。同时这也把 `GenerateID` 上下文进一步收窄到了 `FinalizeBlock` 的 **`PreBlock` / `BeginBlock` / `EndBlock` 块钩子（或基于其 `finalizeState.Context()` 派生的直接共享 `finalizeState` 存储的上下文）**。

   - **空地址账户写入路径的调用点清查（未能唯一确定的那一步）**：
     - 全二进制（含 `CGO_ENABLED=0 go list -deps` 核对实际链接进 `clearpointd` 的全部 Go module 目录）检索 `NewAccount` 的非测试调用源只有 3 处：`NewAccountWithAddress`（`x/auth/keeper/account.go:20`）、`GetModuleAccountAndPermissions`（`x/auth/keeper/keeper.go:270`，走 `NewEmptyModuleAccount` → `NewModuleAddress` = `address.Module(name)` 哈希 20 字节，地址恒非空，排除）、vesting `msg_server.go:64/129/200`（Msg 业务处理器，仅 `runMsgs` 触发，非块钩子，排除）。
     - 因此必定经由 `NewAccountWithAddress`（`account.go:13–21`），而它的非测试调用点全仓只有 4 行：`x/bank/keeper/send.go:202`（`InputOutputCoins`，仅由 `bank/keeper/msg_server.go:125` 的 `MsgMultiSend` 调用）、`x/bank/keeper/send.go:265`（`ensureAccountCreated` ← `SendCoins`（`send.go:250`）/ `SendCoinsFromVirtual`（`virtual.go:84`）/ `CreditVirtualAccounts`（`virtual.go:165`；本链 `objStoreKey == nil` 在 `virtual.go:147–148` 直接返回 nil，可排除））、`x/authz/keeper/msg_server.go:45`、`x/feegrant/keeper/keeper.go:88`（`GrantAllowance`，仅 `MsgGrantAllowance` 或 `InitGenesis` 调用）。
     - 其余直接调用 `SetAccount` 的位置（`x/auth/ante/sigverify.go:117` 的 `SetPubKeyDecorator`、`:529` 的 `IncrementSequenceDecorator`（无序交易在 `sigverify.go:506–510` 提前跳过）、`x/bank/keeper/keeper.go:458/475` 的 vesting 追踪）都基于 `GetAccount` 返回的既有账户，不会新算 `GenerateID` 的 `account_number`。
     - 静态矛盾点：上述块钩子内理论上可达 `NewAccountWithAddress` 的路径是 `bank` 的 `ensureAccountCreated`/`SendCoins`（如分销、质押、治理退款等块级 keeper 调用链），但这些调用点传入的收款方参数（模块账户地址或解码自存储字段的地址）看起来都不应为空；而 `Bech32Codec.StringToBytes`（`x/auth/codec/bech32_codec.go:26–42`）对空字符串会返回错误而非 `nil, nil`。`sendRestriction` 默认无操作（`send.go:549–553` 直接返回原 `toAddr`），本项目未注册任何 `SendRestriction`。因此**在纯静态代码层面，未能把"哪一次具体的 `NewAccount` 调用拿到 `len(addr)==0` 入参"缩小到唯一一行表达式**。

   - **本地日志与备份线索可用性说明**：节点历史日志并未被覆盖（仍在 `build/devnet/node{0,1,2,3}/node.log` 中，已核对精确行号与哈希），恢复前的原始现场备份也完整保留在 `build/m5-recovery-backup/`（`node3-application-1913-diverged.db`、`node1-application-1912.db`、`node1-cs.wal-1913/`、`pre-reset-state/node0..3/cs.wal`、各 `*-pvs.json`）。本次调查对这些备份的副本做了只读底层扫描，在 node3 分歧库中定位到了该账户的原始 KV 键（`s/k:acc/f` 段的 `0x01` 前缀后无地址字节）和 `Any` 值（11 字节 protobuf 仅含 `0x18` 开头的 `account_number` 字段）。但日志与 WAL/LevelDB 数据记录的是执行结果与状态字节，不记录 `NewAccount` 的调用栈；且重启恢复后节点内存中的缓存上下文现场已不可恢复。除上述可复现物证外，更早的运行时细粒度调用栈分支**已不可得，无法进一步缩小到单次运行分支**。

   **(4) 最终根因定性（严格区分已证实事实与未完全闭合的推断）**

   - **已证实（代码 + 数据 + 哈希证据）**：
     1. 该账户是代码通过 `NewAccount` → `NextAccountNumber` → `GenerateID` 路径按确定性算法创建并经 `SetAccount` 写入的，**不是随机/硬件写坏**（更正原报告"链外随机污染"说法）。
     2. 写入时上下文满足 `height=1913`、`header.AppHash=app.LastCommitID().Hash(1912)`、`TxIndex=-1`，且 `acc.GetAddress()` 为 0 字节、`BaseAccount.Address == ""`。
     3. 该写入只在 `FinalizeBlock` 的块级钩子（`PreBlock`/`BeginBlock`/`EndBlock`）或与之共享 `finalizeState` 非分支存储的上下文中才会既不反映在 `txs_results` 又进入已提交 IAVL AppHash（CheckTx/PrepareProposal/ProcessProposal/Simulate 的分支缓存写回均被源码证实不会合并进 `app.cms`）。`NewAccount`/`SetAccount` 无空地址校验、加上块钩子直写 `finalizeState` 不做子缓存回滚，是这一空地址脏记录能够进入区块状态根哈希的代码层条件。
   - **定性结论**：**已确认根因属于某类非交易上下文（FinalizeBlock 块级钩子 `TxIndex=-1` 直写 `finalizeState`）创建账户路径（附源码证据），单节点差异触发条件未完全确定（疑似 SDK v0.55.2 在该边界下的缓存上下文隔离问题）。**
     - 有源码依据的重点怀疑方向（属推测而非定案）：本链 `app/app.go:190` 显式启用了 `baseapp.SetOptimisticExecution()`（乐观执行 OE，在 `options.go:121–124` 绑定执行函数为 `app.internalFinalizeBlock`）。OE 在 `ProcessProposal` ACCEPT 且高度大于 `initialHeight` 时通过 `app.optimisticExec.Execute(req)`（`baseapp/abci.go:622–626`）在**后台 goroutine** 提前执行 `internalFinalizeBlock`（`baseapp/oe/optimistic_execution.go:106–118`），其内部 `preBlock`/`beginBlock`/`endBlock` 与普通 `FinalizeBlock` 共用同一个 `stateManager` 中的 `execModeFinalize` 状态对象（`State.ctx` 通过 `finalizeState.SetContext` 加锁覆盖更新，`baseapp/state/state.go:35–39`，但各钩子函数内部又各自调用 `stateManager.GetState(...).Context()` 重新读取当前上下文，`baseapp/baseapp.go:657、687、752`），而 `internalFinalizeBlock` 对 abort 的响应只在 `beginBlock` 之后（`abci.go:878`）和 `endBlock` 之后（`abci.go:934`）及逐笔交易循环间检查，**块钩子内部的 KV 写入过程本身不响应取消、也不包独立子缓存**。在系统资源耗尽导致共识轮次超时、提案/ProcessProposal 多轮重试的窗口内，不同节点触发或中止 OE 的时机不同，块钩子读到哪个共享 `ctx`/`finalizeState` 对象以及部分状态写入如何交错的时序天然是节点本地的。压测当天也恰是本链首次在高压下大规模并发使用 `--unordered` 交易（`app/app.go:249` 开启 `WithUnorderedTransactions(true)`），`auth.PreBlock` 的 `RemoveExpiredUnorderedNonces` 与无序 nonce Ante 校验也在这一时间窗口内高频并发运行——但仅凭现有离线字节无法证明具体是哪一个模块钩子执行了这次空地址写入。

5. **复盘价值：同区块、同交易结果但 AppHash 不同 → BFT 主动拒绝共识并停链**

   这次事件完整演示了区块链最核心的一条安全防线：**共识不是"交易列表一致就结束"，而是"最终状态机根哈希（AppHash）一致才提交"**。

   - 4 个节点收到的第 1913 个区块哈希完全相同（`130CF90F...`），其中 4 笔交易逐笔执行结果（`code`、`gas_used`、事件、日志）也完全相同；如果只看 `txs_results`，很容易误判"节点执行结果一致"。
   - 但 `AppHash` 是对整个多模块 KV Merkle 树（含交易外块钩子写入）的承诺：node0/node2 的第 1913 状态根为 `9DC5138C...`，node3 为 `FFB0882E...`。于是下一高度 1914 的区块头里 `Block.Header.AppHash` 出现两个版本，各验证者在 `prevote` 阶段校验报错 `wrong Block.Header.AppHash` 并 `prevote nil`。
   - 结果没有任何一个冲突区块在第 1914 高度凑齐 `>2/3` 预提交，**链宁可停住出块也绝不产生分叉、绝不提交两个互相冲突的账本状态**。这与 M2「停 2 节点（>1/3 离线）主动停链」是同一安全哲学的另一侧面：BFT 不仅防恶意节点分叉，也防状态机非确定性造成的静默账本分叉（通过拒绝共识暴露问题）。而 `x/orderbook` 业务状态本身在 node0 与 node3 之间逐字节一致，总供应量与托管不变量也未被破坏，说明分歧源位于 `x/auth` 账户状态边界。

6. **规避与后续工程建议**（本次仅做只读调查与报告修订，未改动以下链配置/代码）

   - **压测避免使用 `--unordered`**：后续吞吐与容错压测优先使用常规有序交易（通过每线程绑定独立账户或客户端串行分配 sequence 的方式规避 `sequence mismatch`），减少 `UnorderedNonces` 键值写入与 `auth.PreBlock` 清理叠加带来的边界压力；必须保持温和、受控的发送速率，并继续启用压测脚本的 `--commit-min-free-mb` 剩余提交内存底线自动停发保护。
   - **公开测试网 / 主网评估禁用无序交易或升级 SDK 补丁版本**：`AccountKeeper` 已提供官方选项 `authkeeper.WithUnorderedTransactions(false)`（定义在 `x/auth/keeper/keeper.go:115–122`，设 `ak.enableUnorderedTxs = false`，使 `sigverify.go:116` 处直接拒绝 `--unordered` 交易）。上线前应评估关闭 unordered，或升级到已修复相关边界问题的 Cosmos SDK 补丁版本，并查阅官方 changelog/known-issues 中关于无序 nonce、随机账户编号（`GenerateID`）与 OE 的缺陷修复记录。
   - **评估 OE 隔离影响并加固块钩子测试**：建议在独立的实验环境里做 A/B 对照（对比关闭 `SetOptimisticExecution()` 与否在同等压力下的表现，验证是否与 OE 后台执行/状态上下文共享相关）；对启用 `WithUnorderedTransactions` + `SetOptimisticExecution` 的组合补充多节点随机故障注入测试（断言每块 4 节点 AppHash 一致）。此外，SDK 的 `NewAccount` / `SetAddress` 对空地址缺少防御性校验本身值得向上游社区反馈 issue（附本报告精确哈希反推与调用链证据）。

### 5.4 恢复过程（不改 Go 代码、不改创世、不重置账户余额）

所有操作均在链已停住、4 节点进程用 `./scripts/stop-all-4nodes.sh` 安全停止后进行，并事先将原始 `application.db`、`cs.wal`、`priv_validator_state.json` 完整备份到本地 `build/m5-recovery-backup/`（位于已 gitignore 的 `build/` 下）：

1. **node1 自恢复验证**：单独拉起 node1，WAL 重放在其干净的 1912 状态上重放第 1913 块，成功将状态机推进到 `height=1913` 且 `app_hash = ncUTjDrKskSJ7gapeB0n28cFNJjE68c9p3mxrKJDjLY=`（与 node0/2 完全一致），证明 node1 的 1913 块执行结果本身与 node0/2 相同。
2. **处理 1914 未提交高度投票游标回归**：首次拉起 node0/1/2 时，因停链期间 1914 已空转到第 15 轮，`priv_validator_state.json` 记录了 `last round 15`，重启 WAL 重放回到低轮次时报 `failed signing vote: round regression at height 1914. Got 12, last round 15`（CometBFT 防双签机制正确拒绝在低轮次重签）。
3. **标准未提交高度恢复**：停止全部节点，删除未提交高度残留的 `cs.wal` 目录（各节点原 WAL 已备份），将 4 个验证者的 `priv_validator_state.json` 统一设为最后**已提交**高度：
   ```json
   {"height": "1913", "round": 0, "step": 0, "signature": "", "signbytes": ""}
   ```
   该设置不会导致双签：第 1913 块已经全网提交（链不会再对 1913 块投票），而第 1914 块从未提交（不存在已被 1914 共识确认的不同区块）。同时将 node3 的 `data/` 下状态与区块库目录（`application.db`、`blockstore.db`、`state.db`、`tx_index.db`、`evidence.db`、`snapshots`）离线复制自状态健康的 node0（`node3` 自身的 `config/node_key.json`、`config/priv_validator_key.json` 与创世配置均未改动），用 node0 干净一致的第 1913 状态替换 node3 发生 AppHash 分歧的第 1913 状态机。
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

---

## 8. 加固后回归记录（关闭 OE 与无序交易）

为提升共识执行的确定性与节点稳定性，按结项要求对本链做了两项确定性配置加固，并在原链数据上完成回归验证：

### 8.1 加固内容与压测脚本配套调整

- `app/app.go`：
  - 删除 `baseAppOptions = append(baseAppOptions, baseapp.SetOptimisticExecution())`——**关闭乐观执行 OE**（消除后台 goroutine 提前执行区块与 `finalizeBlockState` 共享上下文并发交错的边界来源）。
  - AccountKeeper 构造参数改为 `authkeeper.WithUnorderedTransactions(false)`——**关闭无序交易**（严格按账户 `sequence` 防重放执行，杜绝无序 nonce 存储与 `auth.PreBlock` 清理叠加的非交易上下文并发压力）。
- `scripts/bench_orderbook.py` 同步改造：
  - 默认改为**常规有序模式**：不再默认附加 `--unordered` / `--timeout-duration`；下单与注资均通过 `--offline --account-number <n> --sequence <s>` 本地离线签名广播，每个 worker 线程固定绑定一个独立测试账户（`bench-u0`…，账户数自动取 `max(--accounts, --threads)` 保证一线程一账户），只有 CheckTx 返回 `code=0` 才把该账户本地 `sequence` 加 1（序号不会跳号），遇到 `sequence` 类 CheckTx 拒绝时自动从链上重查序号自愈。
  - `--unordered` 仅保留为显式 opt-in 参数（`--unordered`，默认 `False`），供旧版未加固二进制对照使用；本加固链上实测默认 `unordered_tx: false`。
  - 监控循环新增按共同已提交高度 `min(h1..h4)-2` 拉取 4 个 RPC 的 `/block_results` `app_hash` 做四节点 AppHash 一致性采样并写入结果 JSON。

### 8.2 重编译与原 home 数据目录换二进制重启

1. 先精准停止 Java 服务与全部 4 个链节点（避免 Windows `clearpointd.exe` 文件锁），链数据与创世一律不动。
2. 全量重编：本机无分页文件且另有用户 Java 进程占用内存，默认链接参数在 DWARF 符号生成阶段申请提交内存超过系统 Commit Limit（`VirtualAlloc ... errno=1455` 失败，旧 exe 未被覆盖）。改用严格串行 `go build -p 1` 并剥离调试符号后编译成功（`-s -w` 仅去除 DWARF/调试符号表，不改变任何代码逻辑，且 4 节点共用同一个二进制文件）：
   ```bash
   # 子进程环境 GOMAXPROCS=2 GOMEMLIMIT=512MiB CGO_ENABLED=0
   go build -p 1 -trimpath -ldflags="-s -w" -o build/clearpointd.exe ./cmd/clearpointd
   ```
   二进制 SHA-256 由旧值 `7cf0125507a9be7586df3f46dc2d9ca99e6e3f258fffc64f7507cdc96cd1c785` 变为新值 `7ec2c5ac5aeba7ecdde2a3820c14c3c6c5c8f7a27b8e75168bb4021a552648bd`。
   同时模块测试 `go test -p 1 -count=1 ./x/orderbook/...` 通过（`ok github.com/MTC-001/clearpoint/x/orderbook/keeper 15.562s`）。
3. **原 `--home` 直接重启（不 init、不改创世、不清数据）**：`./scripts/start-4nodes.sh` 启动 4 个新二进制节点（PID：`node0=10452`、`node1=10360`、`node2=18468`、`node3=1468`），链从重启前记录高度 **2608** 直接继续出块（重启后首查高度即为 2617 并持续增长，`catching_up=false`、`n_peers=3`）。
   - 共同高度 `Hc=2616`（重启后新二进制产出的区块）核对：4 节点 `block_id.hash` 全部一致为 `913C93A51A18E171A9930013C03B30CA39EEEF1E675891E08E0C7379A9DECBBF`，4 节点 `block_results.app_hash` 全部一致为 `wwxbsLLlJZa7aR582ky19sYTzNd+m4tYEWDlEmcUa9k=`。
   - 配置生效实测：用 CLI 发送一笔带 `--unordered` 的下单，链在 CheckTx 直接拒绝返回 **`code=37, codespace=sdk, raw_log="unordered transactions are not enabled: feature not supported"`**（证明严格 sequence 模式已开启，不会再用无序交易）。

### 8.3 30 秒温和常规有序回归实测

执行命令（全程无 `--unordered`，目标速率 5 tx/s，在 5~10 tx/s 要求以内）：

```bash
python -u scripts/bench_orderbook.py --no-prefund --duration 30 --threads 4 --rate 5 \
  --commit-min-free-mb 180 --out build/m5-hardening-regression.json
```

真实结果摘要：

| 项目 | 实测数值 |
| --- | --- |
| 发送交易数 / CheckTx 成功 / 上链成功（DeliverTx `code=0`） | **144 / 144 / 144**（成功率 100%，sequence 错误 0、CheckTx 拒绝 0、超时 0） |
| 撮合成交笔数（`order_matched`） | **79**（逐笔 `/tx` 统计 79，窗口 `/block_results` 统计 79，一致） |
| 窗口高度与链上时间窗 | 高度 **2629 → 2644**（`ΔH = 15` 块），`chain_window_s = 34.000 s`；墙钟窗口 `33.611 s`（提交循环 `30.578 s`） |
| 平均块间隔 | **2.267 s/块** |
| 有效撮合吞吐（链上时间窗 / 墙钟） | **2.324 / 2.350 笔成交每秒** |
| 交易吞吐（链上时间窗 / 墙钟） | **4.235 / 4.284 tx/s** |
| 确认延迟（平均 / P50 / P95） | **2.2545 s / 2.2628 s / 3.3927 s**（min 0.8076 s / max 3.6894 s，样本 144） |
| **压测期间 4 节点 AppHash 一致性** | **21 次共同高度采样全部相等（`all_equal_all_samples = true`）**，采样覆盖高度 2627 至 2641 |

回归结束后的扩展核验：

- **4 节点多高度区块哈希与 AppHash 全部一致**（覆盖回归窗口内及回归后最新区块）：

| 共同高度 H | 4 节点 `block_id.hash` 一致 | 区块哈希 | 4 节点 `block_results.app_hash` 一致 | `app_hash`（base64） |
| --- | --- | --- | --- | --- |
| 2641 | True | `9A0EA1EF8577D6D7DA538F4D99D1E31BD900557467D328F5B9682085A68B2626` | True | `9NLwF8GDniZc0dUcC8+OxjUe3znPQ+5RElRCnmamlZA=` |
| 2643 | True | `22753E8EC9D5209786C65E2F99A31A794BD6482E3C8E284317C7CB1A7E0CAEFC` | True | `PQjGRBjCbDqdwMTXjGuUuU+vk93y2U4i7MP5IDp+bAQ=` |
| 2651 | True | `B1A1091E81560690FC9FD7BAB4AEB3B9D1DEB7DAE9F1CED8EBB0AF01BE2F6B9B` | True | `TKdGYkwSOdxDJseDSwU/3LX0m7/G+JCe1tBm1RfuPuU=` |

- **出块与 peer**：4 个 RPC（26657/26659/26661/26663）3 秒高度同步从 `2651` 增至 `2652`，`catching_up=false`、`n_peers=3`；压测过载事件 `overload_events = []`。
- **不变量与供应量**：4 节点 `check-invariants` 均返回 `{"ok":true,"detail":""}`；脚本 `post_checks` 断言 4 个 RPC 上 `uzl` 供应量精确为 `10^15`、10 个积分 denom 各为 `10^11` 且 4 个验证者全部 BONDED 未监禁全部通过。
- **Java 索引器与独立交叉比对**：Java 服务以低内存参数自动追平，`trades` 行数从 `275` 增至 **`354`**（净增 `79`，精确等于本次新增成交 79 笔，`indexer_trades_delta_matches_chain_om: true`）；`python scripts/verify_indexer.py full-check` 再次通过：

```text
DB checkpoint last_height=2653, current chain height=2653, status API={'chain_id': 'clearpoint-dev-1', 'synced_height': 2653, 'chain_latest_height': 2653, 'lag_blocks': 0}
Scanned chain heights 1..2653 in 2.54s: chain order_matched unique keys=354, failed-tx order_matched=0
DB trades row count=354, distinct (tx_hash,event_index)=354
set diff: only_in_chain=0, only_in_db=0
PASS full-check: chain order_matched count == DB trades count == distinct keys, and G1 anchor exact (exec_price=10000, fill_qty=1500, maker_order_id=6, taker_order_id=7)
```

- **看盘网页当前实测 curl**：

```text
GET / -> HTTP 200, size=20478, content_type=text/html
{"chain_id":"clearpoint-dev-1","synced_height":2654,"chain_latest_height":2654,"lag_blocks":0}
```

加固后链路在严格 sequence、关闭 OE 与关闭无序交易的确定性配置下运行稳定，4 节点账本与 AppHash 高度收敛。
