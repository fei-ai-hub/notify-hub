-- Web UI administrator credential. The password seeded from the environment
-- or built-in default is temporary and must_change_password forces the user to
-- replace it on first login.
CREATE TABLE IF NOT EXISTS users (
    id                   INTEGER PRIMARY KEY CHECK (id = 1),
    username             TEXT NOT NULL UNIQUE,
    password_hash        TEXT NOT NULL,
    must_change_password INTEGER NOT NULL DEFAULT 0,
    bootstrap_hash       TEXT NOT NULL DEFAULT '',
    password_updated_at  TEXT NOT NULL,
    created_at           TEXT NOT NULL,
    updated_at           TEXT NOT NULL
);
