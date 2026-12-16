CREATE TABLE IF NOT EXISTS applications (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

INSERT INTO applications (id, name, created_at, updated_at)
SELECT id, name, created_at, created_at FROM send_keys;

CREATE TABLE send_keys_new (
    id               TEXT PRIMARY KEY,
    application_id   TEXT NOT NULL REFERENCES applications(id),
    name             TEXT NOT NULL,
    key_hash         TEXT NOT NULL UNIQUE,
    key_hint         TEXT NOT NULL,
    allowed_channels TEXT NOT NULL DEFAULT '[]',
    expires_at       TEXT,
    created_at       TEXT NOT NULL,
    UNIQUE(application_id, name)
);

INSERT INTO send_keys_new
    (id, application_id, name, key_hash, key_hint, allowed_channels, expires_at, created_at)
SELECT id, id, name, key_hash, key_hint, allowed_channels, expires_at, created_at
FROM send_keys;

DROP TABLE send_keys;
ALTER TABLE send_keys_new RENAME TO send_keys;

ALTER TABLE notifications ADD COLUMN application_id TEXT REFERENCES applications(id);
CREATE INDEX IF NOT EXISTS idx_notifications_application_id ON notifications(application_id);
