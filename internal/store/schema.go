package store

// schemaVersion is the PRAGMA user_version of a database holding schema.
const schemaVersion = 1

const schema = `
CREATE TABLE polls (
    seq           INTEGER PRIMARY KEY AUTOINCREMENT,
    id            TEXT NOT NULL UNIQUE,
    title         TEXT NOT NULL,
    network       TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    access_token  TEXT NOT NULL,
    closed        INTEGER NOT NULL DEFAULT 0,
    chain         TEXT NOT NULL,
    height        TEXT NOT NULL,
    valset_at     INTEGER NOT NULL,
    created_at    INTEGER NOT NULL
) STRICT;

-- A validator that leaves the valset stays, inactive, so that its answers
-- count again if it returns.
CREATE TABLE validators (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    poll_id TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    address TEXT NOT NULL,
    moniker TEXT NOT NULL,
    power   INTEGER NOT NULL,
    active  INTEGER NOT NULL
) STRICT;
CREATE INDEX validators_poll ON validators (poll_id);

CREATE TABLE slots (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    poll_id TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    at      INTEGER NOT NULL,
    UNIQUE (poll_id, at)
) STRICT;

CREATE TABLE answers (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    poll_id      TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    validator_id INTEGER NOT NULL REFERENCES validators (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    name_key     TEXT NOT NULL,
    token_hash   TEXT NOT NULL,
    updated_at   INTEGER NOT NULL,
    UNIQUE (poll_id, validator_id, name_key),
    UNIQUE (poll_id, token_hash)
) STRICT;

-- One row per Yes; a missing row is a No.
CREATE TABLE answer_slots (
    answer_id INTEGER NOT NULL REFERENCES answers (id) ON DELETE CASCADE,
    slot_id   INTEGER NOT NULL REFERENCES slots (id) ON DELETE CASCADE,
    PRIMARY KEY (answer_id, slot_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX answer_slots_slot ON answer_slots (slot_id);
`
