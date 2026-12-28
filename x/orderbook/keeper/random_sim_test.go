package keeper_test

import (
	"errors"
	"fmt"
	"math/rand"
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

type trackedOrder struct {
	owner    string
	marketID string
	orderID  uint64
}

// TestOrderbookRandomSimulation runs 5 seeds x 200 blocks x 20..80 mixed messages per block
// (SPEC §11.2 weighted distribution) and checks invariants, I-SUPPLY and exact escrow solvency
// after every block.
func TestOrderbookRandomSimulation(t *testing.T) {
	const (
		numSeeds    = 5
		numBlocks   = 200
		minMsgs     = 20
		maxMsgs     = 80
	)
	denoms := types.DefaultAllowedBaseDenoms()
	supplyDenoms := append([]string{"uzl"}, denoms...)

	for seedIdx := 0; seedIdx < numSeeds; seedIdx++ {
		seed := int64(1001 + seedIdx*7919)
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			r := rand.New(rand.NewSource(seed))

			// 20 test users with varied ZL and point balances to trigger both success and insufficient-funds paths
			const numUsers = 20
			users := make([]string, numUsers)
			overrides := make(map[string]sdk.Coins, numUsers)
			for u := 0; u < numUsers; u++ {
				addr := userAddr(fmt.Sprintf("sim-user-%d-%d", seedIdx, u))
				users[u] = addr
				uzlAmt := int64(1_000_000 + r.Intn(200_000_000))
				gameAmt := int64(r.Intn(200_000))
				mileAmt := int64(r.Intn(150_000))
				mallAmt := int64(r.Intn(150_000))
				overrides[addr] = sdk.NewCoins(
					sdk.NewCoin("uzl", math.NewInt(uzlAmt)),
					sdk.NewCoin("ugame", math.NewInt(gameAmt)),
					sdk.NewCoin("umile", math.NewInt(mileAmt)),
					sdk.NewCoin("umall", math.NewInt(mallAmt)),
				)
			}

			p := types.DefaultParams()
			markets := []types.Market{
				{MarketId: "GAME_ZL", BaseDenom: "ugame", QuoteDenom: "uzl", TickSize: 100, MinOrderQty: 1000, MaxOrderQty: 10000000, Enabled: true},
				{MarketId: "MILE_ZL", BaseDenom: "umile", QuoteDenom: "uzl", TickSize: 100, MinOrderQty: 1000, MaxOrderQty: 10000000, Enabled: true},
				{MarketId: "MALL_ZL", BaseDenom: "umall", QuoteDenom: "uzl", TickSize: 100, MinOrderQty: 1000, MaxOrderQty: 10000000, Enabled: true},
			}
			gs := &types.GenesisState{
				Params:      &p,
				Markets:     []*types.Market{&markets[0], &markets[1], &markets[2]},
				Orders:      nil,
				NextOrderId: 1,
			}
			e := newEnvCustom(t, overrides, gs, nil)
			e.checkInv()

			initialSupply := make(map[string]math.Int, len(supplyDenoms))
			for _, d := range supplyDenoms {
				initialSupply[d] = e.supply(d)
			}

			tracker := make([]trackedOrder, 0, 1024)
			prevMarketIdx := 0
			lastNextID := e.k.GetNextOrderID(e.ctx)
			startBlockHeight := e.ctx.BlockHeight()

			removeTrackedAt := func(idx int) {
				tracker = append(tracker[:idx], tracker[idx+1:]...)
			}
			removeByOrderID := func(orderID uint64) {
				for i := 0; i < len(tracker); i++ {
					if tracker[i].orderID == orderID {
						removeTrackedAt(i)
						return
					}
				}
			}
			findTrackedIdx := func(orderID uint64) int {
				for i, tr := range tracker {
					if tr.orderID == orderID {
						return i
					}
				}
				return -1
			}

			placeValid := func(m types.Market) {
				creator := users[r.Intn(numUsers)]
				side := types.Side_BUY
				if r.Intn(2) == 0 {
					side = types.Side_SELL
				}
				// Tight band around 10,000 (100 uzl ticks) so orders frequently cross and partially fill
				price := uint64(10000 + r.Intn(5)*100)
				qtySpan := m.MinOrderQty * 4
				qty := m.MinOrderQty + uint64(r.Intn(int(qtySpan)))
				if r.Intn(4) == 0 {
					qty = uint64(1000 + r.Intn(50000)) // occasional larger quantities
				}
				res, err := e.placeOrder(creator, m.MarketId, side, price, qty)
				if err == nil {
					if res.RemainingQty > 0 {
						tracker = append(tracker, trackedOrder{owner: creator, marketID: m.MarketId, orderID: res.OrderId})
					}
				} else {
					// Must only be expected domain errors (insufficient funds/fee/disabled)
					require.True(t,
						errors.Is(err, types.ErrInsufficientFunds) ||
							errors.Is(err, types.ErrInsufficientFeeBalance) ||
							errors.Is(err, types.ErrMarketDisabled) ||
							errors.Is(err, types.ErrOrderLimitExceeded),
						"unexpected placeOrder error: %v", err,
					)
				}
			}

			for b := 0; b < numBlocks; b++ {
				require.NoError(t, e.k.BeginBlock(e.ctx))
				require.Equal(t, uint32(0), e.k.GetBlockOrderCount(e.ctx))
				bHeight := startBlockHeight + int64(b) + 1
				e.ctx = e.ctx.WithBlockHeight(bHeight)

				msgCount := minMsgs + r.Intn(maxMsgs-minMsgs+1)
				for mIdx := 0; mIdx < msgCount; mIdx++ {
					w := r.Intn(100)
					switch {
					case w < 45: // 45% legal limit buy/sell
						mi := r.Intn(len(markets))
						prevMarketIdx = mi
						placeValid(markets[mi])

					case w < 55: // 10% invalid parameter orders -> must fail cleanly
						creator := users[r.Intn(numUsers)]
						m := markets[r.Intn(len(markets))]
						// SPEC §5.4 checks market.Enabled before param validity; ensure enabled precondition first
						require.NoError(t, e.setMarketEnabled(e.gov(), m.MarketId, true))
						switch r.Intn(5) {
						case 0:
							_, err := e.placeOrder(creator, m.MarketId, types.Side_BUY, 0, m.MinOrderQty)
							require.ErrorIs(t, err, types.ErrPriceTickMismatch)
						case 1:
							_, err := e.placeOrder(creator, m.MarketId, types.Side_SELL, 10050, m.MinOrderQty)
							require.ErrorIs(t, err, types.ErrPriceTickMismatch)
						case 2:
							_, err := e.placeOrder(creator, m.MarketId, types.Side_BUY, 10000, m.MinOrderQty-1)
							require.ErrorIs(t, err, types.ErrOrderQtyOutOfRange)
						case 3:
							_, err := e.placeOrder(creator, m.MarketId, types.Side_BUY, 10000, m.MaxOrderQty+1)
							require.ErrorIs(t, err, types.ErrOrderQtyOutOfRange)
						case 4:
							_, err := e.placeOrder(creator, m.MarketId, types.Side_SIDE_UNSPECIFIED, 10000, m.MinOrderQty)
							require.ErrorIs(t, err, types.ErrInvalidSide)
						}

					case w < 85: // 30% cancel orders (mostly own, some already matched / unknown)
						var owner, mid string
						var oid uint64
						var idxInTracker = -1
						if len(tracker) > 0 && r.Intn(10) < 7 {
							idxInTracker = r.Intn(len(tracker))
							tr := tracker[idxInTracker]
							owner, mid, oid = tr.owner, tr.marketID, tr.orderID
						} else {
							owner = users[r.Intn(numUsers)]
							mid = markets[r.Intn(len(markets))].MarketId
							oid = uint64(1 + r.Intn(int(e.k.GetNextOrderID(e.ctx)+10)))
							idxInTracker = findTrackedIdx(oid)
						}
						err := e.cancelOrder(owner, mid, oid)
						if err == nil {
							if idxInTracker >= 0 {
								removeTrackedAt(idxInTracker)
							} else {
								removeByOrderID(oid)
							}
						} else if errors.Is(err, types.ErrOrderNotFound) {
							if idxInTracker >= 0 {
								removeTrackedAt(idxInTracker)
							} else {
								removeByOrderID(oid)
							}
						} else {
							require.ErrorIs(t, err, types.ErrNotOrderOwner, "unexpected cancel error")
						}

					case w < 95: // 10% cross-market mixed trading
						mi := (prevMarketIdx + 1 + r.Intn(2)) % len(markets)
						prevMarketIdx = mi
						placeValid(markets[mi])

					default: // 5% governance: toggle market enabled or change order_place_fee_uzl
						if r.Intn(2) == 0 {
							m := markets[r.Intn(len(markets))]
							cur, ok := e.getMarket(m.MarketId)
							require.True(t, ok)
							require.NoError(t, e.setMarketEnabled(e.gov(), m.MarketId, !cur.Enabled))
						} else {
							feeChoices := []uint64{0, 500, 1000, 2500, 10000}
							curParams, err := e.qs.Params(e.ctx, &types.QueryParamsRequest{})
							require.NoError(t, err)
							np := *curParams.Params
							np.OrderPlaceFeeUzl = feeChoices[r.Intn(len(feeChoices))]
							require.NoError(t, e.updateParams(e.gov(), np))
						}
					}
				}

				// Mandatory per-block checks (SPEC §11.2)
				require.NoErrorf(t, e.k.CheckInvariants(e.ctx), "CheckInvariants failed at seed=%d block=%d", seed, b)
				for _, d := range supplyDenoms {
					require.Truef(t, e.supply(d).Equal(initialSupply[d]), "TotalSupply(%s) changed: got %s expected %s", d, e.supply(d), initialSupply[d])
				}

				// Strict escrow identity when no external accidental transfers exist: balance == liability
				eg := e.k.ExportGenesis(e.ctx)
				lUzl := math.ZeroInt()
				lBase := make(map[string]math.Int)
				for _, op := range eg.Orders {
					o := *op
					if o.Side == types.Side_BUY {
						lUzl = lUzl.Add(math.NewIntFromUint64(o.Price).Mul(math.NewIntFromUint64(o.RemQty)))
					} else {
						bd := ""
						for _, m := range markets {
							if m.MarketId == o.MarketId {
								bd = m.BaseDenom
							}
						}
						require.NotEmpty(t, bd, "order references unknown market")
						prev, exists := lBase[bd]
						if exists {
							lBase[bd] = prev.Add(math.NewIntFromUint64(o.RemQty))
						} else {
							lBase[bd] = math.NewIntFromUint64(o.RemQty)
						}
					}
				}
				require.Truef(t, e.escrowBal("uzl").Equal(lUzl), "seed %d block %d: escrow uzl %s != buy liability %s", seed, b, e.escrowBal("uzl"), lUzl)
				// Iterate lBase via sorted base denom list (test-only deterministic order)
				baseDenomSet := make(map[string]bool)
				for _, m := range markets {
					baseDenomSet[m.BaseDenom] = true
				}
				for _, m := range markets {
					if baseDenomSet[m.BaseDenom] {
						baseDenomSet[m.BaseDenom] = false
						liab, ok := lBase[m.BaseDenom]
						if !ok {
							liab = math.ZeroInt()
						}
						require.Truef(t, e.escrowBal(m.BaseDenom).Equal(liab), "seed %d block %d: escrow %s %s != sell liability %s", seed, b, m.BaseDenom, e.escrowBal(m.BaseDenom), liab)
					}
				}
				require.GreaterOrEqual(t, e.k.GetNextOrderID(e.ctx), lastNextID, "next_order_id must never go backwards")
				lastNextID = e.k.GetNextOrderID(e.ctx)
			}
		})
	}
}
