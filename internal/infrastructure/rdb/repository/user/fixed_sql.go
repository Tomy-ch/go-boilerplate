package user

const (
	listUsersSQL = `
SELECT
    u.id,
    u.first_name,
    u.last_name,
    u.email,
    u.phone,
    u.prefecture_id,
    u.city,
    u.street,
    u.building,
    u.postal_code,
    u.deleted_at,
    u.created_at,
    u.updated_at,
    u.search_text
FROM users AS u
ORDER BY u.created_at DESC, u.id DESC
LIMIT $1 OFFSET $2`

	listActiveUsersSQL = `
SELECT
    u.id,
    u.first_name,
    u.last_name,
    u.email,
    u.phone,
    u.prefecture_id,
    u.city,
    u.street,
    u.building,
    u.postal_code,
    u.deleted_at,
    u.created_at,
    u.updated_at,
    u.search_text
FROM users AS u
WHERE u.deleted_at IS NULL
ORDER BY u.created_at DESC, u.id DESC
LIMIT $1 OFFSET $2`

	listDeletedUsersSQL = `
SELECT
    u.id,
    u.first_name,
    u.last_name,
    u.email,
    u.phone,
    u.prefecture_id,
    u.city,
    u.street,
    u.building,
    u.postal_code,
    u.deleted_at,
    u.created_at,
    u.updated_at,
    u.search_text
FROM users AS u
WHERE u.deleted_at IS NOT NULL
ORDER BY u.created_at DESC, u.id DESC
LIMIT $1 OFFSET $2`

	searchUsersSQL = `
SELECT
    u.id,
    u.first_name,
    u.last_name,
    u.email,
    u.phone,
    u.prefecture_id,
    u.city,
    u.street,
    u.building,
    u.postal_code,
    u.deleted_at,
    u.created_at,
    u.updated_at,
    u.search_text
FROM users AS u
WHERE u.search_text ILIKE ANY($1::TEXT[])
ORDER BY u.created_at DESC, u.id DESC
LIMIT $2 OFFSET $3`

	searchActiveUsersSQL = `
SELECT
    u.id,
    u.first_name,
    u.last_name,
    u.email,
    u.phone,
    u.prefecture_id,
    u.city,
    u.street,
    u.building,
    u.postal_code,
    u.deleted_at,
    u.created_at,
    u.updated_at,
    u.search_text
FROM users AS u
WHERE u.search_text ILIKE ANY($1::TEXT[])
    AND u.deleted_at IS NULL
ORDER BY u.created_at DESC, u.id DESC
LIMIT $2 OFFSET $3`

	searchDeletedUsersSQL = `
SELECT
    u.id,
    u.first_name,
    u.last_name,
    u.email,
    u.phone,
    u.prefecture_id,
    u.city,
    u.street,
    u.building,
    u.postal_code,
    u.deleted_at,
    u.created_at,
    u.updated_at,
    u.search_text
FROM users AS u
WHERE u.search_text ILIKE ANY($1::TEXT[])
    AND u.deleted_at IS NOT NULL
ORDER BY u.created_at DESC, u.id DESC
LIMIT $2 OFFSET $3`

	countSearchUsersSQL = `
SELECT COUNT(*)
FROM users AS u
WHERE u.search_text ILIKE ANY($1::TEXT[])`

	countSearchActiveUsersSQL = `
SELECT COUNT(*)
FROM users AS u
WHERE u.search_text ILIKE ANY($1::TEXT[])
    AND u.deleted_at IS NULL`

	countSearchDeletedUsersSQL = `
SELECT COUNT(*)
FROM users AS u
WHERE u.search_text ILIKE ANY($1::TEXT[])
    AND u.deleted_at IS NOT NULL`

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
