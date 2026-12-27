-- name: CountDiscontinueImpactCartsAndUsers :one
-- 廃番の影響を受けるカートの件数と、クーポンの受給対象になる確定済みユーザーの数を返す。
-- 1 文で数えるのは、2 つの件数を同じ時点の明細から求めるため。分けると、間に入った明細で受給者数が
-- カート数を上回り得る。
-- 実行側の SelectDiscontinueAffectedCarts と同じ条件を持つ。片方だけを変えてはならない。
-- 期限切れを決めるのは Cart.IsExpired で、expires_at の条件はその否定の実行形である。
SELECT
    COUNT(*) AS affected_cart_count,
    COUNT(u.id) AS affected_user_count
FROM cart_items AS ci
INNER JOIN carts AS c ON ci.cart_id = c.id
LEFT JOIN users AS u ON c.user_id = u.id AND u.deleted_at IS NULL
WHERE ci.product_id = sqlc.arg('product_id')
    AND c.expires_at >= sqlc.arg('now');
