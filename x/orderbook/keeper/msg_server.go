package keeper

import (
	"context"
	"strconv"

	"cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"

	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

type msgServer struct {
	*Keeper
}

func NewMsgServerImpl(k *Keeper) types.MsgServer {
	return &msgServer{Keeper: k}
}

var _ types.MsgServer = (*msgServer)(nil)

func emitAttrs(ctx sdk.Context, eventType string, kv ...string) {
	attrs := make([]sdk.Attribute, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		attrs = append(attrs, sdk.NewAttribute(kv[i], kv[i+1]))
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent(eventType, attrs...))
}

func u64s(v uint64) string { return strconv.FormatUint(v, 10) }

func (s *msgServer) RegisterMarket(goCtx context.Context, msg *types.MsgRegisterMarket) (*types.MsgRegisterMarketResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if msg.Authority != s.authority {
		return nil, types.ErrInvalidAuthority
	}
	if msg.Market == nil {
		return nil, types.ErrBaseDenomNotAllowed.Wrap("market is nil")
	}
	m := *msg.Market

	// 2. base denom whitelist check
	params := s.getParams(ctx)
	if !isBaseDenomAllowed(m.BaseDenom, params) {
		return nil, types.ErrBaseDenomNotAllowed
	}
	// 3. quote denom check
	if m.QuoteDenom != "uzl" {
		return nil, types.ErrInvalidQuoteDenom
	}
	// 4. market_id format then existence
	if !marketIDRegexOK(m.MarketId) {
		return nil, types.ErrInvalidMarketId
	}
	if _, ok := s.getMarket(ctx, m.MarketId); ok {
		return nil, types.ErrMarketAlreadyExists
	}
	// 5. unique base_denom across existing markets via 0x01 prefix iterator (never map range)
	kv := s.store(ctx)
	iter := storetypes.KVStorePrefixIterator(kv, types.KeyMarketsPrefix)
	for ; iter.Valid(); iter.Next() {
		var existing types.Market
		if err := proto.Unmarshal(iter.Value(), &existing); err != nil {
			_ = iter.Close()
			return nil, types.ErrInvariantViolation.Wrap(err.Error())
		}
		if existing.BaseDenom == m.BaseDenom {
			_ = iter.Close()
			return nil, types.ErrBaseDenomAlreadyListed
		}
	}
	_ = iter.Close()
	// 6. tick and quantity bounds
	if m.TickSize == 0 || m.MinOrderQty == 0 || m.MinOrderQty > m.MaxOrderQty {
		return nil, types.ErrInvalidTickSizeOrQtyBounds
	}
	// 7. store enabled as passed
	if err := s.setMarket(ctx, m); err != nil {
		return nil, err
	}
	emitAttrs(ctx, types.EventTypeMarketRegistered,
		"market_id", m.MarketId, "base_denom", m.BaseDenom, "quote_denom", m.QuoteDenom,
		"tick_size", u64s(m.TickSize), "min_order_qty", u64s(m.MinOrderQty), "max_order_qty", u64s(m.MaxOrderQty),
	)
	return &types.MsgRegisterMarketResponse{}, nil
}

func isBaseDenomAllowed(base string, params types.Params) bool {
	if base == "" || base == "uzl" {
		return false
	}
	for _, d := range params.AllowedBaseDenoms {
		if d == base {
			return true
		}
	}
	return false
}

var marketIDRe = newMarketIDRegexp()

func marketIDRegexOK(s string) bool { return marketIDRe.MatchString(s) }

func (s *msgServer) SetMarketEnabled(goCtx context.Context, msg *types.MsgSetMarketEnabled) (*types.MsgSetMarketEnabledResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if msg.Authority != s.authority {
		return nil, types.ErrInvalidAuthority
	}
	m, ok := s.getMarket(ctx, msg.MarketId)
	if !ok {
		return nil, types.ErrMarketNotFound
	}
	m.Enabled = msg.Enabled
	if err := s.setMarket(ctx, m); err != nil {
		return nil, err
	}
	emitAttrs(ctx, types.EventTypeMarketEnabledUpdated,
		"market_id", m.MarketId, "enabled", strconv.FormatBool(m.Enabled),
	)
	return &types.MsgSetMarketEnabledResponse{}, nil
}

func (s *msgServer) UpdateParams(goCtx context.Context, msg *types.MsgUpdateParams) (*types.MsgUpdateParamsResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if msg.Authority != s.authority {
		return nil, types.ErrInvalidAuthority
	}
	if msg.Params == nil || types.ValidateBasicParams(*msg.Params) != nil {
		return nil, types.ErrInvalidParams
	}
	if err := s.setParams(ctx, *msg.Params); err != nil {
		return nil, err
	}
	emitAttrs(ctx, types.EventTypeParamsUpdated, "order_place_fee_uzl", u64s(msg.Params.OrderPlaceFeeUzl))
	return &types.MsgUpdateParamsResponse{}, nil
}

func minUint64(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}

func (s *msgServer) PlaceOrder(goCtx context.Context, msg *types.MsgPlaceOrder) (*types.MsgPlaceOrderResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	kv := s.store(ctx)

	// 1. Market exists and enabled
	m, ok := s.getMarket(ctx, msg.MarketId)
	if !ok {
		return nil, types.ErrMarketNotFound
	}
	if !m.Enabled {
		return nil, types.ErrMarketDisabled
	}

	// 2. Pure parameter checks
	if msg.Side != types.Side_BUY && msg.Side != types.Side_SELL {
		return nil, types.ErrInvalidSide
	}
	if msg.Price == 0 || msg.Price%m.TickSize != 0 {
		return nil, types.ErrPriceTickMismatch
	}
	if msg.Qty < m.MinOrderQty || msg.Qty > m.MaxOrderQty {
		return nil, types.ErrOrderQtyOutOfRange
	}
	creatorAddr, err := sdk.AccAddressFromBech32(msg.Creator)
	if err != nil {
		return nil, types.ErrInvalidAddress
	}

	// 3. Per-block order limit (before any fund movement; write-back only at step 8)
	cnt := s.getBlockOrderCount(ctx)
	params := s.getParams(ctx)
	if cnt >= params.MaxNewOrdersPerBlock {
		return nil, types.ErrOrderLimitExceeded
	}

	// 4. Fixed order_place_fee into community pool
	if params.OrderPlaceFeeUzl > 0 {
		feeCoins := coinUzl(math.NewIntFromUint64(params.OrderPlaceFeeUzl))
		if err := s.distrKeeper.FundCommunityPool(goCtx, feeCoins, creatorAddr); err != nil {
			return nil, types.ErrInsufficientFeeBalance.Wrap(err.Error())
		}
	}

	// 5. Full collateral lock into M_escrow
	if msg.Side == types.Side_BUY {
		lockAmt := math.NewIntFromUint64(msg.Price).Mul(math.NewIntFromUint64(msg.Qty))
		if !lockAmt.IsUint64() {
			return nil, types.ErrAmountOverflow
		}
		if err := s.bankKeeper.SendCoinsFromAccountToModule(goCtx, creatorAddr, types.ModuleName, coinUzl(lockAmt)); err != nil {
			return nil, types.ErrInsufficientFunds.Wrap(err.Error())
		}
	} else {
		lockCoins := sdk.NewCoins(sdk.NewCoin(m.BaseDenom, math.NewIntFromUint64(msg.Qty)))
		if err := s.bankKeeper.SendCoinsFromAccountToModule(goCtx, creatorAddr, types.ModuleName, lockCoins); err != nil {
			return nil, types.ErrInsufficientFunds.Wrap(err.Error())
		}
	}
	takerOrderID := s.allocateNextOrderID(ctx)

	// 6. Immediate deterministic matching loop (all iterators closed before KV writes)
	rem := msg.Qty
	totalBaseFilled := math.ZeroInt()
	totalQuoteFilled := math.ZeroInt()
	var oppPrefix []byte
	if msg.Side == types.Side_BUY {
		oppPrefix = types.AskMarketPrefix(msg.MarketId)
	} else {
		oppPrefix = types.BuyMarketPrefix(msg.MarketId)
	}

	// Self-trade conservation: when taker == maker, both sides settle against M_escrow and
	// high-limit refund nets to the exact remaining locked collateral.
	for rem > 0 {
		iter := kv.Iterator(oppPrefix, storetypes.PrefixEndBytes(oppPrefix))
		if !iter.Valid() {
			_ = iter.Close()
			break
		}
		makerKey := append([]byte(nil), iter.Key()...)
		makerBz := append([]byte(nil), iter.Value()...)
		_ = iter.Close()

		makerOrder, err := s.unmarshalOrder(makerBz)
		if err != nil {
			return nil, types.ErrInvariantViolation.Wrap(err.Error())
		}
		if (msg.Side == types.Side_BUY && makerOrder.Price > msg.Price) ||
			(msg.Side == types.Side_SELL && makerOrder.Price < msg.Price) {
			break
		}

		fill := minUint64(rem, makerOrder.RemQty)
		execPrice := makerOrder.Price
		makerAddr, err := sdk.AccAddressFromBech32(makerOrder.Owner)
		if err != nil {
			return nil, types.ErrInvalidAddress.Wrap(err.Error())
		}

		quoteForSeller := math.NewIntFromUint64(execPrice).Mul(math.NewIntFromUint64(fill))
		if !quoteForSeller.IsUint64() {
			return nil, types.ErrAmountOverflow
		}
		uzlOut := quoteForSeller.BigInt().Uint64()
		uzlCoins := sdk.NewCoins(sdk.NewCoin("uzl", math.NewIntFromUint64(uzlOut)))
		baseCoins := sdk.NewCoins(sdk.NewCoin(m.BaseDenom, math.NewIntFromUint64(fill)))

		var buyer, seller sdk.AccAddress
		if msg.Side == types.Side_BUY {
			buyer = creatorAddr
			seller = makerAddr
		} else {
			buyer = makerAddr
			seller = creatorAddr
		}
		if err := s.bankKeeper.SendCoinsFromModuleToAccount(goCtx, types.ModuleName, seller, uzlCoins); err != nil {
			return nil, types.ErrInsufficientFunds.Wrap(err.Error())
		}
		if err := s.bankKeeper.SendCoinsFromModuleToAccount(goCtx, types.ModuleName, buyer, baseCoins); err != nil {
			return nil, types.ErrInsufficientFunds.Wrap(err.Error())
		}

		makerOrder.RemQty -= fill
		if makerOrder.RemQty == 0 {
			kv.Delete(makerKey)
			kv.Delete(types.LocKey(makerOrder.OrderId))
		} else {
			updatedBz, err := proto.Marshal(&makerOrder)
			if err != nil {
				return nil, err
			}
			kv.Set(makerKey, updatedBz)
		}

		totalBaseFilled = totalBaseFilled.Add(math.NewIntFromUint64(fill))
		totalQuoteFilled = totalQuoteFilled.Add(quoteForSeller)
		emitAttrs(ctx, types.EventTypeOrderMatched,
			"market_id", m.MarketId, "base_denom", m.BaseDenom, "quote_denom", m.QuoteDenom,
			"maker_order_id", u64s(makerOrder.OrderId), "taker_order_id", u64s(takerOrderID),
			"exec_price", u64s(execPrice), "fill_qty", u64s(fill),
			"maker_owner", makerOrder.Owner, "taker_owner", msg.Creator,
			"taker_side", msg.Side.String(),
		)
		rem -= fill
	}

	// 7. Refund over-lock difference for BUY, rest remainder on book, emit order_placed in all cases
	if msg.Side == types.Side_BUY {
		refundUzl := math.NewIntFromUint64(msg.Price).Mul(totalBaseFilled).Sub(totalQuoteFilled)
		if refundUzl.Sign() > 0 {
			if !refundUzl.IsUint64() {
				return nil, types.ErrAmountOverflow
			}
			if err := s.bankKeeper.SendCoinsFromModuleToAccount(goCtx, types.ModuleName, creatorAddr, coinUzl(refundUzl)); err != nil {
				return nil, err
			}
		}
	}

	if rem > 0 {
		restOrder := types.Order{
			OrderId: takerOrderID, MarketId: m.MarketId, Owner: msg.Creator,
			Side: msg.Side, Price: msg.Price, RemQty: rem,
		}
		if err := s.writeOrderKV(ctx, restOrder); err != nil {
			return nil, err
		}
	}
	emitAttrs(ctx, types.EventTypeOrderPlaced,
		"market_id", m.MarketId, "order_id", u64s(takerOrderID), "owner", msg.Creator,
		"side", msg.Side.String(), "limit_price", u64s(msg.Price),
		"original_qty", u64s(msg.Qty), "resting_qty", u64s(rem),
		"order_place_fee_uzl", u64s(params.OrderPlaceFeeUzl),
	)

	// 8. Commit per-block counter
	s.setBlockOrderCount(ctx, cnt+1)
	if !totalBaseFilled.IsUint64() || !totalQuoteFilled.IsUint64() {
		return nil, types.ErrAmountOverflow
	}
	return &types.MsgPlaceOrderResponse{
		OrderId:       takerOrderID,
		RemainingQty:  rem,
		TotalFilledQty: totalBaseFilled.BigInt().Uint64(),
		TotalFilledUzl: totalQuoteFilled.BigInt().Uint64(),
	}, nil
}

func (s *msgServer) CancelOrder(goCtx context.Context, msg *types.MsgCancelOrder) (*types.MsgCancelOrderResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if _, err := sdk.AccAddressFromBech32(msg.Creator); err != nil {
		return nil, types.ErrInvalidAddress
	}
	m, ok := s.getMarket(ctx, msg.MarketId)
	if !ok {
		return nil, types.ErrMarketNotFound
	}

	kv := s.store(ctx)
	locBz := kv.Get(types.LocKey(msg.OrderId))
	if len(locBz) == 0 {
		return nil, types.ErrOrderNotFound
	}
	side, price, err := types.DecodeLocValue(locBz)
	if err != nil {
		return nil, types.ErrInvariantViolation.Wrap(err.Error())
	}

	mainKey := types.OrderMainKey(side, msg.MarketId, price, msg.OrderId)
	orderBz := kv.Get(mainKey)
	if len(orderBz) == 0 {
		// If the order exists under another market, market_id passed by caller is wrong -> ErrOrderNotFound.
		// Only a truly orphaned loc key (no main order anywhere) is an invariant violation.
		if s.orderExistsInAnyMarket(ctx, msg.OrderId) {
			return nil, types.ErrOrderNotFound
		}
		return nil, types.ErrInvariantViolation.Wrap("loc index points to missing main order key")
	}
	order, err := s.unmarshalOrder(orderBz)
	if err != nil {
		return nil, types.ErrInvariantViolation.Wrap(err.Error())
	}
	if order.MarketId != msg.MarketId {
		return nil, types.ErrOrderNotFound
	}
	if order.Owner != msg.Creator {
		return nil, types.ErrNotOrderOwner
	}

	creatorAddr, err := sdk.AccAddressFromBech32(msg.Creator)
	if err != nil {
		return nil, types.ErrInvalidAddress
	}
	var refundedUzl, refundedBase uint64
	if side == types.Side_BUY {
		refund := math.NewIntFromUint64(order.Price).Mul(math.NewIntFromUint64(order.RemQty))
		if !refund.IsUint64() {
			return nil, types.ErrAmountOverflow
		}
		refundedUzl = refund.BigInt().Uint64()
		if err := s.bankKeeper.SendCoinsFromModuleToAccount(goCtx, types.ModuleName, creatorAddr, coinUzl(refund)); err != nil {
			return nil, err
		}
	} else {
		refundedBase = order.RemQty
		coins := sdk.NewCoins(sdk.NewCoin(m.BaseDenom, math.NewIntFromUint64(order.RemQty)))
		if err := s.bankKeeper.SendCoinsFromModuleToAccount(goCtx, types.ModuleName, creatorAddr, coins); err != nil {
			return nil, err
		}
	}

	kv.Delete(mainKey)
	kv.Delete(types.LocKey(msg.OrderId))
	emitAttrs(ctx, types.EventTypeOrderCanceled,
		"market_id", m.MarketId, "order_id", u64s(msg.OrderId), "owner", msg.Creator,
		"side", side.String(), "refunded_uzl", u64s(refundedUzl), "refunded_base_qty", u64s(refundedBase),
	)
	return &types.MsgCancelOrderResponse{}, nil
}

func (s *msgServer) orderExistsInAnyMarket(ctx context.Context, orderID uint64) bool {
	kv := s.store(ctx)
	iter := storetypes.KVStorePrefixIterator(kv, types.KeyMarketsPrefix)
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		var m types.Market
		if err := proto.Unmarshal(iter.Value(), &m); err != nil {
			continue
		}
		for _, prefix := range [][]byte{types.BuyMarketPrefix(m.MarketId), types.AskMarketPrefix(m.MarketId)} {
			oi := kv.Iterator(prefix, storetypes.PrefixEndBytes(prefix))
			for ; oi.Valid(); oi.Next() {
				o, err := s.unmarshalOrder(oi.Value())
				if err == nil && o.OrderId == orderID {
					_ = oi.Close()
					return true
				}
			}
			_ = oi.Close()
		}
	}
	return false
}
