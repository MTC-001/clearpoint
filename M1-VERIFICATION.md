# ClearPoint M1 验收报告：单机开发网起链与原生多资产发币验证

- 里程碑：M1（单机 `clearpoint-dev-1`，1 验证者）
- Go module：`github.com/MTC-001/clearpoint`（对应远程仓库 `https://github.com/MTC-001/clearpoint`）
- 二进制：`build/clearpointd.exe`（仓库内为 Windows 构建产物；Linux 下构建为 `build/clearpointd`）
- Bech32 账户前缀：`clear`（验证者 `clearval`、共识节点 `clearvalcons`）
- 原生币：`uzl`（显示符号 `ZL`，`1 ZL = 10^6 uzl`，创世 `TotalSupply("uzl") = 10^15`）

本次严格只做 M1 范围：**未编写 `x/orderbook` 代码，未接 IBC / 跨链桥 / EVM**。

---

## 1. 环境检查与网络检查（真实终端输出）

```text
$ go version
go version go1.27.5 windows/amd64

$ docker -v
Docker version 29.9.3, build 5457199

$ uname -a
MSYS_NT-10.0-26300 GG 3.6.11-00eb8435.x86_64 2026-10-16 10:03 UTC x86_64 Msys

$ go env GOPATH GOMODCACHE GOPROXY GOOS GOARCH
C:\Users\86181\go
C:\Users\86181\go\pkg\mod
https://goproxy.cn,direct
windows
amd64
```

Go modules 网络检查：
- 直连 `https://proxy.golang.org/...` 超时（`curl: (28) Connection timed out after 20009 milliseconds`）。
- 本机配置的 `https://goproxy.cn` 正常：`HTTP 200 time 1.217s`，实际执行 `go mod tidy`（全量拉取 SDK/CometBFT 依赖）与 `go mod download` 均成功完成。
- 本机初始 `PATH` 中没有 `git.exe`：为执行 `git init` / 提交，已从 npmmirror 下载免管理员权限的 MinGit 到用户目录 `C:\Users\86181\tools\mingit`（版本 `git version 2.56.1.windows.2`），会话内将其 `cmd` 目录加入 `PATH` 后使用。

## 2. 锁定的版本组合与理由

| 组件 | 锁定版本 | 依据与理由 |
| --- | --- | --- |
| Go 工具链（本机） | `go1.27.5 windows/amd64` | 本机已安装；满足 SDK v0.55.2 `go.mod` 声明的 `go 1.26.11` 最低要求 |
| Cosmos SDK | `v0.55.2` | 白皮书 §3 明确指定 `Cosmos SDK v0.55.x`；goproxy 上 v0.55 稳定线最新补丁版本为 `v0.55.2` |
| CometBFT | `v0.40.0` | Cosmos SDK `v0.55.2` 官方 `go.mod` 原生锁定 `github.com/cometbft/cometbft v0.40.0`，与白皮书 §3 的 `CometBFT v0.40 系列`一致 |
| `cosmossdk.io/client/v2` | `v2.11.0` | SDK v0.55.2 对应官方 `simapp` 同 commit（`a63a1056bbd5`）模板锁定的配套版本 |
| `cosmos-db` / `store/v2` | `v1.1.3` / `v2.0.0` | 与上述 `simapp` 官方模板一致 |

模板来源：SDK `v0.55.2` 起 `simapp` 已拆分为独立目录/模块，本应用 `app/app.go` 直接基于官方 tag `v0.55.2` 对应 commit（`a63a1056bbd5c888b75574191472a0801235ec1d`，模块伪版本 `v0.0.0-20261120224444-c65ac3c00905`）的 `simapp` 手工接线方式裁剪，**未套用任何 v0.45~v0.47 旧教程**：
- 使用 `cometbft`（非 `tendermint`）包名、`cosmossdk.io/log/v2`、`cosmossdk.io/store`/`store/v2` 与 BaseApp `PreBlocker` / `x/consensus` 参数存储 / `x/auth` `UnorderedTransactions` 等 v0.55 API。
- 未使用 `x/gov` 旧 `v1beta1` 提案消息接口（仅保留 SDK 兼容路由注册，与 `simapp` 一致）；gov 默认参数直接写 `app_state.gov.params`。

编译命令（`scripts/init-devnet.sh` 默认自动执行）：

```bash
CGO_ENABLED=0 go build -p 4 -trimpath \
  -ldflags "-s -w -X github.com/cosmos/cosmos-sdk/version.Version=0.1.0-m1" \
  -o build/clearpointd.exe ./cmd/clearpointd
```

> 备注：在 Go 1.27 下 SDK 依赖的 `bytedance/sonic/ast` 会打印一条 WARNING 并自动回退到标准库 `encoding/json`（纯客户端序列化路径回退，不影响共识状态机计算，实测 CLI 输出与链运行均正常）。

## 3. 防超发与创世参数设计要点

1. **彻底移除 `x/mint`**：`app/app.go` 中无 `x/mint` import、无 mint store key、无 `MintKeeper`、无 `mint.NewAppModule`，`BeginBlock` / `InitGenesis` / `ExportGenesis` 顺序表均无 `mint`；同时不挂载已废弃的 `x/crisis`。
2. **零 `minter` 权限**：`maccPerms` 不含任何 `minter`（仅质押池/手续费池保留 SDK 必需的 `burner`/`staking` 权限，`gov` 保留 `burner`）。代码 `init()` 中加入硬检查：任何模块一旦带 `minter` 权限直接 `panic`。
3. **SDK v0.55 真实创世顺序适配**：`x/gov` `InitGenesis` 会断言创世时 `gov` 模块账户余额等于提案押金总额（0 押金即 0 余额）。因此 `SetOrderInitGenesis` 将 `gov` 放在 `bank` **之前**初始化：gov 在初始 0 余额下通过自检，随后 `bank` 把白皮书储备直接写入**真实 gov 模块账户地址**（不伪造任何提案或押金记录）。
4. **`auth.accounts` 同步**：直接修改 `bank.balances` 时，`patch_genesis.py` 同步为所有持有创世余额的普通地址创建 `BaseAccount` 条目（排除 gov 模块账户，模块账户由 `AccountKeeper` 管理），保证 `gentx`  ante 签名校验与手续费支付账户存在。
5. **gov / staking 白皮书参数及 SDK 联动约束**：
   - `bond_denom = "uzl"`、`unbonding_time = "300s"`、`max_validators = 10`；`consensus.params.block.max_gas = "100000000"`；`timeout_commit = "2s"`；`min-gas-prices = "0.005uzl"`；`community_tax` 保持 `0.02`。
   - `min_deposit = 100000000uzl`（100 ZL）、`voting_period = "120s"`、`quorum = "0.334"`、`threshold = "0.5"`。
   - SDK v0.55 校验要求 `expedited_min_deposit > min_deposit` 且 `expedited_voting_period < voting_period`，故分别设为 `500000000uzl`（500 ZL）与 `"60s"`。
   - `denom_metadata` 的 `symbol = "ZL"`；`display` 字段受 SDK denom 最短 3 字符限制设为 `"uzl"`。

### `scripts/init-devnet.sh` 与供应量/分配（支持 N=1 和 N=4）

- 用法：`./scripts/init-devnet.sh 1`（默认 N=1）或 `./scripts/init-devnet.sh 4`。支持 `SKIP_BUILD=1` 跳过重新编译。
- 每次执行清空并重建 `build/devnet`（仅 devnet 目录），节点私钥与测试 `keyring` 均生成在 `build/devnet` 下，`.gitignore` 已排除 `build/`、`priv_validator_key.json`、`node_key.json` 等。
- **N=1 `uzl` 分配（合计精确 `10^15` = `1000000000000000`）**：
  - 创世验证者 `validator0` 账户：`100000000000000` uzl（1 亿 ZL），全部通过 gentx 自质押 → 100% 投票权；
  - `validator-reserve` 普通地址（替代其余验证者预算）：`300000000000000` uzl（3 亿 ZL）→ 验证者预算合计恰为 40%（4 亿 ZL）；
  - `gov` 模块账户真实地址：`300000000000000` uzl（30%）；
  - `multisig-reserve` 普通地址（暂代多签预留）：`200000000000000` uzl（20%）；
  - `faucet` 普通地址（水龙头）：`100000000000000` uzl（10%）。
- **N=4**：生成 `node0`~`node3` 四个独立目录、4 个独立验证者密钥与 4 笔各 `100000000000000uzl`（1 亿 ZL）自质押 gentx（合计 40%），`validator-reserve` 不再占预算，其余 60% 分配不变；四个目录最终 `genesis.json` 字节完全一致且全部通过 `validate-genesis`。N=4 已实测通过，随后为本次 M1 验收重新执行了 `N=1`。
- **积分分配（10 个 denom，各精确 `10^11`）**：`ugame`/`umile`/`umall` 各 `80%`（`80000000000`）给 `platform-inventory` 库存测试地址、`20%`（`20000000000`）给真实 gov 模块账户；`uasset04`…`uasset10` 各 `100%`（`100000000000`）给真实 gov 模块账户。
- 脚本每次改完 `bank.balances` 都用 `scripts/patch_genesis.py` 合并同地址条目并重新计算 `bank.supply`（Python 大整数精确求和），再执行 `clearpointd validate-genesis`（我们在根命令挂载了兼容命令）与原生 `clearpointd genesis validate` 双重校验。v0.55 原生 `genesis gentx` 的 `MsgCreateValidator.delegator_address` 字段为空是 SDK 新版 proto 的正常表现。

---

## 4. 验收 A：编译、`version` 与 `validate-genesis`（真实输出）

`./scripts/init-devnet.sh 1` 输出关键部分：

```text
==> Building clearpointd
==> Initializing 1 node home(s), chain-id=clearpoint-dev-1
[patch_genesis] wrote initial balances + 10 point denoms to build\devnet\node0\config\genesis.json
[patch_genesis] N=1 self_stake_each=100000000000000 reserve_uzl=300000000000000 gov_uzl=300000000000000 multisig_uzl=200000000000000 faucet_uzl=100000000000000
==> Generating 1 gentx(s), self-stake = 100000000000000uzl each
[patch_genesis] synced supply in build\devnet\node0\config\genesis.json: uzl=1000000000000000, 10 point denoms each=100000000000, gentxs=1
[init-devnet] verified gen_txs=1, no mint/crisis in app_state
==> Configuring node ports and persistent peers
==> Validating genesis
File at build\devnet\node0\config\genesis.json is a valid genesis file
File at build\devnet\node0\config\genesis.json is a valid genesis file
```

版本与创世校验：

```text
$ ./build/clearpointd.exe version
0.1.0-m1
$ ./build/clearpointd.exe version --long | grep -E '^(version|go):'
go: go version go1.27.5 windows/amd64
version: 0.1.0-m1

$ ./build/clearpointd.exe validate-genesis --home build/devnet/node0
File at build\devnet\node0\config\genesis.json is a valid genesis file
$ ./build/clearpointd.exe genesis validate --home build/devnet/node0
File at build\devnet\node0\config\genesis.json is a valid genesis file
```

代码层与链运行层双重防铸币核验：

```text
maccPerms block:
authtypes.FeeCollectorName:          nil,
		distrtypes.ModuleName:               nil,
		stakingtypes.BondedPoolName:         {authtypes.Burner, authtypes.Staking},
		stakingtypes.NotBondedPoolName:      {authtypes.Burner, authtypes.Staking},
		stakingtypes.KeyRotationFeePoolName: {authtypes.Burner},
		govtypes.ModuleName:                 {authtypes.Burner},
PASS: no x/mint module/import, no x/crisis, no minter permission in maccPerms

$ ./build/clearpointd.exe query auth module-accounts --node tcp://127.0.0.1:26657 --output json
bonded_tokens_pool ['burner', 'staking']
distribution []
fee_collector []
gov ['burner']
key_rotation_fee_pool ['burner']
not_bonded_tokens_pool ['burner', 'staking']
PASS: all on-chain module accounts have NO minter permission; no mint module account exists
```

---

## 5. 验收 B：后台单节点出块（RPC 两次查询间隔 5 秒）

```text
$ nohup ./build/clearpointd.exe start --home build/devnet/node0 > build/devnet/node0.log 2>&1 &
background shell pid=1388

--- RPC #1: curl -s http://127.0.0.1:26657/status ---
network(chain_id): clearpoint-dev-1
latest_block_height: 0
latest_block_time: 1970-01-01T00:00:00Z
catching_up: False
--- sleep 5 ---
--- RPC #2: curl -s http://127.0.0.1:26657/status (5s later) ---
network(chain_id): clearpoint-dev-1
latest_block_height: 2
latest_block_time: 2026-12-28T03:28:03.6963448Z
catching_up: False
PASS: block height increased 0 -> 2 over 5s
```

节点稳定出块后再做一组间隔 5 秒的观测（非零起点）：

```text
height_t0 = 9
height_t5 = 11
PASS: 9 -> 11
```

单验证者 100% 质押权重核查：

```text
$ ./build/clearpointd.exe query staking validators --node tcp://127.0.0.1:26657 --output json
validators count: 1
[('node0', 'BOND_STATUS_BONDED', '100000000000000', 'clearval1urc4kwaav02p6n5h353mx0fmm2t2lgpfa48ge3')]
```

唯一验证者处于 `BOND_STATUS_BONDED`，质押量精确为 `100000000000000` uzl（1 亿 ZL），独占 100% 投票权并能独立出块。

---

## 6. 验收 C：全网总供应量查询（真实 CLI 输出）

实际 CLI 子命令（已通过 `--help` 核对）：`query bank total-supply` 与 `query bank total-supply-of [denom]`。

```text
$ ./build/clearpointd.exe query bank total-supply --node tcp://127.0.0.1:26657 --output json
{
  "supply": [
    {"denom": "uasset04", "amount": "100000000000"},
    {"denom": "uasset05", "amount": "100000000000"},
    {"denom": "uasset06", "amount": "100000000000"},
    {"denom": "uasset07", "amount": "100000000000"},
    {"denom": "uasset08", "amount": "100000000000"},
    {"denom": "uasset09", "amount": "100000000000"},
    {"denom": "uasset10", "amount": "100000000000"},
    {"denom": "ugame", "amount": "100000000000"},
    {"denom": "umall", "amount": "100000000000"},
    {"denom": "umile", "amount": "100000000000"},
    {"denom": "uzl", "amount": "1000000000000000"}
  ],
  "pagination": {
    "total": "11"
  }
}
```

注：为紧凑展示上面单行化了 coin 对象，实际原始 JSON 为多行缩进格式，数值完全一致。单独按 denom 查询原样输出：

```text
$ ./build/clearpointd.exe query bank total-supply-of uzl --node tcp://127.0.0.1:26657 --output json
{
  "amount": {
    "denom": "uzl",
    "amount": "1000000000000000"
  }
}

$ ./build/clearpointd.exe query bank total-supply-of ugame --node tcp://127.0.0.1:26657 --output json
{
  "amount": {
    "denom": "ugame",
    "amount": "100000000000"
  }
}

$ ./build/clearpointd.exe query bank total-supply-of umile --node tcp://127.0.0.1:26657 --output json
{
  "amount": {
    "denom": "umile",
    "amount": "100000000000"
  }
}

$ ./build/clearpointd.exe query bank total-supply-of umall --node tcp://127.0.0.1:26657 --output json
{
  "amount": {
    "denom": "umall",
    "amount": "100000000000"
  }
}

PASS: uzl total supply == 1000000000000000
PASS: ugame total supply == 100000000000
PASS: umile total supply == 100000000000
PASS: umall total supply == 100000000000
```

---

## 7. 验收 D：两笔跨币种转账与精确对账（真实输出）

账户地址（test keyring，目录 `build/devnet/keyring`，全部排除在 git 之外）：

| 角色 | 地址 |
| --- | --- |
| 用户 A（key: `user-a`） | `clear1jrytvw2z2cz6ujz4czsk8eq6tj22ag2axrma23` |
| 用户 B（key: `user-b`） | `clear19r63epl027m5tlq23xk20qx9e5leyf4dlt2ed2` |
| 平台库存地址（key: `platform-inventory`） | `clear1fvg6uv0gc8aj77q0t5whr0hfenm0rfp254wnu0` |
| gov 模块账户 | `clear10d07y265gmmuvt4z0w9aw880jnsr700jezwyz0` |
| 水龙头（key: `faucet`） | `clear1jwnd769y39q7v57c6smry5j9x4kzy5wfpem9ze` |

转账前创世余额（节点刚启动后）：

```text
FAUCET balances: {"uzl": 100000000000000}
A balances:      {}
B balances:      {}
INV balances:    {"ugame": 80000000000, "umall": 80000000000, "umile": 80000000000}
GOV balances:    {"uasset04": 100000000000, "uasset05": 100000000000, "uasset06": 100000000000, "uasset07": 100000000000, "uasset08": 100000000000, "uasset09": 100000000000, "uasset10": 100000000000, "ugame": 20000000000, "umall": 20000000000, "umile": 20000000000, "uzl": 300000000000000}
```

前置准备（A 和库存地址初始无 `uzl` 付 gas，先从 `faucet` 各转入 `10000000uzl` 作为本金/手续费预算，仅动用创世水龙头普通地址余额）：

```text
$ clearpointd tx bank send faucet <A> 10000000uzl --keyring-backend test --keyring-dir build/devnet/keyring --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 1000uzl --gas 200000 --yes --output json
committed: txhash=55E8A8049F5C3446E1DA40C2E0E4915E2AE960FF5143B9286215029E00C49B28 height=23 code=0 gas_used=89182 fee=[{'denom': 'uzl', 'amount': '1000'}]
$ clearpointd tx bank send faucet <INV> 10000000uzl (同上参数)
committed: txhash=E4955B0DFBB45DA71C893A1469ECBCACF75F2DFB86774F15BA0431F756ECB599 height=24 code=0 gas_used=65321 fee=[{'denom': 'uzl', 'amount': '1000'}]

A after funding: {"uzl": 10000000}
B before ①:      {}
INV after funding: {"ugame": 80000000000, "umall": 80000000000, "umile": 80000000000, "uzl": 10000000}
```

① 用户 A → B 转账 `2500000uzl`（2.5 ZL）：

```text
$ ./build/clearpointd.exe tx bank send user-a clear19r63epl027m5tlq23xk20qx9e5leyf4dlt2ed2 2500000uzl --from user-a --keyring-backend test --keyring-dir build/devnet/keyring --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 1000uzl --gas 200000 --yes --output json
CheckTx code=0
committed: txhash=71BE216D05A29857AEE5811497F6FEBF7DED6A43EFBABC24FFDEF792F03E2616 height=26 code=0 gas_used=89538 fee=[{'denom': 'uzl', 'amount': '1000'}]

A after ①: {"uzl": 7499000}
B after ①: {"uzl": 2500000}
```

② 库存地址 → 用户 A 转账 `50000ugame`（5 万游戏积分）：

```text
$ ./build/clearpointd.exe tx bank send platform-inventory clear1jrytvw2z2cz6ujz4czsk8eq6tj22ag2axrma23 50000ugame --from platform-inventory --keyring-backend test --keyring-dir build/devnet/keyring --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 1000uzl --gas 200000 --yes --output json
CheckTx code=0
committed: txhash=FC56602CCD2661A117E2CED8D8FC749F4F495F9AA21C30883DA0D04BD9FD43E6 height=27 code=0 gas_used=78291 fee=[{'denom': 'uzl', 'amount': '1000'}]

A after ②:   {"ugame": 50000, "uzl": 7499000}
B after ②:   {"uzl": 2500000}
INV after ②: {"ugame": 79999950000, "umall": 80000000000, "umile": 80000000000, "uzl": 9999000}
```

从链上重新查询余额与已上链交易手续费后的精确断言（Python 计算，非手算硬编码）：

```text
Committed tx ①: height=26 code=0 fee=1000uzl
Committed tx ②: height=27 code=0 fee=1000uzl (paid by platform-inventory)
Before ①+②: A={'uzl': 10000000}
After  ①+②: A={'ugame': 50000, 'uzl': 7499000}  (uzl: 10000000 -> 7499000, ugame: 0 -> 50000)
Before ①+②: B={}
After  ①+②: B={'uzl': 2500000}  (uzl: 0 -> 2500000, ugame: 0 -> 0)
Before ②:    INV ugame=80000000000, uzl=10000000
After  ②:    INV ugame=79999950000, uzl=9999000
PASS: ① A->B 2500000uzl exact; ② INV->A 50000ugame exact; ZL and ugame accounting completely separate
PASS: TotalSupply after transfers: uzl=1000000000000000, ugame=100000000000
```

对账解释：
- ① 发送方为 A：B 精确收到 `+2500000 uzl`；A 减少 `2500000` 转账额 + `1000` 手续费 = `2501000`；双方 `ugame` 均保持 0。
- ② 发送方为库存地址（A 是收款方）：A 精确收到 `+50000 ugame` 且 A 的 `uzl` 分文不变（`7499000` 不变，A 不付手续费）；库存地址减少 `50000 ugame`（`80000000000 → 79999950000`）并支付 `1000 uzl` 手续费（`10000000 → 9999000`）；B 的 `ugame` 仍为 0。
- 两笔转账后 `TotalSupply("uzl")` 与 `TotalSupply("ugame")` 完全未变，转账不增发、不销毁。

---

## 8. 验收 E：停止节点并重新启动（重启不丢账、从原高度继续）

```text
=== E1: snapshot height & balances before stop ===
height_before_stop = 39
A before:  {"balances": [{"denom": "ugame", "amount": "50000"}, {"denom": "uzl", "amount": "7499000"}], "pagination": {"total": "2"}}
B before:  {"balances": [{"denom": "uzl", "amount": "2500000"}], "pagination": {"total": "1"}}

=== E2: stop node process ===
$ taskkill.exe //F //IM clearpointd.exe
SUCCESS: The process "clearpointd.exe" with PID 22564 has been terminated.
$ tasklist //FI "IMAGENAME eq clearpointd.exe"
INFO: No tasks are running which match the specified criteria.
RPC 26657 is down (confirmed stopped)

=== E3: restart node from existing home (no reset) ===
$ nohup ./build/clearpointd.exe start --home build/devnet/node0 > build/devnet/node0-restart.log 2>&1 < /dev/null &
restarted background pid=1580
height_after_restart = 42
A after:   {"balances": [{"denom": "ugame", "amount": "50000"}, {"denom": "uzl", "amount": "7499000"}], "pagination": {"total": "2"}}
B after:   {"balances": [{"denom": "uzl", "amount": "2500000"}], "pagination": {"total": "1"}}
PASS: chain continued from height 39 to 42 (not reset to genesis height), and all A/B/INV balances are identical after restart
```

---

## 9. 运行中的节点与常用命令

- 当前机器上保留了一个正在运行的 M1 单节点实例（home：`build/devnet/node0`，RPC：`http://127.0.0.1:26657`）。
- 停止节点：`taskkill //F //IM clearpointd.exe`
- 重新启动：`./build/clearpointd.exe start --home build/devnet/node0`
- 重新生成全新 N=1 创世（会清空 `build/devnet`）：`./scripts/init-devnet.sh 1`
- 预演 M2 四节点创世（4 个独立目录、4 笔 gentx、全部通过校验）：`./scripts/init-devnet.sh 4`

## 10. git 与私钥安全

- `.gitignore` 排除：`build/`、链数据目录（`/.clearpointd/`、`/data/`）、`priv_validator_key.json`、`node_key.json`、`priv_validator_state.json`、`keyring-test/`、`keyring/`、日志与 pid 文件。
- 提交前已用 `git check-ignore` 和 `git ls-files` 核查：没有任何私钥、`node_key.json` 或 `build/` 产物进入 git 基线提交。
