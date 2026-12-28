package campaign

const findCampaignsSQL = `
SELECT
    c.id,
    c.code,
    c.discount_kind,
    c.discount_value,
    c.discount_max_amount,
    c.scope_kind,
    c.scope_target_id,
    c.coupon_min_purchase_amount,
    c.coupon_usable_from,
    c.coupon_expires_at,
    c.starts_at,
    c.ends_at,
    c.total_limit,
    c.per_user_limit,
    c.issued_count,
    c.suspended_at,
    c.created_at,
    c.updated_at
FROM campaigns AS c
ORDER BY c.starts_at DESC, c.id DESC
LIMIT $1 OFFSET $2`
