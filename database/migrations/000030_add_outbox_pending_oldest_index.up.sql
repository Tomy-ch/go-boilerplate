CREATE INDEX CONCURRENTLY outbox_pending_oldest_idx ON outbox (delivery_channel, created_at) WHERE status = 'pending';
