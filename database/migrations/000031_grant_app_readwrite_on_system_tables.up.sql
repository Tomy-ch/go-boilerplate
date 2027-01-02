DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'app_readwrite') THEN
        CREATE ROLE app_readwrite NOLOGIN;
    END IF;
EXCEPTION
    WHEN duplicate_object OR unique_violation THEN NULL;
END
$$;

GRANT SELECT, INSERT, UPDATE ON realtime_stream_sequences TO app_readwrite;
GRANT SELECT, INSERT, UPDATE, DELETE ON idempotency_keys, outbox TO app_readwrite;
