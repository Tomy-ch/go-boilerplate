-- InsertCoupons
INSERT INTO
    coupons (
        id,
        user_id,
        discount_kind,
        discount_value,
        scope_kind,
        scope_target_id,
        expires_at,
        issued_at
    )
SELECT
    ids.id,
    ids.user_id,
    $1,
    $2,
    $3,
    $4,
    $5,
    $6
FROM (
    SELECT
        i.id,
        u.user_id
    FROM UNNEST($7::UUID[]) WITH ORDINALITY AS i (id, ord)
    INNER JOIN UNNEST($8::UUID[]) WITH ORDINALITY AS u (user_id, ord)
        ON i.ord = u.ord
) AS ids;
