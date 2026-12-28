package keeper

import (
	"context"
	"errors"
	"sort"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/types/query"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/gogoproto/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

type queryServer struct {
	*Keeper
}

func NewQueryServerImpl(k *Keeper) types.QueryServer { return &queryServer{Keeper: k} }

var _ types.QueryServer = (*queryServer)(nil)

func (k *queryServer) Params(goCtx context.Context, req *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	ctx := goCtx
	p := k.getParams(ctx)
	return &types.QueryParamsResponse{Params: &p}, nil
}

func (k *queryServer) Market(goCtx context.Context, req *types.QueryMarketRequest) (*types.QueryMarketResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "nil request")
	}
	m, ok := k.getMarket(goCtx, req.MarketId)
	if !ok {
		return nil, status.Error(codes.NotFound, "market not found")
	}
	return &types.QueryMarketResponse{Market: &m}, nil
}

func (k *queryServer) Markets(goCtx context.Context, req *types.QueryMarketsRequest) (*types.QueryMarketsResponse, error) {
	kv := k.store(goCtx)
	iter := storetypes.KVStorePrefixIterator(kv, types.KeyMarketsPrefix)
	defer iter.Close()
	markets := make([]*types.Market, 0)
	for ; iter.Valid(); iter.Next() {
		var m types.Market
		if err := proto.Unmarshal(iter.Value(), &m); err != nil {
			return nil, status.Error(codes.Internal, err.Error())
		}
		mc := m
		markets = append(markets, &mc)
	}
	if req == nil {
		req = &types.QueryMarketsRequest{}
	}
	page, pageRes, err := paginateSlice(markets, req.Pagination)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &types.QueryMarketsResponse{Markets: page, Pagination: pageRes}, nil
}

func (k *queryServer) Orderbook(goCtx context.Context, req *types.QueryOrderbookRequest) (*types.QueryOrderbookResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "nil request")
	}
	if _, ok := k.getMarket(goCtx, req.MarketId); !ok {
		return nil, status.Error(codes.NotFound, "market not found")
	}
	depth := req.Depth
	if depth == 0 {
		depth = 20
	}
	if depth > 500 {
		depth = 500
	}

	bids, err := k.aggregateBookSide(goCtx, types.BuyMarketPrefix(req.MarketId), depth)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	asks, err := k.aggregateBookSide(goCtx, types.AskMarketPrefix(req.MarketId), depth)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryOrderbookResponse{Bids: bids, Asks: asks}, nil
}

func (k *queryServer) aggregateBookSide(ctx context.Context, prefix []byte, depth uint32) ([]*types.Level, error) {
	iter := k.store(ctx).Iterator(prefix, storetypes.PrefixEndBytes(prefix))
	defer iter.Close()

	levels := make([]*types.Level, 0)
	var curPrice uint64
	haveCur := false
	qtySum := math.ZeroInt()

	flush := func() {
		levels = append(levels, &types.Level{Price: curPrice, TotalQty: qtySum.BigInt().Uint64()})
	}

	for ; iter.Valid() && uint32(len(levels)) < depth; iter.Next() {
		o, err := k.unmarshalOrder(iter.Value())
		if err != nil {
			return nil, err
		}
		if !haveCur || o.Price != curPrice {
			if haveCur {
				flush()
				if uint32(len(levels)) >= depth {
					haveCur = false
					break
				}
			}
			curPrice = o.Price
			qtySum = math.ZeroInt()
			haveCur = true
		}
		qtySum = qtySum.Add(math.NewIntFromUint64(o.RemQty))
	}
	if haveCur && uint32(len(levels)) < depth {
		flush()
	}
	return levels, nil
}

func (k *queryServer) Order(goCtx context.Context, req *types.QueryOrderRequest) (*types.QueryOrderResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "nil request")
	}
	kv := k.store(goCtx)
	locBz := kv.Get(types.LocKey(req.OrderId))
	if len(locBz) == 0 {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	side, price, err := types.DecodeLocValue(locBz)
	if err != nil {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	bz := kv.Get(types.OrderMainKey(side, req.MarketId, price, req.OrderId))
	if len(bz) == 0 {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	o, err := k.unmarshalOrder(bz)
	if err != nil || o.MarketId != req.MarketId {
		return nil, status.Error(codes.NotFound, "order not found")
	}
	return &types.QueryOrderResponse{Order: &o}, nil
}

// OrdersByOwner walks the open-order KV prefixes (never maps for iteration), filters by owner,
// and sorts by order_id ascending. Suitable for testnets and single-account lookups; production
// scale indexing belongs in the off-chain Java indexer (SPEC §7).
func (k *queryServer) OrdersByOwner(goCtx context.Context, req *types.QueryOrdersByOwnerRequest) (*types.QueryOrdersByOwnerResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "nil request")
	}
	kv := k.store(goCtx)
	var prefixes [][]byte
	if req.MarketId != "" {
		prefixes = [][]byte{types.BuyMarketPrefix(req.MarketId), types.AskMarketPrefix(req.MarketId)}
	} else {
		prefixes = [][]byte{types.KeyBuyPrefix, types.KeyAskPrefix}
	}

	matched := make([]*types.Order, 0)
	for _, prefix := range prefixes {
		iter := kv.Iterator(prefix, storetypes.PrefixEndBytes(prefix))
		for ; iter.Valid(); iter.Next() {
			o, err := k.unmarshalOrder(iter.Value())
			if err != nil {
				_ = iter.Close()
				return nil, status.Error(codes.Internal, err.Error())
			}
			if o.Owner == req.Owner {
				oc := o
				matched = append(matched, &oc)
			}
		}
		_ = iter.Close()
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].OrderId < matched[j].OrderId })

	page, pageRes, err := paginateSlice(matched, req.Pagination)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &types.QueryOrdersByOwnerResponse{Orders: page, Pagination: pageRes}, nil
}

func (k *queryServer) MarketSummary(goCtx context.Context, req *types.QueryMarketSummaryRequest) (*types.QueryMarketSummaryResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "nil request")
	}
	if _, ok := k.getMarket(goCtx, req.MarketId); !ok {
		return nil, status.Error(codes.NotFound, "market not found")
	}
	bestBid, _, err := k.bestPriceInBook(goCtx, types.BuyMarketPrefix(req.MarketId))
	if err != nil {
		return nil, err
	}
	bestAsk, _, err := k.bestPriceInBook(goCtx, types.AskMarketPrefix(req.MarketId))
	if err != nil {
		return nil, err
	}
	var count uint64
	for _, prefix := range [][]byte{types.BuyMarketPrefix(req.MarketId), types.AskMarketPrefix(req.MarketId)} {
		iter := k.store(goCtx).Iterator(prefix, storetypes.PrefixEndBytes(prefix))
		for ; iter.Valid(); iter.Next() {
			count++
		}
		_ = iter.Close()
	}
	return &types.QueryMarketSummaryResponse{BestBid: bestBid, BestAsk: bestAsk, ActiveOrderCount: count}, nil
}

func (k *queryServer) CheckInvariants(goCtx context.Context, req *types.QueryCheckInvariantsRequest) (*types.QueryCheckInvariantsResponse, error) {
	if err := k.Keeper.CheckInvariants(goCtx); err != nil {
		return &types.QueryCheckInvariantsResponse{Ok: false, Detail: err.Error()}, nil
	}
	return &types.QueryCheckInvariantsResponse{Ok: true}, nil
}

func paginateSlice[T any](items []T, pageReq *query.PageRequest) ([]T, *query.PageResponse, error) {
	total := uint64(len(items))
	if pageReq == nil {
		return items, &query.PageResponse{Total: total}, nil
	}
	if pageReq.Offset > 0 && len(pageReq.Key) > 0 {
		return nil, nil, errors.New("either offset or key expected, got both")
	}
	start := uint64(0)
	if len(pageReq.Key) > 0 {
		v, err := types.Uint64FromBE(pageReq.Key)
		if err != nil {
			return nil, nil, err
		}
		start = v
	} else if pageReq.Offset > 0 {
		start = pageReq.Offset
	}
	if start > total {
		start = total
	}
	limit := pageReq.Limit
	if limit == 0 {
		limit = query.DefaultLimit
	}
	end := start + limit
	if end > total {
		end = total
	}
	page := make([]T, 0, end-start)
	page = append(page, items[start:end]...)
	res := &query.PageResponse{Total: total}
	if end < total {
		res.NextKey = types.Uint64ToBE(end)
	}
	return page, res, nil
}
