package types

import (
	"fmt"
	"regexp"
)

var marketIDRegex = regexp.MustCompile(`^[A-Z0-9_]{2,32}$`)

func DefaultGenesisState() *GenesisState {
	p := DefaultParams()
	return &GenesisState{
		Params:      &p,
		Markets:     nil,
		Orders:      nil,
		NextOrderId: 1,
	}
}

// ValidateGenesis is the pure stateless genesis check (SPEC §9.2). It never reads bank balances.
func ValidateGenesis(data *GenesisState) error {
	if data == nil {
		return fmt.Errorf("genesis state is nil")
	}
	if data.Params == nil {
		return fmt.Errorf("params is nil")
	}
	if err := ValidateBasicParams(*data.Params); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}

	allowed := make(map[string]bool, len(data.Params.AllowedBaseDenoms))
	for _, d := range data.Params.AllowedBaseDenoms {
		allowed[d] = true
	}

	seenMarketIDs := make(map[string]bool)
	seenBaseDenoms := make(map[string]bool)
	marketsByID := make(map[string]Market, len(data.Markets))
	for _, mp := range data.Markets {
		if mp == nil {
			return fmt.Errorf("nil market in markets list")
		}
		m := *mp
		if !marketIDRegex.MatchString(m.MarketId) {
			return fmt.Errorf("invalid market_id %q", m.MarketId)
		}
		if seenMarketIDs[m.MarketId] {
			return fmt.Errorf("duplicate market_id %s", m.MarketId)
		}
		seenMarketIDs[m.MarketId] = true
		if m.BaseDenom == "" || m.BaseDenom == "uzl" || !allowed[m.BaseDenom] {
			return fmt.Errorf("market %s base_denom %q not allowed", m.MarketId, m.BaseDenom)
		}
		if seenBaseDenoms[m.BaseDenom] {
			return fmt.Errorf("duplicate base_denom %s", m.BaseDenom)
		}
		seenBaseDenoms[m.BaseDenom] = true
		if m.QuoteDenom != "uzl" {
			return fmt.Errorf("market %s quote_denom must be uzl", m.MarketId)
		}
		if m.TickSize == 0 || m.MinOrderQty == 0 || m.MinOrderQty > m.MaxOrderQty {
			return fmt.Errorf("market %s invalid tick or quantity bounds", m.MarketId)
		}
		marketsByID[m.MarketId] = m
	}

	seenOrderIDs := make(map[uint64]bool, len(data.Orders))
	var maxOrderID uint64
	for _, op := range data.Orders {
		if op == nil {
			return fmt.Errorf("nil order in orders list")
		}
		o := *op
		if o.OrderId == 0 {
			return fmt.Errorf("order_id must be > 0")
		}
		if seenOrderIDs[o.OrderId] {
			return fmt.Errorf("duplicate order_id %d", o.OrderId)
		}
		seenOrderIDs[o.OrderId] = true
		if o.OrderId > maxOrderID {
			maxOrderID = o.OrderId
		}
		m, ok := marketsByID[o.MarketId]
		if !ok {
			return fmt.Errorf("order %d references unknown market %s", o.OrderId, o.MarketId)
		}
		if o.Side != Side_BUY && o.Side != Side_SELL {
			return fmt.Errorf("order %d invalid side", o.OrderId)
		}
		if o.Price == 0 || o.Price%m.TickSize != 0 {
			return fmt.Errorf("order %d price %d invalid for tick %d", o.OrderId, o.Price, m.TickSize)
		}
		// Partial-fill remainders below min_order_qty are valid in genesis (SPEC §9.2).
		if o.RemQty == 0 {
			return fmt.Errorf("order %d rem_qty must be > 0", o.OrderId)
		}
		if o.Owner == "" {
			return fmt.Errorf("order %d owner is empty", o.OrderId)
		}
	}

	if data.NextOrderId == 0 || data.NextOrderId <= maxOrderID {
		return fmt.Errorf("next_order_id %d must be > 0 and > max order_id %d", data.NextOrderId, maxOrderID)
	}
	return nil
}

func (g GenesisState) Validate() error { return ValidateGenesis(&g) }
