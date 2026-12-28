package com.clearpoint.indexer.event;

import com.fasterxml.jackson.databind.JsonNode;
import org.springframework.stereotype.Component;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayList;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

@Component
public class CometEventParser {
    private static final Set<String> ORDER_EVENT_TYPES = Set.of("order_matched", "order_placed", "order_canceled");
    private static final char[] HEX = "0123456789ABCDEF".toCharArray();

    /**
     * tx_hash = uppercase hex of SHA-256 over raw tx bytes (base64-decoded from /block data.txs).
     */
    public String computeTxHashFromBase64(String base64Tx) {
        return computeTxHash(Base64.getDecoder().decode(base64Tx));
    }

    public String computeTxHash(byte[] rawTxBytes) {
        try {
            MessageDigest md = MessageDigest.getInstance("SHA-256");
            byte[] digest = md.digest(rawTxBytes);
            char[] out = new char[digest.length * 2];
            for (int i = 0; i < digest.length; i++) {
                int v = digest[i] & 0xFF;
                out[i * 2] = HEX[v >>> 4];
                out[i * 2 + 1] = HEX[v & 0x0F];
            }
            return new String(out);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 unavailable", e);
        }
    }

    /**
     * Parses full JSON bodies of CometBFT /block_results and /block for a height.
     * event_index is the exact index inside the owning tx's events array (measured plaintext string key/value).
     */
    public List<TxEvent> parseOrderEvents(long height, JsonNode blockResultsResponse, JsonNode blockResponse) {
        JsonNode brResult = blockResultsResponse.has("result") ? blockResultsResponse.get("result") : blockResultsResponse;
        JsonNode blockResultNode = blockResponse.has("result") ? blockResponse.get("result") : blockResponse;
        JsonNode blockNode = blockResultNode.get("block");
        if (blockNode == null || blockNode.isNull()) {
            throw new IllegalStateException("Missing block node at height " + height);
        }

        JsonNode txsResults = brResult.get("txs_results");
        JsonNode blockTxs = blockNode.get("data") != null ? blockNode.get("data").get("txs") : null;

        int txsCount = (blockTxs == null || blockTxs.isNull()) ? 0 : blockTxs.size();
        int resCount = (txsResults == null || txsResults.isNull()) ? 0 : txsResults.size();
        if (txsCount != resCount) {
            throw new IllegalStateException("Mismatch between block.txs count (" + txsCount
                    + ") and block_results.txs_results count (" + resCount + ") at height " + height);
        }

        List<TxEvent> result = new ArrayList<>();
        for (int ti = 0; ti < txsCount; ti++) {
            String txHash = computeTxHashFromBase64(blockTxs.get(ti).asText());
            JsonNode tr = txsResults.get(ti);
            if (tr.has("code") && !tr.get("code").isNull() && tr.get("code").asInt() != 0) {
                // Failed DeliverTx rolls back state machine writes; skip its events.
                continue;
            }
            JsonNode events = tr.get("events");
            if (events == null || events.isNull() || !events.isArray()) {
                continue;
            }
            for (int ei = 0; ei < events.size(); ei++) {
                JsonNode evNode = events.get(ei);
                String type = evNode.get("type").asText();
                // Only index events from successful transactions' orderbook execution (failed txs roll back state).
                if (!ORDER_EVENT_TYPES.contains(type)) {
                    continue;
                }
                Map<String, String> attrs = new LinkedHashMap<>();
                JsonNode attrsNode = evNode.get("attributes");
                if (attrsNode != null && attrsNode.isArray()) {
                    for (JsonNode a : attrsNode) {
                        String k = a.get("key").asText();
                        String v = a.get("value") == null || a.get("value").isNull() ? "" : a.get("value").asText();
                        attrs.put(k, v);
                    }
                }
                int msgIndex = attrs.containsKey("msg_index") ? Integer.parseInt(attrs.get("msg_index")) : 0;
                result.add(new TxEvent(type, attrs, ti, ei, msgIndex, txHash, height));
            }
        }
        return result;
    }

    public static byte[] utf8(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }
}
