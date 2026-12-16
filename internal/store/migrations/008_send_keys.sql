CREATE TABLE IF NOT EXISTS send_keys (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    key_hash         TEXT NOT NULL UNIQUE,
    key_hint         TEXT NOT NULL,
    allowed_channels TEXT NOT NULL DEFAULT '[]',
    created_at       TEXT NOT NULL
);
