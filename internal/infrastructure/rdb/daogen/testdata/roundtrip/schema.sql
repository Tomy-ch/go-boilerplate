CREATE TYPE sample_kind AS ENUM ('active', 'inactive');

CREATE TABLE type_samples (
    id uuid NOT NULL,
    amount numeric(38, 18),
    occurred_at timestamptz,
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
    source text,
    source_upper text GENERATED ALWAYS AS (upper(source)) STORED,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT type_samples_id_primary PRIMARY KEY (id)
);
