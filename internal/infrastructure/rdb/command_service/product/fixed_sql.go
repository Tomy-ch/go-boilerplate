package product

const listAffectedCartsSQL = `
SELECT
    u.id AS recipient_user_id,
    COUNT(*) AS cart_count
FROM cart_items AS ci
INNER JOIN carts AS c ON ci.cart_id = c.id
LEFT JOIN users AS u ON c.user_id = u.id AND u.deleted_at IS NULL
WHERE ci.product_id = $1
    AND c.expires_at >= $2
GROUP BY u.id`
