-- Additive: per-account login throttling and per-recipient mail throttling.
-- Fail fast instead of queueing order traffic behind a long-held lock; the deploy retries.
SET LOCAL lock_timeout = '5s';

-- login_failures is keyed by the normalized email that was attempted plus the client
-- network (IPv4 address or IPv6 /64), whether or not an account exists: lockouts do not
-- reveal which addresses are registered, and a third party cannot lock the owner out
-- from another network.
CREATE TABLE IF NOT EXISTS login_failures (
    attempt_key TEXT PRIMARY KEY CHECK (attempt_key = lower(attempt_key) AND LENGTH(attempt_key) <= 400),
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

-- Admin tokens issued before this release could last 72 hours. Bumping the session
-- version signs every admin out once, so all admin sessions follow the 8-hour limit.
UPDATE users SET session_version = session_version + 1 WHERE role = 'admin';
