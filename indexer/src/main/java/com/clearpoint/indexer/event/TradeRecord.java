package com.clearpoint.indexer.event;

import java.math.BigInteger;

public record TradeRecord(
        String chainId,
        String marketId,
        String baseDenom,
        String quoteDenom,
        BigInteger makerOrderId,
        BigInteger takerOrderId,
        String makerOwner,
        String takerOwner,
        String buyerOwner,
        String sellerOwner,
        BigInteger execPrice,
        BigInteger fillQty,
        long blockHeight,
        String txHash,
        int txIndex,
        int msgIndex,
        int eventIndex
) {
    public static TradeRecord fromOrderMatched(String chainId, TxEvent ev) {
        if (!"order_matched".equals(ev.type())) {
            throw new IllegalArgumentException("Expected order_matched event, got " + ev.type());
        }
        String makerOwner = ev.require("maker_owner");
        String takerOwner = ev.require("taker_owner");
        String takerSide = ev.attributes().get("taker_side");
        if (takerSide == null || takerSide.isBlank()) {
            throw new IllegalStateException("Missing taker_side attribute on order_matched at height="
                    + ev.blockHeight() + " tx_hash=" + ev.txHash() + " (refusing to guess buyer/seller)");
        }
        String buyerOwner;
        String sellerOwner;
        switch (takerSide) {
            case "BUY" -> {
                buyerOwner = takerOwner;
                sellerOwner = makerOwner;
            }
            case "SELL" -> {
                buyerOwner = makerOwner;
                sellerOwner = takerOwner;
            }
            default -> throw new IllegalStateException("Unexpected taker_side='" + takerSide
                    + "' on order_matched tx_hash=" + ev.txHash());
        }
        return new TradeRecord(
                chainId,
                ev.require("market_id"),
                ev.require("base_denom"),
                ev.require("quote_denom"),
                ev.requireBigInt("maker_order_id"),
                ev.requireBigInt("taker_order_id"),
                makerOwner,
                takerOwner,
                buyerOwner,
                sellerOwner,
                ev.requireBigInt("exec_price"),
                ev.requireBigInt("fill_qty"),
                ev.blockHeight(),
                ev.txHash(),
                ev.txIndex(),
                ev.msgIndex(),
                ev.eventIndex()
        );
    }
}
