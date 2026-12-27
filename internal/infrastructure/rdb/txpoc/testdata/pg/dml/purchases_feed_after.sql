-- ListPurchasesFeedAfter
WITH page AS (
    SELECT
        p.id,
        p.code,
        p.total_amount,
        p.ordered_at,
        p.status_id
    FROM purchases AS p
    WHERE p.user_id = $1
        AND (
            p.ordered_at < $2
            OR (p.ordered_at = $2 AND p.id < $3)
        )
        AND (
            p.ordered_at >= $4
            OR $4 IS NULL
        )
        AND (
            p.ordered_at < $5
            OR $5 IS NULL
        )
        AND (
            $6::SMALLINT[] IS NULL
            OR p.status_id IN (
                SELECT s.id FROM purchase_statuses AS s
                WHERE s.code = ANY($6::SMALLINT[])
            )
        )
        AND (
            $7::UUID IS NULL
            OR EXISTS (
                SELECT 1 FROM purchase_details AS d
                WHERE d.purchase_id = p.id AND d.product_id = $7
            )
        )
    ORDER BY p.ordered_at DESC, p.id DESC
    LIMIT $8
)

SELECT
    page.id,
    page.code,
    page.total_amount,
    page.ordered_at,
    ps.id AS status_id,
    ps.code AS status_code,
    ps.name AS status_name,
    first_item.product_name AS first_item_name,
    item_agg.item_count
FROM page
INNER JOIN purchase_statuses AS ps ON page.status_id = ps.id
INNER JOIN LATERAL (
    SELECT pr.name AS product_name
    FROM purchase_details AS d
    INNER JOIN products AS pr ON d.product_id = pr.id
    WHERE d.purchase_id = page.id
    ORDER BY d.id
    LIMIT 1
) AS first_item ON TRUE
INNER JOIN LATERAL (
    SELECT COUNT(*)::BIGINT AS item_count
    FROM purchase_details AS d
    WHERE d.purchase_id = page.id
) AS item_agg ON TRUE
ORDER BY page.ordered_at DESC, page.id DESC;
