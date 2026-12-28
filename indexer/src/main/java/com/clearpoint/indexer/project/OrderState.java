package com.clearpoint.indexer.project;

import java.math.BigInteger;

public record OrderState(
        String chainId,
        String marketId,
        BigInteger orderId,
        String owner,
        String side,
        BigInteger limitPrice,
        BigInteger originalQty,
        BigInteger remQty,
        String status,
        long lastHeight,
        int lastTxIndex,
        int lastEventIndex
) {
}
