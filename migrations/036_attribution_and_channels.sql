-- Additive: where each sale came from, the connected external accounts and the
-- data read from them. Nothing here changes orders, payments or stock.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS order_attribution (
    order_id INTEGER PRIMARY KEY REFERENCES orders(id) ON DELETE CASCADE,
    utm_source TEXT NOT NULL DEFAULT '',
    utm_medium TEXT NOT NULL DEFAULT '',
    utm_campaign TEXT NOT NULL DEFAULT '',
    utm_content TEXT NOT NULL DEFAULT '',
    utm_term TEXT NOT NULL DEFAULT '',
    utm_id TEXT NOT NULL DEFAULT '',
    fbclid TEXT NOT NULL DEFAULT '',
    fbc TEXT NOT NULL DEFAULT '',
    fbp TEXT NOT NULL DEFAULT '',
    landing_path TEXT NOT NULL DEFAULT '',
    referrer_host TEXT NOT NULL DEFAULT '',
    captured_at TIMESTAMPTZ,
    -- Needed only to report the purchase; cleared afterwards.
    client_ip TEXT NOT NULL DEFAULT '',
    client_user_agent TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_order_attribution_campaign ON order_attribution (utm_campaign) WHERE utm_campaign <> '';

CREATE TABLE IF NOT EXISTS integration_connections (
    provider TEXT PRIMARY KEY CHECK (provider IN ('mercadolibre', 'meta')),
    status TEXT NOT NULL CHECK (status IN ('connected', 'reconnect')),
    external_id TEXT NOT NULL,
    account_name TEXT NOT NULL DEFAULT '',
    encrypted_access BYTEA NOT NULL,
    encrypted_refresh BYTEA,
    expires_at TIMESTAMPTZ NOT NULL,
    settings JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(settings) = 'object'),
    sync_state JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(sync_state) = 'object'),
    last_sync_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    connected_by TEXT NOT NULL,
    connected_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS integration_oauth_states (
    state_hash TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    actor_email TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);

-- Mercado Libre sales. No buyer data is stored.
CREATE TABLE IF NOT EXISTS ml_orders (
    id BIGINT PRIMARY KEY,
    seller_id TEXT NOT NULL,
    status TEXT NOT NULL,
    sold_at TIMESTAMPTZ NOT NULL,
    total_cents BIGINT NOT NULL CHECK (total_cents >= 0),
    refunded_cents BIGINT NOT NULL DEFAULT 0 CHECK (refunded_cents >= 0),
    currency TEXT NOT NULL,
    shipping_id BIGINT,
    checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_ml_orders_sold ON ml_orders (seller_id, sold_at);

CREATE TABLE IF NOT EXISTS ml_order_items (
    order_id BIGINT NOT NULL REFERENCES ml_orders(id) ON DELETE CASCADE,
    line INTEGER NOT NULL,
    item_id TEXT NOT NULL,
    variation_id TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL,
    sku TEXT NOT NULL DEFAULT '',
    quantity INTEGER NOT NULL CHECK (quantity > 0),
    unit_price_cents BIGINT NOT NULL,
    -- NULL when Mercado Libre did not report the fee.
    fee_cents BIGINT,
    PRIMARY KEY (order_id, line)
);
CREATE INDEX IF NOT EXISTS idx_ml_order_items_listing ON ml_order_items (item_id, variation_id);

-- A shipment can carry several orders: its cost is stored once.
CREATE TABLE IF NOT EXISTS ml_shipments (
    id BIGINT PRIMARY KEY,
    seller_cost_cents BIGINT,
    attempts INTEGER NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS ml_listing_links (
    item_id TEXT NOT NULL,
    variation_id TEXT NOT NULL DEFAULT '',
    product_id INTEGER NOT NULL REFERENCES products(id) ON DELETE CASCADE,
    linked_by TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (item_id, variation_id)
);

CREATE TABLE IF NOT EXISTS product_costs (
    product_id INTEGER PRIMARY KEY REFERENCES products(id) ON DELETE CASCADE,
    cost_cents BIGINT NOT NULL CHECK (cost_cents > 0),
    updated_by TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Purchases reported to Meta from the server, at most once per order.
CREATE TABLE IF NOT EXISTS meta_purchase_events (
    order_id INTEGER PRIMARY KEY REFERENCES orders(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('pending', 'sent', 'skipped', 'failed')),
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error TEXT NOT NULL DEFAULT '',
    sent_at TIMESTAMPTZ
);

-- One row per ad and day. NULL means Meta did not report that figure.
CREATE TABLE IF NOT EXISTS meta_insights_daily (
    ad_account_id TEXT NOT NULL,
    day DATE NOT NULL,
    ad_id TEXT NOT NULL,
    ad_name TEXT NOT NULL,
    adset_id TEXT NOT NULL,
    campaign_id TEXT NOT NULL,
    campaign_name TEXT NOT NULL,
    currency TEXT NOT NULL,
    spend_cents BIGINT NOT NULL,
    impressions BIGINT,
    clicks BIGINT,
    landing_views BIGINT,
    product_views BIGINT,
    carts BIGINT,
    checkouts BIGINT,
    purchases BIGINT,
    purchase_value_cents BIGINT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (ad_account_id, day, ad_id)
);
