package coupon

const updateCouponUnusedSQL = `
UPDATE coupons
SET
    used_at = NULL,
    updated_at = NOW()
WHERE id = $1
    AND used_at IS NOT NULL`
