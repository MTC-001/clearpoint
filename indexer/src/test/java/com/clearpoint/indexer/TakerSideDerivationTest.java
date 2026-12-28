package com.clearpoint.indexer;

import com.clearpoint.indexer.event.TradeRecord;
import com.clearpoint.indexer.event.TxEvent;
import org.junit.jupiter.api.Test;

import java.math.BigInteger;
import java.util.HashMap;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;

class TakerSideDerivationTest {
    private TxEvent matchedEvent(String takerSide) {
        Map<String, String> attrs = new HashMap<>();
        attrs.put("market_id", "GAME_ZL");
        attrs.put("base_denom", "ugame");
        attrs.put("quote_denom", "uzl");
        attrs.put("maker_order_id", "11");
        attrs.put("taker_order_id", "22");
        attrs.put("maker_owner", "clearMaker");
        attrs.put("taker_owner", "clearTaker");
        attrs.put("exec_price", "12300");
        attrs.put("fill_qty", "456");
        attrs.put("msg_index", "0");
        if (takerSide != null) {
            attrs.put("taker_side", takerSide);
        }
        return new TxEvent("order_matched", attrs, 0, 3, 0, "ABCDEF", 100L);
    }

    @Test
    void takerBuyMeansTakerIsBuyerMakerIsSeller() {
        TradeRecord tr = TradeRecord.fromOrderMatched("chain", matchedEvent("BUY"));
        assertEquals("clearTaker", tr.buyerOwner());
        assertEquals("clearMaker", tr.sellerOwner());
        assertEquals(new BigInteger("12300"), tr.execPrice());
        assertEquals(new BigInteger("456"), tr.fillQty());
    }

    @Test
    void takerSellMeansMakerIsBuyerTakerIsSeller() {
        TradeRecord tr = TradeRecord.fromOrderMatched("chain", matchedEvent("SELL"));
        assertEquals("clearMaker", tr.buyerOwner());
        assertEquals("clearTaker", tr.sellerOwner());
    }

    @Test
    void missingOrInvalidTakerSideThrowsSoBlockRollsBack() {
        assertThrows(IllegalStateException.class, () -> TradeRecord.fromOrderMatched("chain", matchedEvent(null)));
        assertThrows(IllegalStateException.class, () -> TradeRecord.fromOrderMatched("chain", matchedEvent("UNKNOWN")));
    }
}
