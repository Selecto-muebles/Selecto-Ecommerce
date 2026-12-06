-- Additive: per-account login throttling and per-recipient mail throttling.
-- login_failures is keyed by the normalized email that was attempted, whether or
-- not an account exists, so lockouts do not reveal which addresses are registered.
CREATE TABLE IF NOT EXISTS login_failures (
    email TEXT PRIMARY KEY CHECK (email = lower(email) AND LENGTH(email) <= 320),
    failures INTEGER NOT NULL DEFAULT 0 CHECK (failures >= 0),
    window_started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_until TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_login_failures_window ON login_failures (window_started_at);

-- Lets the API count recent messages per recipient and template cheaply.
CREATE INDEX IF NOT EXISTS idx_email_outbox_recipient_template
    ON email_outbox (lower(recipient), template, created_at DESC);

-- Registration with an existing address answers like a new account and mails the
-- owner instead of revealing that the address is registered.
ALTER TABLE email_outbox DROP CONSTRAINT IF EXISTS email_outbox_template_check;
ALTER TABLE email_outbox ADD CONSTRAINT email_outbox_template_check CHECK (template IN (
    'verify_email','password_reset','order_created','payment_status','shipment_status',
    'newsletter_unsubscribe','withdrawal_ack','withdrawal_update','payment_review_alert',
    'account_exists'
)) NOT VALID;
