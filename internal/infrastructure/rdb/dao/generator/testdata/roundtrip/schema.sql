CREATE TYPE sample_kind AS ENUM ('active', 'inactive');

CREATE TABLE type_samples (
    id uuid NOT NULL,
    amount numeric(38, 18),
    occurred_at timestamptz,
    occurred_at_millis timestamptz(3),
    occurred_on date,
    kind sample_kind,
    doc jsonb,
    raw bytea,
    uuids uuid [],
    texts text [],
    smalls smallint [],
    default_integer integer DEFAULT 7,
    default_boolean boolean DEFAULT true,
    default_text text DEFAULT 'default',
    default_texts text [] DEFAULT '{fallback}',
    source text,
    source_upper text GENERATED ALWAYS AS (upper(source)) STORED,
    source_length integer GENERATED ALWAYS AS (length(source)) STORED,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT type_samples_id_primary PRIMARY KEY (id)
);

CREATE TABLE nullable_time_samples (
    id uuid NOT NULL,
    created_at timestamptz DEFAULT now(),
    updated_at timestamptz DEFAULT now(),
    CONSTRAINT nullable_time_samples_id_primary PRIMARY KEY (id)
);

CREATE TABLE accounts (
    id bigint PRIMARY KEY,
    owner_id bigint
);

CREATE TABLE transfers (
    id bigint PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES accounts (id),
    approver_id bigint REFERENCES accounts (id),
    approver_key bigint REFERENCES accounts (id),
    approver_tx_id bigint REFERENCES accounts (id),
    account__id bigint NOT NULL DEFAULT 0,
    table_id bigint REFERENCES accounts (id),
    table_name_id bigint REFERENCES accounts (id),
    with_context_id bigint REFERENCES accounts (id)
);
