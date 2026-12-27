
-- === source: database/dml/command_service/product/select_discontinue_affected_carts.sql ===
-- name: SelectDiscontinueAffectedCarts :many
-- 廃番の影響を受けるカートを 1 行ずつ、クーポンの受給者のユーザー ID とともに返す。ゲストのカートと
-- 退会済みユーザーのカートは受給者がいないため NULL になる。行数がカートの件数を表す。
-- 1 文で返すのは、カートの件数と受給者を同じ時点の明細から求めるため。
-- 1 ユーザーが持つカートは 1 つ（carts_user_id_unique）なので、受給者は重複しない。
-- 期限切れを決めるのは Cart.IsExpired で、expires_at の条件はその否定の実行形である。
SELECT u.id AS recipient_user_id
FROM cart_items AS ci
INNER JOIN carts AS c ON ci.cart_id = c.id
LEFT JOIN users AS u ON c.user_id = u.id AND u.deleted_at IS NULL
WHERE ci.product_id = sqlc.arg('product_id')
    AND c.expires_at >= sqlc.arg('now');
