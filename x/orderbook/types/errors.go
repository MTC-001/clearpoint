package types

import errorsmod "cosmossdk.io/errors"

var (
	ErrInvalidAuthority          = errorsmod.Register(ModuleName, 2, "invalid authority: must be governance module account")
	ErrInvalidParams             = errorsmod.Register(ModuleName, 3, "invalid orderbook params")
	ErrInvalidMarketId           = errorsmod.Register(ModuleName, 4, "invalid market_id format")
	ErrMarketAlreadyExists       = errorsmod.Register(ModuleName, 5, "market_id already exists")
	ErrMarketNotFound            = errorsmod.Register(ModuleName, 6, "market not found")
	ErrMarketDisabled            = errorsmod.Register(ModuleName, 7, "market is disabled for new orders")
	ErrBaseDenomNotAllowed       = errorsmod.Register(ModuleName, 8, "base denom is empty, uzl, or not in whitelist")
	ErrBaseDenomAlreadyListed    = errorsmod.Register(ModuleName, 9, "base denom already listed in another market")
	ErrInvalidQuoteDenom         = errorsmod.Register(ModuleName, 10, "quote denom must be uzl")
	ErrInvalidTickSizeOrQtyBounds = errorsmod.Register(ModuleName, 11, "invalid tick size or order quantity bounds")
	ErrInvalidSide               = errorsmod.Register(ModuleName, 12, "order side must be BUY or SELL")
	ErrPriceTickMismatch         = errorsmod.Register(ModuleName, 13, "price must be positive multiple of tick_size")
	ErrOrderQtyOutOfRange        = errorsmod.Register(ModuleName, 14, "order quantity out of min/max range")
	ErrInsufficientFeeBalance    = errorsmod.Register(ModuleName, 15, "insufficient uzl balance for order_place_fee")
	ErrInsufficientFunds         = errorsmod.Register(ModuleName, 16, "insufficient funds to lock order collateral")
	ErrAmountOverflow            = errorsmod.Register(ModuleName, 17, "amount multiplication overflows uint64")
	ErrOrderLimitExceeded        = errorsmod.Register(ModuleName, 18, "per-block new order limit exceeded")
	ErrOrderNotFound             = errorsmod.Register(ModuleName, 19, "active order not found")
	ErrNotOrderOwner             = errorsmod.Register(ModuleName, 20, "order owner does not match creator")
	ErrInvalidAddress            = errorsmod.Register(ModuleName, 21, "invalid bech32 address")
	ErrInvariantViolation        = errorsmod.Register(ModuleName, 22, "orderbook invariant violated")
)
