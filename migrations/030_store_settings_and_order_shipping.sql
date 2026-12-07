-- Additive: commercial settings editable from the admin (one row) and the shipping fee
-- charged with each order. orders.total keeps meaning "amount charged" and now includes
-- shipping_fee; existing orders get shipping_fee = 0, so their total is their subtotal.
-- Fail fast instead of queueing order traffic behind a long-held lock; the deploy retries.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS store_settings (
    id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    support_email TEXT NOT NULL DEFAULT '' CHECK (LENGTH(support_email) <= 254),
    support_whatsapp TEXT NOT NULL DEFAULT '' CHECK (support_whatsapp ~ '^([0-9]{10,15})?$'),
    support_hours TEXT NOT NULL DEFAULT '' CHECK (CHAR_LENGTH(support_hours) <= 120),
    delivery_timing TEXT NOT NULL DEFAULT '' CHECK (CHAR_LENGTH(delivery_timing) <= 160),
    free_shipping_postal_ranges JSONB NOT NULL DEFAULT '[]'::jsonb
        CHECK (jsonb_typeof(free_shipping_postal_ranges) = 'array' AND jsonb_array_length(free_shipping_postal_ranges) <= 50),
    out_of_zone_shipping_fee NUMERIC(12, 2) NOT NULL DEFAULT 0
        CHECK (out_of_zone_shipping_fee >= 0 AND out_of_zone_shipping_fee <= 1000000),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by TEXT NOT NULL DEFAULT ''
);

-- The default row reproduces today's behaviour: free shipping to the whole country.
INSERT INTO store_settings (id) VALUES (TRUE) ON CONFLICT (id) DO NOTHING;

-- A constant default keeps this metadata-only on PostgreSQL 11+.
ALTER TABLE orders ADD COLUMN IF NOT EXISTS shipping_fee NUMERIC(12, 2) NOT NULL DEFAULT 0;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'orders_shipping_fee_check') THEN
        -- NOT VALID: existing rows already hold shipping_fee = 0; new rows are checked.
        ALTER TABLE orders ADD CONSTRAINT orders_shipping_fee_check
            CHECK (shipping_fee >= 0 AND shipping_fee <= total) NOT VALID;
    END IF;
END $$;
