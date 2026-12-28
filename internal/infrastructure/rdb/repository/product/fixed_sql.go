package product

const (
	countProductsSQL = `
SELECT
    COUNT(*) AS total_count,
    COUNT(*) FILTER (WHERE published_at IS NOT NULL) AS published_count
FROM products`

	lockProductsByIDsSQL = `
SELECT
    p.id,
    p.name,
    p.description,
    p.price,
    p.quantity,
    p.stock_warning_threshold,
    p.status_id,
    p.category_id,
    p.published_at,
    p.lock_version,
    p.created_at,
    p.updated_at,
    p.discontinued_at,
    ps.name AS status_name,
    pc.name AS category_name
FROM products AS p
INNER JOIN product_statuses AS ps ON p.status_id = ps.id
INNER JOIN product_categories AS pc ON p.category_id = pc.id
WHERE p.id = ANY($1::UUID[])
ORDER BY p.id
FOR UPDATE OF p`

	updateProductSQL = `
UPDATE products
SET
    name = $1,
    description = $2,
    price = $3,
    quantity = $4,
    stock_warning_threshold = $5,
    status_id = $6,
    category_id = $7,
    published_at = $8,
    discontinued_at = $9,
    lock_version = products.lock_version + 1,
    updated_at = NOW()
WHERE products.id = $10
    AND products.lock_version = $11
RETURNING products.lock_version`
)
