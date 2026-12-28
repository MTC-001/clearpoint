package types

import (
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func RegisterInterfaces(reg codectypes.InterfaceRegistry) {
	reg.RegisterImplementations((*sdk.Msg)(nil),
		&MsgRegisterMarket{},
		&MsgSetMarketEnabled{},
		&MsgUpdateParams{},
		&MsgPlaceOrder{},
		&MsgCancelOrder{},
	)
}

func RegisterLegacyAminoCodec(cdc *codec.LegacyAmino) {}
