-- Orders an admin force-cancelled before this change kept their active Mercado
-- Pago preference, so a late approved payment revived them. Drop it so that
-- payment goes to "Pagos en revisión"; the audit row keeps the preference.
-- Fail fast instead of queueing order traffic behind a long-held lock; the deploy retries.
SET LOCAL lock_timeout = '5s';
UPDATE orders o
SET active_payment_preference_id = NULL, active_checkout_url = NULL
WHERE o.status = 'cancelled'
  AND o.active_payment_preference_id IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM audit_logs a
    WHERE a.entity_type = 'order' AND a.entity_id = o.id
      AND a.action = 'order_cancelled' AND (a.metadata->>'forced')::BOOLEAN
  );
