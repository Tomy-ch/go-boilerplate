package summary

const (
	// summarizeByUserIDSQL の canceled_at の条件は、purchase.Purchase の IsCanceled の否定と同じ意味に保ちます。このファイルのほかの 2 つも同じです。
	summarizeByUserIDSQL = `
SELECT
    ps.id AS status_id,
    ps.code AS status_code,
    ps.name AS status_name,
    COUNT(p.id)::BIGINT AS purchase_count,
    COALESCE(SUM(p.total_amount), 0)::BIGINT AS total_amount
FROM purchases AS p
INNER JOIN purchase_statuses AS ps ON p.status_id = ps.id
WHERE p.user_id = $1
    AND p.canceled_at IS NULL
    AND (
        p.ordered_at >= $2
        OR $2 IS NULL
    )
    AND (
        p.ordered_at < $3
        OR $3 IS NULL
    )
GROUP BY ps.id, ps.code, ps.name, ps.sort_key
ORDER BY ps.sort_key ASC`

	sumItemsByUserIDSQL = `
SELECT COALESCE(SUM(pd.unit_price * pd.quantity), 0)::NUMERIC AS items_total
FROM purchase_details AS pd
INNER JOIN purchases AS p ON pd.purchase_id = p.id
WHERE p.user_id = $1
    AND p.canceled_at IS NULL
    AND (
        p.ordered_at >= $2
        OR $2 IS NULL
    )
    AND (
        p.ordered_at < $3
        OR $3 IS NULL
    )`

	summarizeItemsByProductSQL = `
SELECT
    pc.name AS category_name,
    pr.id AS product_id,
    pr.name AS product_name,
    SUM(pd.unit_price * pd.quantity)::NUMERIC AS items_total
FROM purchase_details AS pd
INNER JOIN purchases AS p ON pd.purchase_id = p.id
INNER JOIN products AS pr ON pd.product_id = pr.id
INNER JOIN product_categories AS pc ON pr.category_id = pc.id
WHERE p.user_id = $1
    AND p.canceled_at IS NULL
    AND (
        p.ordered_at >= $2
        OR $2 IS NULL
    )
    AND (
        p.ordered_at < $3
        OR $3 IS NULL
    )
GROUP BY pc.id, pc.name, pc.sort_key, pr.id, pr.name
ORDER BY pc.sort_key ASC, pr.name ASC, pr.id ASC`
)
