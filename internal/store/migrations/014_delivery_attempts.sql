CREATE TABLE delivery_attempts (
    delivery_id TEXT NOT NULL REFERENCES deliveries(id) ON DELETE CASCADE,
    attempt     INTEGER NOT NULL,
    status      TEXT NOT NULL,
    error       TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL,
    finished_at TEXT,
    PRIMARY KEY (delivery_id, attempt)
);

INSERT INTO delivery_attempts (delivery_id, attempt, status, error, started_at, finished_at)
SELECT id, 1, status, error, created_at, finished_at FROM deliveries;
