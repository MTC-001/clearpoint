package types

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func validateAccAddress(addr string) error {
	if _, err := sdk.AccAddressFromBech32(addr); err != nil {
		return ErrInvalidAddress.Wrap(err.Error())
	}
	return nil
}

func (m MsgRegisterMarket) ValidateBasic() error {
	if err := validateAccAddress(m.Authority); err != nil {
		return err
	}
	if m.Market == nil {
		return ErrInvalidMarketId.Wrap("market is nil")
	}
	return nil
}

func (m MsgSetMarketEnabled) ValidateBasic() error {
	if err := validateAccAddress(m.Authority); err != nil {
		return err
	}
	if m.MarketId == "" {
		return ErrInvalidMarketId.Wrap("market_id is empty")
	}
	return nil
}

func (m MsgUpdateParams) ValidateBasic() error {
	if err := validateAccAddress(m.Authority); err != nil {
		return err
	}
	if m.Params == nil {
		return ErrInvalidParams.Wrap("params is nil")
	}
	return ValidateBasicParams(*m.Params)
}

func (m MsgPlaceOrder) ValidateBasic() error {
	if err := validateAccAddress(m.Creator); err != nil {
		return err
	}
	if m.MarketId == "" {
		return ErrInvalidMarketId.Wrap("market_id is empty")
	}
	return nil
}

func (m MsgCancelOrder) ValidateBasic() error {
	if err := validateAccAddress(m.Creator); err != nil {
		return err
	}
	if m.MarketId == "" {
		return ErrInvalidMarketId.Wrap("market_id is empty")
	}
	return nil
}
