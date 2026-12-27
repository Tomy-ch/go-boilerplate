
-- === source: database/dml/repository/inquiry/insert_inquiry.sql ===
-- name: CreateInquiryIfAbsent :one
-- 利用者の問い合わせが無ければ 1 件登録し、既にあればその行をそのまま返す。
-- 一意インデックス（inquiries_user_id_unique）が単一文の中で裁定するため、同一利用者への並行した
-- 作成が競合しても一意制約違反を上げない。存在確認と作成を分けると、その間に他の要求が作った場合に
-- 23505 でトランザクションごと中断してしまい、同じトランザクションの中では続けられなくなる。
-- 衝突時に user_id を同じ値で書き戻すのは、DO NOTHING では RETURNING が行を返さないため。
INSERT INTO inquiries (
    id,
    user_id
) VALUES
    (
        sqlc.arg('id'),
        sqlc.arg('user_id')
    )
ON CONFLICT ON CONSTRAINT inquiries_user_id_unique DO UPDATE
    SET
        user_id = excluded.user_id
RETURNING sqlc.embed(inquiries);

-- === source: database/dml/repository/inquiry/lock_inquiry_by_id.sql ===
-- name: LockInquiryByID :one
-- ID から問い合わせを 1 件、悲観ロック（FOR UPDATE）して取得する。存在しない場合は 0 行（NotFound）。
-- 取得位置の不変条件は docs/spec/usecase/inquiry.md の「追加のロックの順」を参照
-- （ADR-0036 (ordered-pessimistic-row-locks)）。
SELECT sqlc.embed(i)
FROM inquiries AS i
WHERE i.id = sqlc.arg('id')
FOR UPDATE;

-- === source: database/dml/repository/inquiry/select_inquiries_for_operator.sql ===
-- name: ListInquiriesForOperatorFirst :many
-- 運営向けに問い合わせを (updated_at DESC, id DESC) の安定順で先頭ページ取得する。
SELECT sqlc.embed(i)
FROM inquiries AS i
ORDER BY i.updated_at DESC, i.id DESC
LIMIT sqlc.arg('page_size');

-- name: ListInquiriesForOperatorAfter :many
-- 同上を cursor（updated_at, id）より後ろから取得する。複合 cursor の比較は行値式で行い、
-- updated_at が同値の行を id で決着させる（先頭ページと同じ全順序を保つ）。
SELECT sqlc.embed(i)
FROM inquiries AS i
-- 2 番目の要素だけ明示的にキャストする。キャストが無いと sqlc は行値式の 2 要素目の型を推論できず、
-- 1 要素目（timestamptz）を流用した引数を生成する。1 要素目にもキャストを付けると
-- sqlc.yaml の pg_catalog.timestamptz 上書きから外れ pgtype へ落ちるため、こちらは付けない。
WHERE (i.updated_at, i.id) < (sqlc.arg('cursor_updated_at'), sqlc.arg('cursor_id')::UUID)
ORDER BY i.updated_at DESC, i.id DESC
LIMIT sqlc.arg('page_size');

-- === source: database/dml/repository/inquiry/select_inquiry_by_id.sql ===
-- name: GetInquiryByID :one
-- 問い合わせを 1 件取得する。存在しない場合は 0 行（NotFound）。
SELECT sqlc.embed(i)
FROM inquiries AS i
WHERE i.id = sqlc.arg('id');

-- === source: database/dml/repository/inquiry/select_inquiry_by_user_id.sql ===
-- name: GetInquiryByUserID :one
-- 利用者の問い合わせを 1 件取得する。利用者 1 人につき高々 1 件（inquiries_user_id_unique）。
-- 存在しない場合は 0 行（NotFound）。
SELECT sqlc.embed(i)
FROM inquiries AS i
WHERE i.user_id = sqlc.arg('user_id');

-- === source: database/dml/repository/inquiry/select_user_ids_with_inquiries.sql ===
-- name: ListUserIDsWithInquiries :many
-- 与えたユーザー ID のうち、問い合わせを開始したか、メッセージを送ったものを重複なく返す。
-- author_kind で絞らないこと。運営の返信も author_subject_id で users を参照する。
SELECT i.user_id
FROM inquiries AS i
WHERE i.user_id = ANY(sqlc.arg('user_ids')::UUID[])
UNION
SELECT im.author_subject_id
FROM inquiry_messages AS im
WHERE im.author_subject_id = ANY(sqlc.arg('user_ids')::UUID[]);

-- === source: database/dml/repository/inquiry/update_inquiry.sql ===
-- name: TouchInquiry :exec
-- 最後にメッセージが追加された日時を書き込む。後退させない判断はドメインが行う。
UPDATE inquiries
SET updated_at = sqlc.arg('updated_at')
WHERE id = sqlc.arg('id');
