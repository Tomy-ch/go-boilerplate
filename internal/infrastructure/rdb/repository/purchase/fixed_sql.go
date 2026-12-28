package purchase

const (
	createPurchaseSQL = `
INSERT INTO purchases (
    id,
    code,
    user_id,
    status_id,
    subtotal_amount,
    tax_amount,
    shipping_fee,
    total_amount,
    coupon_id,
    discount_amount
) VALUES (
    $1,
    $2,
    $3,
    (
        SELECT ps.id FROM purchase_statuses AS ps
        WHERE ps.code = $4
    ),
    $5,
    $6,
    $7,
    $8,
    $9,
    $10
)`

	findUserIDsWithPurchasesSQL = `
SELECT DISTINCT user_id
FROM purchases
WHERE user_id = ANY($1::UUID[])`
)
