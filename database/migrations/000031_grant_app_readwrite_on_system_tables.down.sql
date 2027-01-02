DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'app_readwrite') THEN
        REVOKE SELECT, INSERT, UPDATE, DELETE ON idempotency_keys, outbox FROM app_readwrite;
        REVOKE SELECT, INSERT, UPDATE ON realtime_stream_sequences FROM app_readwrite;
    END IF;
END
$$;
