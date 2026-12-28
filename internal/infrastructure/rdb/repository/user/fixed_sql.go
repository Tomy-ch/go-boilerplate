package user

const (
	updateUserSQL = `
UPDATE users
SET
    first_name = $1,
    last_name = $2,
    email = $3,
    phone = $4,
    prefecture_id = $5,
    city = $6,
    street = $7,
    building = $8,
    postal_code = $9,
    updated_at = $10,
    deleted_at = $11
WHERE id = $12
    AND deleted_at IS NULL`

	deleteCartsByUserIDsSQL = `
DELETE FROM carts
WHERE carts.id IN (
        SELECT c.id
        FROM carts AS c
        INNER JOIN users AS u ON c.user_id = u.id
        WHERE u.id = ANY($1::UUID[])
            AND u.deleted_at IS NOT NULL
        ORDER BY c.id
        FOR UPDATE OF c
    )`
)
