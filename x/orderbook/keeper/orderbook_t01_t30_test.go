package keeper_test

import (
	"encoding/json"
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	orderbookmodule "github.com/MTC-001/clearpoint/x/orderbook"
	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

func gameMarket() types.Market {
	return types.Market{
		MarketId:   "GAME_ZL",
		BaseDenom:  "ugame",
		QuoteDenom: "uzl",
		TickSize:   100,
		MinOrderQty: 1000,
		MaxOrderQty: 10000000,
		Enabled:    true,
	}
}

func mileMarket() types.Market {
	return types.Market{
		MarketId:   "MILE_ZL",
		BaseDenom:  "umile",
		QuoteDenom: "uzl",
		TickSize:   100,
		MinOrderQty: 1000,
		MaxOrderQty: 10000000,
		Enabled:    true,
	}
}

func envWithGame(t *testing.T) *testEnv {
	e := newEnv(t)
	require.NoError(t, e.registerMarket(e.gov(), gameMarket()))
	return e
}

func envWithFee(t *testing.T, fee uint64) *testEnv {
	e := newEnv(t)
	p := types.DefaultParams()
	p.OrderPlaceFeeUzl = fee
	require.NoError(t, e.updateParams(e.gov(), p))
	require.NoError(t, e.registerMarket(e.gov(), gameMarket()))
	return e
}

func mustSetOrderFee(t *testing.T, e *testEnv, fee uint64) {
	t.Helper()
	res, err := e.qs.Params(e.ctx, &types.QueryParamsRequest{})
	require.NoError(t, err)
	p := *res.Params
	p.OrderPlaceFeeUzl = fee
	require.NoError(t, e.updateParams(e.gov(), p))
}

// T-01: gov registers GAME_ZL and fields are identical
func TestT01_RegisterMarketByGov(t *testing.T) {
	e := newEnv(t)
	m := gameMarket()
	require.NoError(t, e.registerMarket(e.gov(), m))
	got, ok := e.getMarket("GAME_ZL")
	require.True(t, ok)
	require.Equal(t, m, got)

	res, err := e.qs.Markets(e.ctx, &types.QueryMarketsRequest{})
	require.NoError(t, err)
	require.Len(t, res.Markets, 1)
	require.Equal(t, m, *res.Markets[0])
	e.checkInv()
}

// T-02: non-gov authority rejected
func TestT02_RegisterMarketRejectNonGov(t *testing.T) {
	e := newEnv(t)
	err := e.registerMarket(userAddr("alice"), gameMarket())
	require.ErrorIs(t, err, types.ErrInvalidAuthority)
	_, ok := e.getMarket("GAME_ZL")
	require.False(t, ok)
}

// T-03: base denom not in whitelist
func TestT03_RegisterMarketRejectNotInWhitelist(t *testing.T) {
	e := newEnv(t)
	m := gameMarket()
	m.BaseDenom = "fakecoin"
	err := e.registerMarket(e.gov(), m)
	require.ErrorIs(t, err, types.ErrBaseDenomNotAllowed)
	_, ok := e.getMarket("GAME_ZL")
	require.False(t, ok)
}

// T-04: uzl cannot be base denom
func TestT04_RegisterMarketRejectUzlAsBase(t *testing.T) {
	e := newEnv(t)
	m := gameMarket()
	m.BaseDenom = "uzl"
	err := e.registerMarket(e.gov(), m)
	require.ErrorIs(t, err, types.ErrBaseDenomNotAllowed)
	_, ok := e.getMarket("GAME_ZL")
	require.False(t, ok)
}

// T-05: duplicate base_denom across different market_id rejected
func TestT05_RegisterMarketRejectDuplicateBase(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.registerMarket(e.gov(), gameMarket()))
	m2 := gameMarket()
	m2.MarketId = "GAME2_ZL"
	err := e.registerMarket(e.gov(), m2)
	require.ErrorIs(t, err, types.ErrBaseDenomAlreadyListed)
	_, ok := e.getMarket("GAME2_ZL")
	require.False(t, ok)
}

// T-06: duplicate market_id, bad tick, min > max, bad quote_denom
func TestT06_RegisterMarketRejectDuplicateIdAndBadTick(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.registerMarket(e.gov(), gameMarket()))

	errDupID := e.registerMarket(e.gov(), gameMarket())
	require.ErrorIs(t, errDupID, types.ErrMarketAlreadyExists)

	mTick := mileMarket()
	mTick.MarketId = "TICK_ZERO_ZL"
	mTick.TickSize = 0
	errTick := e.registerMarket(e.gov(), mTick)
	require.ErrorIs(t, errTick, types.ErrInvalidTickSizeOrQtyBounds)

	mBounds := gameMarket()
	mBounds.MarketId = "MIN_GT_MAX_ZL"
	mBounds.BaseDenom = "umall"
	mBounds.MinOrderQty = 2000
	mBounds.MaxOrderQty = 1000
	errBounds := e.registerMarket(e.gov(), mBounds)
	require.ErrorIs(t, errBounds, types.ErrInvalidTickSizeOrQtyBounds)

	mQuote := gameMarket()
	mQuote.MarketId = "BAD_QUOTE_ZL"
	mQuote.BaseDenom = "uasset04"
	mQuote.QuoteDenom = "uusdc"
	errQuote := e.registerMarket(e.gov(), mQuote)
	require.ErrorIs(t, errQuote, types.ErrInvalidQuoteDenom)

	for _, id := range []string{"TICK_ZERO_ZL", "MIN_GT_MAX_ZL", "BAD_QUOTE_ZL"} {
		_, ok := e.getMarket(id)
		require.False(t, ok)
	}
	orig, ok := e.getMarket("GAME_ZL")
	require.True(t, ok)
	require.Equal(t, gameMarket(), orig)
	e.checkInv()
}

// T-07: invalid place-order params leave balances, escrow and counter unchanged
func TestT07_PlaceOrderInvalidParamsNoLock(t *testing.T) {
	e := envWithGame(t)
	u := userAddr("alice")
	u0Uzl := e.bal(u, "uzl")
	u0Game := e.bal(u, "ugame")
	esc0Uzl := e.escrowBal("uzl")
	esc0Game := e.escrowBal("ugame")
	cp0 := e.communityPoolStr()
	cnt0 := e.k.GetBlockOrderCount(e.ctx)

	cases := []struct {
		name  string
		side  types.Side
		price uint64
		qty   uint64
		err   error
	}{
		{"zero price", types.Side_BUY, 0, 2000, types.ErrPriceTickMismatch},
		{"non tick price", types.Side_BUY, 25050, 2000, types.ErrPriceTickMismatch},
		{"below min qty", types.Side_BUY, 25000, 500, types.ErrOrderQtyOutOfRange},
		{"above max qty", types.Side_BUY, 25000, 10000001, types.ErrOrderQtyOutOfRange},
		{"unspecified side", types.Side_SIDE_UNSPECIFIED, 25000, 2000, types.ErrInvalidSide},
	}
	for _, tc := range cases {
		_, err := e.placeOrder(u, "GAME_ZL", tc.side, tc.price, tc.qty)
		require.ErrorIs(t, err, tc.err, tc.name)
	}

	requireCoinEq(t, e.bal(u, "uzl"), u0Uzl, "user uzl unchanged")
	requireCoinEq(t, e.bal(u, "ugame"), u0Game, "user ugame unchanged")
	requireCoinEq(t, e.escrowBal("uzl"), esc0Uzl, "escrow uzl unchanged")
	requireCoinEq(t, e.escrowBal("ugame"), esc0Game, "escrow ugame unchanged")
	require.Equal(t, cp0, e.communityPoolStr(), "community pool unchanged")
	require.Equal(t, cnt0, e.k.GetBlockOrderCount(e.ctx), "counter not incremented")
	ob := e.orderbook("GAME_ZL", 20)
	require.Empty(t, ob.Bids)
	require.Empty(t, ob.Asks)
	e.checkInv()
}

// T-08: insufficient fee balance rejected before locking
func TestT08_PlaceOrderInsufficientFeeRejected(t *testing.T) {
	e := envWithGame(t)
	u := userAddr("alice")
	u0Uzl := e.bal(u, "uzl")
	// Order lock (25_000 * 2_000) is much smaller than user balance, but fee is set > balance.
	mustSetOrderFee(t, e, u0Uzl.Add(math.NewInt(1)).Uint64())
	price := uint64(25000)
	qty := uint64(2000)
	cp0 := e.communityPoolStr()

	_, err := e.placeOrder(u, "GAME_ZL", types.Side_BUY, price, qty)
	require.ErrorIs(t, err, types.ErrInsufficientFeeBalance)
	requireCoinEq(t, e.bal(u, "uzl"), u0Uzl, "user uzl unchanged")
	requireCoinEq(t, e.escrowBal("uzl"), math.ZeroInt(), "escrow empty")
	require.Equal(t, cp0, e.communityPoolStr())
	ob := e.orderbook("GAME_ZL", 20)
	require.Empty(t, ob.Bids)
	require.Equal(t, uint32(0), e.k.GetBlockOrderCount(e.ctx))
	e.checkInv()
}

// T-09: insufficient lock fails and fee deduction rolls back atomically
func TestT09_PlaceOrderInsufficientLockRejected(t *testing.T) {
	// Case 1: SELL insufficient points; fee (1000 uzl) must not be charged on failure
	uSell := userAddr("seller-short")
	e := newEnvCustom(t, map[string]sdk.Coins{
		uSell: sdk.NewCoins(sdk.NewCoin("uzl", math.NewInt(10_000_000)), sdk.NewCoin("ugame", math.NewInt(1000))),
	}, nil, nil)
	require.NoError(t, e.registerMarket(e.gov(), gameMarket()))
	u0Uzl := e.bal(uSell, "uzl")
	u0Game := e.bal(uSell, "ugame")
	cp0 := e.communityPoolStr()

	_, err := e.placeOrder(uSell, "GAME_ZL", types.Side_SELL, 25000, 2000)
	require.ErrorIs(t, err, types.ErrInsufficientFunds)
	requireCoinEq(t, e.bal(uSell, "uzl"), u0Uzl, "fee must roll back on failed SELL lock")
	requireCoinEq(t, e.bal(uSell, "ugame"), u0Game, "ugame unchanged")
	require.Equal(t, cp0, e.communityPoolStr(), "community pool unchanged after rollback")
	requireCoinEq(t, e.escrowBal("ugame"), math.ZeroInt(), "escrow empty")
	require.Equal(t, uint32(0), e.k.GetBlockOrderCount(e.ctx))
	require.Empty(t, e.orderbook("GAME_ZL", 20).Asks)
	e.checkInv()

	// Case 2: BUY insufficient ZL; fee must also roll back
	uBuy := userAddr("buyer-short")
	e2 := newEnvCustom(t, map[string]sdk.Coins{
		uBuy: sdk.NewCoins(sdk.NewCoin("uzl", math.NewInt(100_000))),
	}, nil, nil)
	require.NoError(t, e2.registerMarket(e2.gov(), gameMarket()))
	u2Before := e2.bal(uBuy, "uzl")
	cp2Before := e2.communityPoolStr()
	_, err2 := e2.placeOrder(uBuy, "GAME_ZL", types.Side_BUY, 25000, 2000)
	require.ErrorIs(t, err2, types.ErrInsufficientFunds)
	requireCoinEq(t, e2.bal(uBuy, "uzl"), u2Before, "fee must roll back on failed BUY lock")
	require.Equal(t, cp2Before, e2.communityPoolStr())
	requireCoinEq(t, e2.escrowBal("uzl"), math.ZeroInt(), "escrow empty")
	e2.checkInv()
}

// T-10: simple buy rests on book, locks price*qty into escrow
func TestT10_SimpleBuyRestsOnBook(t *testing.T) {
	e := envWithGame(t)
	bob := userAddr("bob")
	u0 := e.bal(bob, "uzl")
	price := uint64(25000)
	qty := uint64(2000)
	fee := u64i(types.DefaultParams().OrderPlaceFeeUzl)

	res, err := e.placeOrder(bob, "GAME_ZL", types.Side_BUY, price, qty)
	require.NoError(t, err)
	require.Equal(t, uint64(1), res.OrderId)
	require.Equal(t, qty, res.RemainingQty)
	require.Equal(t, uint64(0), res.TotalFilledQty)
	require.Equal(t, uint64(0), res.TotalFilledUzl)

	lock := u64i(price).Mul(u64i(qty))
	requireCoinEq(t, e.bal(bob, "uzl"), u0.Sub(fee).Sub(lock), "bob uzl = u0 - fee - lock")
	requireCoinEq(t, e.escrowBal("uzl"), lock, "escrow uzl = lock")

	o, ok := e.getOrder("GAME_ZL", res.OrderId)
	require.True(t, ok, "order must rest on book")
	require.Equal(t, qty, o.RemQty)
	require.Equal(t, types.Side_BUY, o.Side)
	ob := e.orderbook("GAME_ZL", 20)
	require.Len(t, ob.Bids, 1)
	require.Empty(t, ob.Asks)
	e.checkInv()
}

// T-11: simple sell rests on book, locks qty ugame into escrow
func TestT11_SimpleSellRestsOnBook(t *testing.T) {
	e := envWithGame(t)
	alice := userAddr("alice")
	g0 := e.bal(alice, "ugame")
	u0 := e.bal(alice, "uzl")
	price := uint64(25000)
	qty := uint64(2000)
	fee := u64i(types.DefaultParams().OrderPlaceFeeUzl)

	res, err := e.placeOrder(alice, "GAME_ZL", types.Side_SELL, price, qty)
	require.NoError(t, err)
	require.Equal(t, uint64(1), res.OrderId)
	require.Equal(t, qty, res.RemainingQty)

	requireCoinEq(t, e.escrowBal("ugame"), u64i(qty), "escrow ugame locked")
	requireCoinEq(t, e.bal(alice, "ugame"), g0.Sub(u64i(qty)), "alice ugame reduced by lock")
	requireCoinEq(t, e.bal(alice, "uzl"), u0.Sub(fee), "alice uzl reduced by place fee only")
	o, ok := e.getOrder("GAME_ZL", res.OrderId)
	require.True(t, ok)
	require.Equal(t, qty, o.RemQty)
	ob := e.orderbook("GAME_ZL", 20)
	require.Len(t, ob.Asks, 1)
	require.Empty(t, ob.Bids)
	e.checkInv()
}

// T-12: SPEC §6 Example A (buyer maker, seller taker) with fees ignored (order_place_fee=0)
func TestT12_ExampleA_BuyerMakerSellerTaker(t *testing.T) {
	buyer := userAddr("buyerA")
	seller := userAddr("sellerA")
	priceBuy := uint64(25000)
	qtyBuy := uint64(2000)
	priceSell := uint64(24000)
	qtySell := uint64(1500)
	uBuyer0 := uint64(1_000_000_000)
	gSeller0 := uint64(10_000)

	overrides := map[string]sdk.Coins{
		buyer:  sdk.NewCoins(sdk.NewCoin("uzl", u64i(uBuyer0))),
		seller: sdk.NewCoins(sdk.NewCoin("ugame", u64i(gSeller0))),
	}
	e := newEnvCustom(t, overrides, nil, nil)
	p := types.DefaultParams()
	p.OrderPlaceFeeUzl = 0 // SPEC §6: 挂单费与 gas 忽略不计
	require.NoError(t, e.updateParams(e.gov(), p))
	require.NoError(t, e.registerMarket(e.gov(), gameMarket()))

	r1, err := e.placeOrder(buyer, "GAME_ZL", types.Side_BUY, priceBuy, qtyBuy)
	require.NoError(t, err)
	require.Equal(t, uint64(1), r1.OrderId)
	require.Equal(t, qtyBuy, r1.RemainingQty)

	lock1 := u64i(priceBuy).Mul(u64i(qtyBuy))
	requireCoinEq(t, e.bal(buyer, "uzl"), u64i(uBuyer0).Sub(lock1), "buyer uzl after maker buy (950,000,000)")
	requireCoinEq(t, e.escrowBal("uzl"), lock1, "escrow uzl after maker buy (50,000,000)")
	requireCoinEq(t, e.bal(buyer, "ugame"), math.ZeroInt(), "buyer ugame initially 0")

	r2, err := e.placeOrder(seller, "GAME_ZL", types.Side_SELL, priceSell, qtySell)
	require.NoError(t, err)
	require.Equal(t, uint64(2), r2.OrderId)
	require.Equal(t, uint64(0), r2.RemainingQty)
	fill := minTest(qtyBuy, qtySell)
	execPrice := priceBuy // maker price always
	expectedSellerQuote := u64i(execPrice).Mul(u64i(fill))

	requireCoinEq(t, e.bal(seller, "uzl"), expectedSellerQuote, "seller receives execPrice*fill (37,500,000)")
	requireCoinEq(t, e.bal(buyer, "ugame"), u64i(fill), "buyer receives fill ugame (1,500)")
	requireCoinEq(t, e.bal(seller, "ugame"), u64i(gSeller0).Sub(u64i(fill)), "seller ugame reduced by lock")

	maker, ok := e.getOrder("GAME_ZL", r1.OrderId)
	require.True(t, ok)
	require.Equal(t, qtyBuy-fill, maker.RemQty, "maker RemQty = 500")
	_, takerOnBook := e.getOrder("GAME_ZL", r2.OrderId)
	require.False(t, takerOnBook, "fully filled taker not written to KV")

	expectedEscrowUzl := u64i(priceBuy).Mul(u64i(qtyBuy - fill))
	requireCoinEq(t, e.escrowBal("uzl"), expectedEscrowUzl, "escrow uzl = 12,500,000")
	requireCoinEq(t, e.escrowBal("ugame"), math.ZeroInt(), "escrow ugame = 0")
	ob := e.orderbook("GAME_ZL", 20)
	require.Len(t, ob.Bids, 1)
	require.Empty(t, ob.Asks)
	e.checkInv()
}

// T-13: SPEC §6 Example B (cross two ask levels + refund price improvement difference)
func TestT13_ExampleB_CrossTwoLevelsWithRefund(t *testing.T) {
	maker1 := userAddr("makerB1")
	maker2 := userAddr("makerB2")
	taker := userAddr("takerB3")

	p10 := uint64(25000)
	r10 := uint64(60)
	p11 := uint64(26000)
	r11 := uint64(100)
	pTaker := uint64(27000)
	qtyTaker := uint64(100)

	// MinOrderQty set to 10 in this fixture so Example B quantities (60/100) pass entry bounds;
	// tick_size, prices and all cash flows are verbatim SPEC §6 Example B. Fees ignored (0).
	m := gameMarket()
	m.MinOrderQty = 10
	params := types.DefaultParams()
	params.OrderPlaceFeeUzl = 0
	nextID := uint64(12)
	gs := &types.GenesisState{
		Params: &params,
		Markets: []*types.Market{&m},
		Orders: []*types.Order{
			{OrderId: 10, MarketId: m.MarketId, Owner: maker1, Side: types.Side_SELL, Price: p10, RemQty: r10},
			{OrderId: 11, MarketId: m.MarketId, Owner: maker2, Side: types.Side_SELL, Price: p11, RemQty: r11},
		},
		NextOrderId: nextID,
	}
	escrowInitUg := u64i(r10).Add(u64i(r11))
	escrowAddr := authtypes.NewModuleAddress(types.ModuleName).String()
	overrides := map[string]sdk.Coins{
		taker: sdk.NewCoins(sdk.NewCoin("uzl", u64i(10_000_000))),
	}
	extraBank := []banktypes.Balance{
		{Address: escrowAddr, Coins: sdk.NewCoins(sdk.NewCoin("ugame", escrowInitUg))},
	}
	e := newEnvCustom(t, overrides, gs, extraBank)
	require.Equal(t, nextID, e.k.GetNextOrderID(e.ctx))
	requireCoinEq(t, e.escrowBal("ugame"), escrowInitUg, "escrow ugame initial")
	requireCoinEq(t, e.escrowBal("uzl"), math.ZeroInt(), "escrow uzl initial 0")
	takerUzl0 := e.bal(taker, "uzl")

	res, err := e.placeOrder(taker, "GAME_ZL", types.Side_BUY, pTaker, qtyTaker)
	require.NoError(t, err)
	require.Equal(t, nextID, res.OrderId, "taker order gets next_order_id=12")

	f1 := minTest(qtyTaker, r10)      // 60 filled at first maker level
	f2 := qtyTaker - f1 - minTest(qtyTaker-f1, r11) // remaining unfilled after both levels = 0
	_ = f2
	f2Filled := minTest(qtyTaker-f1, r11) // 40 filled at second level
	expectedFilled := f1 + f2Filled
	expectedQuote := u64i(p10).Mul(u64i(f1)).Add(u64i(p11).Mul(u64i(f2Filled)))
	expectedRefund := u64i(pTaker).Mul(u64i(expectedFilled)).Sub(expectedQuote)

	require.Equal(t, expectedFilled, res.TotalFilledQty)
	require.Equal(t, expectedQuote.BigInt().Uint64(), res.TotalFilledUzl)
	require.Equal(t, uint64(0), res.RemainingQty)
	require.Equal(t, expectedRefund.String(), math.NewInt(160000).String(), "refund is 160,000 uzl (computed)")

	// Taker net uzl spend = locked price*qty minus refund = expectedQuote
	takerUzlSpent := takerUzl0.Sub(e.bal(taker, "uzl"))
	require.True(t, takerUzlSpent.Equal(expectedQuote), "taker net spend %s expected %s", takerUzlSpent, expectedQuote)
	require.True(t, takerUzlSpent.Equal(u64i(2540000)), "weighted avg matches 2,540,000 via expression")

	_, exists10 := e.getOrder("GAME_ZL", 10)
	require.False(t, exists10, "ID 10 fully matched and removed")
	o11, exists11 := e.getOrder("GAME_ZL", 11)
	require.True(t, exists11, "ID 11 partially filled remains")
	require.Equal(t, r11-f2Filled, o11.RemQty, "ID 11 remaining qty = 60")
	_, takerExists := e.getOrder("GAME_ZL", nextID)
	require.False(t, takerExists, "taker fully filled not in KV")

	requireCoinEq(t, e.escrowBal("uzl"), math.ZeroInt(), "escrow ZL = 0")
	requireCoinEq(t, e.escrowBal("ugame"), u64i(r11-f2Filled), "escrow ugame = remaining liability 60")
	e.checkInv()
}

// T-14: price priority before time priority
func TestT14_PricePriorityBeforeTime(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")
	b := userAddr("bob")
	c := userAddr("carol")

	pLow := uint64(24000)
	pHigh := uint64(25000)
	qty := uint64(2000)
	rEarly, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, pLow, qty)
	require.NoError(t, err)
	rLate, err := e.placeOrder(b, "GAME_ZL", types.Side_BUY, pHigh, qty)
	require.NoError(t, err)

	qtySell := uint64(1500)
	cU0 := e.bal(c, "uzl")
	_, err = e.placeOrder(c, "GAME_ZL", types.Side_SELL, 23000, qtySell)
	require.NoError(t, err)
	fee := u64i(types.DefaultParams().OrderPlaceFeeUzl)

	// Higher-priced later maker (ID=rLate) matched first at its own maker price 25000
	expectedCQuote := u64i(pHigh).Mul(u64i(qtySell))
	requireCoinEq(t, e.bal(c, "uzl"), cU0.Sub(fee).Add(expectedCQuote), "taker seller receives maker price 25000")

	oLate, okLate := e.getOrder("GAME_ZL", rLate.OrderId)
	require.True(t, okLate)
	require.Equal(t, qty-qtySell, oLate.RemQty)
	oEarly, okEarly := e.getOrder("GAME_ZL", rEarly.OrderId)
	require.True(t, okEarly)
	require.Equal(t, qty, oEarly.RemQty, "lower-priced earlier order untouched")

	ob := e.orderbook("GAME_ZL", 5)
	require.Len(t, ob.Bids, 2)
	require.Equal(t, pHigh, ob.Bids[0].Price)
	require.Equal(t, pLow, ob.Bids[1].Price)
	e.checkInv()
}

// T-15: time priority (FIFO) within same price
func TestT15_TimePriorityWithinSamePriceFIFO(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")
	b := userAddr("bob")
	c := userAddr("carol")

	price := uint64(25000)
	qtyEach := uint64(1500)
	rA, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, price, qtyEach)
	require.NoError(t, err)
	rB, err := e.placeOrder(b, "GAME_ZL", types.Side_BUY, price, qtyEach)
	require.NoError(t, err)
	require.Less(t, rA.OrderId, rB.OrderId, "A placed first so has smaller order ID")

	qtySell := uint64(2000)
	_, err = e.placeOrder(c, "GAME_ZL", types.Side_SELL, price, qtySell)
	require.NoError(t, err)

	fillFromA := minTest(qtySell, qtyEach)
	remAfterA := qtySell - fillFromA
	_, existsA := e.getOrder("GAME_ZL", rA.OrderId)
	require.False(t, existsA, "A's earlier order must be consumed first")
	oB, existsB := e.getOrder("GAME_ZL", rB.OrderId)
	require.True(t, existsB)
	require.Equal(t, qtyEach-remAfterA, oB.RemQty, "B's later order gets remainder of taker quantity")
	e.checkInv()
}

// T-16: partial fill rests with remainder at taker limit and refunds over-lock difference
func TestT16_PartialFillRestsWithRemainder(t *testing.T) {
	e := envWithGame(t)
	seller := userAddr("alice")
	buyer := userAddr("bob")

	makerPrice := uint64(24000)
	makerQty := uint64(1200)
	rMaker, err := e.placeOrder(seller, "GAME_ZL", types.Side_SELL, makerPrice, makerQty)
	require.NoError(t, err)

	buyerU0 := e.bal(buyer, "uzl")
	buyerG0 := e.bal(buyer, "ugame")
	takerPrice := uint64(25000)
	takerQty := uint64(2000)
	res, err := e.placeOrder(buyer, "GAME_ZL", types.Side_BUY, takerPrice, takerQty)
	require.NoError(t, err)

	fill := minTest(makerQty, takerQty)
	rem := takerQty - fill
	fee := u64i(types.DefaultParams().OrderPlaceFeeUzl)
	lockTotal := u64i(takerPrice).Mul(u64i(takerQty))
	actualQuote := u64i(makerPrice).Mul(u64i(fill))
	// SPEC §5.4 step 7: refund = price*totalBaseFilled - totalQuoteFilled (price improvement on filled part only;
	// remainder rem stays locked at taker limit price). Equivalently lockTotal - actualQuote - remainingLock.
	expectedRefund := u64i(takerPrice).Mul(u64i(fill)).Sub(actualQuote)
	remainingLock := u64i(takerPrice).Mul(u64i(rem))
	expectedBuyerUzl := buyerU0.Sub(fee).Sub(lockTotal).Add(expectedRefund)

	require.Equal(t, rem, res.RemainingQty)
	require.Equal(t, fill, res.TotalFilledQty)
	requireCoinEq(t, e.bal(buyer, "uzl"), expectedBuyerUzl, "buyer ZL = init - fee - lock + refund")
	requireCoinEq(t, e.bal(buyer, "ugame"), buyerG0.Add(u64i(fill)), "buyer received filled ugame")

	o, ok := e.getOrder("GAME_ZL", res.OrderId)
	require.True(t, ok)
	require.Equal(t, rem, o.RemQty)
	require.Equal(t, takerPrice, o.Price)
	_, makerExists := e.getOrder("GAME_ZL", rMaker.OrderId)
	require.False(t, makerExists, "maker fully filled")

	escAfter := e.escrowBal("uzl")
	requireCoinEq(t, escAfter, remainingLock, "escrow ZL equals remaining buy liability price*rem")
	// Cross-check refund and outflow conservation without hand-computed literals
	requireCoinEq(t, buyerU0.Sub(fee).Sub(e.bal(buyer, "uzl")), actualQuote.Add(escAfter), "taker net lock outflow = quote paid to seller + escrow balance")
	requireCoinEq(t, expectedRefund, lockTotal.Sub(actualQuote).Sub(escAfter), "refund = lock - quotePaid - escrowRemaining")
	e.checkInv()
}

// T-17: dust remainder below min_order_qty stays open legitimately
func TestT17_DustRemainderBelowMinQtyStaysOpen(t *testing.T) {
	e := envWithGame(t)
	m, _ := e.getMarket("GAME_ZL")
	seller := userAddr("alice")
	buyer := userAddr("bob")

	makerQty := uint64(1400) // >= min 1000
	makerPrice := uint64(25000)
	_, err := e.placeOrder(seller, "GAME_ZL", types.Side_SELL, makerPrice, makerQty)
	require.NoError(t, err)

	takerQty := uint64(1500) // >= min 1000
	res, err := e.placeOrder(buyer, "GAME_ZL", types.Side_BUY, makerPrice, takerQty)
	require.NoError(t, err)
	expectedRem := takerQty - minTest(makerQty, takerQty) // 100
	require.Equal(t, expectedRem, res.RemainingQty)
	require.Less(t, expectedRem, m.MinOrderQty)

	o, ok := e.getOrder("GAME_ZL", res.OrderId)
	require.True(t, ok, "dust remainder must stay on book, not be auto-canceled")
	require.Equal(t, expectedRem, o.RemQty)
	requireCoinEq(t, e.escrowBal("uzl"), u64i(makerPrice).Mul(u64i(expectedRem)), "escrow covers dust liability exactly")
	e.checkInv()
}

// T-18: self trade allowed and conserves principal
func TestT18_SelfTradeConservation(t *testing.T) {
	self := userAddr("selfer")
	u0 := uint64(1_000_000_000)
	g0 := uint64(10_000)
	e := newEnvCustom(t, map[string]sdk.Coins{
		self: sdk.NewCoins(sdk.NewCoin("uzl", u64i(u0)), sdk.NewCoin("ugame", u64i(g0))),
	}, nil, nil)
	mustSetOrderFee(t, e, types.DefaultParams().OrderPlaceFeeUzl)
	require.NoError(t, e.registerMarket(e.gov(), gameMarket()))

	pBuy := uint64(25000)
	qBuy := uint64(2000)
	rBuy, err := e.placeOrder(self, "GAME_ZL", types.Side_BUY, pBuy, qBuy)
	require.NoError(t, err)
	_, ok := e.getOrder("GAME_ZL", rBuy.OrderId)
	require.True(t, ok, "own buy order resting before self SELL crosses it")

	pSell := uint64(24000)
	qSell := uint64(1500)
	rSell, err := e.placeOrder(self, "GAME_ZL", types.Side_SELL, pSell, qSell)
	require.NoError(t, err)
	require.Equal(t, uint64(0), rSell.RemainingQty)

	fill := minTest(qBuy, qSell)
	remMaker := qBuy - fill
	fee := u64i(types.DefaultParams().OrderPlaceFeeUzl)
	expectedUzl := u64i(u0).Sub(fee.Add(fee)).Sub(u64i(pBuy).Mul(u64i(remMaker)))
	requireCoinEq(t, e.bal(self, "uzl"), expectedUzl, "self liquid ZL conserved modulo fees and remaining lock")
	requireCoinEq(t, e.bal(self, "ugame"), u64i(g0), "self ugame principal conserved")
	requireCoinEq(t, e.escrowBal("uzl"), u64i(pBuy).Mul(u64i(remMaker)), "escrow holds remaining buy lock")

	o, ok := e.getOrder("GAME_ZL", rBuy.OrderId)
	require.True(t, ok)
	require.Equal(t, remMaker, o.RemQty)
	oSellerStill := false
	_, oSellerStill = e.getOrder("GAME_ZL", rSell.OrderId)
	require.False(t, oSellerStill)
	e.checkInv()
}

// T-19: cancel buy order after partial fill refunds exact remaining lock
func TestT19_CancelBuyOrderRefundsExact(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")
	b := userAddr("bob")

	price := uint64(25000)
	qtyBuy := uint64(2000)
	aU0 := e.bal(a, "uzl")
	rA, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, price, qtyBuy)
	require.NoError(t, err)

	sellQty := uint64(1200)
	_, err = e.placeOrder(b, "GAME_ZL", types.Side_SELL, price, sellQty)
	require.NoError(t, err)
	fillAmt := minTest(qtyBuy, sellQty)
	remQty := qtyBuy - fillAmt

	uBeforeCancel := e.bal(a, "uzl")
	require.NoError(t, e.cancelOrder(a, "GAME_ZL", rA.OrderId))

	expectedRefund := u64i(price).Mul(u64i(remQty))
	requireCoinEq(t, e.bal(a, "uzl"), uBeforeCancel.Add(expectedRefund), "refund = price * RemQty exact")
	requireCoinEq(t, e.bal(a, "uzl"), aU0.Sub(u64i(types.DefaultParams().OrderPlaceFeeUzl)).Sub(u64i(price).Mul(u64i(fillAmt))), "net ZL after refund equals fee + filled quote")

	_, ok := e.getOrder("GAME_ZL", rA.OrderId)
	require.False(t, ok, "main key removed")
	require.Equal(t, uint64(0), e.marketSummary("GAME_ZL").ActiveOrderCount)
	requireCoinEq(t, e.escrowBal("uzl"), math.ZeroInt(), "escrow drained of buy liability")
	e.checkInv() // INV-3 verifies 0x04 loc key removed as well
}

// T-20: cancel sell order after partial fill refunds exact remaining base qty with zero place fee
func TestT20_CancelSellOrderRefundsExact(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")
	b := userAddr("bob")

	price := uint64(25000)
	qtySell := uint64(2000)
	rA, err := e.placeOrder(a, "GAME_ZL", types.Side_SELL, price, qtySell)
	require.NoError(t, err)

	takerBuyQty := uint64(1000)
	_, err = e.placeOrder(b, "GAME_ZL", types.Side_BUY, price, takerBuyQty)
	require.NoError(t, err)
	remBase := qtySell - minTest(takerBuyQty, qtySell)

	gBefore := e.bal(a, "ugame")
	uBefore := e.bal(a, "uzl")
	cntBefore := e.k.GetBlockOrderCount(e.ctx)

	require.NoError(t, e.cancelOrder(a, "GAME_ZL", rA.OrderId))
	requireCoinEq(t, e.bal(a, "ugame"), gBefore.Add(u64i(remBase)), "refunded remaining ugame exact")
	requireCoinEq(t, e.bal(a, "uzl"), uBefore, "cancel does not charge order_place_fee")
	require.Equal(t, cntBefore, e.k.GetBlockOrderCount(e.ctx), "cancel does not touch block counter")
	_, ok := e.getOrder("GAME_ZL", rA.OrderId)
	require.False(t, ok)
	e.checkInv()
}

// T-21: non-owner cancel rejected, order untouched
func TestT21_CancelByNonOwnerRejected(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")
	b := userAddr("bob")

	price := uint64(25000)
	qty := uint64(2000)
	rA, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, price, qty)
	require.NoError(t, err)
	oBefore, _ := e.getOrder("GAME_ZL", rA.OrderId)
	aU0 := e.bal(a, "uzl")
	esc0 := e.escrowBal("uzl")

	err = e.cancelOrder(b, "GAME_ZL", rA.OrderId)
	require.ErrorIs(t, err, types.ErrNotOrderOwner)
	oAfter, ok := e.getOrder("GAME_ZL", rA.OrderId)
	require.True(t, ok)
	require.Equal(t, oBefore, oAfter)
	requireCoinEq(t, e.bal(a, "uzl"), aU0, "A balance unchanged")
	requireCoinEq(t, e.escrowBal("uzl"), esc0, "escrow unchanged")
	e.checkInv()
}

// T-22: cancel already matched, unknown ID, or wrong market_id -> ErrOrderNotFound
func TestT22_CancelAlreadyMatchedOrUnknownRejected(t *testing.T) {
	e := envWithGame(t)
	require.NoError(t, e.registerMarket(e.gov(), mileMarket()))
	a := userAddr("alice")
	b := userAddr("bob")

	// 1. Fully matched order cannot be cancelled
	r1, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, 25000, 2000)
	require.NoError(t, err)
	_, err = e.placeOrder(b, "GAME_ZL", types.Side_SELL, 25000, 2000)
	require.NoError(t, err)
	_, stillThere := e.getOrder("GAME_ZL", r1.OrderId)
	require.False(t, stillThere)
	require.ErrorIs(t, e.cancelOrder(a, "GAME_ZL", r1.OrderId), types.ErrOrderNotFound)

	// 2. Unknown order ID
	require.ErrorIs(t, e.cancelOrder(a, "GAME_ZL", r1.OrderId+99999), types.ErrOrderNotFound)

	// 3. Cross-market wrong market_id
	rActive, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, 24000, 1500)
	require.NoError(t, err)
	oBefore, ok := e.getOrder("GAME_ZL", rActive.OrderId)
	require.True(t, ok)
	aU0 := e.bal(a, "uzl")
	esc0 := e.escrowBal("uzl")

	require.ErrorIs(t, e.cancelOrder(a, "MILE_ZL", rActive.OrderId), types.ErrOrderNotFound)
	oAfter, stillOk := e.getOrder("GAME_ZL", rActive.OrderId)
	require.True(t, stillOk, "original order must not be removed by cross-market cancel")
	require.Equal(t, oBefore, oAfter)
	requireCoinEq(t, e.bal(a, "uzl"), aU0, "A balance unchanged")
	requireCoinEq(t, e.escrowBal("uzl"), esc0, "escrow unchanged")
	e.checkInv()
}

// T-23: disabled market rejects new orders but allows cancel with full refund
func TestT23_DisabledMarketRejectsPlaceButAllowsCancel(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")

	price := uint64(25000)
	qty := uint64(2000)
	rA, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, price, qty)
	require.NoError(t, err)

	require.NoError(t, e.setMarketEnabled(e.gov(), "GAME_ZL", false))
	m, _ := e.getMarket("GAME_ZL")
	require.False(t, m.Enabled)

	_, err = e.placeOrder(a, "GAME_ZL", types.Side_BUY, 24000, 2000)
	require.ErrorIs(t, err, types.ErrMarketDisabled)

	uBefore := e.bal(a, "uzl")
	require.NoError(t, e.cancelOrder(a, "GAME_ZL", rA.OrderId))
	refund := u64i(price).Mul(u64i(qty))
	requireCoinEq(t, e.bal(a, "uzl"), uBefore.Add(refund), "cancel on disabled market refunds full remaining lock")
	_, ok := e.getOrder("GAME_ZL", rA.OrderId)
	require.False(t, ok)
	e.checkInv()
}

// T-24: UpdateParams by gov only, and new fee applies immediately
func TestT24_UpdateParamsByGovOnly(t *testing.T) {
	e := envWithGame(t)

	p0, err := e.qs.Params(e.ctx, &types.QueryParamsRequest{})
	require.NoError(t, err)
	p := *p0.Params
	p.OrderPlaceFeeUzl = 5000
	require.ErrorIs(t, e.updateParams(userAddr("alice"), p), types.ErrInvalidAuthority)
	pAfterNonGov, err := e.qs.Params(e.ctx, &types.QueryParamsRequest{})
	require.NoError(t, err)
	require.Equal(t, *p0.Params, *pAfterNonGov.Params, "params unchanged after non-gov failure")

	badZero := p
	badZero.MaxNewOrdersPerBlock = 0
	require.ErrorIs(t, e.updateParams(e.gov(), badZero), types.ErrInvalidParams)

	badUzl := p
	badUzl.AllowedBaseDenoms = append(append([]string{}, p.AllowedBaseDenoms...), "uzl")
	require.ErrorIs(t, e.updateParams(e.gov(), badUzl), types.ErrInvalidParams)

	badDup := p
	badDup.AllowedBaseDenoms = []string{"ugame", "ugame"}
	require.ErrorIs(t, e.updateParams(e.gov(), badDup), types.ErrInvalidParams)

	newFee := uint64(2500)
	p.OrderPlaceFeeUzl = newFee
	require.NoError(t, e.updateParams(e.gov(), p))

	a := userAddr("alice")
	u0 := e.bal(a, "uzl")
	price := uint64(25000)
	qty := uint64(2000)
	_, err = e.placeOrder(a, "GAME_ZL", types.Side_BUY, price, qty)
	require.NoError(t, err)
	expectedOutflow := u64i(newFee).Add(u64i(price).Mul(u64i(qty)))
	requireCoinEq(t, u0.Sub(e.bal(a, "uzl")), expectedOutflow, "new order_place_fee applied immediately")
	e.checkInv()
}

// T-25: per-block order limit, cancel does not count, BeginBlock resets counter
func TestT25_PerBlockOrderLimitAndCounterReset(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")

	p := types.DefaultParams()
	p.MaxNewOrdersPerBlock = 3
	require.NoError(t, e.updateParams(e.gov(), p))

	prices := []uint64{24000, 23000, 22000}
	ids := make([]uint64, 0, 3)
	for _, pr := range prices {
		r, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, pr, 1000)
		require.NoError(t, err)
		ids = append(ids, r.OrderId)
	}
	require.Equal(t, uint32(3), e.k.GetBlockOrderCount(e.ctx))

	uBefore4 := e.bal(a, "uzl")
	escBefore4 := e.escrowBal("uzl")
	_, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, 21000, 1000)
	require.ErrorIs(t, err, types.ErrOrderLimitExceeded)
	requireCoinEq(t, e.bal(a, "uzl"), uBefore4, "4th order rejected before funds movement")
	requireCoinEq(t, e.escrowBal("uzl"), escBefore4, "escrow unchanged after rejected 4th order")
	require.Equal(t, uint32(3), e.k.GetBlockOrderCount(e.ctx))

	// Cancel is not limited and does not increment counter
	require.NoError(t, e.cancelOrder(a, "GAME_ZL", ids[2]))
	require.Equal(t, uint32(3), e.k.GetBlockOrderCount(e.ctx), "cancel must not modify block order counter")

	// Next block BeginBlock resets counter -> new orders allowed again
	require.NoError(t, e.k.BeginBlock(e.ctx))
	require.Equal(t, uint32(0), e.k.GetBlockOrderCount(e.ctx))
	_, err = e.placeOrder(a, "GAME_ZL", types.Side_BUY, 21000, 1000)
	require.NoError(t, err)
	require.Equal(t, uint32(1), e.k.GetBlockOrderCount(e.ctx))
	e.checkInv()
}

// T-26: orderbook query depth limit, same-price aggregation, sort order
func TestT26_QueryOrderbookDepthAggregation(t *testing.T) {
	e := envWithGame(t)

	// Asks placed above all bids so no crossing occurs
	qAskA := uint64(1000)
	qAskB := uint64(1100)
	qAskC := uint64(1200)
	_, err := e.placeOrder(userAddr("alice"), "GAME_ZL", types.Side_SELL, 26000, qAskA)
	require.NoError(t, err)
	_, err = e.placeOrder(userAddr("bob"), "GAME_ZL", types.Side_SELL, 26000, qAskB)
	require.NoError(t, err)
	_, err = e.placeOrder(userAddr("carol"), "GAME_ZL", types.Side_SELL, 27000, qAskC)
	require.NoError(t, err)

	qBidLow1 := uint64(1000)
	qBidLow2 := uint64(1200)
	qBidLow3 := uint64(1300)
	_, err = e.placeOrder(userAddr("dave"), "GAME_ZL", types.Side_BUY, 24000, qBidLow1)
	require.NoError(t, err)
	_, err = e.placeOrder(userAddr("erin"), "GAME_ZL", types.Side_BUY, 24000, qBidLow2)
	require.NoError(t, err)
	_, err = e.placeOrder(userAddr("alice"), "GAME_ZL", types.Side_BUY, 24000, qBidLow3)
	require.NoError(t, err)
	qBidTop := uint64(1000)
	_, err = e.placeOrder(userAddr("bob"), "GAME_ZL", types.Side_BUY, 25000, qBidTop)
	require.NoError(t, err)
	qBidThird := uint64(1500)
	_, err = e.placeOrder(userAddr("carol"), "GAME_ZL", types.Side_BUY, 23000, qBidThird)
	require.NoError(t, err)

	ob2 := e.orderbook("GAME_ZL", 2)
	require.Len(t, ob2.Bids, 2, "bids truncated to depth=2")
	require.Len(t, ob2.Asks, 2, "asks truncated to depth=2")
	require.Equal(t, uint64(25000), ob2.Bids[0].Price)
	require.Equal(t, qBidTop, ob2.Bids[0].TotalQty)
	require.Equal(t, uint64(24000), ob2.Bids[1].Price)
	require.Equal(t, qBidLow1+qBidLow2+qBidLow3, ob2.Bids[1].TotalQty, "3 same-price orders aggregated")
	require.Equal(t, uint64(26000), ob2.Asks[0].Price)
	require.Equal(t, qAskA+qAskB, ob2.Asks[0].TotalQty)
	require.Equal(t, uint64(27000), ob2.Asks[1].Price)
	require.Equal(t, qAskC, ob2.Asks[1].TotalQty)

	obAll := e.orderbook("GAME_ZL", 10)
	require.Len(t, obAll.Bids, 3)
	require.Equal(t, uint64(23000), obAll.Bids[2].Price)
	require.Equal(t, qBidThird, obAll.Bids[2].TotalQty)
	e.checkInv()
}

// T-27: ExportGenesis -> fresh chain InitGenesis round trip preserves book and next_order_id
func TestT27_ExportImportGenesisRoundTrip(t *testing.T) {
	e1 := envWithGame(t)
	require.NoError(t, e1.registerMarket(e1.gov(), mileMarket()))

	// Active and cancelled/filled boundary states across 2 markets
	_, err := e1.placeOrder(userAddr("alice"), "GAME_ZL", types.Side_BUY, 25000, 2000)
	require.NoError(t, err)
	_, err = e1.placeOrder(userAddr("bob"), "GAME_ZL", types.Side_SELL, 24000, 1200) // partial fill of ID1
	require.NoError(t, err)
	_, err = e1.placeOrder(userAddr("carol"), "GAME_ZL", types.Side_SELL, 26000, 1500) // resting ask
	require.NoError(t, err)
	_, err = e1.placeOrder(userAddr("dave"), "MILE_ZL", types.Side_BUY, 30000, 2500) // resting buy on MILE_ZL
	require.NoError(t, err)
	rCancel, err := e1.placeOrder(userAddr("erin"), "MILE_ZL", types.Side_SELL, 31000, 1000)
	require.NoError(t, err)
	require.NoError(t, e1.cancelOrder(userAddr("erin"), "MILE_ZL", rCancel.OrderId)) // cancelled order must not export
	e1.checkInv()

	gs := e1.k.ExportGenesis(e1.ctx)
	require.NotNil(t, gs)
	require.Greater(t, len(gs.Orders), 0)
	require.Less(t, uint64(0), gs.NextOrderId)
	for i, o := range gs.Orders {
		require.NotEqual(t, rCancel.OrderId, o.OrderId, "cancelled order excluded from genesis")
		if i > 0 {
			require.Less(t, gs.Orders[i-1].OrderId, o.OrderId, "exported orders sorted ascending by order_id")
		}
	}

	escrowAddr := e1.k.EscrowAddress().String()
	var escCoins sdk.Coins
	for _, d := range []string{"uzl", "ugame", "umile"} {
		amt := e1.escrowBal(d)
		if amt.Sign() > 0 {
			escCoins = append(escCoins, sdk.NewCoin(d, amt))
		}
	}
	escCoins = sdk.NewCoins(escCoins...)

	e2 := newEnvCustom(t, nil, gs, []banktypes.Balance{{Address: escrowAddr, Coins: escCoins}})
	gs2 := e2.k.ExportGenesis(e2.ctx)
	require.Equal(t,
		string(e1.app.AppCodec().MustMarshalJSON(gs)),
		string(e2.app.AppCodec().MustMarshalJSON(gs2)),
		"imported state re-exports byte-identical genesis JSON",
	)
	require.Equal(t, gs.NextOrderId, gs2.NextOrderId)
	e2.checkInv()

	// New orders continue from next_order_id without collision
	maxExistingID := uint64(0)
	for _, o := range gs2.Orders {
		if o.OrderId > maxExistingID {
			maxExistingID = o.OrderId
		}
	}
	rNew, err := e2.placeOrder(userAddr("bob"), "GAME_ZL", types.Side_BUY, 20000, 1000)
	require.NoError(t, err)
	require.Equal(t, gs.NextOrderId, rNew.OrderId)
	require.Greater(t, rNew.OrderId, maxExistingID)
	e1.checkInv()
	e2.checkInv()
}

// T-28: ValidateGenesis rejects bad inputs; allows dust remainders below min_order_qty
func TestT28_ValidateGenesisRejectsBadInputs(t *testing.T) {
	e := newEnv(t)
	mkValid := func() *types.GenesisState {
		p := types.DefaultParams()
		m := gameMarket()
		return &types.GenesisState{
			Params:  &p,
			Markets: []*types.Market{&m},
			Orders: []*types.Order{
				{OrderId: 10, MarketId: m.MarketId, Owner: userAddr("alice"), Side: types.Side_BUY, Price: 25000, RemQty: 2000},
			},
			NextOrderId: 11,
		}
	}
	require.NoError(t, types.ValidateGenesis(mkValid()))

	// Positive boundary: partial-fill dust remain_qty (50 < min_order_qty 1000) is legal in genesis
	dust := mkValid()
	dust.Orders[0].RemQty = 50
	require.NoError(t, types.ValidateGenesis(dust), "genesis dust remainder below min_order_qty must be allowed")

	// Duplicate order_id
	dupID := mkValid()
	o2 := *dupID.Orders[0]
	o2.Price = 26000
	o2.MarketId = "GAME_ZL"
	dupID.Orders = append(dupID.Orders, &o2)
	dupID.NextOrderId = 20
	require.Error(t, types.ValidateGenesis(dupID))

	// rem_qty = 0
	zeroRem := mkValid()
	zeroRem.Orders[0].RemQty = 0
	require.Error(t, types.ValidateGenesis(zeroRem))

	// next_order_id <= max order_id
	badNext := mkValid()
	badNext.NextOrderId = badNext.Orders[0].OrderId
	require.Error(t, types.ValidateGenesis(badNext))
	badNextZero := mkValid()
	badNextZero.NextOrderId = 0
	require.Error(t, types.ValidateGenesis(badNextZero))

	// Market base_denom not in whitelist
	badBase := mkValid()
	badM := *badBase.Markets[0]
	badM.BaseDenom = "not_in_whitelist"
	badBase.Markets = []*types.Market{&badM}
	badBase.Orders = nil
	require.Error(t, types.ValidateGenesis(badBase))

	// Invalid params: whitelist contains uzl
	badParams := mkValid()
	pBad := *badParams.Params
	pBad.AllowedBaseDenoms = append(append([]string{}, pBad.AllowedBaseDenoms...), "uzl")
	badParams.Params = &pBad
	require.Error(t, types.ValidateGenesis(badParams))

	e.checkInv()
}

// T-29: InitGenesis fails when escrow balance cannot cover open orders
func TestT29_InitGenesisFailsWhenEscrowUnderfunded(t *testing.T) {
	e := newEnv(t)
	p := types.DefaultParams()
	m := gameMarket()
	gs := &types.GenesisState{
		Params:  &p,
		Markets: []*types.Market{&m},
		Orders: []*types.Order{
			{OrderId: 1, MarketId: m.MarketId, Owner: userAddr("alice"), Side: types.Side_SELL, Price: 25000, RemQty: 2000},
		},
		NextOrderId: 2,
	}
	require.NoError(t, types.ValidateGenesis(gs), "stateless validation alone cannot see bank balances")

	// Escrow has zero ugame balance in this env -> keeper InitGenesis must fail via CheckInvariants
	cacheCtx, _ := e.ctx.CacheContext()
	err := e.k.InitGenesis(cacheCtx, gs)
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrInvariantViolation)

	// AppModule InitGenesis also rejects by panicking so chain startup cannot proceed
	am := orderbookmodule.NewAppModule(e.k)
	raw, mErr := json.Marshal(gs)
	require.NoError(t, mErr)
	cacheCtx2, _ := e.ctx.CacheContext()
	require.Panics(t, func() {
		am.InitGenesis(cacheCtx2, e.app.AppCodec(), raw)
	})

	e.checkInv()
}

// T-30: external direct transfer to M_escrow creates surplus, never breaks solvency
func TestT30_DirectTransferToEscrowDoesNotBreakSolvency(t *testing.T) {
	e := envWithGame(t)
	a := userAddr("alice")
	b := userAddr("bob")
	c := userAddr("carol")

	price := uint64(25000)
	qtyBuy := uint64(2000)
	rA, err := e.placeOrder(a, "GAME_ZL", types.Side_BUY, price, qtyBuy)
	require.NoError(t, err)
	liab0 := u64i(price).Mul(u64i(qtyBuy))
	requireCoinEq(t, e.escrowBal("uzl"), liab0, "escrow equals buy liability before direct transfer")

	// External direct MsgSend-equivalent transfer to M_escrow (must not be blocked)
	surplusAmt := uint64(500000)
	escrowAddr := e.k.EscrowAddress()
	require.NoError(t, e.execTx(func(ctx sdk.Context) error {
		return e.app.BankKeeper.SendCoins(ctx, mustAcc(b), escrowAddr, sdk.NewCoins(sdk.NewCoin("uzl", u64i(surplusAmt))))
	}))

	e.checkInv() // INV-1 uses >=, so surplus does not violate invariant
	requireCoinEq(t, e.escrowBal("uzl"), liab0.Add(u64i(surplusAmt)), "escrow = liability + surplus")

	// Trade against part of buy order, then cancel the rest: payouts exact and surplus untouched
	sellPart := uint64(1000)
	_, err = e.placeOrder(c, "GAME_ZL", types.Side_SELL, price, sellPart)
	require.NoError(t, err)
	remBuy := qtyBuy - minTest(sellPart, qtyBuy)
	oRem, okRem := e.getOrder("GAME_ZL", rA.OrderId)
	require.True(t, okRem)
	require.Equal(t, remBuy, oRem.RemQty)
	require.NoError(t, e.cancelOrder(a, "GAME_ZL", rA.OrderId))

	requireCoinEq(t, e.escrowBal("uzl"), u64i(surplusAmt), "after full settlement + cancel only untouched surplus remains in escrow")
	e.checkInv()
}

func minTest(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}
