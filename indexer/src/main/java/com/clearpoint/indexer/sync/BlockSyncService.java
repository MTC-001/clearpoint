package com.clearpoint.indexer.sync;

import com.clearpoint.indexer.config.IndexerProperties;
import com.clearpoint.indexer.event.CometEventParser;
import com.clearpoint.indexer.event.TradeRecord;
import com.clearpoint.indexer.event.TxEvent;
import com.clearpoint.indexer.rpc.CometRpcClient;
import com.clearpoint.indexer.store.IndexerRepository;
import com.fasterxml.jackson.databind.JsonNode;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.context.SmartLifecycle;
import org.springframework.stereotype.Component;
import org.springframework.transaction.support.TransactionTemplate;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;

@Component
public class BlockSyncService implements SmartLifecycle {
    private static final Logger log = LoggerFactory.getLogger(BlockSyncService.class);

    private final IndexerProperties props;
    private final CometRpcClient rpc;
    private final CometEventParser parser;
    private final IndexerRepository repo;
    private final TransactionTemplate txTemplate;

    private final AtomicBoolean running = new AtomicBoolean(false);
    private Thread workerThread;
    private volatile String chainId;
    private volatile long chainLatestHeight;

    public BlockSyncService(IndexerProperties props, CometRpcClient rpc, CometEventParser parser,
                            IndexerRepository repo, TransactionTemplate txTemplate) {
        this.props = props;
        this.rpc = rpc;
        this.parser = parser;
        this.repo = repo;
        this.txTemplate = txTemplate;
    }

    @Override
    public void start() {
        if (!props.isEnabled()) {
            log.info("Indexer background sync disabled by indexer.enabled=false");
            return;
        }
        if (running.compareAndSet(false, true)) {
            workerThread = new Thread(this::runLoop, "indexer-block-sync");
            workerThread.setDaemon(true);
            workerThread.start();
            log.info("Started single-thread sequential block sync loop, rpc={} startHeight={}", props.getRpcUrl(), props.getStartHeight());
        }
    }

    @Override
    public void stop() {
        running.set(false);
        if (workerThread != null) {
            workerThread.interrupt();
        }
    }

    @Override
    public boolean isRunning() {
        return running.get();
    }

    public String chainId() {
        String cid = chainId;
        if (cid == null) {
            JsonNode st = rpc.status(props.getRpcUrl());
            cid = st.get("node_info").get("network").asText();
            chainId = cid;
        }
        return chainId;
    }

    public Map<String, Object> statusInfo() {
        String cid = chainId();
        long synced = repo.getLastHeight(cid);
        long chainLatest = chainLatestHeight;
        try {
            JsonNode st = rpc.status(props.getRpcUrl());
            chainLatest = st.get("sync_info").get("latest_block_height").asLong();
            chainLatestHeight = chainLatest;
        } catch (Exception e) {
            log.warn("Failed to fetch live chain status for statusInfo, using last known chainLatest={}: {}", chainLatest, e.getMessage());
        }
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("chain_id", cid);
        out.put("synced_height", synced);
        out.put("chain_latest_height", chainLatest);
        out.put("lag_blocks", Math.max(0L, chainLatest - synced));
        return out;
    }

    private void runLoop() {
        boolean checkpointReady = false;
        boolean loggedCaughtUp = false;
        while (running.get()) {
            try {
                JsonNode st = rpc.status(props.getRpcUrl());
                String cid = st.get("node_info").get("network").asText();
                chainId = cid;
                if (!checkpointReady) {
                    repo.ensureCheckpoint(cid, props.getStartHeight());
                    checkpointReady = true;
                }
                long chainLatest = st.get("sync_info").get("latest_block_height").asLong();
                chainLatestHeight = chainLatest;
                long last = repo.getLastHeight(cid);

                while (last < chainLatest && running.get()) {
                    final long nextHeight = last + 1;
                    // Fetch from RPC outside the DB transaction so the transaction only wraps DB writes.
                    JsonNode blockResults = rpc.blockResults(props.getRpcUrl(), nextHeight);
                    JsonNode block = rpc.block(props.getRpcUrl(), nextHeight);
                    List<TxEvent> orderEvents = parser.parseOrderEvents(nextHeight, blockResults, block);

                    txTemplate.execute(status -> {
                        for (TxEvent ev : orderEvents) {
                            if ("order_matched".equals(ev.type())) {
                                TradeRecord tr = TradeRecord.fromOrderMatched(cid, ev);
                                repo.insertTrade(tr);
                            }
                            repo.applyOrderEvent(cid, ev);
                        }
                        repo.updateCheckpoint(cid, nextHeight);
                        return null;
                    });
                    // Only advance local cursor after the transaction commits successfully.
                    last = nextHeight;
                    if (last % 200 == 0 || last == chainLatest) {
                        log.info("Indexed up to height {} (chain_latest={})", last, chainLatest);
                    }
                    loggedCaughtUp = false;
                }

                if (last >= chainLatest && !loggedCaughtUp) {
                    log.info("Indexer caught up to chain latest height {}", last);
                    loggedCaughtUp = true;
                }
                Thread.sleep(props.getPollIntervalMs());
            } catch (InterruptedException ie) {
                Thread.currentThread().interrupt();
                if (!running.get()) {
                    break;
                }
            } catch (Exception e) {
                log.error("Sync loop error; transaction rolled back / checkpoint not advanced. Retrying after backoff: {}", e.toString());
                try {
                    Thread.sleep(1500L);
                } catch (InterruptedException ie) {
                    Thread.currentThread().interrupt();
                    break;
                }
            }
        }
    }
}
