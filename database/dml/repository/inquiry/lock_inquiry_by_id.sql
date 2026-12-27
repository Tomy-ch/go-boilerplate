-- name: LockInquiryByID :one
-- ID から問い合わせを 1 件、悲観ロック（FOR UPDATE）して取得する。存在しない場合は 0 行（NotFound）。
-- 取得位置の不変条件は docs/spec/usecase/inquiry.md の「追加のロックの順」を参照
-- （ADR-0036 (ordered-pessimistic-row-locks)）。
SELECT sqlc.embed(i)
FROM inquiries AS i
WHERE i.id = sqlc.arg('id')
FOR UPDATE;
