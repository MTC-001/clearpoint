CREATE TABLE IF NOT EXISTS indexer_checkpoint (
    chain_id     VARCHAR(64) PRIMARY KEY,
    last_height  BIGINT NOT NULL,
    updated_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS trades (
    id              BIGSERIAL PRIMARY KEY,
    chain_id        VARCHAR(64) NOT NULL,
    market_id       VARCHAR(64) NOT NULL,
    base_denom      VARCHAR(128) NOT NULL,
    quote_denom     VARCHAR(128) NOT NULL,
    maker_order_id  NUMERIC(38,0) NOT NULL,
    taker_order_id  NUMERIC(38,0) NOT NULL,
    maker_owner     VARCHAR(128) NOT NULL,
    taker_owner     VARCHAR(128) NOT NULL,
    buyer_owner     VARCHAR(128) NOT NULL,
    seller_owner    VARCHAR(128) NOT NULL,
    exec_price      NUMERIC(38,0) NOT NULL,
    fill_qty        NUMERIC(38,0) NOT NULL,
    block_height    BIGINT NOT NULL,
    tx_hash         VARCHAR(80) NOT NULL,
    tx_index        INT NOT NULL,
    msg_index       INT NOT NULL,
    event_index     INT NOT NULL,
    CONSTRAINT uk_trades_chain_tx_event UNIQUE (chain_id, tx_hash, event_index)
);

CREATE INDEX IF NOT EXISTS idx_trades_market_pos
    ON trades (chain_id, market_id, block_height DESC, tx_index DESC, event_index DESC);

CREATE INDEX IF NOT EXISTS idx_trades_buyer
    ON trades (chain_id, buyer_owner, block_height DESC);

CREATE INDEX IF NOT EXISTS idx_trades_seller
    ON trades (chain_id, seller_owner, block_height DESC);

CREATE TABLE IF NOT EXISTS orders (
    chain_id          VARCHAR(64) NOT NULL,
    market_id         VARCHAR(64) NOT NULL,
    order_id          NUMERIC(38,0) NOT NULL,
    owner             VARCHAR(128) NOT NULL,
    side              VARCHAR(16) NOT NULL,
    limit_price       NUMERIC(38,0) NOT NULL,
    original_qty      NUMERIC(38,0) NOT NULL,
    rem_qty           NUMERIC(38,0) NOT NULL,
    status            VARCHAR(20) NOT NULL,
    last_height       BIGINT NOT NULL,
    last_tx_index     INT NOT NULL,
    last_event_index  INT NOT NULL,
    CONSTRAINT pk_orders PRIMARY KEY (chain_id, market_id, order_id)
);

CREATE INDEX IF NOT EXISTS idx_orders_owner
    ON orders (chain_id, owner, market_id);

CREATE INDEX IF NOT EXISTS idx_orders_book
    ON orders (chain_id, market_id, side, status, limit_price);
