# ClearPoint M2 验收报告：四节点 BFT 容错与停链边界实测

- 链 ID：`clearpoint-dev-1`｜二进制：`build/clearpointd.exe`（`version` 输出 `0.1.0-m1`）
- 技术栈：Cosmos SDK `v0.55.2` + CometBFT `v0.40.0`（未接 IBC / 跨链桥 / EVM，未编写 `x/orderbook` 代码）
- 测试环境：Windows x86_64 + Git Bash（MSYS2）+ Python 3.12

**当前进程状态（报告收尾时明确声明）**：**验收结束后保留了全部 4 个节点进程在线**（当前实时 PID 见下方端口与 PID 对照表），方便手动通过 4 个 RPC 端口查询。一键停止全部 4 个节点的命令为：

```bash
./scripts/stop-all-4nodes.sh        # 依次按各节点 pid 文件精准 taskkill，不按进程名全杀
```

---

## 1. 第 0 步：清理残留进程与 git PATH

真实命令输出：

```text
$ taskkill.exe //F //IM clearpointd.exe
ERROR: The process "clearpointd.exe" not found.   （此前已无残留节点进程）

$ tasklist //FI "IMAGENAME eq clearpointd.exe"
INFO: No tasks are running which match the specified criteria.

netstat 检查 26656~26663 / 9090~9093 端口：
OK: target P2P/RPC/gRPC ports are free

$ export PATH="/c/Users/86181/tools/mingit/cmd:/c/Users/86181/tools/git-full/cmd:$PATH"
$ which git
/c/Users/86181/tools/mingit/cmd/git
$ git --version
git version 2.56.1.windows.2
```

- 会话内 `git` 使用 MinGit（`/c/Users/86181/tools/mingit/cmd`）。
- 所有节点启动/停止脚本（`start-4nodes.sh`、`stop-node.sh`、`stop-all-4nodes.sh`）只依赖 `python`（标准库）、`clearpointd.exe`、`curl`、`tasklist`/`taskkill`，**不依赖 git，也不写死临时 PATH**，重启后可直接运行。

## 2. 第 1 步：devnet 关闭罚没与离线监禁参数（持久生效于脚本）

修改了 `scripts/patch_genesis.py` 与 `scripts/init-devnet.sh`，以后每次执行 `init-devnet.sh`（N=1 或 N=4）都会自动写入并自检：

- `app_state.slashing.params`（SDK v0.55 中罚没参数位于 **slashing** 模块而非 staking）：
  - `slash_fraction_double_sign = "0.000000000000000000"`
  - `slash_fraction_downtime = "0.000000000000000000"`
  - `min_signed_per_window = "0.000000000000000000"`（签比例不可能 < 0，永不触发离线 jailing）
- `x/slashing` 模块本身**保留正常挂载**（`app/app.go` 中 keeper、module、store key 均保留；在线 `clearpointd query slashing params` 能正常返回参数即证明模块仍在运行），仅改参数。
- `app_state.gov.params` 防销毁：`burn_vote_quorum=false`、`burn_proposal_deposit_prevote=false`、`burn_vote_veto=false`、`proposal_cancel_ratio="0.000000000000000000"`。
- `staking.params.bond_denom = "uzl"`，`unbonding_time = "300s"` 保持不变（脚本断言核验）。
- 两个脚本均已加入指定注释原文：
  `本地 devnet 为隔离测试纯 BFT 网络容错已关闭 slashing 罚没与离线监禁，公开测试网或主网严禁关闭该安全机制`

创世文件中打印核对输出：

```text
[init-devnet] verified gen_txs=4, no mint/crisis, zero slashing & zero deposit-burn params
[init-devnet] genesis slashing.params.slash_fraction_double_sign = 0.000000000000000000
[init-devnet] genesis slashing.params.slash_fraction_downtime = 0.000000000000000000
[init-devnet] genesis slashing.params.min_signed_per_window = 0.000000000000000000
```

### 本机多节点 P2P 互联的关键参数修正（真实排障记录）

首次未改 `allow_duplicate_ip` 时，4 个节点同以 `127.0.0.1` 作为源 IP 互拨，CometBFT 默认 `allow_duplicate_ip = false` 将跨对连接以 `duplicate CONN` 拒绝，网络分裂成 `{node0,node1}` 与 `{node2,node3}` 两个孤立的 2 节点对（各只有 1 个 peer，高度停在 0）。在 `scripts/patch_genesis.py` 的 `config.toml` 补丁中加入 `allow_duplicate_ip = true` 后，4 节点两两全互联（每个节点 `n_peers = 3`），立即正常出块。

## 3. 第 2 步：四节点创世生成与硬性校验

执行命令：`SKIP_BUILD=1 ./scripts/init-devnet.sh 4`（Go 源码未改动，跳过重新编译；脚本也支持不加 `SKIP_BUILD` 正常编译）。

硬性检查结果（真实终端输出）：

```text
$ sha256sum build/devnet/node*/config/genesis.json
6a1913a712aec1161e92a624e47147256b0e3ef78eddca30510d3b17f56fa116 *build/devnet/node0/config/genesis.json
6a1913a712aec1161e92a624e47147256b0e3ef78eddca30510d3b17f56fa116 *build/devnet/node1/config/genesis.json
6a1913a712aec1161e92a624e47147256b0e3ef78eddca30510d3b17f56fa116 *build/devnet/node2/config/genesis.json
6a1913a712aec1161e92a624e47147256b0e3ef78eddca30510d3b17f56fa116 *build/devnet/node3/config/genesis.json

PASS: 4 genesis.json byte-identical, sha256 = 6a1913a712aec1161e92a624e47147256b0e3ef78eddca30510d3b17f56fa116
PASS: gentx self-stakes = ['100000000000000', '100000000000000', '100000000000000', '100000000000000'] denom = {'uzl'}
node0: chain_id=clearpoint-dev-1 gentxs=4 slashing3=('0.000000000000000000', '0.000000000000000000', '0.000000000000000000')
node1: chain_id=clearpoint-dev-1 gentxs=4 slashing3=('0.000000000000000000', '0.000000000000000000', '0.000000000000000000')
node2: chain_id=clearpoint-dev-1 gentxs=4 slashing3=('0.000000000000000000', '0.000000000000000000', '0.000000000000000000')
node3: chain_id=clearpoint-dev-1 gentxs=4 slashing3=('0.000000000000000000', '0.000000000000000000', '0.000000000000000000')

--- node0 validate-genesis ---
File at build\devnet\node0\config\genesis.json is a valid genesis file
--- node1 validate-genesis ---
File at build\devnet\node1\config\genesis.json is a valid genesis file
--- node2 validate-genesis ---
File at build\devnet\node2\config\genesis.json is a valid genesis file
--- node3 validate-genesis ---
File at build\devnet\node3\config\genesis.json is a valid genesis file
```

`persistent_peers` 配置核验（`comet show-node-id` 获取真实 node_id，各自只含其余 3 个节点，`addr_book_strict = false`）：

| 节点 | 本节点 `node_id` | P2P laddr | RPC laddr | `persistent_peers`（3 个其他节点） |
| --- | --- | --- | --- | --- |
| node0 | `40a31187912c2d9756ffcf4ce27d4ef5232c11d3` | `tcp://0.0.0.0:26656` | `tcp://127.0.0.1:26657` | `60544354...@127.0.0.1:26658,12c0b18b...@127.0.0.1:26660,dc8be4bf...@127.0.0.1:26662` |
| node1 | `605443547dbcb48c1234d5c07855827d322f7446` | `tcp://0.0.0.0:26658` | `tcp://127.0.0.1:26659` | `40a31187...@127.0.0.1:26656,12c0b18b...@127.0.0.1:26660,dc8be4bf...@127.0.0.1:26662` |
| node2 | `12c0b18b4acf640c7b06a48d02a6de5806ed3a60` | `tcp://0.0.0.0:26660` | `tcp://127.0.0.1:26661` | `40a31187...@127.0.0.1:26656,60544354...@127.0.0.1:26658,dc8be4bf...@127.0.0.1:26662` |
| node3 | `dc8be4bf606a4581732df722da955ff8f4626839` | `tcp://0.0.0.0:26662` | `tcp://127.0.0.1:26663` | `40a31187...@127.0.0.1:26656,60544354...@127.0.0.1:26658,12c0b18b...@127.0.0.1:26660` |

脚本断言验证：每个节点的 peer 数均为 3、均不包含自身 node_id、端口列表恰为其余 3 个节点的 P2P 端口、`addr_book_strict = false`。gRPC 端口为 `9090/9091/9092/9093`（app.toml 已改），默认 `grpc-web` 关闭避免端口冲突，`pprof_laddr` 置空避开本机 6060 占用。

## 4. 第 3 步：精准启停脚本与端口/PID 对照

- 启动：`./scripts/start-4nodes.sh`（无参启动全部 4 个；`./scripts/start-4nodes.sh node2 node3` 只启动指定节点）。启动通过 `scripts/devnet_proc.py` 以 Windows 分离进程方式拉起 `clearpointd start --home <原有目录>`，并把 **真实 Windows PID** 写入 `build/devnet/node<i>.pid`（Git Bash `$!` 在 MSYS 下是包装进程 PID，直接写 `$!` 会导致按 PID 结束失败，这里专门规避）。
- 停止：`./scripts/stop-node.sh node3`（支持传 `node3` 或 `3`）——只读取该节点自己的 pid 文件，先核验该 PID 确实是 `--home` 指向本节点的 `clearpointd.exe`，再执行 `taskkill.exe //PID <PID> //F`，绝不按进程名 `clearpointd.exe` 全杀。停止后确认目标 PID 消失、目标 RPC 端口不可达，并打印其余仍在运行的 `clearpointd` 进程证明未被误杀。

### 当前在线节点端口与 PID 对照表（报告写完时实测）

| 节点 | 目录 `--home` | P2P 端口 | RPC 端口 | gRPC 端口 | 当前在线真实 Windows PID（pid 文件内容） | 场景期间 PID 轨迹 |
| --- | --- | --- | --- | --- | --- | --- |
| node0 | `build/devnet/node0` | 26656 | 26657 | 9090 | **6676** | 12188（场景 0–2）→ 最后重拉为 6676 |
| node1 | `build/devnet/node1` | 26658 | 26659 | 9091 | **16172** | 15468（场景 0–2）→ 最后重拉为 16172 |
| node2 | `build/devnet/node2` | 26660 | 26661 | 9092 | **3680** | 3532（场景 0–1）→ 20648（场景 3 恢复）→ 最后重拉为 3680 |
| node3 | `build/devnet/node3` | 26662 | 26663 | 9093 | **21516** | 2732（场景 0，场景 1/2 停机）→ 25400（场景 3 恢复）→ 最后重拉为 21516 |

## 5. 场景 0：四节点健康启动核验

启动命令 `./scripts/start-4nodes.sh` 输出：

```text
start timestamp: 2026-12-28 12:31:27
started node0 -> PID=12188 (real Windows PID), home=build/devnet/node0, RPC=127.0.0.1:26657, pid_file=build/devnet/node0.pid
started node1 -> PID=15468 (real Windows PID), home=build/devnet/node1, RPC=127.0.0.1:26659, pid_file=build/devnet/node1.pid
started node2 -> PID=3532 (real Windows PID), home=build/devnet/node2, RPC=127.0.0.1:26661, pid_file=build/devnet/node2.pid
started node3 -> PID=2732 (real Windows PID), home=build/devnet/node3, RPC=127.0.0.1:26663, pid_file=build/devnet/node3.pid
clearpointd process count = 4
```

各 RPC `/status` 间隔 5 秒轮次输出（为同时满足“间隔 5 秒两轮”与“同步增长至 10 以上”，给出初始两轮与补充的 14→16 两轮，全部为真实测量）：

| 轮次（时间戳） | RPC 26657 | RPC 26659 | RPC 26661 | RPC 26663 | chain_id / catching_up |
| --- | --- | --- | --- | --- | --- |
| 第 1 轮（12:31:49） | 7 | 7 | 7 | 7 | 全部 `clearpoint-dev-1` / 全部 `False` |
| 第 2 轮（12:31:54，间隔 5s） | 9 | 9 | 9 | 9 | 全部 `clearpoint-dev-1` / 全部 `False` |
| 补充第 A 轮（12:32:05） | 14 | 14 | 14 | 14 | 全部 `clearpoint-dev-1` / 全部 `False` |
| 补充第 B 轮（12:32:10，间隔 5s） | 16 | 16 | 16 | 16 | 全部 `clearpoint-dev-1` / 全部 `False` |

```text
=== peer counts per RPC ===
RPC 26657 n_peers=3
RPC 26659 n_peers=3
RPC 26661 n_peers=3
RPC 26663 n_peers=3

=== query staking validators via node0 RPC ===
node0 clearval12ta0zr9qmcmpt023t05afh6jks2y8lhxktk2w2 BOND_STATUS_BONDED tokens=100000000000000 jailed=false
node1 clearval17k5qag7c3ftawrfucm9rerjwcjtlfcm08kt2en BOND_STATUS_BONDED tokens=100000000000000 jailed=false
node2 clearval1v8pdz27wyhysan00vamar4j9vny8flgw92rt8z BOND_STATUS_BONDED tokens=100000000000000 jailed=false
node3 clearval1kkejtkpkqr4rd2vdp9afyqvvwzt0sunqa3rqcg BOND_STATUS_BONDED tokens=100000000000000 jailed=false
PASS: 4 validators all BOND_STATUS_BONDED, tokens=100000000000000, jailed=false (protojson default false)
```

## 6. 场景 1：停 1 个节点（离线 25%），剩余 75% 继续出块并成交

### 6.1 精准停 node3

```text
$ ./scripts/stop-node.sh node3
stopping node3 only: taskkill //PID 2732 //F (RPC port 26663)
SUCCESS: The process with PID 2732 has been terminated.
OK: node3 stopped (PID 2732 gone, RPC 26663 unreachable)
Remaining clearpointd processes (must NOT include node3):
clearpointd process count = 3
  PID=3532 home=E:\project\clearpoint\build\devnet\node2
  PID=12188 home=E:\project\clearpoint\build\devnet\node0
  PID=15468 home=E:\project\clearpoint\build\devnet\node1

node3 RPC 26663 unreachable: OK
node0/1/2 RPC alive check:
RPC 26657 reachable, height=24
RPC 26659 reachable, height=24
RPC 26661 reachable, height=24
```

### 6.2 15 秒高度窗口（t = 0、5、10、15 秒）查询 node0 与 node1

| 目标相对时间 | 实际相对秒 | 本地时间戳 | node0 (26657) 高度 | node1 (26659) 高度 | 两者 latest_block_hash 是否相同 |
| --- | --- | --- | --- | --- | --- |
| 0 s | 0.000 | 12:33:10 | 37 | 37 | True |
| 5 s | 5.001 | 12:33:15 | 39 | 39 | True |
| 10 s | 10.001 | 12:33:20 | 40 | 40 | True |
| 15 s | 15.000 | 12:33:25 | 42 | 42 | True |

高度序列：node0 = `[37, 39, 40, 42]`，node1 = `[37, 39, 40, 42]`，每个采样点两节点高度和区块哈希完全一致且严格递增。

补充说明（真实观测）：首个窗口曾测得 `[25, 27, 27, 29]`，查看共识日志确认是因为高度 28 的 Round 0 指定 proposer 恰好是离线的 node3，CometBFT 按 BFT 规则等待 `timeout_propose`（3s）超时后进入 Round 1 由在线节点提案成功。离线节点当 proposer 时个别槽位间隔变长属于预期行为，窗口总体高度持续上涨。

### 6.3 node3 停机期间提交跨账户转账

发送方 faucet = `clear1nj968gce90sgnp5hx32keza0aelgl65aarhfmt`（初始 `uzl = 100000000000000`）；
收款方用户 A（keyring 中 `user-a`）= `clear1nlu3rseukm3jgza90h2cdt9mxlwrw4sgnss3e3`（初始 `uzl = 0`）。

命令与返回：

```text
$ ./build/clearpointd.exe tx bank send faucet clear1nlu3rseukm3jgza90h2cdt9mxlwrw4sgnss3e3 10000000uzl \
    --from faucet --keyring-backend test --keyring-dir build/devnet/keyring \
    --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 1000uzl --gas 200000 --yes --output json
Broadcast response: {"height":"0","txhash":"BA10B0776C655A4501EB1B77A06181402138740F756853C5FEFB647964C5CC06","codespace":"","code":0,...}

$ ./build/clearpointd.exe query tx BA10B0776C655A4501EB1B77A06181402138740F756853C5FEFB647964C5CC06 --node tcp://127.0.0.1:26657 --output json
CLI query tx: txhash=BA10B0776C655A4501EB1B77A06181402138740F756853C5FEFB647964C5CC06 H_tx=44 code=0 gas_used=89182

--- 等高度超过 H_tx 至少 3 个区块 ---
node0 height=48 > H_tx(44) + 3 OK
```

### 6.4 三个在线节点分别查询收付款余额核对

```text
RPC 26657 A balances:      {"balances":[{"denom":"uzl","amount":"10000000"}],"pagination":{"total":"1"}}
RPC 26657 FAUCET balances: {"balances":[{"denom":"uzl","amount":"99999989999000"}],"pagination":{"total":"1"}}
RPC 26659 A balances:      {"balances":[{"denom":"uzl","amount":"10000000"}],"pagination":{"total":"1"}}
RPC 26659 FAUCET balances: {"balances":[{"denom":"uzl","amount":"99999989999000"}],"pagination":{"total":"1"}}
RPC 26661 A balances:      {"balances":[{"denom":"uzl","amount":"10000000"}],"pagination":{"total":"1"}}
RPC 26661 FAUCET balances: {"balances":[{"denom":"uzl","amount":"99999989999000"}],"pagination":{"total":"1"}}
PASS: node0/1/2 balances byte-identical (sorted JSON) and deltas exact
```

核对：A 的 `uzl` 从 `0 → 10000000`（精确 +10 ZL）；faucet 从 `100000000000000 → 99999989999000`（减少 `10001000` = 转账 `10000000` + 手续费 `1000`）；A 的积分 denom 无变动。此时 node3 离线未查询。

## 7. 场景 2：再停第 2 个节点（累计离线 50% > 1/3），停链不分叉

### 7.1 在 node3 保持停机的前提下只停 node2

```text
before stop node2 timestamp: 2026-12-28 12:34:00
$ ./scripts/stop-node.sh node2
stopping node2 only: taskkill //PID 3532 //F (RPC port 26661)
SUCCESS: The process with PID 3532 has been terminated.
OK: node2 stopped (PID 3532 gone, RPC 26661 unreachable)
Remaining clearpointd processes (must NOT include node2):
clearpointd process count = 2
  PID=12188 home=E:\project\clearpoint\build\devnet\node0
  PID=15468 home=E:\project\clearpoint\build\devnet\node1

tasklist //FI "IMAGENAME eq clearpointd.exe":
clearpointd.exe               12188 Console                    2    130,284 K
clearpointd.exe              15468 Console                    2    130,480 K

PASS: only node0 and node1 processes are alive
stopped node RPC 26661 unreachable: OK
stopped node RPC 26663 unreachable: OK
```

### 7.2 连续 15 秒（t = 0、5、10、15 秒）高度与区块哈希停滞观测

停掉 node2 后先等 5 秒让在途轮次落定，然后采样：

| 目标相对时间 | 本地时间戳 | node0 (26657) latest_block_height | node1 (26659) latest_block_height | 两者 `latest_block_hash` | 两节点是否完全一致 |
| --- | --- | --- | --- | --- | --- |
| 0 s | 2026-12-28 12:34:08 | 52 | 52 | `CAFAE5437B6930FBC3A92A4461003AE2A14E2529A467839AD4CA4F3BD2642965` | True |
| 5 s | 2026-12-28 12:34:13 | 52 | 52 | 同上 `CAFAE543...962965` | True |
| 10 s | 2026-12-28 12:34:18 | 52 | 52 | 同上 | True |
| 15 s | 2026-12-28 12:34:23 | 52 | 52 | 同上 | True |

断言输出：

```text
PASS: H_stop=52 identical across all 8 samples on both nodes with identical latest_block_hash (no fork, liveness halted at 50% online)
```

剩余投票权 50% < 2/3（66.67%），链严格停在 `H_stop = 52` 不再出块，且两个存活节点对最新区块哈希的认知完全一致（保安全、不分叉）。

## 8. 场景 3：恢复两节点、自动追块、账本与验证者一致

### 8.1 复用原 `--home` 恢复 node2 与 node3（禁止 reset / 重新 init）

```text
restart timestamp: 2026-12-28 12:34:39
$ ./scripts/start-4nodes.sh node2 node3
started node2 -> PID=20648 (real Windows PID), home=build/devnet/node2, RPC=127.0.0.1:26661, pid_file=build/devnet/node2.pid
started node3 -> PID=25400 (real Windows PID), home=build/devnet/node3, RPC=127.0.0.1:26663, pid_file=build/devnet/node3.pid

$ sha256sum 比对 4 个 genesis.json（重启前后 diff）
PASS: genesis.json sha256 unchanged across node2/node3 restart
```

未执行 `unsafe-reset-all`、未重新执行 `init-devnet`、未覆盖 `genesis.json`，4 份 genesis 哈希在重启前后仍为同一个 `6a1913a7...`。

### 8.2 最多 60 秒内轮询追平（真实采样）

`H_stop = 52`：

```text
t=  0.0s (12:34:46) rpc26657=54(catching_up=false) rpc26659=54(catching_up=false) rpc26661=54(catching_up=false) rpc26663=52(catching_up=true)
t=  2.1s (12:34:48) rpc26657=55(catching_up=false) rpc26659=55(catching_up=false) rpc26661=55(catching_up=false) rpc26663=55(catching_up=false)
3s-later follow-up heights: {'26657': 56, '26659': 56, '26661': 56, '26663': 56}
PASS: all 4 nodes caught up past H_stop within 60s and are producing blocks
```

node3 刚连上时 `catching_up=true` 高度为 52，通过区块同步在 2.1 秒内追平到 55，随后 4 节点同步推进到 56（均超过 `H_stop=52`）。最终证据核验时高度已达到 62–63 且 `catching_up` 全部为 `false`。

### 8.3 证据 1：场景 1 交易账户余额在 4 个节点完全一致

命令（对 4 个端口分别执行）：

```bash
clearpointd query bank balances clear1nlu3rseukm3jgza90h2cdt9mxlwrw4sgnss3e3 --node tcp://127.0.0.1:<RPC_PORT> --output json
clearpointd query bank balances clear1nj968gce90sgnp5hx32keza0aelgl65aarhfmt --node tcp://127.0.0.1:<RPC_PORT> --output json
```

真实输出（4 个端口逐字相同）：

```text
RPC 26657 A balances:      {"balances":[{"denom":"uzl","amount":"10000000"}],"pagination":{"total":"1"}}
RPC 26657 faucet balances: {"balances":[{"denom":"uzl","amount":"99999989999000"}],"pagination":{"total":"1"}}
RPC 26659 A balances:      {"balances":[{"denom":"uzl","amount":"10000000"}],"pagination":{"total":"1"}}
RPC 26659 faucet balances: {"balances":[{"denom":"uzl","amount":"99999989999000"}],"pagination":{"total":"1"}}
RPC 26661 A balances:      {"balances":[{"denom":"uzl","amount":"10000000"}],"pagination":{"total":"1"}}
RPC 26661 faucet balances: {"balances":[{"denom":"uzl","amount":"99999989999000"}],"pagination":{"total":"1"}}
RPC 26663 A balances:      {"balances":[{"denom":"uzl","amount":"10000000"}],"pagination":{"total":"1"}}
RPC 26663 faucet balances: {"balances":[{"denom":"uzl","amount":"99999989999000"}],"pagination":{"total":"1"}}
EVIDENCE 1 PASS: A and faucet balances identical across all 4 nodes and equal to Scenario 1 values
```

### 8.4 证据 2：同一高度 H_cmp（> H_stop）区块哈希一致

取 `H_cmp = H_stop + 5 = 57`（> 52），分别请求 4 个节点的 `GET /block?height=57`：

```text
RPC 26657: block_id.hash = BBADB8D4B4F925A89831DC05343437CFFE0E170804942077DD2F18CFCB119791, height = 57
RPC 26659: block_id.hash = BBADB8D4B4F925A89831DC05343437CFFE0E170804942077DD2F18CFCB119791, height = 57
RPC 26661: block_id.hash = BBADB8D4B4F925A89831DC05343437CFFE0E170804942077DD2F18CFCB119791, height = 57
RPC 26663: block_id.hash = BBADB8D4B4F925A89831DC05343437CFFE0E170804942077DD2F18CFCB119791, height = 57
EVIDENCE 2 PASS: H_cmp=57 block hash identical on all 4 RPCs = BBADB8D4B4F925A89831DC05343437CFFE0E170804942077DD2F18CFCB119791
```

### 8.5 证据 3：全网总供应量恒定

命令：`clearpointd query bank total-supply --node tcp://127.0.0.1:<RPC_PORT> --output json`（4 个端口返回 JSON 完全一致）。`RPC 26657` 原始输出：

```json
{
  "supply": [
    { "denom": "uasset04", "amount": "100000000000" },
    { "denom": "uasset05", "amount": "100000000000" },
    { "denom": "uasset06", "amount": "100000000000" },
    { "denom": "uasset07", "amount": "100000000000" },
    { "denom": "uasset08", "amount": "100000000000" },
    { "denom": "uasset09", "amount": "100000000000" },
    { "denom": "uasset10", "amount": "100000000000" },
    { "denom": "ugame", "amount": "100000000000" },
    { "denom": "umall", "amount": "100000000000" },
    { "denom": "umile", "amount": "100000000000" },
    { "denom": "uzl", "amount": "1000000000000000" }
  ],
  "pagination": { "total": "11" }
}
```

（注：上表为紧凑排版，原始文件缩进为多行 JSON，字段与数值一字不差。）

```text
EVIDENCE 3 PASS: uzl=1000000000000000 and all 10 point denoms=100000000000 on all 4 nodes
```

`uzl` 精确为 `1000000000000000`（10^15），`ugame/umile/umall/uasset04~uasset10` 10 个积分各精确为 `100000000000`（10^11）——杀节点、停链、追块、转账手续费流转均未改变任何币的总供应量。

### 8.6 证据 4：验证者全员归位（无节点残留 jail）

4 个 RPC 端口分别执行 `clearpointd query staking validators --node tcp://127.0.0.1:<PORT> --output json`，4 份 JSON 完全一致：

```text
  node0: jailed=false status=BOND_STATUS_BONDED tokens=100000000000000 operator=clearval12ta0zr9qmcmpt023t05afh6jks2y8lhxktk2w2
  node1: jailed=false status=BOND_STATUS_BONDED tokens=100000000000000 operator=clearval17k5qag7c3ftawrfucm9rerjwcjtlfcm08kt2en
  node2: jailed=false status=BOND_STATUS_BONDED tokens=100000000000000 operator=clearval1v8pdz27wyhysan00vamar4j9vny8flgw92rt8z
  node3: jailed=false status=BOND_STATUS_BONDED tokens=100000000000000 operator=clearval1kkejtkpkqr4rd2vdp9afyqvvwzt0sunqa3rqcg
EVIDENCE 4 PASS: 4 validators all jailed=false, BOND_STATUS_BONDED, tokens=100000000000000
```

在线链参数复核：`live slashing params: {'slash_fraction_double_sign': '0.000000000000000000', 'slash_fraction_downtime': '0.000000000000000000', 'min_signed_per_window': '0.000000000000000000'}`。

## 9. 一键启停与脚本说明

| 脚本 | 作用 | 典型用法 |
| --- | --- | --- |
| `scripts/start-4nodes.sh` | 启动全部或指定节点（复用已有 `--home`，绝不 init 或清空 data），写真实 Windows PID 到 `build/devnet/nodeX.pid` | `./scripts/start-4nodes.sh`<br>`./scripts/start-4nodes.sh node2 node3` |
| `scripts/stop-node.sh` | 按单个节点 pid 文件精准 `taskkill //PID <pid> //F`，校验 cmdline 归属防误杀，确认其 RPC 不可达且其余节点存活 | `./scripts/stop-node.sh node3`（或 `3`） |
| `scripts/stop-all-4nodes.sh` | 依次调用 `stop-node.sh` 按 PID 精准停掉 4 个节点 | `./scripts/stop-all-4nodes.sh` |
| `scripts/devnet_proc.py` | Python 辅助模块：分离进程拉起、校验 PID 与命令行、列出当前 `clearpointd` 进程；不依赖 git | 由上述脚本内部调用 |
| `scripts/init-devnet.sh` | 重建 `build/devnet` 并生成 N=1 或 N=4 创世与网络配置（含零罚没、零监禁、gov 零押金销毁参数） | `SKIP_BUILD=1 ./scripts/init-devnet.sh 4` |

### 启停脚本实测补充（`stop-all-4nodes.sh` → `start-4nodes.sh`）

在场景 3 完成后实测了一轮全停再全启，确认两个脚本端到端可用：

- `./scripts/stop-all-4nodes.sh` 依次按 PID 结束 `12188`、`15468`、`20648`、`25400`，输出 `clearpointd process count = 0`，4 个 RPC 端口 `26657/26659/26661/26663` 全部关闭。
- 随后执行 `./scripts/start-4nodes.sh` 从原目录重新拉起全部 4 个节点，生成当前在线的新 PID（`6676 / 16172 / 3680 / 21516`），轮询确认 4 个 RPC 高度全部恢复并超过原停机时高度（输出均为 `height=70 catching_up=False`）。

## 10. 最终状态声明

- **当前保留了全部 4 个节点在线**，用于手动核查：
  - `node0`：PID `6676`，RPC `http://127.0.0.1:26657`
  - `node1`：PID `16172`，RPC `http://127.0.0.1:26659`
  - `node2`：PID `3680`，RPC `http://127.0.0.1:26661`
  - `node3`：PID `21516`，RPC `http://127.0.0.1:26663`
- 停止全部节点的命令：`./scripts/stop-all-4nodes.sh`
- 单独重启某个节点的命令：先 `./scripts/stop-node.sh nodeX`，再 `./scripts/start-4nodes.sh nodeX`（复用原数据目录）。
