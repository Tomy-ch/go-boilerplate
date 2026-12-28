package cart

const (
	// deleteExpiredCartsSQL の期限の条件は、cart.Cart の IsExpired と同じ意味に保ちます。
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
