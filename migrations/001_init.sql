CREATE TABLE IF NOT EXISTS market_events (
    seq            BIGSERIAL   PRIMARY KEY,
    best_bid_price BIGINT      NOT NULL,
    best_bid_qty   BIGINT      NOT NULL,
    has_bid        BOOLEAN     NOT NULL,
    best_ask_price BIGINT      NOT NULL,
    best_ask_qty   BIGINT      NOT NULL,
    has_ask        BOOLEAN     NOT NULL,
    trade_count    INT         NOT NULL,
    payload        JSONB       NOT NULL,
    occurred_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS trades (
    id             BIGSERIAL   PRIMARY KEY,
    maker_order_id BIGINT      NOT NULL,
    taker_order_id BIGINT      NOT NULL,
    price          BIGINT      NOT NULL,
    qty            BIGINT      NOT NULL,
    executed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_trades_executed_at ON trades (executed_at DESC);