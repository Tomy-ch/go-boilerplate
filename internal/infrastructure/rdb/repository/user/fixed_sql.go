package user

const (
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
