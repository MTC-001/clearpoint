package keeper

import (
	"context"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/codec"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/gogoproto/proto"

	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

type Keeper struct {
	cdc         codec.Codec
	storeKey    *storetypes.KVStoreKey
	bankKeeper  types.BankKeeper
	distrKeeper types.DistributionKeeper
	authority   string
}

func NewKeeper(
	cdc codec.Codec,
	storeKey *storetypes.KVStoreKey,
	bankKeeper types.BankKeeper,
	distrKeeper types.DistributionKeeper,
	authority string,
) *Keeper {
	if authority == "" {
		panic("orderbook keeper authority must not be empty")
	}
	return &Keeper{
		cdc:         cdc,
		storeKey:    storeKey,
		bankKeeper:  bankKeeper,
		distrKeeper: distrKeeper,
		authority:   authority,
	}
}

func (k *Keeper) Authority() string { return k.authority }

func (k *Keeper) EscrowAddress() sdk.AccAddress {
	return authtypes.NewModuleAddress(types.ModuleName)
}

func (k *Keeper) store(ctx context.Context) storetypes.KVStore {
	return sdk.UnwrapSDKContext(ctx).KVStore(k.storeKey)
}

func (k *Keeper) BeginBlock(ctx context.Context) error {
	kv := k.store(ctx)
	kv.Set(types.KeyBlockOrderCount, make([]byte, 4))
	return nil
}

func (k *Keeper) GetBlockOrderCount(ctx context.Context) uint32 {
	return k.getBlockOrderCount(ctx)
}

func (k *Keeper) GetNextOrderID(ctx context.Context) uint64 {
	return k.getNextOrderID(ctx)
}

func (k *Keeper) getParams(ctx context.Context) types.Params {
	bz := k.store(ctx).Get(types.KeyParams)
	if len(bz) == 0 {
		return types.DefaultParams()
	}
	var p types.Params
	if err := proto.Unmarshal(bz, &p); err != nil {
		panic(err)
	}
	return p
}

func (k *Keeper) setParams(ctx context.Context, p types.Params) error {
	bz, err := proto.Marshal(&p)
	if err != nil {
		return err
	}
	k.store(ctx).Set(types.KeyParams, bz)
	return nil
}

func (k *Keeper) getMarket(ctx context.Context, marketID string) (types.Market, bool) {
	bz := k.store(ctx).Get(types.MarketKey(marketID))
	if len(bz) == 0 {
		return types.Market{}, false
	}
	var m types.Market
	if err := proto.Unmarshal(bz, &m); err != nil {
		panic(err)
	}
	return m, true
}

func (k *Keeper) setMarket(ctx context.Context, m types.Market) error {
	bz, err := proto.Marshal(&m)
	if err != nil {
		return err
	}
	k.store(ctx).Set(types.MarketKey(m.MarketId), bz)
	return nil
}

func (k *Keeper) unmarshalOrder(bz []byte) (types.Order, error) {
	var o types.Order
	if err := proto.Unmarshal(bz, &o); err != nil {
		return types.Order{}, err
	}
	return o, nil
}

func (k *Keeper) writeOrderKV(ctx context.Context, o types.Order) error {
	kv := k.store(ctx)
	bz, err := proto.Marshal(&o)
	if err != nil {
		return err
	}
	kv.Set(types.OrderMainKey(o.Side, o.MarketId, o.Price, o.OrderId), bz)
	kv.Set(types.LocKey(o.OrderId), types.EncodeLocValue(o.Side, o.Price))
	return nil
}

func (k *Keeper) getNextOrderID(ctx context.Context) uint64 {
	bz := k.store(ctx).Get(types.KeyNextOrderID)
	if len(bz) == 0 {
		return 1
	}
	v, err := types.Uint64FromBE(bz)
	if err != nil || v == 0 {
		return 1
	}
	return v
}

func (k *Keeper) setNextOrderID(ctx context.Context, v uint64) {
	k.store(ctx).Set(types.KeyNextOrderID, types.Uint64ToBE(v))
}

func (k *Keeper) allocateNextOrderID(ctx context.Context) uint64 {
	id := k.getNextOrderID(ctx)
	k.setNextOrderID(ctx, id+1)
	return id
}

func (k *Keeper) getBlockOrderCount(ctx context.Context) uint32 {
	bz := k.store(ctx).Get(types.KeyBlockOrderCount)
	if len(bz) == 0 {
		return 0
	}
	v, err := binaryUint32(bz)
	if err != nil {
		return 0
	}
	return v
}

func (k *Keeper) setBlockOrderCount(ctx context.Context, v uint32) {
	b := make([]byte, 4)
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
	k.store(ctx).Set(types.KeyBlockOrderCount, b)
}

func binaryUint32(b []byte) (uint32, error) {
	if len(b) != 4 {
		return 0, types.ErrInvariantViolation.Wrap("invalid uint32 byte length")
	}
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]), nil
}

func coinUzl(amount math.Int) sdk.Coins {
	return sdk.NewCoins(sdk.NewCoin("uzl", amount))
}
