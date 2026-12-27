-- name: TouchInquiry :exec
-- 最後にメッセージが追加された日時を書き込む。後退させない判断はドメインが行う。
UPDATE inquiries
SET updated_at = sqlc.arg('updated_at')
WHERE id = sqlc.arg('id');
