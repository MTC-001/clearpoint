package keeper

import (
	"context"
	"sort"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/gogoproto/proto"

	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

func (k *Keeper) InitGenesis(ctx context.Context, gs *types.GenesisState) error {
	if err := types.ValidateGenesis(gs); err != nil {
		return types.ErrInvalidParams.Wrap(err.Error())
	}
	if err := k.setParams(ctx, *gs.Params); err != nil {
		return err
	}
	for _, mp := range gs.Markets {
		if mp == nil {
			return types.ErrInvalidParams.Wrap("nil market in genesis")
		}
		if err := k.setMarket(ctx, *mp); err != nil {
			return err
		}
	}
	for _, op := range gs.Orders {
		if op == nil {
			return types.ErrInvalidParams.Wrap("nil order in genesis")
		}
		if err := k.writeOrderKV(ctx, *op); err != nil {
			return err
		}
	}
	k.setNextOrderID(ctx, gs.NextOrderId)
	// Block-level counter always starts at 0 on genesis import (SPEC §9.1/9.2)
	k.setBlockOrderCount(ctx, 0)

	if err := k.CheckInvariants(ctx); err != nil {
		return err
	}
	return nil
}

func (k *Keeper) ExportGenesis(ctx context.Context) *types.GenesisState {
	p := k.getParams(ctx)
	kv := k.store(ctx)

	mkIter := storetypes.KVStorePrefixIterator(kv, types.KeyMarketsPrefix)
	markets := make([]*types.Market, 0)
	for ; mkIter.Valid(); mkIter.Next() {
		bz := append([]byte(nil), mkIter.Value()...)
		var m types.Market
		if err := proto.Unmarshal(bz, &m); err != nil {
			_ = mkIter.Close()
			panic(err)
		}
		mc := m
		markets = append(markets, &mc)
	}
	_ = mkIter.Close()

	orders := make([]*types.Order, 0)
	for _, prefix := range [][]byte{types.KeyBuyPrefix, types.KeyAskPrefix} {
		iter := kv.Iterator(prefix, storetypes.PrefixEndBytes(prefix))
		for ; iter.Valid(); iter.Next() {
			o, err := k.unmarshalOrder(iter.Value())
			if err != nil {
				_ = iter.Close()
				panic(err)
			}
			oc := o
			orders = append(orders, &oc)
		}
		_ = iter.Close()
	}
	sort.Slice(orders, func(i, j int) bool { return orders[i].OrderId < orders[j].OrderId })

	return &types.GenesisState{
		Params:      &p,
		Markets:     markets,
		Orders:      orders,
		NextOrderId: k.getNextOrderID(ctx),
	}
}
