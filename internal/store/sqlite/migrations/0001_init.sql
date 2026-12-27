-- Times are Unix seconds unless the name ends in _ms. "start" is the first second of a bucket and
-- "step" its width in seconds.

CREATE TABLE agents (
    id                  INTEGER PRIMARY KEY,
    name                TEXT    NOT NULL UNIQUE,
    key_id              TEXT    NOT NULL UNIQUE,
    key_hash            BLOB    NOT NULL,
    created_at          INTEGER NOT NULL,
    last_seen_ms        INTEGER,
    newest_record_ms    INTEGER,
    clock_offset_ms     INTEGER NOT NULL DEFAULT 0,
    out_of_range        INTEGER NOT NULL DEFAULT 0,
    series_refused      INTEGER NOT NULL DEFAULT 0,
    report              TEXT    NOT NULL DEFAULT '{}'
);

-- The last batch stored of each stream. It is written in the transaction that stores the batch.
CREATE TABLE streams (
    agent_id  INTEGER NOT NULL REFERENCES agents (id),
    stream    TEXT    NOT NULL,
    last_seq  INTEGER NOT NULL,
    used_at   INTEGER NOT NULL,
    PRIMARY KEY (agent_id, stream)
) WITHOUT ROWID;

CREATE TABLE http_totals (
    agent_id  INTEGER NOT NULL REFERENCES agents (id),
    step      INTEGER NOT NULL,
    source    TEXT    NOT NULL,
    start     INTEGER NOT NULL,
    class     INTEGER NOT NULL,
    requests  INTEGER NOT NULL,
    bytes     INTEGER NOT NULL,
    PRIMARY KEY (agent_id, step, start, source, class)
) WITHOUT ROWID;

CREATE TABLE latency_counts (
    agent_id  INTEGER NOT NULL REFERENCES agents (id),
    step      INTEGER NOT NULL,
    source    TEXT    NOT NULL,
    start     INTEGER NOT NULL,
    bound     INTEGER NOT NULL,
    requests  INTEGER NOT NULL,
    PRIMARY KEY (agent_id, step, start, source, bound)
) WITHOUT ROWID;

CREATE TABLE series (
    id        INTEGER PRIMARY KEY,
    agent_id  INTEGER NOT NULL REFERENCES agents (id),
    name      TEXT    NOT NULL,
    label     TEXT    NOT NULL,
    UNIQUE (agent_id, name, label)
);

CREATE TABLE metric_totals (
    series_id  INTEGER NOT NULL REFERENCES series (id),
    step       INTEGER NOT NULL,
    start      INTEGER NOT NULL,
    samples    INTEGER NOT NULL,
    total      REAL    NOT NULL,
    last       REAL    NOT NULL,
    last_ms    INTEGER NOT NULL,
    PRIMARY KEY (series_id, step, start)
) WITHOUT ROWID;

CREATE TABLE panel_password (
    id    INTEGER PRIMARY KEY CHECK (id = 1),
    hash  TEXT NOT NULL
);

CREATE TABLE sessions (
    token_hash  BLOB    PRIMARY KEY,
    expires_at  INTEGER NOT NULL
) WITHOUT ROWID;
