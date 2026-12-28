package com.clearpoint.indexer;

import com.clearpoint.indexer.event.TxEvent;
import com.clearpoint.indexer.project.OrderProjection;
import com.clearpoint.indexer.project.OrderState;
import org.junit.jupiter.api.Test;

import java.math.BigInteger;
import java.util.HashMap;
import java.util.Map;
import java.util.Optional;

import static org.junit.jupiter.api.Assertions.*;

class OrderPositionGateTest {
    private final OrderProjection projection = new OrderProjection();

    private TxEvent ev(String type, long height, int txIndex, int eventIndex, Map<String, String> extra) {
        Map<String, String> a = new HashMap<>();
        a.put("market_id", "GAME_ZL");
        a.put("msg_index", "0");
        a.putAll(extra);
        return new TxEvent(type, a, txIndex, eventIndex, 0, "HASH" + height + "_" + txIndex + "_" + eventIndex, height);
    }

    @Test
    void positionComparisonBoundaries() {
        assertTrue(OrderProjection.isPositionAfter(10, 0, 5, 11, 0, 0));
        assertTrue(OrderProjection.isPositionAfter(10, 0, 5, 10, 1, 0));
        assertTrue(OrderProjection.isPositionAfter(10, 0, 5, 10, 0, 6));
        assertFalse(OrderProjection.isPositionAfter(10, 0, 5, 10, 0, 5), "equal position must NOT apply");
        assertFalse(OrderProjection.isPositionAfter(10, 0, 5, 10, 0, 4), "older event_index must NOT apply");
        assertFalse(OrderProjection.isPositionAfter(10, 0, 5, 9, 99, 999), "older height must never apply regardless of larger tx/event index");
    }

    @Test
    void replayedMatchEventsNeverDoubleDeductOrRevertState() {
        OrderState s = null;
        Map<String, String> pAttrs = Map.of(
                "order_id", "9", "owner", "clearOwner1", "side", "BUY",
                "limit_price", "25000", "original_qty", "2000", "resting_qty", "2000");
        s = projection.applyPlaced("chain", null, ev("order_placed", 100L, 0, 10, pAttrs)).orElseThrow();
        assertEquals("OPEN", s.status());
        assertEquals(new BigInteger("2000"), s.remQty());

        // Replay placed at same position -> ignored
        Optional<OrderState> samePlaced = projection.applyPlaced("chain", s, ev("order_placed", 100L, 0, 10, pAttrs));
        assertTrue(samePlaced.isEmpty());
        assertEquals(s, samePlaced.orElse(s));

        // Maker matched 1200 at position (105, 0, 3)
        Map<String, String> m1 = Map.of("maker_order_id", "9", "fill_qty", "1200");
        TxEvent match1 = ev("order_matched", 105L, 0, 3, m1);
        OrderState afterM1 = projection.applyMatched(s, match1).orElseThrow();
        assertEquals(new BigInteger("800"), afterM1.remQty());
        assertEquals("PARTIALLY_FILLED", afterM1.status());

        // Replay same match (105,0,3) multiple times and older positions -> all skipped
        for (int i = 0; i < 5; i++) {
            Optional<OrderState> dup = projection.applyMatched(afterM1, match1);
            assertTrue(dup.isEmpty(), "replaying exact same event position must be skipped");
            afterM1 = dup.orElse(afterM1);
        }
        assertEquals(new BigInteger("800"), afterM1.remQty(), "rem_qty must not be deducted twice on replay");
        assertTrue(projection.applyMatched(afterM1, ev("order_matched", 104L, 0, 99, m1)).isEmpty());

        // Higher tx_index at same height applies, then fill remaining 800 -> FILLED and rem stays 0
        OrderState afterM2 = projection.applyMatched(afterM1, ev("order_matched", 105L, 2, 0, Map.of("maker_order_id", "9", "fill_qty", "800"))).orElseThrow();
        assertEquals(BigInteger.ZERO, afterM2.remQty());
        assertEquals("FILLED", afterM2.status());
        assertTrue(projection.applyMatched(afterM2, match1).isEmpty(), "older match must not reopen FILLED order");
        assertEquals(afterM2, projection.applyMatched(afterM2, match1).orElse(afterM2));

        // Cancel on separate open order with position gate
        OrderState open2 = projection.applyPlaced("chain", null, ev("order_placed", 100L, 0, 20,
                Map.of("order_id", "10", "owner", "clearOwner2", "side", "SELL", "limit_price", "30000",
                        "original_qty", "5000", "resting_qty", "5000"))).orElseThrow();
        assertTrue(projection.applyCanceled(open2, ev("order_canceled", 100L, 0, 10, Map.of("order_id", "10"))).isEmpty());
        OrderState cancelled = projection.applyCanceled(open2, ev("order_canceled", 110L, 0, 4, Map.of("order_id", "10"))).orElseThrow();
        assertEquals(BigInteger.ZERO, cancelled.remQty());
        assertEquals("CANCELLED", cancelled.status());
        assertTrue(projection.applyMatched(cancelled, ev("order_matched", 109L, 9, 9, m1)).isEmpty(), "late replay must not mutate CANCELLED");
    }

    @Test
    void partialAtPlacementStatusMapping() {
        OrderState s = projection.applyPlaced("chain", null, ev("order_placed", 50L, 0, 1,
                Map.of("order_id", "1", "owner", "o", "side", "BUY", "limit_price", "1000",
                        "original_qty", "5000", "resting_qty", "1000"))).orElseThrow();
        assertEquals("PARTIALLY_FILLED", s.status());
        assertEquals(new BigInteger("1000"), s.remQty());
        assertEquals(new BigInteger("5000"), s.originalQty());
    }
}
