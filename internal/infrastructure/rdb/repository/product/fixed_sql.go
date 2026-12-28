package product

const (
	countProductsSQL = `
SELECT
    COUNT(*) AS total_count,
    COUNT(*) FILTER (WHERE published_at IS NOT NULL) AS published_count
FROM products`
)
