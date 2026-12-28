package cart

const (
	updateCartSQL = `
UPDATE carts
SET
    user_id = $1,
    session_token = $2,
    expires_at = $3,
    updated_at = NOW()
WHERE carts.id = $4`

	// deleteExpiredCartsSQL の期限の条件は、cart.Cart の IsExpired と同じ意味に保ちます。期限ちょうどは期限切れに含めません。
	deleteExpiredCartsSQL = `
DELETE FROM carts
WHERE carts.id IN (
        SELECT c.id
        FROM carts AS c
        WHERE c.expires_at < $1
        ORDER BY c.expires_at, c.id
        LIMIT $2
    )`
)
