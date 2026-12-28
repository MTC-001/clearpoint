# ClearPoint M3-B 验收报告：4 节点 BFT 集群上的 `x/orderbook` 真实撮合、容错一致性与状态恢复

- 链 ID：`clearpoint-dev-1`｜Go module：`github.com/MTC-001/clearpoint`｜二进制：`build/clearpointd.exe`
- 基线：Cosmos SDK `v0.55.2` + CometBFT `v0.40.0`；未引入 `x/mint`、IBC、跨链桥或 EVM。

## 当前进程状态（报告收尾时明确声明）

**验收结束后保留了全部 4 个节点在线**供手动查看，当前实时状态如下（刚查询均为 `height=167` 同步且 `catching_up=false`）：

| 节点 | 当前在线真实 Windows PID | RPC 地址 | 目录 |
| --- | --- | --- | --- |
| node0 | `23600` | `http://127.0.0.1:26657` | `build/devnet/node0` |
| node1 | `19368` | `http://127.0.0.1:26659` | `build/devnet/node1` |
| node2 | `27116` | `http://127.0.0.1:26661` | `build/devnet/node2` |
| node3 | `25484` | `http://127.0.0.1:26663` | `build/devnet/node3` |

- **一键停止全部 4 节点命令**：`./scripts/stop-all-4nodes.sh`（按各节点 pid 文件精准停止）。
- 单停/单启某节点：`./scripts/stop-node.sh node2` / `./scripts/start-4nodes.sh node2`。

---

## 代码变更与范围披露（重要）

1. **`x/orderbook` 业务代码零改动**：`git status` 核查显示本次 `x/orderbook` 下所有 Go / proto 文件均未修改，无需重跑单测之外的业务修改流程（也未出现需要修复的业务 bug）。`x/mint` 未挂载，无铸币权限改动。
2. **唯一仓库脚本小修（进程管理脚本，非业务代码）**：在场景 C 停机前测试编排时，Windows Python 直接 `subprocess` 拉起 MSYS `bash` 导致子 shell `PATH` 不匹配（找不到 `python`）。这暴露出 `scripts/stop-node.sh` 原分支把 `check-pid` 的任何非零退出码（含 `127` 等异常码）都当成“进程已退出”并删除 pid 文件。已加固 `stop-node.sh`：**只有 `check-pid` 返回 `1`（进程确认不存在）才按已退出清理；返回其他错误码立即中止并保留 pid 文件**。随后全部启停操作均改在标准 MSYS Git Bash 工具环境执行（Step 4 的 stop-all/export/start 实测干净通过）。临时 Python 编排脚本位于 gitignored 的 `build/` 目录下，不入库。
3. devnet 依旧使用关闭 slashing 罚没与离线监禁的本地容错测试参数（脚本生成，主网严禁使用）。

---

## 1. 第 0 步：编译与四节点创世校验

执行前 `tasklist` 确认无 `clearpointd.exe` 运行、26657~26663 端口空闲。实际执行：

```bash
CGO_ENABLED=0 go build -p 2 -trimpath -o build/clearpointd.exe ./cmd/clearpointd
SKIP_BUILD=1 ./scripts/init-devnet.sh 4
```

真实结果：

```text
build exit=0
[patch_genesis] synced supply in build\devnet\node0\config\genesis.json: uzl=1000000000000000, 10 point denoms each=100000000000, gentxs=4
[init-devnet] verified gen_txs=4, no mint/crisis, zero slashing & zero deposit-burn params

4 genesis sha256 identical = 3f7ffe1b8df76ef223907c5989ca0b475fe16344e52801b1617efa10e22a6f23
4 份 genesis.json sha256sum 全部为 3f7ffe1b8df76ef223907c5989ca0b475fe16344e52801b1617efa10e22a6f23（字节完全一致）

validate-genesis（node0~node3 逐一执行）：
File at build\devnet\node0\config\genesis.json is a valid genesis file
File at build\devnet\node1\config\genesis.json is a valid genesis file
File at build\devnet\node2\config\genesis.json is a valid genesis file
File at build\devnet\node3\config\genesis.json is a valid genesis file

orderbook params: {'order_place_fee_uzl': '1000', 'max_new_orders_per_block': 2000, 'allowed_base_denoms': ['ugame', 'umile', 'umall', 'uasset04', 'uasset05', 'uasset06', 'uasset07', 'uasset08', 'uasset09', 'uasset10']}
genesis market OK: GAME_ZL(base=ugame, quote=uzl, tick=100, min=1000, max=10000000, enabled=True)
genesis market OK: MILE_ZL(base=umile, quote=uzl, tick=100, min=1000, max=10000000, enabled=True)
genesis market OK: MALL_ZL(base=umall, quote=uzl, tick=100, min=1000, max=10000000, enabled=True)
genesis supply OK: uzl = 1000000000000000, all 10 point denoms = 100000000000
```

---

## 2. 第 1 步：四节点启动、市场一致性与多资产注资基准

### 2.1 集群启动与 4 RPC 核验

`./scripts/start-4nodes.sh` 启动（初始进程 PID 分别为 `23772 / 20212 / 17564 / 17572`）。高度采样与 `n_peers` 实测：

```text
round 1 (13:50:32): rpc26657 h=15 catching_up=false, rpc26659 h=15 catching_up=false, rpc26661 h=15 catching_up=false, rpc26663 h=16 catching_up=false
round 2 (13:51:47 新一轮复核): rpc26657 h=49 rpc26659 h=49 rpc26661 h=49 rpc26663 h=50 catching_up 均 false
PASS: 4 RPC heights growing, catching_up=false, n_peers=3 on all 4
```

4 个 RPC 的 `query orderbook markets` 和 `query orderbook check-invariants`：

```text
RPC 26657: markets count=3 identical=True check-invariants={'ok': True, 'detail': ''}
RPC 26659: markets count=3 identical=True check-invariants={'ok': True, 'detail': ''}
RPC 26661: markets count=3 identical=True check-invariants={'ok': True, 'detail': ''}
RPC 26663: markets count=3 identical=True check-invariants={'ok': True, 'detail': ''}
markets JSON: GAME_ZL(ugame), MALL_ZL(umall), MILE_ZL(umile)，quote 全为 uzl、tick=100、enabled=true
```

### 2.2 测试账户与注资交易

全部使用 `--keyring-backend test --keyring-dir build/devnet/keyring`（新建 `buyer`、`seller` 两个测试 key）：

- `buyer` = `clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr`
- `seller` = `clear1am3hj9skh70ce25j0lqgfffj3js6lrk7wwzd6v`
- `platform-inventory` = `clear1uqwpncxhzw5q3prw9p9mf4gctax95jzd0tlln5`
- `faucet` = `clear1546cjqzj836zgcwz87csf5d2n6l59zhkfypavw`

注资银行转账全部上链 `code=0`（从 `faucet` 补 ZL，从 `platform-inventory` 发放 `ugame`/`umile` 积分）：

| 用途 | txhash | 上链高度 | code | tx fee (uzl) |
| --- | --- | --- | --- | --- |
| faucet → buyer `6,000,000,000uzl` | `729EDA81375798FABD56B9D80E07764F0E55C5E35B3EE5FF1141038EE43D3936` | 21 | 0 | 2000 |
| faucet → seller `6,000,000,000uzl` | `7F6FFC8D5FB5EAFB01B523892A639ED8E21005BCE2EF265FB9A5386B3617C3FD` | 52 | 0 | 2000 |
| faucet → inventory `6,000,000,000uzl` | `5C08D5407F03F5FD4B8A5C189A237D84CBC5E41F57D6DC858AB14A559FEED062` | 53 | 0 | 2000 |
| inventory → buyer `2,000,000,000ugame` | `91085C044A1BAABE99C1FA7E8CF5460F7A4436BEB5C4AE0C4620DDF8A7563A6F` | 54 | 0 | 2000 |
| inventory → buyer `2,000,000,000umile` | `264DA095181328F3D192E9F8AAD2B1F6A314540B850D3B4AE7C8D059B30B3BAC` | 55 | 0 | 2000 |
| inventory → seller `2,000,000,000ugame` | `B0EA18B1A015F24B637ADA6BA7632C5FD070B0E1CEDDF04C062FA54AA03746EA` | 56 | 0 | 2000 |
| inventory → seller `2,000,000,000umile` | `5097D625CFF8891598771BDBAEFC46F1750F520022D535AB0B73B9EB3398B964` | 57 | 0 | 2000 |

注资完成后基准余额（4 个 RPC 返回完全一致，满足 `uzl>=5e9`、`ugame/umile>=1e9` 阈值断言）：

```text
buyer:     {"ugame": 2000000000, "umile": 2000000000, "uzl": 6000000000}
seller:    {"ugame": 2000000000, "umile": 2000000000, "uzl": 6000000000}
inventory: {"ugame": 76000000000, "umall": 80000000000, "umile": 76000000000, "uzl": 5999992000}
M_escrow:  {} （初始托管余额为 0）
```

---

## 3. 场景 A：跨档位撮合、价格优先与差额退还

### 3.1 挂单与跨档吃单真实交易

| 订单 | CLI 参数 | txhash | 上链高度 | DeliverTx code | 实际 tx fee（auth_info.fee） | order_id |
| --- | --- | --- | --- | --- | --- | --- |
| B1（买家挂买） | `place-order --market GAME_ZL --side BUY --price 26000 --qty 2000` | `EF7DBEB77573E133A25BA0435BC00E2DAD28AA7CCFD70A7C388DF57ACCBC759C` | 71 | 0 | `2000` | 1 |
| B2（买家挂买） | `place-order --market GAME_ZL --side BUY --price 25000 --qty 3000` | `AA25713ED3183814554335AF6E99C5108FED9F27C2B9104A24585090EDEBAFBB` | 72 | 0 | `2000` | 2 |
| S1（卖家吃卖） | `place-order --market GAME_ZL --side SELL --price 24000 --qty 6000` | `AEE3E31546A8F8E2AF0879C2D9F70BA33C98EA8CBEF15394FBAD1809C1296775` | 73 | 0 | `2000` | 3（剩余入簿单） |

两笔买单入簿后盘口（价格从高到低 `26000`、`25000`）：

```text
Bids after B1 & B2: {"bids": [{"price": "26000", "total_qty": "2000"}, {"price": "25000", "total_qty": "3000"}], "asks": []}
```

S1 上链真实事件（`order_matched` 两笔成交严格按 maker 价格 `26000` 与 `25000`，`taker_side` 均为 `SELL`；`order_placed` 显示剩余 `1000` 入簿）：

```text
S1 event order_matched: {'market_id': 'GAME_ZL', 'base_denom': 'ugame', 'quote_denom': 'uzl', 'maker_order_id': '1', 'taker_order_id': '3', 'exec_price': '26000', 'fill_qty': '2000', 'taker_side': 'SELL', ...}
S1 event order_matched: {'market_id': 'GAME_ZL', 'base_denom': 'ugame', 'quote_denom': 'uzl', 'maker_order_id': '2', 'taker_order_id': '3', 'exec_price': '25000', 'fill_qty': '3000', 'taker_side': 'SELL', ...}
S1 event order_placed: {'market_id': 'GAME_ZL', 'order_id': '3', 'owner': '<seller>', 'side': 'SELL', 'limit_price': '24000', 'original_qty': '6000', 'resting_qty': '1000', 'order_place_fee_uzl': '1000'}
```

### 3.2 盘口、余额、手续费与托管专户精确断言输出

```text
Final GAME_ZL orderbook CLI JSON: {"bids": [], "asks": [{"price": "24000", "total_qty": "1000"}]}
Resting S1 remainder order JSON: {"order_id": "3", "market_id": "GAME_ZL", "owner": "clear1am3hj9skh70ce25j0lqgfffj3js6lrk7wwzd6v", "side": "SELL", "price": "24000", "rem_qty": "1000"}
Query filled maker B order_id=1: rc=1 (non-zero NotFound expected)
Query filled maker B order_id=2: rc=1 (non-zero NotFound expected)
Buyer ZL decrease actual=127006000 expected=127006000 (= goods 127000000 + place fees 2000 + B1/B2 tx fees 2000+2000=4000)
M_escrow bank balances raw JSON: {"balances": [{"denom": "ugame", "amount": "1000"}], "pagination": {"total": "1"}}
Seller ZL change actual=126997000 expected=126997000 (= goods 127000000 - S1 place fee 1000 - S1 tx fee 2000)
PASS 4-node identical: GAME_ZL orderbook + buyer/seller balances consistent on all 4 RPCs
```

卖家可用 `ugame` 变化：因 `6000` 全部先锁入托管，其中 `5000` 成交转给买家、`1000` 继续以未成交卖单形式锁在 `M_escrow`，卖家**可用** `ugame` 减少精确 `6000`（脚本断言 `g_seller_pre - g_seller_post == 6000` 通过），托管专户 `ugame` 精确为 `1000`；买家精确获得 `5000 ugame`。以上手续费均从 `query tx` 的 `tx.auth_info.fee.amount` 读取（脚本另核对广播和查询代码，没有取广播阶段为 0 的假费用）。

### 3.3 非 tick 负向交易（price=24550）

```bash
clearpointd tx orderbook place-order --market GAME_ZL --side BUY --price 24550 --qty 2000 --from buyer ...
```

```text
broadcast: CheckTx code=0 txhash=2E349793A71AE679ECBB4ED2792F919558D0E7364CE1E0DA9B9D75CE43488992
committed: height=76 code=13 codespace=orderbook tx_fee_uzl=2000 gas_used=47884
raw_log: failed to execute message; message index: 0: price must be positive multiple of tick_size
Buyer uzl before/after bad tx: 5872994000 -> 5872992000 (diff=2000); escrow uzl 0 -> 0
```

断言确认：以 `query tx` 最终 `code`（13 != 0）为准；从 `tx.auth_info.fee.amount` 读出真实扣费 `2000uzl`，买家可用 ZL 仅减少这 `2000`（无任何锁仓扣款）；`M_escrow` 的 `uzl` 仍为 0，盘口与挂单和交易前完全一致，`check-invariants` 仍返回 `ok=true`。

---

## 4. 场景 B：跨市场隔离与治理权限

### 4.1 MILE_ZL 交易与跨市场不串账

- 买家 MILE_ZL 买单 `price=80000 qty=2000`：tx `A79257460CB14E3BFF97B02E0114916CEF8EB150357161708DC114CC63A3189B`（height=84，code=0），`order_id=4`。
- 卖家 MILE_ZL 交叉卖单 `price=79000 qty=1000`：tx `D7B1475FD08C5509FBA9D08F90F8A00CEE50041884DAA49212CA6889985AA990`（height=85，code=0），按 maker 价 `80000` 成交 `1000`（`order_matched` `maker_order_id=4, fill_qty=1000, exec_price=80000`），taker `resting_qty=0`。

查询与托管对账：

```text
MILE_ZL orderbook: {"bids": [{"price": "80000", "total_qty": "1000"}], "asks": []}
GAME_ZL orderbook after MILE activity: {"bids": [], "asks": [{"price": "24000", "total_qty": "1000"}]}
M_escrow balances across denoms: {'ugame': 1000, 'uzl': 80000000}; expected uzl=80000000 ugame=1000
PASS B1: cross-market isolation & multi-denom independent escrow accounting, check-invariants ok on all 4 RPCs
```

GAME_ZL 的 `price=24000` 卖单（ID 3，`rem_qty=1000`）与盘口原样未动；`M_escrow` 同时持有 `ugame=1000`（对应 GAME 卖单锁定）和 `uzl=80,000,000`（= `80000 × 1000`，对应 MILE 剩余买单锁定），分币种独立核算，`check-invariants` 在 4 个 RPC 上全部 `ok=true`。

### 4.2 非治理普通账户 register-market 权限拒绝

`--from seller` 且 `--authority <seller>`（保证签名者为普通账户 seller，能通过 ante 签名验证，进入 handler 后触发 authority 权限校验）：

```bash
clearpointd tx orderbook register-market --authority clear1am3hj9skh70ce25j0lqgfffj3js6lrk7wwzd6v --from seller \
  --market-id FAKE_ZL --base-denom uasset04 --quote-denom uzl --tick-size 100 --min-order-qty 1000 --max-order-qty 10000000 --enabled=true ...
```

```text
broadcast: CheckTx code=0 txhash=70F096EE7CAAF95CB52B6081587E6E32A52E54514683BC0ABC585FD52CEBD555
committed: height=87 code=2 codespace=orderbook tx_fee_uzl=2000 gas_used=47001
raw_log: failed to execute message; message index: 0: invalid authority: must be governance module account
Chain height after non-gov rejection: 86 -> 88 (chain continues producing blocks)
SCENARIO B ALL PASS
```

`markets` 列表仍为原 3 个市场、没有新增 `FAKE_ZL`（4 个 RPC 均核验），链继续正常出块，不变量检查通过。

---

## 5. 场景 C：带活跃挂单停机重启恢复 + Export 导出校验

### 5.1 停机前快照（4 个 RPC 结果完全一致）

停机前 `H_pre = 138`（4 个 RPC 最大高度），活跃挂单与盘口快照在 4 个 RPC 上逐字节相同（通过扫描本地 keyring 全部 12 个地址的 `orders-by-owner` 汇总所有活跃单，外加 `orderbook` 盘口查询）：

```text
Active orders:
[
  {"market_id": "GAME_ZL", "order_id": "3", "price": "24000", "rem_qty": "1000", "side": "SELL", "owner": "clear1am3hj9skh70ce25j0lqgfffj3js6lrk7wwzd6v"},
  {"market_id": "MILE_ZL", "order_id": "4", "price": "80000", "rem_qty": "1000", "side": "BUY",  "owner": "clear18hn7z0pe2cnrzxlrxgky8lfy5gp75dty4p85jr"}
]
Books:
  GAME_ZL:  {"bids": [], "asks": [{"price": "24000", "total_qty": "1000"}]}
  MILE_ZL:  {"bids": [{"price": "80000", "total_qty": "1000"}], "asks": []}
  MALL_ZL:  {"bids": [], "asks": []}
M_escrow balances: {'ugame': 1000, 'uzl': 80000000}
```

### 5.2 全停节点（进程数为 0）

`./scripts/stop-all-4nodes.sh` 从标准 MSYS Bash 执行，依次精准结束 PID `23772 / 20212 / 17564 / 17572`：

```text
=== stop-all summary ===
INFO: No tasks are running which match the specified criteria.
clearpointd process count = 0
tasklist //FI "IMAGENAME eq clearpointd.exe": INFO: No tasks are running which match the specified criteria.
```

### 5.3 独立导出 Genesis 与校验

命令（输出到独立路径 `E:/project/clearpoint/build/m3b-export/exported-genesis.json`，**不覆盖任何节点的 `config/genesis.json`**）：

```bash
./build/clearpointd.exe export --home build/devnet/node0 --height 138 \
  --output-document E:/project/clearpoint/build/m3b-export/exported-genesis.json
./build/clearpointd.exe validate-genesis E:/project/clearpoint/build/m3b-export/exported-genesis.json --home build/devnet/node0
```

真实结果：

```text
export rc=0
-rw-r--r-- 1 86181 86181 32314 Dec 28 13:55 E:/project/clearpoint/build/m3b-export/exported-genesis.json
File at E:/project/clearpoint/build/m3b-export/exported-genesis.json is a valid genesis file
```

（仓库相对路径为 `build/m3b-export/exported-genesis.json`，属 gitignored 的 `build/` 目录，文件大小 32,314 字节。）

导出文件解析断言输出：

```text
Exported orderbook orders: GAME_ZL #3 SELL price=24000 rem_qty=1000；MILE_ZL #4 BUY price=80000 rem_qty=1000（与停机前快照逐字段相等）
orderbook.next_order_id = 6 （> 现有最大 order_id 4）
Exported bank.balances entry for M_escrow:
{"address": "clear1nktm8p0dnf5dx3l6f6r7t0jhtwqr8csusv7hcj", "coins": [{"denom": "ugame", "amount": "1000"}, {"denom": "uzl", "amount": "80000000"}]}
PASS: exported bank.supply == sum(bank.balances) for all denoms
4 node config/genesis.json untouched & identical, sha256 = 3f7ffe1b8df76ef223907c5989ca0b475fe16344e52801b1617efa10e22a6f23
```

### 5.4 复用原 home 重启与高度恢复

执行 `./scripts/start-4nodes.sh`（未重新 init、未覆盖 genesis），重启进程新 PID 为 `23600 / 19368 / 27116 / 25484`。高度轮询：

```text
poll t= 0.2s heights=[148, 148, 148, 148] catching_up=[False, False, False, False]
3s later follow-up heights: [149, 149, 149, 149]
PASS: all 4 nodes caught up and exceeded H_pre(138) within 60s and continue producing
```

### 5.5 重启后 4 组恢复核验（全部在 4 个 RPC 上分别查询）

1. **挂单与盘口快照恢复一致**：4 个 RPC 分别调用 `orders-by-owner` 汇总活跃单列表及 `orderbook` 查询三市场盘口，与停机前快照逐字段完全一致（`market_id`、`order_id`、`price`、`rem_qty`、`side`、`owner` 全部相同）：

```text
PASS: all 4 RPCs active orders (market_id/order_id/price/rem_qty/side/owner), books bids/asks and escrow balances identical to pre-shutdown snapshot and across all 4 nodes
PASS: check-invariants ok=true on all 4 RPCs after restart
```

2. **托管专户余额与停机前一致**：4 个 RPC 的 `M_escrow` 余额均为 `{'ugame': 1000, 'uzl': 80000000}`，与停机前完全一致。

3. **恢复后原挂单可撤单与精确退款**（对 GAME_ZL `price=24000` 卖单 ID=3 由卖家发起撤单）：

```text
$ clearpointd tx orderbook cancel-order --market GAME_ZL --order-id 3 --from seller ... --fees 2000uzl --gas 400000
committed: txhash=7D2BCFC83F0F829EC2EF18D6F2154BE5C91C53BBFC7E3F50D4420A4C688C58E8 height=158 code=0 tx_fee_uzl=2000 gas_used=64695
Before cancel GAME_ZL #3: seller ugame=1999994000 escrow ugame=1000
PASS cancel exact: seller ugame 1999994000 -> 1999995000 (+1000); seller ZL delta = -2000 (tx gas fee only, no place fee); escrow ugame 1000 -> 0
PASS: after cancel all 4 RPCs return identical seller/escrow balances and empty GAME_ZL book; MILE_ZL 80000x1000 buy order still active
```

### 5.6 最终全网总供应量（4 个 RPC 返回完全一致）

```text
{"supply": [{"denom": "uasset04", "amount": "100000000000"}, {"denom": "uasset05", "amount": "100000000000"}, {"denom": "uasset06", "amount": "100000000000"}, {"denom": "uasset07", "amount": "100000000000"}, {"denom": "uasset08", "amount": "100000000000"}, {"denom": "uasset09", "amount": "100000000000"}, {"denom": "uasset10", "amount": "100000000000"}, {"denom": "ugame", "amount": "100000000000"}, {"denom": "umall", "amount": "100000000000"}, {"denom": "umile", "amount": "100000000000"}, {"denom": "uzl", "amount": "1000000000000000"}], "pagination": {"total": "11"}}
PASS final total-supply: uzl = 1000000000000000 (10^15), all 10 point denoms each = 10^11
```

---

## 6. Git 与私钥安全核查

- `build/`（含链数据、pid 文件、导出 genesis、临时脚本、keyring）与节点私钥（`priv_validator_key.json`、`node_key.json`）均由 `.gitignore` 排除。
- 提交前 `git ls-files` 核查无任何私钥或 `build/` 产物被追踪。

## Git 提交记录（git log -1 --oneline 实测输出）

以下为包含全部 M3-B 验证脚本与报告正文的提交执行 `git log -1 --oneline` 的真实返回：

```text
46a4677 M3-B: verify 4-node orderbook matching, fault tolerance, and genesis recovery
```
