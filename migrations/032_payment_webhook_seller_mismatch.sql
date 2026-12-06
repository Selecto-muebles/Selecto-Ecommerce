-- Additive: the payments service reports an approved payment of one of our orders that
-- another Mercado Pago account collected with status 'seller_mismatch'. The webhook
-- records the event and opens a manual review without touching the order.
-- Fail fast instead of queueing order traffic behind a long-held lock; the deploy retries.
SET LOCAL lock_timeout = '5s';

ALTER TABLE payment_webhook_events DROP CONSTRAINT IF EXISTS payment_webhook_events_status_check;
ALTER TABLE payment_webhook_events ADD CONSTRAINT payment_webhook_events_status_check
    CHECK (status IN ('paid', 'failed', 'cancelled', 'seller_mismatch')) NOT VALID;
