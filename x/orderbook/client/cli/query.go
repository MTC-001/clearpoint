package cli

import (
	"fmt"
	"strconv"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/spf13/cobra"

	"github.com/MTC-001/clearpoint/x/orderbook/types"
)

func GetQueryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "orderbook",
		Short: "Query orderbook state",
	}
	cmd.AddCommand(
		NewQueryParamsCmd(),
		NewQueryMarketCmd(),
		NewQueryMarketsCmd(),
		NewQueryOrderbookCmd(),
		NewQueryOrderCmd(),
		NewQueryOrdersByOwnerCmd(),
		NewQueryCheckInvariantsCmd(),
	)
	for _, sub := range cmd.Commands() {
		flags.AddQueryFlagsToCmd(sub)
	}
	return cmd
}

func queryClientFromCmd(cmd *cobra.Command) (types.QueryClient, client.Context, error) {
	clientCtx := client.GetClientContextFromCmd(cmd)
	return types.NewQueryClient(clientCtx), clientCtx, nil
}

func NewQueryParamsCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "params",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			qc, clientCtx, err := queryClientFromCmd(cmd)
			if err != nil {
				return err
			}
			res, err := qc.Params(cmd.Context(), &types.QueryParamsRequest{})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}
}

func NewQueryMarketCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "market [market_id]",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			qc, clientCtx, err := queryClientFromCmd(cmd)
			if err != nil {
				return err
			}
			res, err := qc.Market(cmd.Context(), &types.QueryMarketRequest{MarketId: args[0]})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}
}

func NewQueryMarketsCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "markets",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			qc, clientCtx, err := queryClientFromCmd(cmd)
			if err != nil {
				return err
			}
			limit, _ := cmd.Flags().GetUint64("limit")
			offset, _ := cmd.Flags().GetUint64("offset")
			res, err := qc.Markets(cmd.Context(), &types.QueryMarketsRequest{Pagination: &query.PageRequest{Limit: limit, Offset: offset}})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}
}

func NewQueryOrderbookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:  "orderbook [market_id]",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			qc, clientCtx, err := queryClientFromCmd(cmd)
			if err != nil {
				return err
			}
			depth, _ := cmd.Flags().GetUint32("depth")
			res, err := qc.Orderbook(cmd.Context(), &types.QueryOrderbookRequest{MarketId: args[0], Depth: depth})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}
	cmd.Flags().Uint32("depth", 20, "maximum number of price levels per side")
	return cmd
}

func NewQueryOrderCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "order [market_id] [order_id]",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			orderID, err := strconv.ParseUint(args[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid order_id: %w", err)
			}
			qc, clientCtx, err := queryClientFromCmd(cmd)
			if err != nil {
				return err
			}
			res, err := qc.Order(cmd.Context(), &types.QueryOrderRequest{MarketId: args[0], OrderId: orderID})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}
}

func NewQueryOrdersByOwnerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:  "orders-by-owner [owner]",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			marketID, _ := cmd.Flags().GetString("market")
			qc, clientCtx, err := queryClientFromCmd(cmd)
			if err != nil {
				return err
			}
			res, err := qc.OrdersByOwner(cmd.Context(), &types.QueryOrdersByOwnerRequest{Owner: args[0], MarketId: marketID})
			if err != nil {
				return err
			}
			return clientCtx.PrintProto(res)
		},
	}
	cmd.Flags().String("market", "", "optional market_id filter (empty = all markets)")
	return cmd
}

func NewQueryCheckInvariantsCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "check-invariants",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			qc, clientCtx, err := queryClientFromCmd(cmd)
			if err != nil {
				return err
			}
			res, err := qc.CheckInvariants(cmd.Context(), &types.QueryCheckInvariantsRequest{})
			if err != nil {
				return err
			}
			if !res.Ok {
				return fmt.Errorf("invariants violated: %s", res.Detail)
			}
			return clientCtx.PrintProto(res)
		},
	}
}
