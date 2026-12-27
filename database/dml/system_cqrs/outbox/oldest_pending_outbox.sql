-- name: OldestPendingOutbox :one
-- 指定チャネルの最古 pending 行の created_at を返す。pending 行が無ければ 0 行を返す。
-- バックオフ中の行も対象。lag の定義は docs/design/outbox.md の outbox.lag_seconds を参照。
SELECT created_at
FROM outbox
WHERE status = 'pending'
    AND delivery_channel = $1
ORDER BY created_at
LIMIT 1;
