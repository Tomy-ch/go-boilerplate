
-- === source: database/dml/command_service/product/select_discontinue_affected_carts.sql ===
-- name: SelectDiscontinueAffectedCarts :many
-- 廃番の影響を受けるカートの件数を、クーポンの受給者ごとに返す。ゲストのカートと退会済みユーザーの
-- カートは受給者がいないため、受給者が NULL の 1 行にまとまる。cart_count の合計が影響カートの件数になる。
-- 1 文で返すのは、カートの件数と受給者を同じ時点の明細から求めるため。
-- 期限切れを決めるのは Cart.IsExpired で、expires_at の条件はその否定の実行形である。
SELECT
    u.id AS recipient_user_id,
    COUNT(*) AS cart_count
FROM cart_items AS ci
INNER JOIN carts AS c ON ci.cart_id = c.id
LEFT JOIN users AS u ON c.user_id = u.id AND u.deleted_at IS NULL
WHERE ci.product_id = sqlc.arg('product_id')
    AND c.expires_at >= sqlc.arg('now')
GROUP BY u.id;
