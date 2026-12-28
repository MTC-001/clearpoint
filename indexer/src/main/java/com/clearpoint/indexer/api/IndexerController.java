package com.clearpoint.indexer.api;

import com.clearpoint.indexer.store.IndexerRepository;
import com.clearpoint.indexer.sync.BlockSyncService;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

@RestController
public class IndexerController {
    private final BlockSyncService syncService;
    private final IndexerRepository repo;

    public IndexerController(BlockSyncService syncService, IndexerRepository repo) {
        this.syncService = syncService;
        this.repo = repo;
    }

    @GetMapping("/api/indexer/status")
    public ResponseEntity<Map<String, Object>> status() {
        return ResponseEntity.ok(syncService.statusInfo());
    }

    @GetMapping("/api/markets")
    public ResponseEntity<Map<String, Object>> markets() {
        String cid = syncService.chainId();
        List<String> markets = repo.findMarkets(cid);
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("chain_id", cid);
        out.put("count", markets.size());
        out.put("markets", markets);
        return ResponseEntity.ok(out);
    }

    @GetMapping("/api/markets/{marketId}/trades")
    public ResponseEntity<Map<String, Object>> marketTrades(
            @PathVariable String marketId,
            @RequestParam(defaultValue = "50") int limit,
            @RequestParam(defaultValue = "0") int offset) {
        int lim = clamp(limit, 1, 500);
        int off = Math.max(0, offset);
        String cid = syncService.chainId();
        List<Map<String, Object>> trades = repo.findMarketTrades(cid, marketId, lim, off);
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("market_id", marketId);
        out.put("limit", lim);
        out.put("offset", off);
        out.put("count", trades.size());
        out.put("trades", trades);
        return ResponseEntity.ok(out);
    }

    @GetMapping("/api/markets/{marketId}/orderbook")
    public ResponseEntity<Map<String, Object>> marketOrderbook(
            @PathVariable String marketId,
            @RequestParam(defaultValue = "20") int depth) {
        int d = clamp(depth, 1, 500);
        String cid = syncService.chainId();
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("bids", repo.findOrderbookLevels(cid, marketId, "BUY", d));
        out.put("asks", repo.findOrderbookLevels(cid, marketId, "SELL", d));
        return ResponseEntity.ok(out);
    }

    @GetMapping("/api/accounts/{address}/orders")
    public ResponseEntity<Map<String, Object>> accountOrders(
            @PathVariable String address,
            @RequestParam(value = "market_id", required = false) String marketId) {
        String cid = syncService.chainId();
        String midFilter = (marketId == null || marketId.isBlank()) ? null : marketId;
        List<Map<String, Object>> orders = repo.findAccountOrders(cid, address, midFilter);
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("address", address);
        out.put("market_id", midFilter);
        out.put("count", orders.size());
        out.put("orders", orders);
        return ResponseEntity.ok(out);
    }

    @GetMapping("/api/accounts/{address}/trades")
    public ResponseEntity<Map<String, Object>> accountTrades(
            @PathVariable String address,
            @RequestParam(defaultValue = "50") int limit) {
        int lim = clamp(limit, 1, 500);
        String cid = syncService.chainId();
        List<Map<String, Object>> trades = repo.findAccountTrades(cid, address, lim);
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("address", address);
        out.put("limit", lim);
        out.put("count", trades.size());
        out.put("trades", trades);
        return ResponseEntity.ok(out);
    }

    private int clamp(int v, int min, int max) {
        return Math.min(max, Math.max(min, v));
    }
}
