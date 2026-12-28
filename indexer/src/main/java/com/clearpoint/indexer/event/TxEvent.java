package com.clearpoint.indexer.event;

import java.math.BigInteger;
import java.util.Collections;
import java.util.Map;

public record TxEvent(
        String type,
        Map<String, String> attributes,
        int txIndex,
        int eventIndex,
        int msgIndex,
        String txHash,
        long blockHeight
) {
    public TxEvent {
        attributes = Collections.unmodifiableMap(attributes);
    }

    public String get(String key) {
        return attributes.get(key);
    }

    public String require(String key) {
        String v = attributes.get(key);
        if (v == null) {
            throw new IllegalStateException("Missing required event attribute '" + key + "' on " + type
                    + " at height=" + blockHeight + " tx_hash=" + txHash);
        }
        return v;
    }

    public BigInteger requireBigInt(String key) {
        return new BigInteger(require(key));
    }
}
