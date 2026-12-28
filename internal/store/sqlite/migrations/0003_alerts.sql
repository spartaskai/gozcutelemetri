-- What the alert rules found and what is not over yet. The subject is a client, a disk or empty.
CREATE TABLE alert_events (
    agent_id     INTEGER NOT NULL REFERENCES agents (id),
    rule         TEXT    NOT NULL,
    subject      TEXT    NOT NULL,
    opened_at    INTEGER NOT NULL,
    ends_at      INTEGER NOT NULL,
    reported_at  INTEGER,
    PRIMARY KEY (agent_id, rule, subject)
) WITHOUT ROWID;

-- Alerts that wait for the receiver. A delivered alert is deleted.
CREATE TABLE alerts (
    id          TEXT    PRIMARY KEY,
    created_at  INTEGER NOT NULL,
    body        TEXT    NOT NULL,
    attempts    INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;
