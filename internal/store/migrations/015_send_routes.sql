CREATE TABLE send_routes (
    id             TEXT PRIMARY KEY,
    application_id TEXT NOT NULL REFERENCES applications(id),
    name           TEXT NOT NULL,
    enabled        INTEGER NOT NULL DEFAULT 1,
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL,
    UNIQUE(application_id, name)
);

CREATE INDEX idx_send_routes_application_id ON send_routes(application_id);

CREATE TABLE send_route_channels (
    route_id     TEXT NOT NULL REFERENCES send_routes(id) ON DELETE CASCADE,
    channel_id   TEXT NOT NULL REFERENCES channels(id),
    min_severity TEXT NOT NULL DEFAULT 'info',
    PRIMARY KEY (route_id, channel_id)
);

CREATE INDEX idx_send_route_channels_channel_id ON send_route_channels(channel_id);

ALTER TABLE send_keys ADD COLUMN route_id TEXT REFERENCES send_routes(id);
CREATE INDEX idx_send_keys_route_id ON send_keys(route_id);

ALTER TABLE notifications ADD COLUMN route_id TEXT REFERENCES send_routes(id);
CREATE INDEX idx_notifications_route_id ON notifications(route_id);

ALTER TABLE deliveries ADD COLUMN skip_reason TEXT NOT NULL DEFAULT '';

DROP INDEX IF EXISTS idx_notifications_idempotency_key_scope;
CREATE UNIQUE INDEX idx_notifications_idempotency_key_scope
    ON notifications(
        CASE
            WHEN route_id IS NOT NULL AND route_id <> '' THEN 'route:' || route_id
            WHEN application_id IS NOT NULL AND application_id <> '' THEN 'application:' || application_id
            ELSE ''
        END,
        idempotency_key
    )
    WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';
