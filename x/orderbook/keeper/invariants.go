package keeper

import (
	"context"

	"cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/gogoproto/proto"

	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

// CheckInvariants is a pure read-only check over KV state (INV-1 through INV-5).
func (k *Keeper) CheckInvariants(ctx context.Context) error {
	kv := k.store(ctx)
	params := k.getParams(ctx)

	// Collect markets deterministically via 0x01 prefix iterator
	mkIter := storetypes.KVStorePrefixIterator(kv, types.KeyMarketsPrefix)
	markets := make([]types.Market, 0)
	for ; mkIter.Valid(); mkIter.Next() {
		var m types.Market
		if err := proto.Unmarshal(mkIter.Value(), &m); err != nil {
			_ = mkIter.Close()
			return types.ErrInvariantViolation.Wrapf("market decode failed: %v", err)
		}
		markets = append(markets, m)
	}
	_ = mkIter.Close()

	lUzl := math.ZeroInt()
	lBase := make(map[string]math.Int)
	activeIDs := make(map[uint64]bool)
	var maxActiveOrderID uint64
	activeCount := 0

	// INV-1/INV-2 over all active orders
	for _, m := range markets {
		buyPrefix := types.BuyMarketPrefix(m.MarketId)
		askPrefix := types.AskMarketPrefix(m.MarketId)

		// Buy book
		bi := kv.Iterator(buyPrefix, storetypes.PrefixEndBytes(buyPrefix))
		for ; bi.Valid(); bi.Next() {
			o, err := k.unmarshalOrder(bi.Value())
			if err != nil {
				_ = bi.Close()
				return types.ErrInvariantViolation.Wrapf("buy order decode failed: %v", err)
			}
			if err := checkSingleOrderFields(o, m, types.Side_BUY, bi.Key(), buyPrefix); err != nil {
				_ = bi.Close()
				return err
			}
			l := math.NewIntFromUint64(o.Price).Mul(math.NewIntFromUint64(o.RemQty))
			lUzl = lUzl.Add(l)
			if activeIDs[o.OrderId] {
				_ = bi.Close()
				return types.ErrInvariantViolation.Wrapf("duplicate active order_id %d", o.OrderId)
			}
			activeIDs[o.OrderId] = true
			if o.OrderId > maxActiveOrderID {
				maxActiveOrderID = o.OrderId
			}
			activeCount++
		}
		_ = bi.Close()

		// Ask book
		ai := kv.Iterator(askPrefix, storetypes.PrefixEndBytes(askPrefix))
		for ; ai.Valid(); ai.Next() {
			o, err := k.unmarshalOrder(ai.Value())
			if err != nil {
				_ = ai.Close()
				return types.ErrInvariantViolation.Wrapf("ask order decode failed: %v", err)
			}
			if err := checkSingleOrderFields(o, m, types.Side_SELL, ai.Key(), askPrefix); err != nil {
				_ = ai.Close()
				return err
			}
			if prev, ok := lBase[m.BaseDenom]; ok {
				lBase[m.BaseDenom] = prev.Add(math.NewIntFromUint64(o.RemQty))
			} else {
				lBase[m.BaseDenom] = math.NewIntFromUint64(o.RemQty)
			}
			if activeIDs[o.OrderId] {
				_ = ai.Close()
				return types.ErrInvariantViolation.Wrapf("duplicate active order_id %d", o.OrderId)
			}
			activeIDs[o.OrderId] = true
			if o.OrderId > maxActiveOrderID {
				maxActiveOrderID = o.OrderId
			}
			activeCount++
		}
		_ = ai.Close()
	}

	// Verify loc index per active order and exact 1:1 bijection (INV-3)
	locIter := storetypes.KVStorePrefixIterator(kv, types.KeyLocIndexPrefix)
	locCount := 0
	seenLocOrderID := make(map[uint64]bool)
	for ; locIter.Valid(); locIter.Next() {
		locCount++
		locKey := locIter.Key()
		if len(locKey) != 9 {
			_ = locIter.Close()
			return types.ErrInvariantViolation.Wrapf("loc key length %d != 9", len(locKey))
		}
		orderID := uint64(locKey[1])<<56 | uint64(locKey[2])<<48 | uint64(locKey[3])<<40 | uint64(locKey[4])<<32 |
			uint64(locKey[5])<<24 | uint64(locKey[6])<<16 | uint64(locKey[7])<<8 | uint64(locKey[8])
		side, price, err := types.DecodeLocValue(locIter.Value())
		if err != nil {
			_ = locIter.Close()
			return types.ErrInvariantViolation.Wrap(err.Error())
		}
		if seenLocOrderID[orderID] {
			_ = locIter.Close()
			return types.ErrInvariantViolation.Wrapf("duplicate loc entry for order_id %d", orderID)
		}
		seenLocOrderID[orderID] = true
		// Look up main order across known markets deterministically via markets slice (no map range)
		found := false
		for _, m := range markets {
			mainBz := kv.Get(types.OrderMainKey(side, m.MarketId, price, orderID))
			if len(mainBz) > 0 {
				o, err := k.unmarshalOrder(mainBz)
				if err != nil {
					_ = locIter.Close()
					return types.ErrInvariantViolation.Wrap(err.Error())
				}
				if o.OrderId != orderID || o.Side != side || o.Price != price || o.MarketId != m.MarketId {
					_ = locIter.Close()
					return types.ErrInvariantViolation.Wrapf("loc entry inconsistent with main order %d", orderID)
				}
				found = true
				break
			}
		}
		if !found {
			_ = locIter.Close()
			return types.ErrInvariantViolation.Wrapf("orphan loc index for order_id %d", orderID)
		}
	}
	_ = locIter.Close()
	if locCount != activeCount {
		return types.ErrInvariantViolation.Wrapf("loc count %d != active order count %d", locCount, activeCount)
	}

	// Escrow solvency (INV-1): balance >= liability
	escrow := k.EscrowAddress()
	uzlBal := k.bankKeeper.GetBalance(ctx, escrow, "uzl").Amount
	if uzlBal.LT(lUzl) {
		return types.ErrInvariantViolation.Wrapf("uzl escrow balance %s < buy liability %s", uzlBal, lUzl)
	}
	// Iterate base liabilities deterministically via markets slice (deduplicated sorted order via KV market key order)
	checkedBase := make(map[string]bool)
	for _, m := range markets {
		if checkedBase[m.BaseDenom] {
			continue
		}
		checkedBase[m.BaseDenom] = true
		l, ok := lBase[m.BaseDenom]
		if !ok {
			l = math.ZeroInt()
		}
		bal := k.bankKeeper.GetBalance(ctx, escrow, m.BaseDenom).Amount
		if bal.LT(l) {
			return types.ErrInvariantViolation.Wrapf("escrow %s balance %s < sell liability %s", m.BaseDenom, bal, l)
		}
	}

	// INV-4 No crossed book per market
	for _, m := range markets {
		bestBid, hasBid, err := k.bestPriceInBook(ctx, types.BuyMarketPrefix(m.MarketId))
		if err != nil {
			return err
		}
		bestAsk, hasAsk, err := k.bestPriceInBook(ctx, types.AskMarketPrefix(m.MarketId))
		if err != nil {
			return err
		}
		if hasBid && hasAsk && bestBid >= bestAsk {
			return types.ErrInvariantViolation.Wrapf("market %s crossed book: bestBid %d >= bestAsk %d", m.MarketId, bestBid, bestAsk)
		}
	}

	// INV-5 next_order_id > max active order_id and counter <= max_new_orders_per_block
	nextID := k.getNextOrderID(ctx)
	if nextID == 0 || nextID <= maxActiveOrderID {
		return types.ErrInvariantViolation.Wrapf("next_order_id %d must be > max active order_id %d", nextID, maxActiveOrderID)
	}
	if k.getBlockOrderCount(ctx) > params.MaxNewOrdersPerBlock {
		return types.ErrInvariantViolation.Wrapf("block order count %d exceeds max %d", k.getBlockOrderCount(ctx), params.MaxNewOrdersPerBlock)
	}
	return nil
}

func checkSingleOrderFields(o types.Order, m types.Market, expectedSide types.Side, rawKey, prefix []byte) error {
	if o.RemQty == 0 {
		return types.ErrInvariantViolation.Wrapf("order %d has rem_qty=0", o.OrderId)
	}
	if o.MarketId != m.MarketId {
		return types.ErrInvariantViolation.Wrapf("order %d market_id %s mismatch key market %s", o.OrderId, o.MarketId, m.MarketId)
	}
	if o.Side != expectedSide {
		return types.ErrInvariantViolation.Wrapf("order %d side %v mismatch book side %v", o.OrderId, o.Side, expectedSide)
	}
	if o.Price == 0 || o.Price%m.TickSize != 0 {
		return types.ErrInvariantViolation.Wrapf("order %d price %d invalid for tick %d", o.OrderId, o.Price, m.TickSize)
	}
	if len(rawKey) != len(prefix)+16 {
		return types.ErrInvariantViolation.Wrapf("order %d malformed main key length %d", o.OrderId, len(rawKey))
	}
	priceBits, _ := types.Uint64FromBE(rawKey[len(prefix) : len(prefix)+8])
	orderID, _ := types.Uint64FromBE(rawKey[len(prefix)+8:])
	if expectedSide == types.Side_BUY {
		if (^uint64(0) - priceBits) != o.Price {
			return types.ErrInvariantViolation.Wrapf("buy main key price encoding mismatch for order %d", o.OrderId)
		}
	} else if priceBits != o.Price {
		return types.ErrInvariantViolation.Wrapf("sell main key price encoding mismatch for order %d", o.OrderId)
	}
	if orderID != o.OrderId {
		return types.ErrInvariantViolation.Wrapf("main key order_id %d != order.OrderId %d", orderID, o.OrderId)
	}
	return nil
}

func (k *Keeper) bestPriceInBook(ctx context.Context, prefix []byte) (uint64, bool, error) {
	iter := k.store(ctx).Iterator(prefix, storetypes.PrefixEndBytes(prefix))
	defer iter.Close()
	if !iter.Valid() {
		return 0, false, nil
	}
	o, err := k.unmarshalOrder(iter.Value())
	if err != nil {
		return 0, false, types.ErrInvariantViolation.Wrap(err.Error())
	}
	return o.Price, true, nil
}
