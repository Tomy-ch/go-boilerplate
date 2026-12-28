package product

const (
	countProductsSQL = `
SELECT
    COUNT(*) AS total_count,
    COUNT(*) FILTER (WHERE published_at IS NOT NULL) AS published_count
FROM products`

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
