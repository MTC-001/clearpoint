package keeper_test

import (
	"crypto/sha256"
	"encoding/json"
	"sort"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"
	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/stretchr/testify/require"

	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	capp "github.com/MTC-001/clearpoint/app"
	"github.com/MTC-001/clearpoint/x/orderbook/keeper"
	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

type testAppOpts map[string]interface{}

func (m testAppOpts) Get(k string) interface{} { return m[k] }

func init() {
	cfg := sdk.GetConfig()
	cfg.SetBech32PrefixForAccount("clear", "clearpub")
	cfg.SetBech32PrefixForValidator("clearval", "clearvalpub")
	cfg.SetBech32PrefixForConsensusNode("clearvalcons", "clearvalconspub")
	sdk.DefaultBondDenom = "uzl"
}

func userAddr(name string) string {
	h := sha256.Sum256([]byte("clearpoint-orderbook-test:" + name))
	return sdk.AccAddress(h[:20]).String()
}

var defaultUserNames = []string{"alice", "bob", "carol", "dave", "erin"}

func defaultFunds() map[string]sdk.Coins {
	out := make(map[string]sdk.Coins, len(defaultUserNames))
	for _, name := range defaultUserNames {
		out[name] = sdk.NewCoins(
			sdk.NewCoin("uzl", math.NewInt(2_000_000_000_000)),
			sdk.NewCoin("ugame", math.NewInt(100_000_000)),
			sdk.NewCoin("umile", math.NewInt(100_000_000)),
			sdk.NewCoin("umall", math.NewInt(100_000_000)),
		)
	}
	return out
}

type testEnv struct {
	t   *testing.T
	app *capp.ClearPointApp
	k   *keeper.Keeper
	ms  types.MsgServer
	qs  types.QueryServer
	ctx sdk.Context
}

func newEnv(t *testing.T) *testEnv {
	return newEnvCustom(t, nil, nil, nil)
}

func newEnvCustom(t *testing.T, overrides map[string]sdk.Coins, obGenesis *types.GenesisState, extraBalances []banktypes.Balance) *testEnv {
	t.Helper()
	sdk.DefaultBondDenom = "uzl"
	app := capp.NewClearPointApp(log.NewNopLogger(), dbm.NewMemDB(), true, testAppOpts{})

	privVal := mock.NewPV()
	pubKey, err := privVal.GetPubKey()
	require.NoError(t, err)
	valSet := cmttypes.NewValidatorSet([]*cmttypes.Validator{cmttypes.NewValidator(pubKey, 1)})

	// Dedicated validator self-bond funding account so user balances stay exact and untouched.
	valFundAddr := userAddr("validator-funder")
	accMap := map[string]authtypes.GenesisAccount{}
	funds := defaultFunds()
	for k, v := range overrides {
		funds[k] = v
	}
	balByAddr := map[string]sdk.Coins{}
	balOrder := []string{}
	addBal := func(addr string, c sdk.Coins) {
		if _, exists := balByAddr[addr]; !exists {
			balOrder = append(balOrder, addr)
		}
		if prev, ok := balByAddr[addr]; ok {
			balByAddr[addr] = prev.Add(c...)
		} else {
			balByAddr[addr] = c
		}
	}

	genAccs := make([]authtypes.GenesisAccount, 0, len(funds)+2)
	addAccount := func(addrStr string, c sdk.Coins, acctNum uint64) {
		addr, err := sdk.AccAddressFromBech32(addrStr)
		require.NoError(t, err)
		if _, ok := accMap[addrStr]; !ok {
			accMap[addrStr] = authtypes.NewBaseAccount(addr, nil, acctNum, 0)
		}
		addBal(addrStr, c)
	}
	accNum := uint64(1)
	addAccount(valFundAddr, sdk.NewCoins(sdk.NewCoin("uzl", math.NewInt(1_000_000_000_000))), accNum)
	accNum++
	for name, c := range funds {
		addr := userAddr(name)
		// Only map known default users through userAddr(name); custom overrides may already be bech32 addresses.
		if _, err := sdk.AccAddressFromBech32(name); err == nil {
			addr = name
		}
		addAccount(addr, c, accNum)
		accNum++
	}
	for _, eb := range extraBalances {
		addBal(eb.Address, eb.Coins)
	}
	moduleAddrs := make(map[string]bool)
	for modName := range capp.GetMaccPerms() {
		moduleAddrs[authtypes.NewModuleAddress(modName).String()] = true
	}
	extraAddrs := make([]string, 0)
	for addrStr := range accMap {
		if addrStr != valFundAddr {
			extraAddrs = append(extraAddrs, addrStr)
		}
	}
	sort.Strings(extraAddrs)
	sort.Strings(balOrder)
	for _, addrStr := range balOrder {
		if _, ok := accMap[addrStr]; !ok && !moduleAddrs[addrStr] {
			addr, err := sdk.AccAddressFromBech32(addrStr)
			require.NoError(t, err)
			accMap[addrStr] = authtypes.NewBaseAccount(addr, nil, accNum, 0)
			accNum++
			if addrStr != valFundAddr {
				extraAddrs = append(extraAddrs, addrStr)
			}
		}
	}
	sort.Strings(extraAddrs)
	genAccs = append(genAccs, accMap[valFundAddr])
	seenInGen := map[string]bool{valFundAddr: true}
	for _, addrStr := range extraAddrs {
		if !seenInGen[addrStr] {
			genAccs = append(genAccs, accMap[addrStr])
			seenInGen[addrStr] = true
		}
	}

	balances := make([]banktypes.Balance, 0, len(balOrder))
	for _, a := range balOrder {
		balances = append(balances, banktypes.Balance{Address: a, Coins: balByAddr[a]})
	}

	genesisState := app.DefaultGenesis()
	if obGenesis == nil {
		obGenesis = types.DefaultGenesisState()
	}
	genesisState[types.ModuleName] = app.AppCodec().MustMarshalJSON(obGenesis)

	genesisState, err = simtestutil.GenesisStateWithValSet(app.AppCodec(), genesisState, valSet, genAccs, balances...)
	require.NoError(t, err)
	// Ensure staking bond_denom is uzl regardless of DefaultParams ordering
	var stakingGen map[string]interface{}
	require.NoError(t, json.Unmarshal(genesisState["staking"], &stakingGen))
	stakingGen["params"].(map[string]interface{})["bond_denom"] = "uzl"
	genesisState["staking"], err = json.Marshal(stakingGen)
	require.NoError(t, err)

	stateBytes, err := cmtjson.MarshalIndent(genesisState, "", " ")
	require.NoError(t, err)
	_, err = app.InitChain(&abci.RequestInitChain{
		Validators:      []abci.ValidatorUpdate{},
		ConsensusParams: simtestutil.DefaultConsensusParams,
		AppStateBytes:   stateBytes,
	})
	require.NoError(t, err)

	_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height:             app.LastBlockHeight() + 1,
		Hash:               app.LastCommitID().Hash,
		NextValidatorsHash: valSet.Hash(),
	})
	require.NoError(t, err)

	ctx := app.NewContextLegacy(false, cmtproto.Header{
		Height: app.LastBlockHeight() + 1,
		Time:   time.Unix(1_700_000_000, 0).UTC(),
	})
	return &testEnv{
		t:   t,
		app: app,
		k:   app.OrderBookKeeper,
		ms:  keeper.NewMsgServerImpl(app.OrderBookKeeper),
		qs:  keeper.NewQueryServerImpl(app.OrderBookKeeper),
		ctx: ctx,
	}
}

func mustAcc(addr string) sdk.AccAddress {
	a, err := sdk.AccAddressFromBech32(addr)
	if err != nil {
		panic(err)
	}
	return a
}

func (e *testEnv) gov() string { return e.k.Authority() }

func (e *testEnv) bal(addr, denom string) math.Int {
	return e.app.BankKeeper.GetBalance(e.ctx, mustAcc(addr), denom).Amount
}

func (e *testEnv) supply(denom string) math.Int {
	return e.app.BankKeeper.GetSupply(e.ctx, denom).Amount
}

func (e *testEnv) escrowBal(denom string) math.Int {
	return e.bal(e.k.EscrowAddress().String(), denom)
}

func (e *testEnv) communityPoolStr() string {
	fp, err := e.app.DistrKeeper.FeePool.Get(e.ctx)
	require.NoError(e.t, err)
	return fp.CommunityPool.String()
}

func (e *testEnv) execTx(fn func(ctx sdk.Context) error) error {
	cacheCtx, write := e.ctx.CacheContext()
	if err := fn(cacheCtx); err != nil {
		return err // discard cacheCtx: all writes (incl. fees) roll back atomically
	}
	write()
	return nil
}

func (e *testEnv) registerMarket(auth string, m types.Market) error {
	return e.execTx(func(ctx sdk.Context) error {
		_, err := e.ms.RegisterMarket(ctx, &types.MsgRegisterMarket{Authority: auth, Market: &m})
		return err
	})
}

func (e *testEnv) setMarketEnabled(auth, marketID string, enabled bool) error {
	return e.execTx(func(ctx sdk.Context) error {
		_, err := e.ms.SetMarketEnabled(ctx, &types.MsgSetMarketEnabled{Authority: auth, MarketId: marketID, Enabled: enabled})
		return err
	})
}

func (e *testEnv) updateParams(auth string, p types.Params) error {
	return e.execTx(func(ctx sdk.Context) error {
		_, err := e.ms.UpdateParams(ctx, &types.MsgUpdateParams{Authority: auth, Params: &p})
		return err
	})
}

func (e *testEnv) placeOrder(creator, marketID string, side types.Side, price, qty uint64) (*types.MsgPlaceOrderResponse, error) {
	var res *types.MsgPlaceOrderResponse
	err := e.execTx(func(ctx sdk.Context) error {
		r, err := e.ms.PlaceOrder(ctx, &types.MsgPlaceOrder{
			Creator: creator, MarketId: marketID, Side: side, Price: price, Qty: qty,
		})
		if err != nil {
			return err
		}
		res = r
		return nil
	})
	return res, err
}

func (e *testEnv) cancelOrder(creator, marketID string, orderID uint64) error {
	return e.execTx(func(ctx sdk.Context) error {
		_, err := e.ms.CancelOrder(ctx, &types.MsgCancelOrder{Creator: creator, MarketId: marketID, OrderId: orderID})
		return err
	})
}

func (e *testEnv) getMarket(marketID string) (types.Market, bool) {
	res, err := e.qs.Market(e.ctx, &types.QueryMarketRequest{MarketId: marketID})
	if err != nil || res.Market == nil {
		return types.Market{}, false
	}
	return *res.Market, true
}

func (e *testEnv) getOrder(marketID string, orderID uint64) (types.Order, bool) {
	res, err := e.qs.Order(e.ctx, &types.QueryOrderRequest{MarketId: marketID, OrderId: orderID})
	if err != nil || res.Order == nil {
		return types.Order{}, false
	}
	return *res.Order, true
}

func (e *testEnv) orderbook(marketID string, depth uint32) *types.QueryOrderbookResponse {
	res, err := e.qs.Orderbook(e.ctx, &types.QueryOrderbookRequest{MarketId: marketID, Depth: depth})
	require.NoError(e.t, err)
	return res
}

func (e *testEnv) marketSummary(marketID string) *types.QueryMarketSummaryResponse {
	res, err := e.qs.MarketSummary(e.ctx, &types.QueryMarketSummaryRequest{MarketId: marketID})
	require.NoError(e.t, err)
	return res
}

func (e *testEnv) ordersByOwner(owner, marketID string) []*types.Order {
	res, err := e.qs.OrdersByOwner(e.ctx, &types.QueryOrdersByOwnerRequest{Owner: owner, MarketId: marketID})
	require.NoError(e.t, err)
	return res.Orders
}

func (e *testEnv) checkInv() {
	require.NoError(e.t, e.k.CheckInvariants(e.ctx))
}

func u64i(v uint64) math.Int { return math.NewIntFromUint64(v) }

func requireCoinEq(t *testing.T, actual math.Int, expected math.Int, label string) {
	t.Helper()
	require.Truef(t, actual.Equal(expected), "%s: got %s, expected %s", label, actual.String(), expected.String())
}
