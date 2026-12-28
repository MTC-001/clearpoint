# ClearPoint G1 治理闭环实战验收报告：新平台接入（库存划拨 + 自动开市场）与治理改参

- 链 ID：`clearpoint-dev-1`｜环境：4 节点 BFT 集群（M3-B 延续集群，全程未重启）｜Go module：`github.com/MTC-001/clearpoint`
- 本次未修改任何 `x/orderbook` 业务代码，未引入 `x/mint`、IBC 或 EVM；所有测试密钥均在 test keyring（`build/devnet/keyring`），私钥未入 git。

## 当前进程状态（收尾明确声明）

**结束后保留全部 4 个节点在线**（收尾时刚查询 4 个 RPC 高度均为 `565` 且 `catching_up=false`）：

| 节点 | PID | RPC 地址 | 停止命令（单节点） |
| --- | --- | --- | --- |
| node0 | 23600 | `http://127.0.0.1:26657` | `./scripts/stop-node.sh node0` |
| node1 | 19368 | `http://127.0.0.1:26659` | `./scripts/stop-node.sh node1` |
| node2 | 27116 | `http://127.0.0.1:26661` | `./scripts/stop-node.sh node2` |
| node3 | 25484 | `http://127.0.0.1:26663` | `./scripts/stop-node.sh node3` |

- 一键停止全部 4 节点：`./scripts/stop-all-4nodes.sh`
- 一键拉起全部 4 节点（若离线）：`./scripts/start-4nodes.sh`

---

## 0. 前置检查与账户注资（防法定人数与可用押金坑）

1. 4 节点在线与高度增长确认：`height` 从 `359` 在 5 秒后同步增至 `361`（4 个 RPC 全部一致，`catching_up=false`）。
2. 链上治理参数查询（`query gov params`）：
   - `voting_period = "2m0s"`（120s）、`quorum = "0.334"`、`threshold = "0.5"`、`min_deposit = [{"denom":"uzl","amount":"100000000"}]`（100 ZL）。
   - 4 个验证者各持有 1 亿 ZL 质押（投票权 `100,000,000,000,000` uzl，合计 `400,000,000,000,000` uzl）。单个验证者仅 25%，不足法定人数 33.4%，因此两个提案均由 **4 个验证者全部投 YES**。
3. 验证者操作账户在 keyring 中的 key 名与地址（`keys list`）及注资前可用余额：
   - `validator0` `clear1p9zv46r7esthnjj9r9q22c58f6l86g8tsczwsj`（注资前可用 uzl = `0`）
   - `validator1` `clear1keyvc3ys5987dv5eg7aswfy92mzwlwhqjsyz9v`（注资前可用 uzl = `0`）
   - `validator2` `clear1yky7rjqnque4qn2fzpc0rupc3pcguj6fu3xncn`（注资前可用 uzl = `0`）
   - `validator3` `clear1u7r52rlz5z2rhvxessh58t03hdt87cda333xut`（注资前可用 uzl = `0`）

用 `faucet` 普通 `bank send` 各补足 `10,000,000,000 uzl`（全部上链 `code=0`）：

| 验证者 key | faucet 转账 txhash | 上链高度 | code | 注资后可用 uzl |
| --- | --- | --- | --- | --- |
| validator0 | `D49CE4777756A564CD3E725AE6B1EB9A8EEE563635EFE83FC89E1749F955AA83` | 380 | 0 | `10000000000` |
| validator1 | `C0FAE30CE88C28FB8056E21A7354B1F9F744B02A898E517EE73F5B8B99665194` | 381 | 0 | `10000000000` |
| validator2 | `D1FAEC033D4B77384D526CB212E46AAA8C641BCC99708235A553A5B3F2192877` | 382 | 0 | `10000000000` |
| validator3 | `FA274E28F083FC6015E3A676AD697843BDCAF5271511BF5752CFFE216FCECA8E` | 384 | 0 | `10000000000` |

新建测试账户（test keyring）：
- 新平台 D 库存账户 `platform-d`：`clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z`（faucet 另补 gas 钱 `50,000,000uzl`，tx `443134BD...`，高度 386，code=0）
- 后续新终端用户 `platform-d-user`：`clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5`（faucet 给 gas 钱 `50,000,000uzl`，tx `12EDC5D2...`，高度 387，code=0）

`query auth module-account gov` 返回的真实 gov 模块账户地址：

```json
{"account": {"type": "/cosmos.auth.v1beta1.ModuleAccount", "value": {"account_number": 14541275249009342428, "address": "clear10d07y265gmmuvt4z0w9aw880jnsr700jezwyz0", "name": "gov", "permissions": ["burner"]}}}
```

---

## 任务 1：提交包含两条消息的新平台接入提案（proposal_id = 1）

- 用 `clearpointd tx orderbook register-market --generate-only --authority <gov真实地址> ...` 获取 `MsgRegisterMarket` 精确 protojson 模板：`@type` 为 `/orderbook.v1.MsgRegisterMarket`，字段为 `tick_size: "100"` 等字符串编码 uint64、`enabled: true`；随后设置 `authority` 为 gov 真实地址 `clear10d07y265gmmuvt4z0w9aw880jnsr700jezwyz0`。
- 提案 JSON 文件（已纳入 git，不含任何私钥）：`scripts/proposals/g1-proposal-1-onboard-uasset04.json`

完整提案 JSON 内容：

```json
{
  "messages": [
    {
      "@type": "/cosmos.bank.v1beta1.MsgSend",
      "from_address": "clear10d07y265gmmuvt4z0w9aw880jnsr700jezwyz0",
      "to_address": "clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z",
      "amount": [
        { "denom": "uasset04", "amount": "100000000000" }
      ]
    },
    {
      "@type": "/orderbook.v1.MsgRegisterMarket",
      "authority": "clear10d07y265gmmuvt4z0w9aw880jnsr700jezwyz0",
      "market": {
        "market_id": "ASSET04_ZL",
        "base_denom": "uasset04",
        "quote_denom": "uzl",
        "tick_size": "100",
        "min_order_qty": "1000",
        "max_order_qty": "10000000",
        "enabled": true
      }
    }
  ],
  "metadata": "https://clearpoint.local/proposals/g1-uasset04-platform-d.json",
  "deposit": "100000000uzl",
  "title": "G1: Onboard platform D uasset04 reserve and open ASSET04_ZL market",
  "summary": "Transfer all 100000000000 uasset04 reserve from gov module account to platform-d via bank.MsgSend and register market ASSET04_ZL via orderbook MsgRegisterMarket in a single governance proposal.",
  "expedited": false
}
```

提交真实命令与输出（`proposer = validator0`）：

```bash
clearpointd tx gov submit-proposal scripts/proposals/g1-proposal-1-onboard-uasset04.json \
  --from validator0 --keyring-backend test --keyring-dir build/devnet/keyring \
  --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 4000uzl --gas 800000 --yes --output json
```

```text
broadcast CheckTx code=0 txhash=443ABAC71E7E970A01F17D61C0E810F653562398242F2E50BF8D8C7AF39126C3
committed height=411 code=0
submit event: submit_proposal {'proposal_id': '1', 'proposal_proposer': 'clear1p9zv46r7esthnjj9r9q22c58f6l86g8tsczwsj', 'proposal_messages': '/cosmos.bank.v1beta1.MsgSend,/orderbook.v1.MsgRegisterMarket', 'msg_index': '0'}
submit event: proposal_deposit {'depositor': 'clear1p9zv46r7esthnjj9r9q22c58f6l86g8tsczwsj', 'amount': '100000000uzl', 'proposal_id': '1', 'msg_index': '0'}
Proposal right after submit: id=1 status=PROPOSAL_STATUS_VOTING_PERIOD voting_end_time=2026-12-28T06:07:32.3189224Z
```

---

## 任务 2：多验证者投票 YES 与提案通过确认

4 个验证者投 YES 的真实命令形式（`clearpointd tx gov vote 1 yes --from validatorN ... --fees 2000uzl --gas 400000`）与上链结果：

| 投票账户 | vote txhash | 上链高度 | DeliverTx code | tx fee |
| --- | --- | --- | --- | --- |
| validator0 | `828F0D466D5A9E3EB37545DEDE1CB65EF842061891646337807FDAFB6CE767CA` | 412 | 0 | 2000 |
| validator1 | `F9E42E5300693F5E9BD5417795FDB2C252A7046CCF5828B15F3A9158A25CB79B` | 413 | 0 | 2000 |
| validator2 | `613ACA3AD6F27D38F75E0C0170197822AB9A3EA37204B1F636872339483D450E` | 414 | 0 | 2000 |
| validator3 | `76891A88C477A519590D3C4E2CEF8B0CC39E8BB439A247F169F865C49A145D69` | 415 | 0 | 2000 |

投完 4 票后实时 tally 与投票记录（`query gov tally 1` / `query gov votes 1`）：

```json
{"tally": {"yes_count": "400000000000000", "abstain_count": "0", "no_count": "0", "no_with_veto_count": "0"}}
```

投票记录条数 `4`，每个选项均为 `VOTE_OPTION_YES`（weight `1.0`）。

120 秒投票期轮询真实输出：

```text
poll elapsed=  0.5s block_height=415 status=PROPOSAL_STATUS_VOTING_PERIOD
poll elapsed= 17.3s block_height=423 status=PROPOSAL_STATUS_VOTING_PERIOD
poll elapsed= 34.0s block_height=431 status=PROPOSAL_STATUS_VOTING_PERIOD
poll elapsed= 50.7s block_height=438 status=PROPOSAL_STATUS_VOTING_PERIOD
poll elapsed= 68.4s block_height=446 status=PROPOSAL_STATUS_VOTING_PERIOD
poll elapsed= 85.3s block_height=454 status=PROPOSAL_STATUS_VOTING_PERIOD
poll elapsed=102.1s block_height=462 status=PROPOSAL_STATUS_VOTING_PERIOD
poll elapsed=114.6s block_height=467 status=PROPOSAL_STATUS_PASSED
```

通过后再次查询确认：

```text
status= PROPOSAL_STATUS_PASSED id= 1
voting_start_time= 2026-12-28T06:05:32.3189224Z voting_end_time= 2026-12-28T06:07:32.3189224Z
final tally: {"tally": {"yes_count": "400000000000000", "abstain_count": "0", "no_count": "0", "no_with_veto_count": "0"}}
```

- 赞成票数占比：`yes_count = 400,000,000,000,000`（对应 4 个验证者全部投票权），`total voted = 4e14` → **赞成比例 100%（且占全网质押投票权 100%，远高于 quorum 0.334 与 threshold 0.5）**。
- 提案通过区块高度：轮询首次观测到 `PROPOSAL_STATUS_PASSED` 的区块高度为 **`467`**（此时提案在 `EndBlock` 投票期结算后已执行；`voting_end_time = 2026-12-28T06:07:32.3189224Z`）。
- 备注：投票结束后 `x/gov` 自动清理提案选票存储，再查 `query gov votes 1` 返回空数组（protojson 省略 `votes` 字段），而链上 `status` 与 `tally` 如上真实保存。

---

## 任务 3：库存自动到账、新市场自动开通与真实交易核验

### 3.1 余额与全网总供应量

提案执行前后 `uasset04` 库存归属变化（Python 查询断言通过）：

```text
提案执行前: gov 模块账户持有 uasset04 = 100000000000（10^11）
提案通过后: platform-d uasset04 = 100000000000；gov 模块账户 uasset04 = 0
TotalSupply(uasset04) = 100000000000（仍精确 10^11，纯所有权转移、零增发）
TotalSupply(uzl) = 1000000000000000（仍精确 10^15）
```

### 3.2 4 个 RPC 查询市场列表

4 个 RPC 端口（26657/26659/26661/26663）分别执行 `query orderbook markets`，4 份 JSON 完全一致（`ASSET04_ZL` 因 KV `0x01` 键字典序排第 1 位，`total: "4"`）：

```text
Markets after proposal 1 on all 4 RPCs (identical): ['ASSET04_ZL', 'GAME_ZL', 'MALL_ZL', 'MILE_ZL']
ASSET04_ZL: {"market_id":"ASSET04_ZL","base_denom":"uasset04","quote_denom":"uzl","tick_size":"100","min_order_qty":"1000","max_order_qty":"10000000","enabled":true}
pagination: {"next_key":null,"total":"4"}
```

### 3.3 platform-d 库存发放与新市场交易

① `platform-d` 向新用户 `platform-d-user` 普通转账 `5,000,000,000 uasset04`：

```bash
clearpointd tx bank send platform-d clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5 5000000000uasset04 --from platform-d ...
```

```text
txhash=59E51183491B4FC936D1EFD6A83F92487B004220B3D2FAE0F5E2843BFBDD819E height=488 CheckTx code=0 DeliverTx code=0 tx_fee=2000 gas_used=79790
After send: platform-d uasset04=95000000000 (= 100000000000 - 5000000000)，new user uasset04=5000000000
```

② 在新市场 `ASSET04_ZL`（tick=100, min=1000）完成交叉限价撮合：
- 新用户（`platform-d-user`）下买单：`price=10000 qty=2500` → tx `EDB8CD71BD95221B750EB3512B84C063BE5CE5D48BA15DE93971970D4F413A80`（height=490，`code=0`，`order_id=6`）。入簿确认：

```text
Resting buy order after placement: {"order_id":"6","market_id":"ASSET04_ZL","owner":"clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5","side":"BUY","price":"10000","rem_qty":"2500"}
```

- `platform-d` 下交叉卖单：`price=9500 qty=1500` → tx `36A197448EA09F2C19E3FAA60B200B7A6D7D4379CE2FCAD406D09934239D9689`（height=493，`code=0`）。上链事件：

```text
order_matched {'market_id': 'ASSET04_ZL', 'base_denom': 'uasset04', 'quote_denom': 'uzl', 'maker_order_id': '6', 'taker_order_id': '7', 'exec_price': '10000', 'fill_qty': '1500', 'maker_owner': 'clear1gxz30l58gzxlj620gygcy2dnh87zfplm9pcqn5', 'taker_owner': 'clear1dggvahnjhrvcwl73lzdaw2yhrf6spmemmas39z', 'taker_side': 'SELL', ...}
order_placed {'market_id': 'ASSET04_ZL', 'order_id': '7', 'side': 'SELL', 'limit_price': '9500', 'original_qty': '1500', 'resting_qty': '0', 'order_place_fee_uzl': '1000', ...}
ASSET04_ZL orderbook after match: {"bids": [{"price": "10000", "total_qty": "1000"}], "asks": []}
```

对账断言（均通过）：
- 成交价取 maker 买价 `10000`（高于 seller 限价 `9500`），成交 `1500 uasset04`：
  - 新用户可用 `uasset04` 精确增加 `+1500`（`5,000,000,000 → 5,000,001,500`）；
  - `platform-d` 可用 `uasset04` 减少 `1500`（锁入 1500、交付 1500），`platform-d` 收到货款 `1500×10000 = 15,000,000 uzl`，扣掉挂单费 `1000` 与 SELL tx fee `2000` 后净增精确对账通过；
  - 买单 ID 6 剩余量精确为 `2500 - 1500 = 1000` 留簿（盘口 `bids` 只有 `{price:"10000", total_qty:"1000"}`）。
- 4 个 RPC 的 `check-invariants` 全部 `ok=true`，且 4 个 RPC 查询新用户与 `platform-d` 的 `uasset04` 余额完全一致。

---

## 任务 4：第二个治理提案修改挂单费 `1000 → 2000`（proposal_id = 2）

### 4.1 提案 JSON（完整 Params 覆盖保护）

先查询链上完整 `params`（`{"order_place_fee_uzl":"1000","max_new_orders_per_block":2000,"allowed_base_denoms":[10个积分...]}`），仅将 `order_place_fee_uzl` 改为 `"2000"`，`max_new_orders_per_block=2000` 和全部 10 个 `allowed_base_denoms` 原样保留。

文件已纳入 git：`scripts/proposals/g1-proposal-2-update-order-fee.json`

```json
{
  "messages": [
    {
      "@type": "/orderbook.v1.MsgUpdateParams",
      "authority": "clear10d07y265gmmuvt4z0w9aw880jnsr700jezwyz0",
      "params": {
        "order_place_fee_uzl": "2000",
        "max_new_orders_per_block": 2000,
        "allowed_base_denoms": [
          "ugame", "umile", "umall", "uasset04", "uasset05",
          "uasset06", "uasset07", "uasset08", "uasset09", "uasset10"
        ]
      }
    }
  ],
  "metadata": "https://clearpoint.local/proposals/g1-update-order-place-fee.json",
  "deposit": "100000000uzl",
  "title": "G1-2: Update orderbook order_place_fee_uzl from 1000 to 2000",
  "summary": "Update full orderbook Params keeping max_new_orders_per_block and all 10 allowed_base_denoms unchanged, setting order_place_fee_uzl to 2000 uzl.",
  "expedited": false
}
```

提交与投票结果：

```text
submit-proposal txhash=FD60F038F08F42E34BA2D8CE8C555629F95B9FAE4C69A4ED62AB0F2762638DA5 height=506 DeliverTx code=0 tx_fee=4000 gas_used=208091
proposal_id = 2, after submit status = PROPOSAL_STATUS_VOTING_PERIOD, voting_end_time = 2026-12-28T06:11:01.6946925Z
```

4 个验证者 `tx gov vote 2 yes` 上链记录：

| 验证者 | vote txhash | 上链高度 | code | tx fee |
| --- | --- | --- | --- | --- |
| validator0 | `F07CBA712C83F41FDA5A457477A4221FFF1FD88E4FA1547B144AB609816F31E6` | 507 | 0 | 2000 |
| validator1 | `192605008D2A9A5830B0D88E1C02BC9DD5374F034A6F955B273761CDFE472986` | 508 | 0 | 2000 |
| validator2 | `E037263CEA946B76A86925603E3F58DB7035EBD17A1F4180591327BA7E75E0C1` | 509 | 0 | 2000 |
| validator3 | `15E668D63A5AB4F932DFEB0DCFA51A0284EE01713ED586A0A0960797D16DFD1B` | 510 | 0 | 2000 |

通过后状态与 tally：

```text
proposal 2 final poll elapsed=112.4s height=560 status=PROPOSAL_STATUS_PASSED
Proposal 2 PASSED: status=PROPOSAL_STATUS_PASSED yes=400000000000000 ratio=1.0000 tally={'yes_count': '400000000000000', 'abstain_count': '0', 'no_count': '0', 'no_with_veto_count': '0'}
```

- 赞成比例：`4e14 / 4e14 = 100%`（4 个验证者全部投票权投 YES）；首次轮询观测到 PASSED 的区块高度 **`560`**（`voting_end_time = 2026-12-28T06:11:01.6946925Z`）。

### 4.2 参数修改前后对比

| 参数 | 提案通过前 | 提案通过后 |
| --- | --- | --- |
| `order_place_fee_uzl` | `"1000"` | **`"2000"`** |
| `max_new_orders_per_block` | `2000` | `2000`（未变） |
| `allowed_base_denoms` | 10 个积分白名单（ugame, umile, umall, uasset04..uasset10） | 完全相同 10 个白名单，无丢失（Python 列表相等断言通过） |

### 4.3 新挂单费 2000 实际扣除验证

在 `ASSET04_ZL` 由新用户下一笔非交叉小买单 `price=8000 qty=1000`：

```text
$ clearpointd tx orderbook place-order --market ASSET04_ZL --side BUY --price 8000 --qty 1000 --from platform-d-user ...
txhash=989E643A41899EA94B9E324CB0FC6C4C1DACD5BCA5CCE3B085E383C5C8C51FE4 height=561 CheckTx code=0 DeliverTx code=0 tx_fee=2000 gas_used=102481
order_placed event under new fee: {'market_id': 'ASSET04_ZL', 'order_id': '8', 'side': 'BUY', 'limit_price': '8000', 'original_qty': '1000', 'resting_qty': '1000', 'order_place_fee_uzl': '2000'}
New-fee order ZL accounting: user decrease actual=8004000 expected=8004000 (= lock 8000000 + place_fee 2000 + tx_fee 2000); escrow delta = 8000000 (== lock 8000000)
```

核对结论：用户实际减少 ZL `8,004,000` = 锁仓 `8,000,000` + **新挂单费 `2,000`** + gas 手续费 `2,000`；托管专户增加恰好等于锁仓 `8,000,000`（挂单费走社区池不进入托管）；4 个节点 `check-invariants` 均为 `ok=true`。

---

### Git 提交记录（git log -1 --oneline 实测输出）

以下为包含两份提案 JSON、报告正文及零私钥文件的提交执行 `git log -1 --oneline` 的真实返回：

```text
d535377 G1: gov proposals for platform onboarding and order fee update with live verification
```
