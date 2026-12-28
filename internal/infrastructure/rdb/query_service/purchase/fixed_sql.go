package purchase

const (
	findPurchaseDetailSQL = `
SELECT
    p.id,
    p.code,
    p.user_id,
    ps.id AS status_id,
    ps.code AS status_code,
    ps.name AS status_name,
    p.subtotal_amount,
    p.tax_amount,
    p.shipping_fee,
    p.total_amount,
    p.ordered_at,
    p.paid_at,
    p.canceled_at,
    p.discount_amount,
    c.id AS coupon_id,
    c.discount_kind AS coupon_discount_kind,
    c.discount_value AS coupon_discount_value,
    c.scope_kind AS coupon_scope_kind,
    c.scope_target_id AS coupon_scope_target_id
FROM purchases AS p
INNER JOIN purchase_statuses AS ps ON p.status_id = ps.id
LEFT JOIN coupons AS c ON p.coupon_id = c.id
WHERE p.code = $1 AND p.user_id = $2`
)
