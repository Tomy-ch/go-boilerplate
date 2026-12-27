-- name: FindSubjectsByUserID :many
SELECT DISTINCT ui.subject
FROM user_identities AS ui
WHERE ui.user_id = sqlc.arg('user_id_param')
ORDER BY ui.subject;
