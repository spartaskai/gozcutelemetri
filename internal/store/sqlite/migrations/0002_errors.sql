-- Requests that were answered with an error, by who asked for what. The clients of the monitored servers
-- write most of the texts. An empty text was not in the log.
CREATE TABLE error_totals (
    agent_id  INTEGER NOT NULL REFERENCES agents (id),
    start     INTEGER NOT NULL,
    client    TEXT    NOT NULL,
    -- 1 when the bucket was full: method, host and path were left out, and for a new client its address too.
    folded    INTEGER NOT NULL,
    source    TEXT    NOT NULL,
    status    INTEGER NOT NULL,
    method    TEXT    NOT NULL,
    host      TEXT    NOT NULL,
    path      TEXT    NOT NULL,
    requests  INTEGER NOT NULL,
    first_ms  INTEGER NOT NULL,
    last_ms   INTEGER NOT NULL,
    PRIMARY KEY (agent_id, start, client, folded, source, status, method, host, path)
) WITHOUT ROWID;
