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
