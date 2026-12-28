package com.clearpoint.indexer.store;

import com.clearpoint.indexer.event.TradeRecord;
import com.clearpoint.indexer.event.TxEvent;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.core.namedparam.MapSqlParameterSource;
import org.springframework.jdbc.core.namedparam.NamedParameterJdbcTemplate;
import org.springframework.stereotype.Repository;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.util.List;
import java.util.Map;

@Repository
public class IndexerRepository {
    private final JdbcTemplate jdbc;
    private final NamedParameterJdbcTemplate namedJdbc;

    public IndexerRepository(JdbcTemplate jdbc, NamedParameterJdbcTemplate namedJdbc) {
        this.jdbc = jdbc;
        this.namedJdbc = namedJdbc;
    }

    public void ensureCheckpoint(String chainId, long startHeight) {
        MapSqlParameterSource p = new MapSqlParameterSource()
                .addValue("chainId", chainId)
                .addValue("lastHeight", startHeight - 1);
        namedJdbc.update(
                "INSERT INTO indexer_checkpoint (chain_id, last_height, updated_at) VALUES (:chainId, :lastHeight, CURRENT_TIMESTAMP) " +
                "ON CONFLICT (chain_id) DO NOTHING", p);
    }

    public long getLastHeight(String chainId) {
        Long v = jdbc.query(
                "SELECT last_height FROM indexer_checkpoint WHERE chain_id = ?",
                rs -> rs.next() ? rs.getLong(1) : null, chainId);
        return v == null ? 0L : v;
    }

    public void updateCheckpoint(String chainId, long height) {
        namedJdbc.update(
                "UPDATE indexer_checkpoint SET last_height = :h, updated_at = CURRENT_TIMESTAMP WHERE chain_id = :chainId",
                new MapSqlParameterSource().addValue("h", height).addValue("chainId", chainId));
    }

    public int insertTrade(TradeRecord t) {
        String sql = "INSERT INTO trades (" +
                "chain_id, market_id, base_denom, quote_denom, maker_order_id, taker_order_id, " +
                "maker_owner, taker_owner, buyer_owner, seller_owner, exec_price, fill_qty, " +
                "block_height, tx_hash, tx_index, msg_index, event_index) " +
                "VALUES (:chainId, :marketId, :baseDenom, :quoteDenom, :makerOrderId, :takerOrderId, " +
                ":makerOwner, :takerOwner, :buyerOwner, :sellerOwner, :execPrice, :fillQty, " +
                ":blockHeight, :txHash, :txIndex, :msgIndex, :eventIndex) " +
                "ON CONFLICT (chain_id, tx_hash, event_index) DO NOTHING";
        MapSqlParameterSource p = new MapSqlParameterSource()
                .addValue("chainId", t.chainId())
                .addValue("marketId", t.marketId())
                .addValue("baseDenom", t.baseDenom())
                .addValue("quoteDenom", t.quoteDenom())
                .addValue("makerOrderId", toDec(t.makerOrderId()))
                .addValue("takerOrderId", toDec(t.takerOrderId()))
                .addValue("makerOwner", t.makerOwner())
                .addValue("takerOwner", t.takerOwner())
                .addValue("buyerOwner", t.buyerOwner())
                .addValue("sellerOwner", t.sellerOwner())
                .addValue("execPrice", toDec(t.execPrice()))
                .addValue("fillQty", toDec(t.fillQty()))
                .addValue("blockHeight", t.blockHeight())
                .addValue("txHash", t.txHash())
                .addValue("txIndex", t.txIndex())
                .addValue("msgIndex", t.msgIndex())
                .addValue("eventIndex", t.eventIndex());
        return namedJdbc.update(sql, p);
    }

    public void applyOrderEvent(String chainId, TxEvent ev) {
        switch (ev.type()) {
            case "order_placed" -> applyPlaced(chainId, ev);
            case "order_matched" -> applyMatchedToMaker(chainId, ev);
            case "order_canceled" -> applyCanceled(chainId, ev);
            default -> throw new IllegalArgumentException("Unexpected order event type: " + ev.type());
        }
    }

    private void applyPlaced(String chainId, TxEvent ev) {
        BigDecimal rem = toDec(ev.requireBigInt("resting_qty"));
        BigDecimal original = toDec(ev.requireBigInt("original_qty"));
        String status = rem.signum() == 0 ? "FILLED" : (rem.compareTo(original) < 0 ? "PARTIALLY_FILLED" : "OPEN");
        String sql = "INSERT INTO orders (" +
                "chain_id, market_id, order_id, owner, side, limit_price, original_qty, rem_qty, status, " +
                "last_height, last_tx_index, last_event_index) " +
                "VALUES (:chainId, :marketId, :orderId, :owner, :side, :limitPrice, :originalQty, :remQty, :status, " +
                ":h, :tx, :ev) " +
                "ON CONFLICT (chain_id, market_id, order_id) DO UPDATE SET " +
                "owner = EXCLUDED.owner, side = EXCLUDED.side, limit_price = EXCLUDED.limit_price, " +
                "original_qty = EXCLUDED.original_qty, rem_qty = EXCLUDED.rem_qty, status = EXCLUDED.status, " +
                "last_height = EXCLUDED.last_height, last_tx_index = EXCLUDED.last_tx_index, last_event_index = EXCLUDED.last_event_index " +
                "WHERE " + positionGate("orders");
        MapSqlParameterSource p = basePosParams(chainId, ev)
                .addValue("marketId", ev.require("market_id"))
                .addValue("orderId", toDec(ev.requireBigInt("order_id")))
                .addValue("owner", ev.require("owner"))
                .addValue("side", ev.require("side"))
                .addValue("limitPrice", toDec(ev.requireBigInt("limit_price")))
                .addValue("originalQty", original)
                .addValue("remQty", rem)
                .addValue("status", status);
        namedJdbc.update(sql, p);
    }

    private void applyMatchedToMaker(String chainId, TxEvent ev) {
        BigDecimal fill = toDec(ev.requireBigInt("fill_qty"));
        String sql = "UPDATE orders SET " +
                "rem_qty = GREATEST(0, rem_qty - :fill), " +
                "status = CASE WHEN rem_qty <= :fill THEN 'FILLED' ELSE 'PARTIALLY_FILLED' END, " +
                "last_height = :h, last_tx_index = :tx, last_event_index = :ev " +
                "WHERE chain_id = :chainId AND market_id = :marketId AND order_id = :orderId AND " + positionGate("orders");
        MapSqlParameterSource p = basePosParams(chainId, ev)
                .addValue("marketId", ev.require("market_id"))
                .addValue("orderId", toDec(ev.requireBigInt("maker_order_id")))
                .addValue("fill", fill);
        namedJdbc.update(sql, p);
    }

    private void applyCanceled(String chainId, TxEvent ev) {
        String sql = "UPDATE orders SET " +
                "rem_qty = 0, status = 'CANCELLED', " +
                "last_height = :h, last_tx_index = :tx, last_event_index = :ev " +
                "WHERE chain_id = :chainId AND market_id = :marketId AND order_id = :orderId AND " + positionGate("orders");
        MapSqlParameterSource p = basePosParams(chainId, ev)
                .addValue("marketId", ev.require("market_id"))
                .addValue("orderId", toDec(ev.requireBigInt("order_id")));
        namedJdbc.update(sql, p);
    }

    private MapSqlParameterSource basePosParams(String chainId, TxEvent ev) {
        return new MapSqlParameterSource()
                .addValue("chainId", chainId)
                .addValue("h", ev.blockHeight())
                .addValue("tx", ev.txIndex())
                .addValue("ev", ev.eventIndex());
    }

    private String positionGate(String table) {
        // NamedParameterJdbcTemplate resolves :h, :tx, :ev; table-qualified columns avoid ambiguity in upsert
        String cols = table + ".last_height";
        String tcols = table + ".last_tx_index";
        String ecols = table + ".last_event_index";
        return "((" + cols + " < :h) OR (" + cols + " = :h AND " + tcols + " < :tx) OR (" +
                cols + " = :h AND " + tcols + " = :tx AND " + ecols + " < :ev))";
    }

    private BigDecimal toDec(BigInteger v) {
        return new BigDecimal(v);
    }

    public List<Map<String, Object>> findMarketTrades(String chainId, String marketId, int limit, int offset) {
        String sql = "SELECT id, chain_id, market_id, base_denom, quote_denom, maker_order_id, taker_order_id, " +
                "maker_owner, taker_owner, buyer_owner, seller_owner, exec_price, fill_qty, " +
                "block_height, tx_hash, tx_index, msg_index, event_index FROM trades " +
                "WHERE chain_id = ? AND market_id = ? " +
                "ORDER BY block_height DESC, tx_index DESC, event_index DESC LIMIT ? OFFSET ?";
        return jdbc.queryForList(sql, chainId, marketId, limit, offset);
    }

    public List<Map<String, Object>> findOrderbookLevels(String chainId, String marketId, String side, int depth) {
        String orderDir = "BUY".equals(side) ? "DESC" : "ASC";
        String sql = "SELECT limit_price AS price, COALESCE(SUM(rem_qty), 0) AS total_qty FROM orders " +
                "WHERE chain_id = ? AND market_id = ? AND side = ? AND status IN ('OPEN', 'PARTIALLY_FILLED') AND rem_qty > 0 " +
                "GROUP BY limit_price ORDER BY limit_price " + orderDir + " LIMIT ?";
        List<Map<String, Object>> rows = jdbc.queryForList(sql, chainId, marketId, side, depth);
        List<Map<String, Object>> out = new java.util.ArrayList<>();
        for (Map<String, Object> r : rows) {
            BigDecimal price = (BigDecimal) r.get("price");
            BigDecimal totalQty = (BigDecimal) r.get("total_qty");
            Map<String, Object> level = new java.util.LinkedHashMap<>();
            level.put("price", price.toPlainString());
            level.put("total_qty", totalQty.toPlainString());
            out.add(level);
        }
        return out;
    }

    public List<Map<String, Object>> findAccountOrders(String chainId, String address, String marketId) {
        String baseCols = "SELECT chain_id, market_id, order_id, owner, side, limit_price, original_qty, rem_qty, status, " +
                "last_height, last_tx_index, last_event_index FROM orders ";
        if (marketId == null) {
            return jdbc.queryForList(baseCols + "WHERE chain_id = ? AND owner = ? ORDER BY market_id ASC, order_id DESC",
                    chainId, address);
        }
        return jdbc.queryForList(baseCols + "WHERE chain_id = ? AND owner = ? AND market_id = ? ORDER BY market_id ASC, order_id DESC",
                chainId, address, marketId);
    }

    public List<Map<String, Object>> findAccountTrades(String chainId, String address, int limit) {
        String sql = "SELECT id, chain_id, market_id, base_denom, quote_denom, maker_order_id, taker_order_id, " +
                "maker_owner, taker_owner, buyer_owner, seller_owner, exec_price, fill_qty, " +
                "block_height, tx_hash, tx_index, msg_index, event_index FROM trades " +
                "WHERE chain_id = ? AND (buyer_owner = ? OR seller_owner = ?) " +
                "ORDER BY block_height DESC, tx_index DESC, event_index DESC LIMIT ?";
        return jdbc.queryForList(sql, chainId, address, address, limit);
    }

    public List<String> findMarkets(String chainId) {
        return jdbc.queryForList(
                "SELECT market_id FROM orders WHERE chain_id = ? UNION SELECT market_id FROM trades WHERE chain_id = ? ORDER BY market_id",
                String.class, chainId, chainId);
    }

    public long countTrades(String chainId) {
        Long n = jdbc.query("SELECT COUNT(*) FROM trades WHERE chain_id = ?", rs -> rs.next() ? rs.getLong(1) : 0L, chainId);
        return n == null ? 0L : n;
    }
}
