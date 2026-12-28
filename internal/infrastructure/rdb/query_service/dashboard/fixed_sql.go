package dashboard

const (
	// canceled_at IS NULL は、Purchase.IsCanceled の否定にあたります。
	// 状態と日時がそろうことは、購入の集約が保証します。
	summarizeSalesSQL = `
SELECT
    COALESCE(SUM(total_amount), 0)::BIGINT AS sales_amount,
    COUNT(id)::BIGINT AS sales_count
FROM purchases
WHERE canceled_at IS NULL
    AND (ordered_at >= $1 OR $1 IS NULL)
    AND (ordered_at < $2 OR $2 IS NULL)`

	countPurchasesByStatusSQL = `
SELECT
    ps.id AS status_id,
    ps.code AS status_code,
    ps.name AS status_name,
    COUNT(p.id)::BIGINT AS purchase_count
FROM purchases AS p
INNER JOIN purchase_statuses AS ps ON p.status_id = ps.id
WHERE (p.ordered_at >= $1 OR $1 IS NULL)
    AND (p.ordered_at < $2 OR $2 IS NULL)
GROUP BY ps.id, ps.code, ps.name, ps.sort_key
ORDER BY ps.sort_key ASC`
)
