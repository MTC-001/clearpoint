package cli

import (
	"fmt"
	"strings"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/spf13/cobra"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

func GetTxCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "orderbook",
		Short: "Orderbook transactions",
	}
	cmd.AddCommand(
		NewPlaceOrderCmd(),
		NewCancelOrderCmd(),
		NewRegisterMarketCmd(),
		NewSetMarketEnabledCmd(),
	)
	return cmd
}

func NewPlaceOrderCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "place-order",
		Short: "Place a limit order (side BUY or SELL; price and qty in smallest units)",
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}
			if clientCtx.FromAddress == nil {
				return fmt.Errorf("--from is required")
			}
			marketID, _ := cmd.Flags().GetString("market")
			sideStr, _ := cmd.Flags().GetString("side")
			price, _ := cmd.Flags().GetUint64("price")
			qty, _ := cmd.Flags().GetUint64("qty")

			var side types.Side
			switch strings.ToUpper(strings.TrimSpace(sideStr)) {
			case "BUY":
				side = types.Side_BUY
			case "SELL":
				side = types.Side_SELL
			default:
				return fmt.Errorf("invalid --side %q: expected BUY or SELL", sideStr)
			}
			if marketID == "" {
				return fmt.Errorf("--market is required")
			}
			msg := &types.MsgPlaceOrder{
				Creator:  clientCtx.FromAddress.String(),
				MarketId: marketID,
				Side:     side,
				Price:    price,
				Qty:      qty,
			}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}
	cmd.Flags().String("market", "", "market_id (e.g. GAME_ZL)")
	cmd.Flags().String("side", "", "BUY or SELL")
	cmd.Flags().Uint64("price", 0, "limit price in uzl")
	cmd.Flags().Uint64("qty", 0, "order quantity in base denom smallest unit")
	flags.AddTxFlagsToCmd(cmd)
	cmd.MarkFlagRequired("market")
	cmd.MarkFlagRequired("side")
	return cmd
}

func NewCancelOrderCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cancel-order",
		Short: "Cancel an active order owned by --from",
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}
			if clientCtx.FromAddress == nil {
				return fmt.Errorf("--from is required")
			}
			marketID, _ := cmd.Flags().GetString("market")
			orderID, _ := cmd.Flags().GetUint64("order-id")
			msg := &types.MsgCancelOrder{
				Creator:  clientCtx.FromAddress.String(),
				MarketId: marketID,
				OrderId:  orderID,
			}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}
	cmd.Flags().String("market", "", "market_id (e.g. GAME_ZL)")
	cmd.Flags().Uint64("order-id", 0, "active order ID to cancel")
	flags.AddTxFlagsToCmd(cmd)
	cmd.MarkFlagRequired("market")
	return cmd
}

func NewRegisterMarketCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "register-market",
		Short: "Build and broadcast a governance-authority MsgRegisterMarket",
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}
			authority, _ := cmd.Flags().GetString("authority")
			if authority == "" {
				authority = authtypes.NewModuleAddress("gov").String()
			}
			marketID, _ := cmd.Flags().GetString("market-id")
			baseDenom, _ := cmd.Flags().GetString("base-denom")
			quoteDenom, _ := cmd.Flags().GetString("quote-denom")
			tick, _ := cmd.Flags().GetUint64("tick-size")
			minQty, _ := cmd.Flags().GetUint64("min-order-qty")
			maxQty, _ := cmd.Flags().GetUint64("max-order-qty")
			enabled, _ := cmd.Flags().GetBool("enabled")
			msg := &types.MsgRegisterMarket{
				Authority: authority,
				Market: &types.Market{
					MarketId: marketID, BaseDenom: baseDenom, QuoteDenom: quoteDenom,
					TickSize: tick, MinOrderQty: minQty, MaxOrderQty: maxQty, Enabled: enabled,
				},
			}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}
	cmd.Flags().String("authority", "", "governance authority address (default: gov module account)")
	cmd.Flags().String("market-id", "", "market_id (e.g. ASSET04_ZL)")
	cmd.Flags().String("base-denom", "", "base asset denom")
	cmd.Flags().String("quote-denom", "uzl", "quote denom (must be uzl)")
	cmd.Flags().Uint64("tick-size", 100, "tick size in uzl")
	cmd.Flags().Uint64("min-order-qty", 1000, "minimum order quantity")
	cmd.Flags().Uint64("max-order-qty", 10000000, "maximum order quantity")
	cmd.Flags().Bool("enabled", true, "whether market accepts new orders")
	flags.AddTxFlagsToCmd(cmd)
	return cmd
}

func NewSetMarketEnabledCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set-market-enabled",
		Short: "Build and broadcast a governance-authority MsgSetMarketEnabled",
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}
			authority, _ := cmd.Flags().GetString("authority")
			if authority == "" {
				authority = authtypes.NewModuleAddress("gov").String()
			}
			marketID, _ := cmd.Flags().GetString("market")
			enabled, _ := cmd.Flags().GetBool("enabled")
			msg := &types.MsgSetMarketEnabled{Authority: authority, MarketId: marketID, Enabled: enabled}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}
	cmd.Flags().String("authority", "", "governance authority address")
	cmd.Flags().String("market", "", "market_id")
	cmd.Flags().Bool("enabled", true, "enabled flag")
	flags.AddTxFlagsToCmd(cmd)
	cmd.MarkFlagRequired("market")
	return cmd
}
