package product

const (
	countImpactCartsAndUsersSQL = `
SELECT
    COUNT(*) AS affected_cart_count,
    COUNT(u.id) AS affected_user_count
FROM cart_items AS ci
INNER JOIN carts AS c ON ci.cart_id = c.id
LEFT JOIN users AS u ON c.user_id = u.id AND u.deleted_at IS NULL
WHERE ci.product_id = $1
    AND c.expires_at >= $2`

	countImpactInProgressPurchasesSQL = `
SELECT COUNT(DISTINCT p.id)
FROM purchases AS p
INNER JOIN purchase_details AS pd ON p.id = pd.purchase_id
INNER JOIN purchase_statuses AS ps ON p.status_id = ps.id
WHERE pd.product_id = $1
    AND NOT (ps.code = ANY($2::SMALLINT[]))`
)
