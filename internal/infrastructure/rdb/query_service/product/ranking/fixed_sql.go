package ranking

// canceled_at IS NULL は、Purchase.IsCanceled の否定にあたります。
// 状態と日時がそろうことは、購入の集約が保証します。
const (
	listQuantitySQL = `
SELECT
    p.id AS product_id,
    p.name,
    p.price,
    p.published_at,
    SUM(pd.quantity)::BIGINT AS sold_quantity
FROM purchase_details AS pd
INNER JOIN purchases AS pur ON pd.purchase_id = pur.id AND pur.canceled_at IS NULL
INNER JOIN products AS p ON pd.product_id = p.id AND p.published_at IS NOT NULL
WHERE (pur.ordered_at >= $1 OR $1 IS NULL)
    AND (pur.ordered_at < $2 OR $2 IS NULL)
GROUP BY p.id
ORDER BY sold_quantity DESC, p.id ASC
LIMIT $3`

	listAmountSQL = `
SELECT
    p.id AS product_id,
    p.name,
    p.price,
    p.published_at,
    SUM(pd.unit_price * pd.quantity)::NUMERIC AS sales_amount
FROM purchase_details AS pd
INNER JOIN purchases AS pur ON pd.purchase_id = pur.id AND pur.canceled_at IS NULL
INNER JOIN products AS p ON pd.product_id = p.id AND p.published_at IS NOT NULL
WHERE (pur.ordered_at >= $1 OR $1 IS NULL)
    AND (pur.ordered_at < $2 OR $2 IS NULL)
GROUP BY p.id
ORDER BY sales_amount DESC, p.id ASC
LIMIT $3`
)
