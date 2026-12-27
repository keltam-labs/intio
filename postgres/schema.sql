CREATE TABLE IF NOT EXISTS intio_records (
    id            text PRIMARY KEY,
    environment   text NOT NULL,
    company_id    text NOT NULL,
    key           text NOT NULL,
    fingerprint   text NOT NULL,
    ruc           text NOT NULL,
    type          text NOT NULL,
    series        text NOT NULL,
    number        integer NOT NULL,
    digest        text NOT NULL,
    qr            text NOT NULL,
    xml           bytea NOT NULL,
    zip           bytea NOT NULL,
    state         text NOT NULL,
    code          integer NOT NULL,
    message       text NOT NULL,
    observations  text NOT NULL,
    cdr           bytea,
    deadline      timestamptz,
    at_risk       boolean NOT NULL,
    ambiguous     boolean NOT NULL,
    attempts      integer NOT NULL,
    duplicates    integer NOT NULL,
    next_attempt  timestamptz NOT NULL,
    created_at    timestamptz NOT NULL,
    updated_at    timestamptz NOT NULL,
    voided        boolean NOT NULL,
    voids         text NOT NULL,
    reason        text NOT NULL,
    ticket        text NOT NULL,
    lease         text,
    leased_until  timestamptz,
    UNIQUE (environment, company_id, key),
    UNIQUE (environment, ruc, type, series, number)
);

CREATE INDEX IF NOT EXISTS intio_records_open ON intio_records (environment, state, next_attempt)
    WHERE state IN ('queued', 'sending', 'waiting', 'uncertain');

CREATE UNIQUE INDEX IF NOT EXISTS intio_records_void ON intio_records (voids)
    WHERE voids <> '' AND state NOT IN ('rejected', 'expired');

CREATE INDEX IF NOT EXISTS intio_records_voids ON intio_records (voids, created_at) WHERE voids <> '';

CREATE TABLE IF NOT EXISTS intio_events (
    id            text PRIMARY KEY,
    sequence      bigint GENERATED ALWAYS AS IDENTITY,
    type          text NOT NULL,
    environment   text NOT NULL,
    company_id    text NOT NULL,
    record_id     text NOT NULL,
    voids         text NOT NULL,
    number_type   text NOT NULL,
    series        text NOT NULL,
    number        integer NOT NULL,
    code          integer NOT NULL,
    message       text NOT NULL,
    at            timestamptz NOT NULL,
    leased_until  timestamptz
);

CREATE INDEX IF NOT EXISTS intio_events_pending ON intio_events (environment, sequence);

CREATE TABLE IF NOT EXISTS intio_pauses (
    environment   text NOT NULL,
    company_id    text NOT NULL,
    until         timestamptz NOT NULL,
    PRIMARY KEY (environment, company_id)
);
