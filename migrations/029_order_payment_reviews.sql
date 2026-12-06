-- Additive: manual review queue for approved payments that could not be applied to their order.
-- Creates one new table; no existing table is rewritten.
CREATE TABLE IF NOT EXISTS order_payment_reviews (
    id BIGSERIAL PRIMARY KEY,
    order_id INTEGER NOT NULL REFERENCES orders(id),
    reason TEXT NOT NULL CHECK (BTRIM(reason) <> ''),
    payment_key TEXT NOT NULL CHECK (BTRIM(payment_key) <> ''),
    payment_id BIGINT,
    provider TEXT,
    provider_payment_id TEXT,
    amount_cents BIGINT,
    status_at_event TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at TIMESTAMPTZ,
    resolved_by TEXT,
    resolution_note TEXT,
    CONSTRAINT order_payment_reviews_resolution_check
        CHECK (resolved_at IS NULL OR (COALESCE(BTRIM(resolved_by), '') <> '' AND COALESCE(BTRIM(resolution_note), '') <> ''))
);

-- Re-delivery of the same payment event must not open a second review.
CREATE UNIQUE INDEX IF NOT EXISTS idx_order_payment_reviews_event
    ON order_payment_reviews (order_id, reason, payment_key);

CREATE INDEX IF NOT EXISTS idx_order_payment_reviews_open
    ON order_payment_reviews (created_at DESC)
    WHERE resolved_at IS NULL;

-- Allow the internal alert template. NOT VALID keeps the swap metadata-only: existing rows
-- already satisfy the narrower previous list and new rows are still checked.
ALTER TABLE email_outbox DROP CONSTRAINT IF EXISTS email_outbox_template_check;
ALTER TABLE email_outbox ADD CONSTRAINT email_outbox_template_check CHECK (template IN (
    'verify_email','password_reset','order_created','payment_status','shipment_status',
    'newsletter_unsubscribe','withdrawal_ack','withdrawal_update','payment_review_alert'
)) NOT VALID;
