# SPEC-02：多市场订单簿模块（`x/orderbook`）协议规格书

- 版本：v0.2.0（对应《清分链白皮书》v0.2 第 §2、§5.2、§6、§8.1、§8.2 节）
- 模块名（ModuleName）：`orderbook`；Keeper 标识：`types.ModuleName = "orderbook"`
- 目标实现基线：Go + Cosmos SDK v0.55.x（结构兼容 v0.53.x；所有 `math.Int` 使用 `cosmossdk.io/math`）+ CometBFT BFT
- 治理 authority：gov 模块账户地址（构造 Keeper 时传入并校验非空；所有治理消息要求 `msg.Authority == keeper.authority`）
- 验收目标里程碑：M3（本地 4 节点多市场撮合与 Genesis 导入导出）

> 使用方式：本文是实现契约（Contract）。写 Go 代码（包括借助 AI 生成代码）时，数据结构、Key 编码、校验顺序、伪代码、错误码和不变量必须逐条对齐；遇到实现细节冲突时，以本文确定性约束为准，不得自行引入随机性或浮点数。

---

## 0. 不可协商的确定性纪律（Consensus-Safe Rules）

以下任何一条违反都会导致不同节点 `AppHash` 不一致、链分叉：

1. **禁止在状态转换中直接 `range` Go 的 `map`**：Go map 遍历顺序随机。遍历订单或市场一律通过 KV Store 的前缀迭代器（`Iterator` / 显式收集后按 `order_id` 升序排序）。只读查询接口（Query）虽然不改共识状态，但也按相同规则排序返回，保证返回结果可复现。
2. **禁止浮点数参与任何余额、价格、数量、手续费计算**：链上结构体中价格与数量一律为 `uint64` 整型（Proto `uint64`）；计算乘积 `price × qty` 时转换为 `math.Int`（大整数）后再运算并检查溢出，禁止 `float64` 中转。
3. **禁止在共识逻辑中读取本地时钟 `time.Now()`、随机数生成器、节点本地文件或网络状态**：所有时间相关逻辑以区块时间 `ctx.BlockTime()` 为准（v0.2.0 的 GTC 订单本版不依赖时间，故此仅作纪律声明）。
4. **所有资产变动必须通过 `bankKeeper` 完成**：严禁直接修改账户余额 KV；任何业务错误通过 `return error` 触发 Cosmos 交易级回滚（见 §5.6）。
5. **模块账户零特殊权限**：`maccPerms["orderbook"]` 必须为空切片 `[]string{}`（**严禁包含 `Minter` 或 `Burner`**）。bank 模块的模块间转账函数（`SendCoinsFromAccountToModule` / `SendCoinsFromModuleToAccount`）不要求 Minter/Burner 权限即可正常划转托管资金，因此本模块既能收发托管币，又在代码层永远不可能铸造或销毁任何 `denom`。
6. **跨模块状态修改与顺序**：模块内计数器、订单余量、市场配置的修改必须全部落在模块 KVStore 内，不依赖内存全局变量缓存订单簿（**严禁使用进程内 `sync.Map` 作为权威订单簿**；节点重启或状态同步后必须从 KVStore 完整恢复）。内存缓存若用于优化，只能作为 KV 的只读加速镜像且可安全丢弃。

---

## 1. 术语、资产与单位约定

| 术语 | 定义 |
|---|---|
| `base_denom` | 市场内被买卖的积分资产 denom（如 `ugame`），必须是治理白名单 `allowed_base_denoms` 成员 |
| `quote_denom` | 市场计价与结算资产 denom，v0.2.0 **固定只允许 `"uzl"`**（字段保留用于 v2 扩展） |
| `price` | 每 1 个 `base_denom` 最小单位值多少 `uzl`（整数，`uzl / 单位积分`），无除法 |
| `qty` / `RemQty` | 积分数量，以该积分最小单位（即 1 积分）计，正整数 `uint64` |
| `taker`（吃单方） | 新提交的 `MsgPlaceOrder`，立即与簿内已有订单撮合的一方 |
| `maker`（挂单方） | 已在订单簿 KV 中存在的对手方订单；成交价永远取 maker 的 `Price` |
| 买单锁定负债 | 某未成交买单在托管账户对应的债务：`Price × RemQty`（单位 `uzl`） |
| 卖单锁定负债 | 某未成交卖单在托管账户对应的债务：`RemQty`（单位 `base_denom`） |

**最小锁仓与无手续费抵扣原则**：下单锁定的担保资金**不用于抵扣固定挂单费**；固定挂单费 `order_place_fee_uzl` 从用户可用 `uzl` 余额**单独**扣除并注入治理社区池。

---

## 2. 数据结构与 KV 存储编码

### 2.1 Proto 核心结构（`proto/orderbook/v1/orderbook.proto` 等价定义）

```protobuf
message Params {
  uint64 order_place_fee_uzl = 1;        // 默认 1000
  uint32 max_new_orders_per_block = 2;   // 默认 2000（全市场合计新增订单消息上限）
  repeated string allowed_base_denoms = 3; // 治理白名单：初始 10 个创世积分 denom，不含 "uzl"
}

message Market {
  string market_id = 1;        // 唯一标识，正则 ^[A-Z0-9_]{2,32}$，建议形如 "GAME_ZL"
  string base_denom = 2;       // 如 "ugame"，不等于 "uzl"
  string quote_denom = 3;      // 本版固定 "uzl"
  uint64 tick_size = 4;        // 价格最小变动单位（uzl），默认 100，必须 > 0
  uint64 min_order_qty = 5;    // 默认 1000
  uint64 max_order_qty = 6;    // 默认 10000000
  bool enabled = 7;            // 是否允许新下单（不影响撤单）
}

message Order {
  uint64 order_id = 1;         // 全模块单调递增唯一 ID（Time-Priority 序号）
  string market_id = 2;        // 所属市场
  string owner = 3;            // bech32 地址字符串（内部编码亦可用原始字节，本规格统一存字符串）
  Side side = 4;               // BUY = 0? 明确枚举见下：BUY = 1, SELL = 2, 0 为 UNSPECIFIED 非法
  uint64 price = 5;            // 限价（uzl/单位）
  uint64 rem_qty = 6;          // 剩余未成交数量（> 0）
}
// enum Side: SIDE_UNSPECIFIED = 0; BUY = 1; SELL = 2;

message GenesisState {
  Params params = 1;
  repeated Market markets = 2;
  repeated Order orders = 3;     // 仅当前未成交（活跃）订单
  uint64 next_order_id = 4;      // 下一个待分配 ID，必须大于所有现存 order_id
}
```

**不存历史订单与冗余汇总字段的设计决策**：
- 链上 KV **只存当前未成交活跃订单（Open Orders）**；已完全成交或已撤销的订单**从 KV 物理删除**，不在链上存归档表。
- 历史成交、历史撤单事实通过 **区块交易与事件（Events，见 §8）** 对外提供，由 M4 的 Java 索引器落库查询。
- 不维护 `TotalLocked` 之类的冗余汇总字段，防止"订单集合与汇总字段双写不同步"。核对负债时通过遍历活跃订单即时求和。

### 2.2 KV Key 布局与价格-时间优先编码（关键）

模块 KV 前缀约定（字节串，`|` 仅作分隔示意、实际不写分隔符）：

| 用途 | Key 编码（大端 BigEndian 无符号整数） | Value |
|---|---|---|
| 全局参数 | `0x00` | `Params` Proto 编码（或二进制编解码器） |
| 市场配置 | `0x01 \| bytes(market_id)` | `Market` Proto 编码 |
| 买单簿（BUY） | `0x02 \| uint16be(len(market_id)) \| bytes(market_id) \| uint64be(MaxUint64 - price) \| uint64be(order_id)` | `Order` Proto 编码（含剩余量） |
| 卖单簿（ASK） | `0x03 \| uint16be(len(market_id)) \| bytes(market_id) \| uint64be(price) \| uint64be(order_id)` | `Order` Proto 编码 |
| 活跃订单定位索引（供撤单/按 ID 点查） | `0x04 \| uint64be(order_id)` | 固定 9 字节：`side_byte(1B: 1=BUY, 2=SELL)` 拼接 `uint64be(price)(8B)`（随主订单创建写入、主订单删除时同步删除） |
| 下一个订单 ID | `0x05` | `uint64be(next_order_id)`（初值 1；0 保留不用） |
| 本区块新增订单计数 | `0x06` | `uint32be(orders_in_current_block)`（`BeginBlock` 重置为 0） |

**为什么买单 Key 要用 `MaxUint64 - price` 而不是反向迭代器 `ReverseIterator`？**
- 若直接按 `price_be` 正序编码再用反向迭代器，价格确实从大到小（优先高价），**但同一价格内的 `order_id` 也会变成从大到小（后下单的先成交，LIFO）**，违背"同价时间优先（FIFO）"。
- 采用正序迭代器 `Iterator(prefixBuyMarket)`：价格越大，`MaxUint64 - price` 越小，排在越前面（**价格优先**）；同一价格时 `order_id` 按大端正序从小到大排列（**同价先挂先成交 FIFO**）。
- 卖单 Key 同样用正序 `Iterator`：`price` 小的在前（**最低卖价优先**），同价 `order_id` 小者在前（FIFO）。两边都只用正序迭代器，无反向迭代器歧义。
- **为什么撤单需要 `0x04` 定位索引**：撤单请求只携带 `(market_id, order_id)`，而盘口主 Key 含方向与价格；通过仅 9 字节的定位键即可 O(1) 精确算出主 Key，无需遍历订单簿或要求用户填写原始价格。

### 2.3 消息结构与 `maccPerms` 定案

消息列表（所有 `Msg` 均需实现 `ValidateBasic()` 静态字段检查）：

```protobuf
message MsgRegisterMarket {
  string authority = 1; Market market = 2; // 见 §5.1
}
message MsgSetMarketEnabled {               // 治理紧急启停市场
  string authority = 1; string market_id = 2; bool enabled = 3;
}
message MsgUpdateParams {                   // 治理更新全局 Params 与 allowed_base_denoms
  string authority = 1; Params params = 2;
}
message MsgPlaceOrder {
  string creator = 1; string market_id = 2;
  Side side = 3; uint64 price = 4; uint64 qty = 5;
}
message MsgCancelOrder {
  string creator = 1; string market_id = 2; uint64 order_id = 3;
}
```

`maccPerms` 定案（与 SPEC-00 对齐）：`maccPerms["orderbook"] = []string{}`（空权限普通模块账户，地址 `authtypes.NewModuleAddress("orderbook")`，记为 `M_escrow`）。`M_escrow` 不在 `blockedAddrs` 中（因此外部用户理论上可直接向 `M_escrow` 误转资金——这正是 §9 采用"余额 ≥ 负债"而非强制 `==` 的原因）。

---

## 3. Keeper 依赖接口（最小权限原则）

模块只依赖以下窄接口（在 `x/orderbook/types/expected_keepers.go` 声明，通过构造函数注入，不直接 import 其他模块 keeper 具体实现以免循环依赖）：

```go
type BankKeeper interface {
    GetBalance(ctx context.Context, addr sdk.AccAddress, denom string) sdk.Coin
    SendCoinsFromAccountToModule(ctx context.Context, senderAddr sdk.AccAddress, recipientModule string, amt sdk.Coins) error
    SendCoinsFromModuleToAccount(ctx context.Context, senderModule string, recipientAddr sdk.AccAddress, amt sdk.Coins) error
}

type DistributionKeeper interface {
    // 将 sender 的 amount 注入社区池（x/distribution keeper 原生方法）
    FundCommunityPool(ctx context.Context, amount sdk.Coins, sender sdk.AccAddress) error
}
```
查询托管账户 `M_escrow` 余额使用 `bankKeeper.GetBalance(ctx, keeper.escrowAddress(), denom)`，其中 `escrowAddress()` 返回模块账户自身地址 `authtypes.NewModuleAddress(types.ModuleName)`（模块默认账户地址即模块托管地址）。

---

## 4. 参数与 `BeginBlock` 钩子

- **默认 `Params`**：
  - `OrderPlaceFeeUzl = 1000`
  - `MaxNewOrdersPerBlock = 2000`
  - `AllowedBaseDenoms`：创世写入白皮书的 10 个合法积分 `denom`（`ugame, umile, umall, uasset04…uasset10`）
- **`Params` 合法性校验（`ValidateBasicParams`）**：`OrderPlaceFeeUzl` 无上限要求但须小于 `math.MaxUint64`（uint64 天然满足）；`MaxNewOrdersPerBlock` 必须 > 0；`AllowedBaseDenoms` 内每个字符串非空、不含 `"uzl"`、无重复。
- **`BeginBlock(ctx)`**：只做一件事——将 KV 键 `0x06` 对应计数器写入 `uint32(0)`。该操作是纯状态机函数、所有节点确定性执行。`EndBlock` 为空操作（本版撮合在 `DeliverTx` 消息内同步即时完成，而非块末批量撮合）。

---

## 5. 消息状态转换规格（伪代码为权威契约）

### 5.1 `MsgRegisterMarket`（注册新市场，仅治理）

前置校验顺序（任一失败立即返回对应错误，不做任何状态写）：
1. `msg.Authority != k.authority` → 返回 `ErrInvalidAuthority`。
2. `m := msg.Market`：`m.BaseDenom` 为空或 `m.BaseDenom == "uzl"` 或 `m.BaseDenom` 不在 `params.AllowedBaseDenoms` 中 → 返回 `ErrBaseDenomNotAllowed`。
3. `m.QuoteDenom != "uzl"` → 返回 `ErrInvalidQuoteDenom`。
4. `m.MarketId` 不匹配正则 `^[A-Z0-9_]{2,32}$` → 返回 `ErrInvalidMarketId`；KV 中已存在该 `MarketId` → 返回 `ErrMarketAlreadyExists`。
5. **遍历所有已注册市场**，若发现某已有市场 `existing.BaseDenom == m.BaseDenom` → 返回 `ErrBaseDenomAlreadyListed`（保证同一积分全链唯一主市场）。注意：遍历必须走 KV 前缀迭代器（`0x01` 前缀），不得遍历内存 map。
6. `m.TickSize == 0` 或 `m.MinOrderQty == 0` 或 `m.MinOrderQty > m.MaxOrderQty` → 返回 `ErrInvalidTickSizeOrQtyBounds`。
7. 若 `m.Enabled` 字段未显式设定语义统一：注册时无论传入什么，`enabled` 按传入值原样保存（CLI 默认传 `true`）。

状态写入：向 KV `0x01 | bytes(m.MarketId)` 写入 `m`。发射事件 `EventMarketRegistered`（属性：`market_id`, `base_denom`, `quote_denom`, `tick_size`）。返回 `&types.MsgRegisterMarketResponse{}`。

### 5.2 `MsgSetMarketEnabled`（启停市场，仅治理）

校验 `msg.Authority == k.authority`；读取 `market_id` 市场不存在返回 `ErrMarketNotFound`。更新 `enabled` 字段写回 KV，发射事件 `EventMarketEnabledUpdated{market_id, enabled}`。**铁律：停用市场只拦截新的 `MsgPlaceOrder`，绝不拦截 `MsgCancelOrder`**（保证任何情况下用户都能取回托管资金）。

### 5.3 `MsgUpdateParams`（更新全局参数，仅治理）

校验 `msg.Authority == k.authority` 并执行 `ValidateBasicParams(msg.Params)`（失败返回 `ErrInvalidParams`）。额外保护：新的 `AllowedBaseDenoms` 不得导致**已注册市场**的 `BaseDenom` 被移出白名单？——为减少限制歧义，规定：**允许将已开市资产保留在市场中继续交易与撤单，但参数更新时不强制回收市场；实现校验改为"允许白名单缩减（已有市场不受影响），但新增市场仍按最新白名单校验"**。写回全局 `Params` 并发出参数更新事件。

### 5.4 `MsgPlaceOrder`（下单与撮合，核心）

入参校验与执行顺序严格按下列编号执行：

1. **市场与启用状态**：
   - 读市场 `m = getMarket(msg.MarketId)`；不存在 → `ErrMarketNotFound`。
   - `m.Enabled == false` → `ErrMarketDisabled`。
2. **订单参数合法性（纯参数检查，不改状态）**：
   - `msg.Side` 非 `BUY` 且非 `SELL` → `ErrInvalidSide`。
   - `msg.Price == 0` 或 `msg.Price % m.TickSize != 0` → `ErrPriceTickMismatch`。
   - `msg.Qty < m.MinOrderQty` 或 `msg.Qty > m.MaxOrderQty` → `ErrOrderQtyOutOfRange`。
   - 解析 `creator` 为 `sdk.AccAddress`；失败 → `ErrInvalidAddress`。
3. **单块计数器检查（先于任何资金划转）**：
   - 读当前块计数器 `cnt = getOrdersInCurrentBlock()`（KV `0x06`）。
   - `cnt >= params.MaxNewOrdersPerBlock` → 返回 `ErrOrderLimitExceeded`。
   - 此处先不写回计数器，待整笔消息**全部成功后**在步骤 8 写回 `cnt + 1`（即使中途失败回滚也一致，见 §5.6）。
4. **预扣固定挂单费（独立可用余额）**：
   - 若 `params.OrderPlaceFeeUzl > 0`：构造 `feeCoins = sdk.NewCoins(sdk.NewCoin("uzl", math.NewIntFromUint64(params.OrderPlaceFeeUzl)))`；调用 `distributionKeeper.FundCommunityPool(ctx, feeCoins, creatorAddr)`。若返回余额不足错误 → 返回包装后的 `ErrInsufficientFeeBalance`（不继续执行）。若该函数内部错误非余额类也一并视为本步骤失败返回。
5. **全额冻结担保资产进托管账户**：
   - 若 `side == BUY`：`lockAmt = price × qty`（用 `math.Int` 相乘：`math.NewIntFromUint64(price).Mul(math.NewIntFromUint64(qty))`，若 `!lockAmt.IsUint64()` 返回 `ErrAmountOverflow`）。将 `lockAmt` 的 `"uzl"` 从 `creator` 通过 `bankKeeper.SendCoinsFromAccountToModule(ctx, creatorAddr, types.ModuleName, coins)` 转入模块托管账户。余额不足 → `ErrInsufficientFunds`。
   - 若 `side == SELL`：将 `qty` 个 `m.BaseDenom` 通过同一函数转入模块托管账户。余额不足 → `ErrInsufficientFunds`。
   - 分配订单号：`takerOrderID = allocateNextOrderID(ctx)`（读 KV `0x05` 当前值 `id`，写入 `id + 1` 回 KV，返回 `id`；初值 1，保证严格单调递增）。
6. **撮合循环（即时、同步、确定性）**：
   定义剩余吃单量 `rem = msg.Qty`，累计成交基础量 `totalBaseFilled = 0`，累计成交金额 `totalQuoteFilled = 0`（均以 `math.Int` 或安全 uint64 累加；由于全部来自托管实际划转且受初始锁定封顶，总量不越界）。

   **明确双方角色地址**：若 `side == BUY`（taker 为买方）：`buyerAddr = creatorAddr`；`takerPriceLimit = msg.Price`。
   对手簿前缀 `oppPrefix` = 卖单簿前缀（`0x03 | market_id`）；买价交叉条件：对手卖单 `maker.Price <= msg.Price`。
   若 `side == SELL`（taker 为卖方）：`sellerAddr = creatorAddr`；对手簿前缀 `oppPrefix` = 买单簿前缀（`0x02 | market_id`，已含 `MaxUint64 - price` 反转编码）；交叉条件：对手买单 `maker.Price >= msg.Price`。

   **循环伪代码（两边统一）**：

   ```text
   for rem > 0:
       iter = kvStore.Iterator(oppPrefix)        // 永远用正序 Iterator，得到最优 maker 优先序列
       // 取第一个元素并立即 Close() 当前 iterator（修改 KV 前必须关闭迭代器）
       hasNext = iter.Valid()
       if !hasNext:
           iter.Close()
           break
       makerOrder = decodeOrder(iter.Value())
       makerKey   = iter.Key()
       iter.Close()

       // 判断是否价格交叉
       if (side == BUY  && makerOrder.Price > msg.Price) || (side == SELL && makerOrder.Price < msg.Price):
           break                                  // 后续 maker 价格只会更差（单调性由 key 编码保证），直接结束撮合

       fill       = min(rem, makerOrder.RemQty)     // uint64 最小值
       execPrice  = makerOrder.Price               // 永远按 maker 价格成交

       // 解析 maker owner 与买卖双方
       makerAddr = parse(makerOrder.Owner)
       if side == BUY:
           buyer  = creatorAddr; seller = makerAddr
           quoteForSeller = math.NewIntFromUint64(execPrice).Mul(math.NewIntFromUint64(fill)) // 卖方应收 uzl
           uzlOut   = quoteForSeller.ToUint64()   // 已在上方检查过 maker 初始锁定的 uint64 上界
           // a) 卖方收 ZL：从托管账户 M_escrow 付给 seller
           sendModuleToAccount(ctx, seller, coins(uzl, uzlOut))
           // b) 买方收积分：从托管账户 M_escrow 付给 buyer
           sendModuleToAccount(ctx, buyer,  coins(m.BaseDenom, fill))
       else:
           // side == SELL：taker 卖方应收 uzl（来自 maker 买方在托管账户锁定的 ZL）
           buyer = makerAddr; seller = creatorAddr
           quoteForSeller = math.NewIntFromUint64(execPrice).Mul(math.NewIntFromUint64(fill))
           uzlOut   = quoteForSeller.ToUint64()
           // a) 卖方（taker 自己）收 ZL
           sendModuleToAccount(ctx, seller, coins(uzl, uzlOut))
           // b) 买方（maker）收积分
           sendModuleToAccount(ctx, buyer,  coins(m.BaseDenom, fill))

       // 更新 maker 订单余量：为 0 则同时删除主 KV 与 0x04 定位索引，否则仅写回主 KV（价格未变，定位键无需改）
       makerOrder.RemQty -= fill
       if makerOrder.RemQty == 0:
           deleteKV(makerKey)
           deleteKV(prefixLocIndex + uint64be(makerOrder.OrderId))
       else:
           putOrder(makerKey, makerOrder)

       // 累加统计并发出成交事件 EventOrderMatched
       totalBaseFilled  += fill
       totalQuoteFilled += execPrice * fill      // 使用 math.Int 计算后转 uint64（受锁仓上限保证不溢出）
       emit EventOrderMatched{
           market_id, base_denom, quote_denom,
           maker_order_id: makerOrder.OrderId, taker_order_id: takerOrderID,
           price: execPrice, qty: fill, maker_owner: makerOrder.Owner, taker_owner: msg.Creator
       }
       rem -= fill
   ```

   **为什么从 M_escrow 给买卖双方直接转钱永远有钱可付？**（实现时不要把这一步改成普通账户直转而弄错资金来源）：
   - taker 是买方：买方已在步骤 5 把自己的 `price × qty` uzl 锁进了 `M_escrow`；maker 卖方也早把自己的 `RemQty` 积分锁进了 `M_escrow`。所以 `M_escrow` 同时握着买方要出的 ZL 和卖方要出的积分，两笔转出都只是"把托管库里的担保物交割给对手方"。
   - taker 是卖方：卖方刚把自己的积分锁进 `M_escrow`；maker 买方早把自己的 ZL 锁在 `M_escrow` 里。同理两笔转出全部来自 `M_escrow`。
   - 对 `sendModuleToAccount` 若返回 error（理论上已冻结不应发生）→ 立即 `return err` 回滚整笔交易，绝不忽略 error 继续跑。

7. **退回买方多锁差额 & 剩余量入簿**：
   - **仅当 `side == BUY`**：计算本次已成交部分的高报价预锁与实际成交之差（退差额）：
     `refundUzl = (price × totalBaseFilled) − totalQuoteFilled`（用 `math.Int` 计算；价格 ≥ execPrice 保证 `refundUzl >= 0`）。
     若 `refundUzl > 0`：调用 `bankKeeper.SendCoinsFromModuleToAccount(ctx, types.ModuleName, creatorAddr, coins("uzl", refundUzl))` 退回 taker 买方可用余额。
     （若 `side == SELL` 无此步，因为卖方锁的是固定数量积分，成交价高低只影响其应收 ZL，由对手方托管资金直接补足。）
   - **剩余量入簿**：若 `rem > 0`：构造 `restOrder = Order{OrderId: takerOrderID, MarketId: m.MarketId, Owner: msg.Creator, Side: side, Price: msg.Price, RemQty: rem}`，按 §2.2 对应方向 Key 写入主 KV，**同时写入 `0x04` 定位索引**（键 `0x04 | uint64be(takerOrderID)`，值为 `[side_byte(1=BUY/2=SELL)] + uint64be(msg.Price)`），发射 `EventOrderPlaced{order_id: takerOrderID, market_id, side, price: msg.Price, original_qty: msg.Qty, resting_qty: rem}`。若 `rem == 0`（全部成交）则不写主 KV 也不写定位键，但仍在事件中用 `resting_qty: 0` 报告最终去向（`EventOrderPlaced` 与 `EventOrderMatched` 均发射，便于索引器按 `taker_order_id` 完整重建生命周期）。
8. **写回计数器并返回**：
   - 将 KV `0x06` 写为 `uint32be(cnt + 1)`。
   - 返回 `&types.MsgPlaceOrderResponse{OrderId: takerOrderID, RemainingQty: rem, TotalFilledQty: totalBaseFilled, TotalFilledUzl: totalQuoteFilled}`。

**自成交守恒说明（写入代码注释）**：当 taker 与 maker 是同一地址时，循环中对同一地址既转出 uzl 又转入 base；差价退款按 taker 限价计算后，对 ZL 托管等式而言总流出 = `Σ execPrice×fill + refund = price×totalBaseFilled`，恰好等于买方委托剩余量缩减所减少的负债，故 §9 全部托管等式依然严格成立。

### 5.5 `MsgCancelOrder`（撤单，owner 专属）

1. 解析 `creator`（失败 → `ErrInvalidAddress`）。读取市场 `m`（不要求 `m.Enabled` 为 true——停用市场照常可撤单），不存在 → `ErrMarketNotFound`。
2. 读定位索引键 `0x04 | uint64be(msg.OrderId)`，不存在 → `ErrOrderNotFound`。从 9 字节值解出 `side`（首字节 1=BUY/2=SELL，否则报 `ErrInvariantViolation`）与 `price`（后 8 字节大端），据此按 §2.2 拼出主订单 Key `orderKey` 并读取 `Order`（若主键不存在报 `ErrInvariantViolation`）。校验 `order.MarketId == msg.MarketId`，不符返回 `ErrOrderNotFound`（防止跨市场传错参数）。
3. `order.Owner != msg.Creator` → `ErrNotOrderOwner`。
4. 退款（从托管账户退回 owner 可用余额）：
   - 若 `side == BUY`：`refund = math.NewIntFromUint64(order.Price).Mul(math.NewIntFromUint64(order.RemQty))`，若 `!refund.IsUint64()` 返回 `ErrAmountOverflow`，将 `refund` 的 `uzl` 通过 `bankKeeper.SendCoinsFromModuleToAccount` 转给 owner。
   - 若 `side == SELL`：将 `order.RemQty` 个 `m.BaseDenom` 通过 `bankKeeper.SendCoinsFromModuleToAccount` 转给 owner。
5. 删除主键 KV 与定位键 KV `0x04`；发射 `EventOrderCanceled{market_id, order_id, owner: msg.Creator, side, refunded_uzl, refunded_base_qty}`；返回空响应。**撤单不修改 `0x06` 单块新增订单计数器，不收 `order_place_fee_uzl`。**

### 5.6 原子回滚语义（Cosmos 交易级保证）

- 任何上述消息返回非 nil `error` 时：该笔交易对应用状态的所有写操作（含步骤 5 的锁仓转账、步骤 4 的挂单费注入、步骤 6 已发生的部分撮合划转、`next_order_id` 递增、KV 写入）**全部回滚**，账本如同该消息从未执行业务逻辑。
- **唯一保留的消耗是 gas 手续费与 gas 计量**：用户余额不足导致挂单失败时，仍会损失本次交易消耗的 gas 费（由 `min-gas-prices` 折算成 `uzl`）。这也是 §4 计数器只在成功后递增不会纵容免费 DoS 的原因——刷无效挂单同样要付真实 gas。
- 代码要求：**严禁在 `return err` 前对 `ctx` 之外的指针状态做不可逆修改**；模块内存中不得保存跨消息的缓存计数。`k.SetParams` / KV 写全部通过 SDK 传入的 `ctx` KVStore 执行（SDK 自动负责 `CacheMultiStore` 回滚）。

---

## 6. 撮合算例（数值自检基准，单测直接照搬）

固定市场 `GAME_ZL`：`base_denom = "ugame"`，`quote_denom = "uzl"`，`tick_size = 100`，`min_order_qty = 1000`，`max_order_qty = 10000000`。`order_place_fee_uzl = 1000`。

### 算例 A：买方 maker、卖方 taker，差价为 0
初始（挂单费与 gas 忽略不计以便核对）：
- 买方乙可用：`1,000,000,000 uzl`，托管账户 `M_escrow` 初始 0。
1. 乙下买单 `BUY price=25000 qty=2000`：锁仓 `25,000 × 2,000 = 50,000,000 uzl` 入 `M_escrow`。无对手单，`rem = 2000` 入买方簿（订单 ID=1）。
   - 乙可用 `uzl`：`950,000,000`；`M_escrow` 余额：`50,000,000 uzl`；`ugame` 余额：`0`。
2. 甲下卖单 `SELL price=24000 qty=1500`（甲原有 `10,000` 积分）：锁仓 `1,500` 个 `ugame` 入 `M_escrow`。`ugame` 托管余额变 `1,500`。
   - 对手簿最优买单 maker：乙的 ID=1，price=25000 ≥ 24000 交叉。`fill = min(1500, 2000) = 1500`，`execPrice = 25000`。
   - 卖方甲收 ZL：`1500 × 25000 = 37,500,000 uzl`（`M_escrow` 转给甲）。
   - 买方乙收积分：`1,500 ugame`（`M_escrow` 转给乙）。
   - maker 乙 `RemQty`：`2000 - 1500 = 500`（写回 KV，订单 ID=1 保留）。taker `rem` 变 0，不入簿。
   - 因 taker 是卖方，不执行退差价。
3. 终态核对：
   - `M_escrow`：`uzl` 剩 `50,000,000 − 37,500,000 = 12,500,000`；`ugame` 剩 `1,500 − 1,500 = 0`。
   - 活跃买单仅 ID=1：负债 `25000 × 500 = 12,500,000 uzl` → **严格相等**。
   - 活跃卖单为空：`ugame` 负债 `0` → **与托管余额 0 相等**。
   - 簿状态无交叉（卖簿为空），`bestAsk` 不存在，合法。

### 算例 B：卖方 maker、买方 taker，跨档成交且产生正退差
接独立新状态：`M_escrow` 初始为 0。簿内已有两个卖方 maker 订单：
- 卖单 ID=10（用户丁）：`price = 25000, rem_qty = 60`（丁托管积分已扣 `60`）；
- 卖单 ID=11（用户戊）：`price = 26000, rem_qty = 100`（戊托管积分已扣 `100`）。
此时 `M_escrow` 的 `ugame` 余额 = 160，`uzl` 余额 = 0（买单簿为空）。

新用户丙下买单：`BUY price = 27000, qty = 100`（`27000` 是 `100` 的整数倍，合法）。
1. 丙预冻结 `27000 × 100 = 2,700,000 uzl` 入 `M_escrow`（此时 `M_escrow` uzl = 2,700,000）。
2. 撮合第 1 档（ID=10）：`fill = min(100, 60) = 60`，`execPrice = 25000`。卖方丁收 `25000×60 = 1,500,000 uzl`，买方丙收 `60 ugame`。ID=10 余量变 0 → 删除。丙累计 `totalBaseFilled=60, totalQuoteFilled=1,500,000, rem=40`。
3. 撮合第 2 档（ID=11）：交叉（26000 ≤ 27000），`fill = min(40, 100) = 40`，`execPrice = 26000`。卖方戊收 `26000×40 = 1,040,000 uzl`，买方丙收 `40 ugame`。ID=11 余量变 `100−40 = 60` 写回。丙累计 `totalBaseFilled=100, totalQuoteFilled=2,540,000, rem=0`。
4. 差价退还：taker 为 BUY，`refundUzl = (27000 × 100) − 2,540,000 = 2,700,000 − 2,540,000 = 160,000 uzl`，从 `M_escrow` 退给丙。
5. 终态核对：
   - 丙获得 `100 ugame`；丙净支出 ZL = `2,700,000 − 160,000 = 2,540,000 uzl`（两档加权均价 `(1500000+1040000)/100 = 25400`）。
   - `M_escrow` 的 `uzl` 余额：`2,700,000 − 1,500,000 − 1,040,000 − 160,000 = 0`（买单簿已空，ZL 负债 = 0，相等）。
   - `M_escrow` 的 `ugame` 余额：`160 − 60 − 40 = 60`；当前唯一活跃卖单 ID=11 余量 `60` → 负债 `60`，相等。

---

## 7. gRPC 查询接口（只读，严禁修改状态）

在 `proto/orderbook/v1/query.proto` 定义 `Query` service，以下方法全部走 `ctx` 只读查询（通过 `cacheCtx` 隔离或只调用只读方法）：

| RPC 方法 | 请求参数 | 返回内容 | 规则与排序保证 |
|---|---|---|---|
| `Params` | 空 | `Params` | 返回当前全局参数 |
| `Market` | `market_id` | `Market`（不存在返回 gRPC `NotFound`） | 点查 |
| `Markets` | `pagination.PageRequest` | 重复 `Market` + 分页响应 | 按 KV 键字典序（即 `market_id` 字典序）返回，支持 Cosmos 标准分页 |
| `Orderbook` | `market_id`, `uint32 depth`（默认 20，上限 500） | `repeated Level bids`, `repeated Level asks`；`message Level { uint64 price = 1; uint64 total_qty = 2; }` | 买盘用正序迭代器（价格已由反转编码保证从高到低），同价位聚合累加 `total_qty` 至同一档位；最多 `depth` 档；卖盘同理从低到高。空簿返回空数组非报错 |
| `Order` | `market_id`, `order_id` | `Order`（不存在返回 `NotFound`） | 只返回未成交活跃订单 |
| `OrdersByOwner` | `owner`, `market_id`（空字符串表示全部市场） | 重复 `Order` + 分页响应 | 实现走 KV 盘口前缀迭代，过滤 `order.Owner == owner` 后按 `order_id` 升序排序输出；文档注明"适合测试网与单账户查询，生产大规模检索由 Java 索引器承担" |
| `MarketSummary`（可选 M3 加） | `market_id` | `best_bid`（无则 0）, `best_ask`（无则 0）, `active_order_count` | 仅用于快速查看盘口顶档 |

---

## 8. 链上事件定义（供 Java 索引器与测试断言）

事件类型名使用 kebab/snake 风格固定字符串（模块前缀 `orderbook.` 或直接用下表类型名，全项目统一即可，推荐直接用下表名称）：

1. `market_registered`：`market_id`, `base_denom`, `quote_denom`, `tick_size`, `min_order_qty`, `max_order_qty`
2. `market_enabled_updated`：`market_id`, `enabled`（`"true"` / `"false"` 字符串，SDK 事件属性统一 string）
3. `order_placed`：`market_id`, `order_id`, `owner`, `side`（`"BUY"` / `"SELL"`）, `limit_price`, `original_qty`, `resting_qty`（剩余入簿量，全部成交时为 `"0"`）, `order_place_fee_uzl`
4. `order_matched`：`market_id`, `maker_order_id`, `taker_order_id`, `maker_owner`, `taker_owner`, `exec_price`, `fill_qty`, `base_denom`, `quote_denom`
   - **方向判别规则写死供索引器用**：`taker_side` 属性必须一并写入 `order_matched`（值为发起该成交的 taker 方向 `"BUY"` 或 `"SELL"`）！索引器据此判断哪一方是买方哪一方是卖方，不得靠猜。计算归属：若 `taker_side == "BUY"`，则买方为 `taker_owner`、卖方为 `maker_owner`；反之买方为 `maker_owner`、卖方为 `taker_owner`。
5. `order_canceled`：`market_id`, `order_id`, `owner`, `side`, `refunded_uzl`（买单退款金额，卖单为 `"0"`）, `refunded_base_qty`（卖单退款积分量，买单为 `"0"`）

---

## 9. Genesis 导入导出与系统不变量

### 9.1 `ExportGenesis(ctx)` 规则

导出 `GenesisState{params, markets, orders, next_order_id}`：
- `markets` 通过 KV 前缀 `0x01` 顺序导出；`orders` 遍历买簿与卖簿两个前缀汇总，并按 `order_id` 升序排序后输出（保证同一链状态导出的 genesis JSON 字节确定性，便于测试比对）。
- `next_order_id` 读取 KV `0x05`（若从未分配过则为初始值 1）。
- **块内订单计数器不写入 GenesisState**；导入时一律初始化为 `0`（新链从新块计数周期开始）。
- 同时提醒运维：**Cosmos 原生 `export-genesis` 会连同 `x/bank` 模块的全部账户余额一起导出，其中已包含托管模块账户 `M_escrow` 的真实资产**。因此从运行中链导出并重启时，托管资金自动跟随迁移，无需手工补算。

### 9.2 `ValidateGenesis(data)` 与 `InitGenesis(ctx, data)` 规则

`ValidateGenesis`（纯函数，在 `validate-genesis` 阶段执行，不访问 bank 模块余额）：
1. `Params` 合法；`markets` 内 `market_id` 无重复、`base_denom` 无重复且均在 `params.allowed_base_denoms` 内、`quote_denom == "uzl"`、各上下限与 tick 参数合法。
2. `orders` 中：`order_id > 0` 且全列表无重复；每个订单 `market_id` 必须存在于 `markets`；`side` 为 BUY 或 SELL；`price > 0` 且 `price % 该市场 tick_size == 0`；`rem_qty >= 该市场 min_order_qty`？——注意**部分成交后的剩余量可能小于 `min_order_qty`**（例如最小下单量 1000，成交了 950 剩 50，这 50 合法地留在簿里！）。**所以：对 Genesis 导入的存量订单与已入簿订单，`rem_qty` 只校验 `> 0` 且不校验 `>= min_order_qty`**（`min_order_qty` 仅在 `MsgPlaceOrder` 新单创建入口检查一次）。这是一个极易写错的边界，特此明确！
3. `next_order_id` 必须 `> 0` 且严格大于所有导出订单中的最大 `order_id`（空订单列表时 `>= 1` 即可，规范为 `>= 1` 且 `> max(existing IDs)`）。

`InitGenesis` 除写上述 KV（并初始化 `0x06` 计数器为 0，写定位键 `0x04`）外，**在写完状态后调用一次 `CheckInvariants(ctx)`**：如果操作方手工伪造了含未成交订单、却没在 `bank.balances` 给 `M_escrow` 配足托管币的 genesis，`initGenesis` 阶段就会直接报错使链拒绝以非法创世启动。

### 9.3 系统不变量集合（`CheckInvariants(ctx) error` 纯查询函数）

实现一个只读遍历函数 `CheckInvariants(ctx context.Context) error`，返回 `nil` 表示全部满足，否则返回带明细的 `error`：

1. **INV-1 分币种托管充足与负债精确**：
   - 汇总每个业务资产 `d` 的托管负债 `L_base[d] = Σ 卖单 RemQty`，及全市场买单 ZL 负债 `L_uzl = Σ 买单 Price×RemQty`（用 `math.Int` 累加防溢出）。
   - 断言 `balance(M_escrow, "uzl") >= L_uzl` 且 `balance(M_escrow, d) >= L_base[d]` 对所有业务 `d` 成立。
   - 说明：用 `>=` 而非 `==` 是因为外部用户可能直接向 `M_escrow` 地址误转资金，多出的 `surplus = balance − liability` 属于无归属盈余，不影响协议足额兑付任何挂单。内部负债本身严格等于所有活跃订单公式之和（无冗余字段不一致风险）。
2. **INV-2 活跃订单参数有效**：每个 KV 中订单 `rem_qty > 0`，`market_id` 指向已存在市场，`price > 0` 且为 `tick_size` 整数倍，主键编码与 Order 字段值（side、price、order_id、market_id）一致，且对应 `0x04` 定位键存在且值匹配（`side, price`）。
3. **INV-3 定位键无孤儿**：遍历所有 `0x04` 定位键，必须能找到对应主订单 KV（无已删除订单残留索引）。
4. **INV-4 盘口无交叉（No Crossed Book）**：对每个市场，若同时存在买一和卖一，必须满足 `bestBidPrice < bestAskPrice`。撮合终止条件保证了只要存在 `bestBid >= bestAsk` 就说明撮合引擎有 bug 或手造了非法状态（注意自成交允许，但自成交产生的交叉单也会在当笔交易内被立即撮合掉，不会残留交叉盘口）。
5. **INV-5 ID 单调与计数器范围**：`next_order_id` 大于所有活跃订单的最大 `order_id`（已成交删掉的订单也占用了历史 ID，所以只需 `next_order_id > max(活跃ID)`，更进一步校验 `next_order_id > 历史已分配最大ID`，后者由 KV `0x05` 单调整数天然保证）；`0x06` 计数器值 `<= max_new_orders_per_block`。

**不变量执行时机（务实分环境，不吹性能）**：
- 在**单元测试每条用例结束**、**`InitGenesis` 结束**、以及**`x/simulation` 的 Invariant 钩子（每区块模拟结束后调用）**中强制执行。
- 在真实多节点测试网运行期**默认不挂在每区块 `EndBlock` 全量遍历**（避免未来订单量增大时每块全表扫描拖慢出块），而提供 CLI 查询命令 `clearpointd query orderbook check-invariants`（在 query 的 `cacheCtx` 上执行只读检查，不写状态）供定期人工/巡检调用。

---

## 10. 错误码表（`x/orderbook/types/errors.go`）

使用 Cosmos SDK `errorsmod.Register(types.ModuleName, code, description)` 注册，`code` 从 2 开始（1 常保留给模块通用错误）：

| code | Go 常量名 | 错误信息摘要 | 触发位置 |
|---|---|---|---|
| 2 | `ErrInvalidAuthority` | authority 非 gov 模块账户 | 治理类消息开头 |
| 3 | `ErrInvalidParams` | Params 非法（白名单含 uzl/重复、上限为 0） | `MsgUpdateParams` |
| 4 | `ErrInvalidMarketId` | market_id 格式非法或为空 | 注册市场 |
| 5 | `ErrMarketAlreadyExists` | market_id 已存在 | 注册市场 |
| 6 | `ErrMarketNotFound` | 市场不存在 | 下单/撤单/启停/查询 |
| 7 | `ErrMarketDisabled` | 市场已停用，不接受新订单 | `MsgPlaceOrder` |
| 8 | `ErrBaseDenomNotAllowed` | base_denom 为空、为 uzl 或不在白名单 | 注册市场 |
| 9 | `ErrBaseDenomAlreadyListed` | 该 base_denom 已有主市场 | 注册市场 |
| 10 | `ErrInvalidQuoteDenom` | quote_denom 不为 uzl | 注册市场 |
| 11 | `ErrInvalidTickSizeOrQtyBounds` | tick_size 为 0 或量上下限非法 | 注册市场 |
| 12 | `ErrInvalidSide` | 买卖方向非法（非 BUY/SELL） | `MsgPlaceOrder` / `ValidateBasic` |
| 13 | `ErrPriceTickMismatch` | price 为 0 或非 tick_size 整数倍 | `MsgPlaceOrder` |
| 14 | `ErrOrderQtyOutOfRange` | 下单数量不在 min/max 范围内 | `MsgPlaceOrder` |
| 15 | `ErrInsufficientFeeBalance` | 可用 uzl 不足支付固定挂单费 | `MsgPlaceOrder` 步骤 4 |
| 16 | `ErrInsufficientFunds` | 可用余额不足以支付全额锁仓担保 | `MsgPlaceOrder` 步骤 5 |
| 17 | `ErrAmountOverflow` | 金额乘法超出 uint64 表示范围 | 锁仓/退款计算 |
| 18 | `ErrOrderLimitExceeded` | 本区块新增订单消息数已达上限 | `MsgPlaceOrder` 步骤 3 |
| 19 | `ErrOrderNotFound` | 活跃订单不存在（已成交/已撤/ID 错误） | `MsgCancelOrder` |
| 20 | `ErrNotOrderOwner` | 撤单发起者不是订单所有者 | `MsgCancelOrder` |
| 21 | `ErrInvalidAddress` | bech32 地址解析失败 | 消息 `ValidateBasic` / handler |
| 22 | `ErrInvariantViolation` | 不变量校验未通过（附详情） | `CheckInvariants` / `InitGenesis` |

`ValidateBasic()`（消息纯字段静态检查）只做不依赖状态的检查：地址格式、正整数参数范围（`price > 0`、数量非零与 tick 初筛留给 handler 用市场参数查），确保 gRPC `tx` 模拟与 ante 阶段拦截格式错误。

---

## 11. 验收测试规范（30 个单元测试 + 随机仿真）

所有测试基于 `keepertest` / `testutil` 测试上下文（带真实 `x/bank`、`x/distribution`、`x/gov` keeper 或 bank/distribution 的轻量真实集成），测试结束**统一调用 `require.NoError(t, keeper.CheckInvariants(ctx))`**（除非用例本身专门测 `InitGenesis` 非法捕获）。

### 11.1 单元测试清单（T-01 ~ T-30）

| 编号 | 测试名（建议 Go 函数名后缀） | 场景与输入 | 必须断言的预期结果 |
|---|---|---|---|
| T-01 | `RegisterMarketByGov` | gov authority 注册 `GAME_ZL`（`ugame`） | 成功，查询市场字段完全一致，INV 通过 |
| T-02 | `RegisterMarketRejectNonGov` | 普通账户 authority 调注册 | 返回 `ErrInvalidAuthority`，市场未创建 |
| T-03 | `RegisterMarketRejectNotInWhitelist` | `base_denom = "fakecoin"` 不在白名单 | 返回 `ErrBaseDenomNotAllowed` |
| T-04 | `RegisterMarketRejectUzlAsBase` | `base_denom = "uzl"`（若在白名单边界测试也拒绝） | 返回 `ErrBaseDenomNotAllowed` |
| T-05 | `RegisterMarketRejectDuplicateBase` | 先用 `GAME_ZL` 注册 `ugame`，再用 `GAME2_ZL` 注册 `ugame` | 返回 `ErrBaseDenomAlreadyListed` |
| T-06 | `RegisterMarketRejectDuplicateIdAndBadTick` | 重复 `market_id`；`tick_size=0`；`min > max`；`quote_denom="uusdc"` | 分别返回 `ErrMarketAlreadyExists`、`ErrInvalidTickSizeOrQtyBounds`、`ErrInvalidQuoteDenom` |
| T-07 | `PlaceOrderInvalidParamsNoLock` | 下单 price=0、price 非 tick 整数倍（如 25050）、qty<min、qty>max、side=0 | 全部报对应参数错误，用户可用余额与托管余额不变（除 gas 模拟外无变动），计数器不增 |
| T-08 | `PlaceOrderInsufficientFeeRejected` | 用户 uzl 足够锁仓，但故意把手续费参数设很大使可用余额扣不起 `order_place_fee` | 返回 `ErrInsufficientFeeBalance`，无任何订单写入簿内，托管 0 变化 |
| T-09 | `PlaceOrderInsufficientLockRejected` | 用户有 fee 钱但积分不足锁卖单（或 ZL 不足锁买单） | 返回 `ErrInsufficientFunds`，**手续费扣款也被回滚**（用户 uzl 净减仅含测试 gas 差异、无 1000 uzl 挂单费流出至社区池），簿为空 |
| T-10 | `SimpleBuyRestsOnBook` | 簿空，乙挂买单 `price=25000, qty=2000` | 锁 50,000,000 uzl，簿内 1 笔买单，`RemQty=2000`，ID=1，`remaining=2000` |
| T-11 | `SimpleSellRestsOnBook` | 簿空，甲挂卖单 `price=25000, qty=2000` | 锁 2000 `ugame` 进托管，簿内 1 笔卖单 |
| T-12 | **完全复算白皮书算例 A**（买方 maker 卖方 taker） | 按 §6 算例 A 执行两笔单 | 所有终态余额与 §6 数字完全一致，ID=1 余量 500，无残留卖单 |
| T-13 | **完全复算白皮书算例 B**（跨两档成交 + 退差价） | 按 §6 算例 B 执行 | `refund=160,000 uzl` 准确退回丙；ID=10 删除，ID=11 余量 60；托管 ZL 归 0 |
| T-14 | `PricePriorityBeforeTime` | 簿内先挂买单 24000（早）、后挂买单 25000（晚），来卖单 taker price=23000 qty=小量 | **先撮合价格更高的 25000**（虽然它后挂），验证反转价格编码优先级正确 |
| T-15 | `TimePriorityWithinSamePriceFIFO` | 同一价格 25000 先后挂两笔买单（甲先 ID 小，乙后 ID 大），来卖单只成交一部分 | **先成交甲（ID 小）**，甲吃完才吃乙；专门验证未踩 `ReverseIterator` 的坑 |
| T-16 | `PartialFillRestsWithRemainder` | 买 2000 成交 1200，剩 800 | `RemQty=800` 入簿，锁定恰好 `price×800`，差额全部退回买家可用余额 |
| T-17 | `DustRemainderBelowMinQtyStaysOpen` | `min_order_qty=1000`，下单 1500 成交 1400 剩 **100**（小于最小下单量 1000） | 剩余 100 **合法留在簿内**，不会被自动撤销或报错（与 §9.2 规则一致） |
| T-18 | `SelfTradeConservation` | 同一账户自己挂买单再吃自己的卖单（交叉价） | 允许成交；账户基础币与 ZL 守恒（扣除 taker/maker 角色划转后净变动符合成交差），所有托管 INV 通过 |
| T-19 | `CancelBuyOrderRefundsExact` | 部分成交后撤剩余买单 | 退回 `price × rem_qty` 的 uzl 精确到分，主 KV 与 `0x04` 定位键同时删除 |
| T-20 | `CancelSellOrderRefundsExact` | 部分成交后撤剩余卖单 | 退回 `rem_qty` 的积分，不额外扣 `order_place_fee` |
| T-21 | `CancelByNonOwnerRejected` | B 尝试撤 A 的挂单 | 返回 `ErrNotOrderOwner`，订单原样保留 |
| T-22 | `CancelAlreadyMatchedOrUnknownRejected` | 对已全成交或不存在 ID 撤单（含跨市场传错 market_id） | 返回 `ErrOrderNotFound`，无资金变动 |
| T-23 | `DisabledMarketRejectsPlaceButAllowsCancel` | 治理调 `MsgSetMarketEnabled(false)` 后，用户下单再撤旧单 | 新 `MsgPlaceOrder` 返回 `ErrMarketDisabled`；旧订单 `MsgCancelOrder` **成功且全额退款** |
| T-24 | `UpdateParamsByGovOnly` | 非 gov 改参数失败；gov 修改 `order_place_fee_uzl` 后下一笔新单按新费扣 | 权限控制生效，新参数即时作用于后续交易 |
| T-25 | `PerBlockOrderLimitAndCounterReset` | 将 `max_new_orders_per_block` 设为 3：同块内第 1、2、3 笔成功新单通过，第 4 笔报 `ErrOrderLimitExceeded`；随后**下一区块 `BeginBlock` 后**再下新单 | 第 4 笔明确拒绝且资金与锁仓不变；跨区块后计数器清零，新单恢复成功；**撤单不计入该 3 笔上限** |
| T-26 | `QueryOrderbookDepthAggregation` | 同一价格挂 3 笔同方向单 + 2 个不同档位，`depth=2` 查询盘口 | 同价聚合 `total_qty` 正确，买档从高到低排、卖档从低到高排，档位数量不超过 `depth` |
| T-27 | `ExportImportGenesisRoundTrip` | 构造含多个市场、部分成交活跃单、双方撤单边界的状态后 `ExportGenesis` → 新模块 `InitGenesis` | 导出订单按 ID 排序；导入后订单簿状态逐字段相等、`next_order_id` 不变、INV 全通过；后续新单 ID 不与旧单冲突 |
| T-28 | `ValidateGenesisRejectsBadInputs` | 构造重复 `order_id`、`rem_qty=0`、`next_order_id` 小于现有最大 ID、市场 `base_denom` 不在白名单的 genesis | `ValidateGenesis` 全部返回非 nil 错误 |
| T-29 | `InitGenesisFailsWhenEscrowUnderfunded` | 构造合法订单状态的 genesis，但手工导入的 bank genesis **不给 `M_escrow` 分配足够托管资产** | `InitGenesis` 调用 `CheckInvariants` 失败并拒绝启动（防手工造无抵押假单） |
| T-30 | `DirectTransferToEscrowDoesNotBreakSolvency` | 外部用户直接向 `M_escrow` 地址 `MsgSend` 误转 500,000 uzl | `CheckInvariants` **依然通过**（`balance > liability`，差额为无归属盈余）；既有用户撤单与成交全部足额兑付不受影响 |

### 11.2 随机仿真测试（`x/simulation` / 自建 fuzz 循环）

- **目标**：证明任意畸形消息顺序、部分成交、撤单、参数边界与自成交混合下，协议负债守恒、无交叉残留、ID 无碰撞。
- **运行规模**：不少于 **20 个随机种子 × 每种子 500 个区块 × 每区块 20~150 条随机消息**（约百万级消息量级，本地 Go 测试可在分钟级跑完；若时间过长作为 CI nightly 跑，PR 阶段跑 5 种子快速集）。
- **随机动作分布（加权）**：合法限价买/卖（45%）、参数越界或价格非 tick 的非法单（10%）、撤自己已有单（含偶发撤已成交/不存在 ID 的无效撤单，共 30%）、跨市场混合交易（10%）、治理偶发启停某市场与修改挂单费（5%）。用户资金池预充值少量多 denom 以频繁触发余额不足回滚场景。
- **每区块模拟后强制检查（全部必须通过才算过）**：
  1. `CheckInvariants(ctx)` 返回 `nil`（覆盖 INV-1 ~ INV-5）；
  2. `TotalSupply("uzl")` 与每个业务积分 `denom` 的 `TotalSupply` **精确等于创世值**（验证模块零铸币零销毁；手续费进入社区池属于余额搬家不改变供应）；
  3. 逐笔重放对账（建议在独立测试 harness 里另维护一份**极简参考撮合实现或离线账本记账**核对用户净收支，至少核对"任何用户可用积分 + 托管欠款份额守恒"）：累计进入模块托管账户的资产 − 累计离开托管账户的资产 == 当前 `M_escrow` 余额减去外部直接误转账盈余（测试环境不注入直接误转时，严格满足 `balance(M_escrow, d) == L_d`）。

---

## 12. 非目标与已知限制（明确写清，防止后续误用）

1. **跨积分换汇不保证原子两步**：用户把 `umile` 换成 `ugame` 时，第一笔卖出 `MILE/ZL` 与第二笔买入 `GAME/ZL` 是**两笔独立订单**；中间存在价格变动或只成交一部分的可能。用户剩余 ZL 保留在自己钱包，不会锁死，但"一键按指定总量原子换汇"属于 v1.x 后续增强（可引入 IOC 限价单或专门跨市场路由消息），不在本版 SPEC 范围。
2. **GTC 单无自动过期**：本版仅支持撤销前有效（`GTC`），不支持 `IOC`（立即成交否则取消剩余）或按高度过期。若希望"只成交不挂单"，调用方需自行把吃单限价贴近对手价或在客户端撤余量——注意：这也带来了 §12-1 的体验限制，已记录为未来增强项（建议下一版优先加 `time_in_force` 字段支持 IOC，实现成本低、只影响入簿一步：当 `time_in_force == IOC` 时剩余 `rem` 不入簿并直接退还剩余锁定资金）。
3. **托管盈余（`surplus`）暂不自动回收**：外部误转到 `M_escrow` 的资金会增加托管账户盈余，本版不提供自动划转至社区池的机制（避免误把记账差错扫走），由后续治理评估处理。
4. **TPS 不作纸面承诺**：本版采用单线程确定性状态转换同步撮合，性能受单节点 CPU、KV 写入量与区块 gas 限制；真实撮合 TPS 与吞吐上限留待 M5 实测填写，SPEC 不预设未经验证的指标。
