package com.clearpoint.indexer;

import com.clearpoint.indexer.event.CometEventParser;
import com.clearpoint.indexer.event.TradeRecord;
import com.clearpoint.indexer.event.TxEvent;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.io.InputStream;
import java.math.BigInteger;
import java.util.List;

import static org.junit.jupiter.api.Assertions.*;

class CometEventParserTest {
    private final ObjectMapper mapper = new ObjectMapper();
    private final CometEventParser parser = new CometEventParser();

    private JsonNode fixture() throws Exception {
        try (InputStream in = getClass().getResourceAsStream("/orderbook-fixtures.json")) {
            assertNotNull(in);
            return mapper.readTree(in);
        }
    }

    @Test
    void realG1Block493PlaintextEventAndSha256TxHashMatch() throws Exception {
        JsonNode f = fixture();
        String rawTxB64 = f.get("raw_tx_base64").asText();
        // Exact anchor transaction hash from /block raw bytes SHA-256
        assertEquals("36A197448EA09F2C19E3FAA60B200B7A6D7D4379CE2FCAD406D09934239D9689",
                parser.computeTxHashFromBase64(rawTxB64));

        com.fasterxml.jackson.databind.node.ObjectNode root = mapper.createObjectNode();
        root.putObject("result").putObject("block").putObject("data")
                .set("txs", mapper.createArrayNode().add(rawTxB64));
        List<TxEvent> events = parser.parseOrderEvents(493, f.get("block_results"), root);

        assertEquals(2, events.size(), "expected 1 order_matched and 1 order_placed at height 493");
        TxEvent matched = events.get(0);
        assertEquals("order_matched", matched.type());
        assertEquals(0, matched.txIndex());
        // Measured real array index in txs_results[0].events (plaintext string attributes)
        assertEquals(24, matched.eventIndex(), "event_index must be index inside tx events array");
        assertEquals(0, matched.msgIndex());
        // Plaintext strings, not base64: direct string comparison must match
        assertEquals("ASSET04_ZL", matched.get("market_id"));
        assertEquals("uasset04", matched.get("base_denom"));
        assertEquals("uzl", matched.get("quote_denom"));
        assertEquals("SELL", matched.get("taker_side"));

        TradeRecord tr = TradeRecord.fromOrderMatched("clearpoint-dev-1", matched);
        assertEquals(new BigInteger("6"), tr.makerOrderId());
        assertEquals(new BigInteger("7"), tr.takerOrderId());
        assertEquals(new BigInteger("10000"), tr.execPrice());
        assertEquals(new BigInteger("1500"), tr.fillQty());
        assertEquals(493L, tr.blockHeight());
        assertEquals(24, tr.eventIndex());

        TxEvent placed = events.get(1);
        assertEquals("order_placed", placed.type());
        assertEquals(25, placed.eventIndex());
        assertEquals(new BigInteger("0"), placed.requireBigInt("resting_qty"));
    }

    @Test
    void realCancelBlock158OrderCanceledEventFields() throws Exception {
        JsonNode f = fixture();
        JsonNode br = f.get("cancel_block_results");
        // Build matching dummy block txs count from txs_results so parser tx count check passes
        int txCount = br.get("result").get("txs_results").size();
        com.fasterxml.jackson.databind.node.ArrayNode txs = mapper.createArrayNode();
        for (int i = 0; i < txCount; i++) {
            txs.add("AAAA"); // 3 zero bytes; tx hash computed deterministically
        }
        com.fasterxml.jackson.databind.node.ObjectNode root = mapper.createObjectNode();
        root.putObject("result").putObject("block").putObject("data").set("txs", txs);
        List<TxEvent> events = parser.parseOrderEvents(158, br, root);
        assertEquals(1, events.size());
        TxEvent ev = events.get(0);
        assertEquals("order_canceled", ev.type());
        assertEquals("GAME_ZL", ev.get("market_id"));
        assertEquals("3", ev.get("order_id"));
        assertEquals("SELL", ev.get("side"));
        assertEquals(12, ev.eventIndex());
    }

    @Test
    void bigIntegerPrecisionNotRoundedByFloat() {
        String huge = "123456789012345678901234567890123456";
        JsonNode ev = mapper.createObjectNode().put("type", "order_matched")
                .set("attributes", mapper.createArrayNode()
                        .add(mapper.createObjectNode().put("key", "market_id").put("value", "GAME_ZL"))
                        .add(mapper.createObjectNode().put("key", "base_denom").put("value", "ugame"))
                        .add(mapper.createObjectNode().put("key", "quote_denom").put("value", "uzl"))
                        .add(mapper.createObjectNode().put("key", "maker_order_id").put("value", huge))
                        .add(mapper.createObjectNode().put("key", "taker_order_id").put("value", "2"))
                        .add(mapper.createObjectNode().put("key", "maker_owner").put("value", "makerAddr"))
                        .add(mapper.createObjectNode().put("key", "taker_owner").put("value", "takerAddr"))
                        .add(mapper.createObjectNode().put("key", "exec_price").put("value", "100"))
                        .add(mapper.createObjectNode().put("key", "fill_qty").put("value", "10"))
                        .add(mapper.createObjectNode().put("key", "taker_side").put("value", "BUY"))
                        .add(mapper.createObjectNode().put("key", "msg_index").put("value", "0")));
        com.fasterxml.jackson.databind.node.ObjectNode brRoot = mapper.createObjectNode();
        brRoot.putObject("result").putArray("txs_results").addObject().set("events", evs(ev));
        com.fasterxml.jackson.databind.node.ObjectNode bRoot = mapper.createObjectNode();
        bRoot.putObject("result").putObject("block").putObject("data").putArray("txs").add("AAAA");
        List<TxEvent> parsed = parser.parseOrderEvents(1L, brRoot, bRoot);
        assertEquals(new BigInteger(huge), TradeRecord.fromOrderMatched("chain", parsed.get(0)).makerOrderId());
    }

    private JsonNode evs(JsonNode single) {
        return mapper.createArrayNode().add(single);
    }
}

