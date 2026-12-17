DROP INDEX IF EXISTS idx_notifications_idempotency_key;
CREATE UNIQUE INDEX idx_notifications_idempotency_key_scope
    ON notifications(COALESCE(application_id, ''), idempotency_key)
    WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';
