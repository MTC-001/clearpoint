package com.clearpoint.indexer.project;

import com.clearpoint.indexer.event.TxEvent;
import org.springframework.stereotype.Component;

import java.math.BigInteger;
import java.util.Optional;

/**
 * Pure position-gated order projection rules, mirroring the atomic SQL WHERE gate in IndexerRepository.
 * Position P=(height, tx_index, event_index) must be strictly greater than stored cursor to apply.
 */
@Component
public class OrderProjection {
    public static boolean isPositionAfter(long lastH, int lastTx, int lastEv, long h, int tx, int ev) {
        if (h != lastH) {
            return h > lastH;
        }
        if (tx != lastTx) {
            return tx > lastTx;
        }
        return ev > lastEv;
    }

    public Optional<OrderState> applyPlaced(String chainId, OrderState existing, TxEvent ev) {
        if (ev.type() == null || !"order_placed".equals(ev.type())) {
            throw new IllegalArgumentException("Expected order_placed event");
        }
        if (existing != null && !isPositionAfter(existing.lastHeight(), existing.lastTxIndex(), existing.lastEventIndex(),
                ev.blockHeight(), ev.txIndex(), ev.eventIndex())) {
            return Optional.empty();
        }
        BigInteger rem = ev.requireBigInt("resting_qty");
        BigInteger original = ev.requireBigInt("original_qty");
        String status = rem.signum() == 0 ? "FILLED" : (rem.compareTo(original) < 0 ? "PARTIALLY_FILLED" : "OPEN");
        return Optional.of(new OrderState(
                chainId,
                ev.require("market_id"),
                ev.requireBigInt("order_id"),
                ev.require("owner"),
                ev.require("side"),
                ev.requireBigInt("limit_price"),
                original,
                rem,
                status,
                ev.blockHeight(),
                ev.txIndex(),
                ev.eventIndex()
        ));
    }

    public Optional<OrderState> applyMatched(OrderState existing, TxEvent ev) {
        if (!"order_matched".equals(ev.type())) {
            throw new IllegalArgumentException("Expected order_matched event");
        }
        if (existing == null) {
            return Optional.empty();
        }
        if (!isPositionAfter(existing.lastHeight(), existing.lastTxIndex(), existing.lastEventIndex(),
                ev.blockHeight(), ev.txIndex(), ev.eventIndex())) {
            return Optional.empty();
        }
        BigInteger fill = ev.requireBigInt("fill_qty");
        BigInteger newRem = existing.remQty().subtract(fill).max(BigInteger.ZERO);
        String status = newRem.signum() == 0 ? "FILLED" : "PARTIALLY_FILLED";
        return Optional.of(new OrderState(
                existing.chainId(), existing.marketId(), existing.orderId(), existing.owner(), existing.side(),
                existing.limitPrice(), existing.originalQty(), newRem, status,
                ev.blockHeight(), ev.txIndex(), ev.eventIndex()
        ));
    }

    public Optional<OrderState> applyCanceled(OrderState existing, TxEvent ev) {
        if (!"order_canceled".equals(ev.type())) {
            throw new IllegalArgumentException("Expected order_canceled event");
        }
        if (existing == null) {
            return Optional.empty();
        }
        if (!isPositionAfter(existing.lastHeight(), existing.lastTxIndex(), existing.lastEventIndex(),
                ev.blockHeight(), ev.txIndex(), ev.eventIndex())) {
            return Optional.empty();
        }
        return Optional.of(new OrderState(
                existing.chainId(), existing.marketId(), existing.orderId(), existing.owner(), existing.side(),
                existing.limitPrice(), existing.originalQty(), BigInteger.ZERO, "CANCELLED",
                ev.blockHeight(), ev.txIndex(), ev.eventIndex()
        ));
    }
}
