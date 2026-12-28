# ClearPoint M3-A 验收报告：`x/orderbook` 多市场订单簿模块实现与单节点集成

- Go module：`github.com/MTC-001/clearpoint`｜链 ID：`clearpoint-dev-1`｜二进制：`build/clearpointd.exe`（`0.1.0-m1`）
- 基线：Cosmos SDK `v0.55.2` + CometBFT `v0.40.0`（与 M1/M2 相同，`go.mod` 未变动）
- 范围：仅 M3-A（模块实现、挂载、30 条单测 + 随机仿真、单节点集成验证）。**未编写任何 IBC / 跨链桥 / EVM 代码，未做多节点订单簿实战（留待 M3-B）。**

## 0. 最终进程状态

验收完成后已执行 `taskkill.exe //F //IM clearpointd.exe` 停掉本次 C 阶段单节点并确认：
`tasklist` 无 `clearpointd.exe`（进程数为 0），`26657` 端口已释放。机器上当前**没有残留运行的节点进程**。

---

## 1. 模块文件结构与关键设计对齐说明

### 1.1 文件清单

```text
proto/orderbook/v1/
  orderbook.proto       # Params / Market / Order / Side(BUY=1,SELL=2,SIDE_UNSPECIFIED=0) / GenesisState
  tx.proto              # service Msg（cosmos.msg.v1.service）+ 5 个 Msg（含 cosmos.msg.v1.signer 注解）及 Response
  query.proto           # service Query + QueryClient/REST 路由（含 Pagination、盘口聚合、CheckInvariants）

x/orderbook/
  module.go             # AppModule / AppModuleBasic（DefaultGenesis/ValidateGenesis/InitGenesis/ExportGenesis/RegisterServices/BeginBlock）
  types/
    *.pb.go, *.pb.gw.go # 由锁定版本 protoc-gen-gocosmos / grpc-gateway 生成（非手写）
    keys.go             # StoreKey="orderbook"，0x00~0x06 前缀与 Key 编码函数（买簿 MaxUint64-price BE + orderID BE）
    errors.go           # SPEC §10 错误码 2~22 逐一注册（errorsmod.Register(ModuleName, code, ...)）
    params.go           # DefaultParams（1000 / 2000 / 10 个积分 denom）与 ValidateBasicParams
    genesis.go          # DefaultGenesisState 与纯函数 ValidateGenesis（允许 rem_qty < min_order_qty 的存量尘埃单）
    codec.go            # RegisterInterfaces（注册 5 个 sdk.Msg 实现）
    expected_keepers.go # 窄接口 BankKeeper / DistributionKeeper（与 SPEC §3 签名完全一致）
    events.go           # 事件类型常量
    msgs.go             # 5 个 Msg 的 ValidateBasic() 静态检查
  keeper/
    keeper.go           # NewKeeper（校验 authority 非空）、KV 读写辅助、0x05 next_order_id、0x06 计数器、BeginBlock
    msg_server.go       # 5 个 Msg handler：严格按 SPEC §5.1~5.5 顺序与错误码执行
    invariants.go       # CheckInvariants(ctx) 纯只读检查 INV-1~INV-5（KV 迭代器遍历，不改状态）
    genesis.go          # keeper InitGenesis（先 ValidateGenesis，写 KV 后强制执行 CheckInvariants）与 ExportGenesis（按 order_id 排序）
    query.go            # types.QueryServer 8 个只读查询方法（含分页、聚合 depth 上限 500、定位索引点查）
    regex.go            # market_id 正则 ^[A-Z0-9_]{2,32}$
    test_harness_test.go# 基于全内存 app.ClearPointApp 的真实 bank/distribution 测试环境（ctx.CacheContext 原子回滚）
    orderbook_t01_t30_test.go # T-01~T-30（函数名 TestT01_... 至 TestT30_...）
    random_sim_test.go  # TestOrderbookRandomSimulation（5 种子 × 200 区块 × 20~80 消息）
  client/cli/
    tx.go               # tx orderbook place-order / cancel-order / register-market / set-market-enabled
    query.go            # query orderbook params / market / markets / orderbook / order / orders-by-owner / check-invariants

scripts/
  gen-proto.sh          # 可重复执行的 proto 生成脚本（锁定插件版本参数与 M 映射）
```

### 1.2 代码生成工具链（未使用 `@latest`）

| 工具 | 版本 | 依据 |
| --- | --- | --- |
| `protoc` | `libprotoc 3.20.3` | npmmirror 官方镜像下载 |
| `protoc-gen-gocosmos` | `github.com/cosmos/gogoproto@v1.7.2` | 与项目 `go.mod` 中 `gogoproto v1.7.2` 完全一致 |
| `protoc-gen-grpc-gateway` | `github.com/grpc-ecosystem/grpc-gateway@v1.16.0` | 与项目 `go.mod` 中 `grpc-gateway v1.16.0` 完全一致 |

生成参数严格对齐 SDK v0.55.2 官方 `proto/buf.gen.gogo.yaml`：
`plugins=grpc,Mgoogle/protobuf/any.proto=github.com/cosmos/gogoproto/types/any`，并补充 `google/api`、`cosmos_proto`、`cosmos/msg/v1`、`pagination.proto` 的 `M` 包路径映射，避免生成错误 import。生成产物已干净编译通过。

### 1.3 硬红线核对

1. **零铸币**：`app/app.go` 未挂载 `x/mint`；`maccPerms["orderbook"] = []string{}`（空权限），`init()` 中除原有“任意模块含 `Minter` 即 `panic`”外，新增 `len(maccPerms[orderbook]) != 0` 即 `panic`（burner 也不给）。在线 `query auth module-accounts` 实测 `orderbook` 权限为 `[]`。
2. **确定性**：状态转换遍历一律用 KV 前缀**正序**迭代器（`store.Iterator(prefix, storetypes.PrefixEndBytes(prefix))` 或 `KVStorePrefixIterator`），撮合前取首条后立即 `Close()` 迭代器再写 KV；买簿键用 `MaxUint64 - price` 大端编码实现价格降序 + 同价 `order_id` 大端升序 FIFO（T-14/T-15 专项验证）；金额乘法用 `math.Int` 并检查 `.IsUint64()`；无 `float64`、无本地时钟、无内存权威订单簿。
3. **只存活跃订单与事件溯源**：完全成交与撤单同步物理删除主键和 `0x04` 九字节定位索引（`[side_byte(1/2)] + uint64be(price)`）。`order_matched` 事件包含 SPEC §8 全部属性及 `taker_side`（下方 C 阶段贴出真实上链事件）。
4. **边界语义**：`min_order_qty` 只在 `MsgPlaceOrder` 入口校验（部分成交剩余尘埃单与 Genesis 存量单只要求 `rem_qty > 0`）；市场 `enabled=false` 仅拒绝下单、照常撤单全额退款（T-17/T-23/T-28 覆盖）。
5. **挂载细节**：
   - `M_escrow` 地址从 `BlockedAddresses()` 中显式移除（SPEC §2.3 要求外部可直接误转，INV-1 用 `>=`，T-30 验证）。
   - `InitGenesis` 顺序中 `orderbook` 排在 `bank` **之后**，保证 `InitGenesis` 末尾执行 `CheckInvariants` 时 `bank.balances` 已初始化（如果手工造了未配足托管资金的开仓创世会直接拒绝启动，T-29 验证）。
   - `AppModule` 实现 `BeginBlock(ctx context.Context) error` 并注册进 `SetOrderBeginBlockers`，每块把 `0x06` 计数器重置为 0（T-25 验证）。

### 1.4 创世初始化（`scripts/patch_genesis.py`）

每次运行 `init-devnet.sh`（N=1 或 N=4）都会写入 `app_state.orderbook`：
- `params`：`order_place_fee_uzl="1000"`、`max_new_orders_per_block=2000`、`allowed_base_denoms` 为 10 个积分 denom（`ugame, umile, umall, uasset04..uasset10`，不含 `uzl`）；
- 预置 3 个市场：`GAME_ZL`(`ugame`) / `MILE_ZL`(`umile`) / `MALL_ZL`(`umall`)，`quote_denom="uzl"`，`tick_size="100"`，`min_order_qty="1000"`，`max_order_qty="10000000"`，`enabled=true`；
- `orders=[]`、`next_order_id="1"`；10 个积分总供应量仍各 `10^11`、总 `uzl` 仍 `10^15`。

---

## 2. 验收 A：`go test ./x/orderbook/... -v` 真实结果

实际执行命令：

```bash
go test ./x/orderbook/... -v
```

退出码为 `0`，完整原始输出中 `--- PASS` 与 `ok` 行如下（30 个编号测试逐一 PASS + 随机仿真 PASS，0 个 `FAIL`）：

```text
--- PASS: TestT01_RegisterMarketByGov (0.09s)
--- PASS: TestT02_RegisterMarketRejectNonGov (0.05s)
--- PASS: TestT03_RegisterMarketRejectNotInWhitelist (0.06s)
--- PASS: TestT04_RegisterMarketRejectUzlAsBase (0.05s)
--- PASS: TestT05_RegisterMarketRejectDuplicateBase (0.06s)
--- PASS: TestT06_RegisterMarketRejectDuplicateIdAndBadTick (0.06s)
--- PASS: TestT07_PlaceOrderInvalidParamsNoLock (0.06s)
--- PASS: TestT08_PlaceOrderInsufficientFeeRejected (0.06s)
--- PASS: TestT09_PlaceOrderInsufficientLockRejected (0.11s)
--- PASS: TestT10_SimpleBuyRestsOnBook (0.07s)
--- PASS: TestT11_SimpleSellRestsOnBook (0.06s)
--- PASS: TestT12_ExampleA_BuyerMakerSellerTaker (0.07s)
--- PASS: TestT13_ExampleB_CrossTwoLevelsWithRefund (0.07s)
--- PASS: TestT14_PricePriorityBeforeTime (0.06s)
--- PASS: TestT15_TimePriorityWithinSamePriceFIFO (0.07s)
--- PASS: TestT16_PartialFillRestsWithRemainder (0.06s)
--- PASS: TestT17_DustRemainderBelowMinQtyStaysOpen (0.06s)
--- PASS: TestT18_SelfTradeConservation (0.05s)
--- PASS: TestT19_CancelBuyOrderRefundsExact (0.06s)
--- PASS: TestT20_CancelSellOrderRefundsExact (0.05s)
--- PASS: TestT21_CancelByNonOwnerRejected (0.06s)
--- PASS: TestT22_CancelAlreadyMatchedOrUnknownRejected (0.06s)
--- PASS: TestT23_DisabledMarketRejectsPlaceButAllowsCancel (0.06s)
--- PASS: TestT24_UpdateParamsByGovOnly (0.05s)
--- PASS: TestT25_PerBlockOrderLimitAndCounterReset (0.06s)
--- PASS: TestT26_QueryOrderbookDepthAggregation (0.06s)
--- PASS: TestT27_ExportImportGenesisRoundTrip (0.12s)
--- PASS: TestT28_ValidateGenesisRejectsBadInputs (0.05s)
--- PASS: TestT29_InitGenesisFailsWhenEscrowUnderfunded (0.06s)
--- PASS: TestT30_DirectTransferToEscrowDoesNotBreakSolvency (0.05s)
--- PASS: TestOrderbookRandomSimulation (12.34s)
    --- PASS: TestOrderbookRandomSimulation/seed_1001 (2.73s)
    --- PASS: TestOrderbookRandomSimulation/seed_8920 (2.38s)
    --- PASS: TestOrderbookRandomSimulation/seed_16839 (2.39s)
    --- PASS: TestOrderbookRandomSimulation/seed_24758 (2.43s)
    --- PASS: TestOrderbookRandomSimulation/seed_32677 (2.42s)
PASS
ok  	github.com/MTC-001/clearpoint/x/orderbook/keeper	14.415s
FAIL count: 0
```

测试实现说明：
- 所有测试基于全内存 `app.ClearPointApp` 的真实 `bankKeeper`、`distrKeeper`（`FundCommunityPool` 真实跑通并更新社区池 KV）和 `accountKeeper`；每条消息在 `ctx.CacheContext()` 内执行，失败直接丢弃 cache（精确验证交易级原子回滚，T-09 证实挂单费未流出到社区池）。
- 30 条测试每条结束均断言 `keeper.CheckInvariants(ctx)` 通过（T-29 在独立 `cacheCtx` 上断言非法 InitGenesis 失败后，在干净环境上继续断言 `CheckInvariants` 通过）。
- SPEC §6 算例 B 的成交数量（60/100）小于 GAME_ZL 默认 `min_order_qty=1000`，测试 T-13 中将该夹具市场的 `min_order_qty` 设为 `10` 使数值前置条件可达（聚焦跨两档成交与退差公式，其余价格/数量/金额按 SPEC §6 原值以表达式计算核对）。T-17 则专门测试正常入口下 `min=1000` 产生 `100` 尘埃剩余量合法留簿。

---

## 3. 验收 B：编译、创世重建与 `validate-genesis`

实际执行命令（先确认 0 个 `clearpointd.exe` 运行，避免 Windows exe 文件锁）：

```bash
CGO_ENABLED=0 go build -p 2 -trimpath \
  -ldflags "-s -w -X github.com/cosmos/cosmos-sdk/version.Version=0.1.0-m1" \
  -o build/clearpointd.exe ./cmd/clearpointd

SKIP_BUILD=1 ./scripts/init-devnet.sh 1
```

说明：上面刚用 `CGO_ENABLED=0 go build` 编译出最新二进制，随后 `init-devnet.sh 1` 加 `SKIP_BUILD=1` 直接复用该二进制重建 `build/devnet`（避免本机有限分页提交额度下重复链接触发 OOM；不加 `SKIP_BUILD` 脚本本身也会用 `CGO_ENABLED=0 go build` 重新编译）。

真实输出：

```text
=== B1: explicit CGO_ENABLED=0 go build ===
0.1.0-m1
=== B2: ./scripts/init-devnet.sh 1 (SKIP_BUILD=1 reusing just-built binary to avoid OOM duplicate link) ===
==> Initializing 1 node home(s), chain-id=clearpoint-dev-1
[patch_genesis] wrote initial balances + 10 point denoms to build\devnet\node0\config\genesis.json
[patch_genesis] N=1 self_stake_each=100000000000000 reserve_uzl=300000000000000 gov_uzl=300000000000000 multisig_uzl=200000000000000 faucet_uzl=100000000000000
==> Generating 1 gentx(s), self-stake = 100000000000000uzl each
Genesis transaction written to "build\\devnet\\node0\\config\\gentx\\gentx-46b8f633ed64b268f5d850dc999286b85a2315cc.json"
[patch_genesis] synced supply in build\devnet\node0\config\genesis.json: uzl=1000000000000000, 10 point denoms each=100000000000, gentxs=1
[init-devnet] verified gen_txs=1, no mint/crisis, zero slashing & zero deposit-burn params
==> Validating genesis
File at build\devnet\node0\config\genesis.json is a valid genesis file
File at build\devnet\node0\config\genesis.json is a valid genesis file

=== B3: explicit clearpointd validate-genesis ===
File at build\devnet\node0\config\genesis.json is a valid genesis file
File at build\devnet\node0\config\genesis.json is a valid genesis file
```

---

## 4. 验收 C：单节点链集成实测

启动命令（后台运行，`--home build/devnet/node0`，RPC 26657；中途修 CLI `--node` 查询 flag 后重启过一次并复用原 home 继续出块）：

```bash
nohup ./build/clearpointd.exe start --home build/devnet/node0 > build/devnet/m3a-node.log 2>&1 &
```

链启动时 `x/orderbook` 的 `AppModule.InitGenesis` 正常完成且内部 `CheckInvariants` 通过，高度持续增长（`chain_id=clearpoint-dev-1`，重启示高度 15 后继续出块）。

### 4.1 C1：查询 orderbook params、markets 与在线权限

```text
$ ./build/clearpointd.exe query orderbook params --node tcp://127.0.0.1:26657 --output json
{"params":{"order_place_fee_uzl":"1000","max_new_orders_per_block":2000,"allowed_base_denoms":["ugame","umile","umall","uasset04","uasset05","uasset06","uasset07","uasset08","uasset09","uasset10"]}}

$ ./build/clearpointd.exe query orderbook markets --node tcp://127.0.0.1:26657 --output json
{"markets":[{"market_id":"GAME_ZL","base_denom":"ugame","quote_denom":"uzl","tick_size":"100","min_order_qty":"1000","max_order_qty":"10000000","enabled":true},{"market_id":"MALL_ZL","base_denom":"umall","quote_denom":"uzl","tick_size":"100","min_order_qty":"1000","max_order_qty":"10000000","enabled":true},{"market_id":"MILE_ZL","base_denom":"umile","quote_denom":"uzl","tick_size":"100","min_order_qty":"1000","max_order_qty":"10000000","enabled":true}],"pagination":{"next_key":null,"total":"3"}}
```

（markets 返回顺序 `GAME_ZL, MALL_ZL, MILE_ZL` 正是 `0x01|market_id` KV 字典序正序遍历结果。）

在线不变量与模块权限：

```text
$ clearpointd query orderbook check-invariants --node tcp://127.0.0.1:26657 --output json
{"ok":true,"detail":""}

orderbook module perms = []
PASS: orderbook module account has [] permissions and no module has minter
```

### 4.2 C2：CLI 真实下单、撮合与查询/余额核对

测试地址：
- 用户 A（keyring `user-a`）：`clear1p5ewc2vghnnq7x2lxgqta866dehf403a8j8k6z`
- 平台库存地址（keyring `platform-inventory`）：`clear1x8rxayg0a68z63vke7a6z7dqham8k0kznzdzau`
- 水龙头（keyring `faucet`）：`clear1z8gwretp07352xu45c6xq09pe0pzkltghl4783`
- 托管专户 `M_escrow`（`debug module-address orderbook`）：`clear1nktm8p0dnf5dx3l6f6r7t0jhtwqr8csusv7hcj`

前置资金（A 初始无 ZL 付 gas/锁仓、库存地址初始无 ZL 付 gas，从 `faucet` 普通转账补充，仅动用创世水龙头余额）：

```text
bank send 100000000uzl: committed: txhash=C91AE6FB0CDD0BFEA4C5C7120F762D04180FA74512C4D3EA7E289FD70E4EC8F1 height=37 code=0 gas_used=89222
bank send 50000000uzl: committed: txhash=CC9CDB9FEF2C828AC4FB78248F6CAF0A4A8D376F16DA4E523E361AA0C3A63341 height=38 code=0 gas_used=65321
A ugame balance (expect 0): 0
ESCROW uzl balance (expect 0): 0
```

A 下买单（限价 `10000`、数量 `5000`）：

```bash
./build/clearpointd.exe tx orderbook place-order --market GAME_ZL --side BUY --price 10000 --qty 5000 \
  --from user-a --keyring-backend test --keyring-dir build/devnet/keyring \
  --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 2000uzl --gas 400000 --yes --output json
```

```text
place-order broadcast: {"height":"0","txhash":"E3A17AE4348E4D319AAFACBD896FDF2CEFE2F994514F7FF4AD7E211A5F143AE0","codespace":"","code":0,...}
committed: txhash=E3A17AE4348E4D319AAFACBD896FDF2CEFE2F994514F7FF4AD7E211A5F143AE0 height=40 code=0 gas_used=126456
order_placed event attrs: {'market_id': 'GAME_ZL', 'order_id': '1', 'owner': 'clear1p5ewc2vghnnq7x2lxgqta866dehf403a8j8k6z', 'side': 'BUY', 'limit_price': '10000', 'original_qty': '5000', 'resting_qty': '5000', 'order_place_fee_uzl': '1000', 'msg_index': '0'}
```

查询订单、盘口与 owner 订单列表：

```text
$ clearpointd query orderbook order GAME_ZL 1 --node tcp://127.0.0.1:26657 --output json
{"order":{"order_id":"1","market_id":"GAME_ZL","owner":"clear1p5ewc2vghnnq7x2lxgqta866dehf403a8j8k6z","side":"BUY","price":"10000","rem_qty":"5000"}}

$ clearpointd query orderbook orderbook GAME_ZL --node tcp://127.0.0.1:26657 --output json
{"bids":[{"price":"10000","total_qty":"5000"}],"asks":[]}

$ clearpointd query orderbook orders-by-owner <A> --node tcp://127.0.0.1:26657 --output json
{"orders":[{"order_id":"1","market_id":"GAME_ZL","owner":"clear1p5ewc2vghnnq7x2lxgqta866dehf403a8j8k6z","side":"BUY","price":"10000","rem_qty":"5000"}],"pagination":{"next_key":null,"total":"1"}}
```

余额与托管核对（Python 用表达式精确计算）：

```text
Before place: A_uzl=100000000 ESCROW_uzl=0
After place:  A_uzl=49997000  A_ugame=0 ESCROW_uzl=50000000
PASS C2 place: locked escrow +50000000 uzl; A uzl change = -50003000 (lock 50000000 + place_fee 1000 + tx gas fee 2000); order on book RemQty=5000
```

额外演示真实撮合（库存地址向 A 的买簿卖出 `2000 ugame`）：

```bash
./build/clearpointd.exe tx orderbook place-order --market GAME_ZL --side SELL --price 10000 --qty 2000 \
  --from platform-inventory ...（同上 flags）
```

上链交易返回与真实上链事件（注意 `order_matched` 带齐 `taker_side: 'SELL'` 等全部属性；全成吃单仍发 `order_placed` 且 `resting_qty: '0'`）：

```text
$ query tx C9A14D3B199E1AE6739F16A74D0743C53BD67B400F96F0B0D250C985B3F8B6D1（height=42, code=0, gas_used=141152）
order_matched {'market_id': 'GAME_ZL', 'base_denom': 'ugame', 'quote_denom': 'uzl', 'maker_order_id': '1', 'taker_order_id': '2', 'exec_price': '10000', 'fill_qty': '2000', 'maker_owner': 'clear1p5ewc2vghnnq7x2lxgqta866dehf403a8j8k6z', 'taker_owner': 'clear1x8rxayg0a68z63vke7a6z7dqham8k0kznzdzau', 'taker_side': 'SELL', 'msg_index': '0'}
order_placed {'market_id': 'GAME_ZL', 'order_id': '2', 'owner': 'clear1x8rxayg0a68z63vke7a6z7dqham8k0kznzdzau', 'side': 'SELL', 'limit_price': '10000', 'original_qty': '2000', 'resting_qty': '0', 'order_place_fee_uzl': '1000', 'msg_index': '0'}
```

撮合后盘口与余额核对：

```text
{"bids":[{"price":"10000","total_qty":"3000"}],"asks":[]}
After match: A_uzl=49997000 A_ugame=2000 ESCROW_uzl=30000000 INV_uzl=69997000
Remaining qty on A's order before cancel = 3000
PASS C2 match: A received +2000 ugame, buy order remainder = 3000, escrow uzl = remaining liability 30000000 uzl
```

（库存地址 uzl `50,000,000 → 69,997,000`：收到 `2000 × 10000 = 20,000,000` 成交款并减去 `2000` 交易 gas 手续费；成交价取 maker 挂单价 `10000`。）

### 4.3 C3：CLI 撤剩余单与精确退款

命令：

```bash
./build/clearpointd.exe tx orderbook cancel-order --market GAME_ZL --order-id 1 \
  --from user-a --keyring-backend test --keyring-dir build/devnet/keyring \
  --chain-id clearpoint-dev-1 --node tcp://127.0.0.1:26657 --fees 2000uzl --gas 400000 --yes --output json
```

真实输出：

```text
committed: txhash=B3C2DE2086C4F7C9AD3197BF103E0F0360A80D9F85C8B117FC12A18B64EE6F56 height=44 code=0 gas_used=64440
After cancel: A_uzl=79995000 A_ugame=2000 ESCROW_uzl=0
Query cancelled order (expect not found / non-zero exit):
rpc error: code = NotFound desc = rpc error: code = NotFound desc = order not found: key not found
(exit non-zero as expected)
Query orderbook after cancel:
{"bids":[],"asks":[]}

{"ok":true,"detail":""}
PASS C3 cancel: refunded exactly 30000000 uzl from escrow to A; A net ZL delta = 29998000 (= refund 30000000 - tx gas fee 2000, zero place fee on cancel); order removed & book empty
```

核对明细：撤单前托管余额为 `30000000 uzl`，撤单后变为 `0`（主键与 `0x04` 索引同步删除，随后查询返回 gRPC `NotFound`）；A 的 ZL 增加 `29998000` = 剩余锁仓退款 `30000000` − 本笔交易 gas 费 `2000`，**未收取任何 `order_place_fee`**；A 的 `ugame` 仍为 `2000` 不变。

### 4.4 C4：总供应量核验

```text
$ clearpointd query bank total-supply-of uzl --node tcp://127.0.0.1:26657 --output json
{"amount":{"denom":"uzl","amount":"1000000000000000"}}

$ clearpointd query bank total-supply-of ugame --node tcp://127.0.0.1:26657 --output json
{"amount":{"denom":"ugame","amount":"100000000000"}}

PASS C4 supply: uzl = 1000000000000000
PASS C4 supply: ugame = 100000000000
PASS C4 supply: umile = 100000000000
PASS C4 supply: umall = 100000000000
```

（上面 C4 两段原始 JSON 打印为多行缩进，字段与数值一致。）

---

## 5. Git 管理与 `.gitignore`

- `.gitignore` 保持排除 `build/`、`priv_validator_key.json`、`node_key.json`、`keyring-test/` 等目录和文件；提交前已用 `git status` / `git ls-files` 核查 `build/` 与私钥均未入库。

### Git 提交记录（git log -1 --oneline 实测输出）

以下为包含本模块全部代码、测试、脚本与报告正文的提交执行 `git log -1 --oneline` 的真实返回：

```text
846848c M3-A: implement x/orderbook matching module, tests, and app integration
```
