package coupon

const insertCouponsSQL = `
INSERT INTO coupons (
    id,
    user_id,
    discount_kind,
    discount_value,
    discount_max_amount,
    scope_kind,
    scope_target_id,
    min_purchase_amount,
    usable_from,
    expires_at,
    issued_at
)
SELECT
    i.id,
    i.user_id,
    i.discount_kind,
    i.discount_value,
    i.discount_max_amount,
    i.scope_kind,
    i.scope_target_id,
    i.min_purchase_amount,
    i.usable_from,
    i.expires_at,
    i.issued_at
FROM UNNEST(
    $1::UUID[],
    $2::UUID[],
    $3::SMALLINT[],
    $4::NUMERIC[],
    $5::BIGINT[],
    $6::SMALLINT[],
    $7::UUID[],
    $8::BIGINT[],
    $9::TIMESTAMPTZ[],
    $10::TIMESTAMPTZ[],
    $11::TIMESTAMPTZ[]
) AS i (
    id,
    user_id,
    discount_kind,
    discount_value,
    discount_max_amount,
    scope_kind,
    scope_target_id,
    min_purchase_amount,
    usable_from,
    expires_at,
    issued_at
)`
