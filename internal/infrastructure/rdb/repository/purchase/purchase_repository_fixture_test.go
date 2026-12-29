package purchase

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/lexicon/money"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/tx"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
)

const (
	seedCanceledID  = "e9d72547-adfe-48d9-9037-bd1f55d4158b"
	seedDeliveredID = "6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e"
	// unassignedStatusCode は、購入ステータスマスタから code を引けない状態を作るための退避先です。
	unassignedStatusCode = 98
	// lockNotAvailable は、NOWAIT で行のロックを取れなかったときの PostgreSQL のエラーコードです。
	lockNotAvailable = "55P03"
	bystanderID      = "ee000000-0000-4000-8000-0000000000dd"

	tryPurchaseLockSQL = "SELECT id FROM purchases WHERE id = $1 FOR UPDATE NOWAIT"
	lockDetailsSQL     = "LOCK TABLE purchase_details IN ACCESS EXCLUSIVE MODE"
	tryDetailLockSQL   = "SELECT id FROM purchase_details WHERE id = $1 FOR UPDATE NOWAIT"
)

// errRollbackTx は、成功した tx をロールバックさせるための番兵です。
var errRollbackTx = xerrors.New("rollback tx")

type (
	storedPurchase struct {
		Code                                                string
		UserID, StatusID                                    uuid.UUID
		SubtotalAmount, TaxAmount, ShippingFee, TotalAmount int64
		OrderedAt                                           time.Time
		PaidAt, CanceledAt, ShippedAt, DeliveredAt          *time.Time
		CreatedAt, UpdatedAt                                time.Time
		CouponID                                            *uuid.UUID
		DiscountAmount                                      int64
	}

	storedDetail struct {
		ID, ProductID uuid.UUID
		Quantity      int
		UnitPrice     string
	}

	purchaseSnapshot struct {
		ID                                         uuid.UUID
		Code                                       string
		UserID, StatusID                           uuid.UUID
		StatusCode                                 int
		SubtotalAmount, DiscountAmount             int
		CouponID                                   *uuid.UUID
		TaxAmount, ShippingFee, TotalAmount        int
		Details                                    []storedDetail
		OrderedAt                                  time.Time
		PaidAt, CanceledAt, ShippedAt, DeliveredAt *time.Time
	}
)

// newTxManager は、再試行しない tx.Manager を返します。同じ処理が 2 度動くと、試験の中の待ち合わせが崩れるためです。
func newTxManager(t *testing.T, db driver.DatabaseDriver) tx.Manager {
	t.Helper()
	return driver.NewTransactionManager(
		db,
		config.NewDatabaseConfig(config.MockConfigForTest(t, func(l *config.Loader) { l.Database.TxMaxRetries = 1 })),
		logging.NewTestLogger(t),
		system.NewSleeper(),
	)
}

func utcPtr(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	return ptr.To(at.UTC())
}

// newStoredPurchase は、取り違えを見分けられるよう、列ごとに違う値を持つ支払い済みの購入を返します。
func newStoredPurchase(t *testing.T, code string) storedPurchase {
	t.Helper()
	at := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	return storedPurchase{
		Code:           code,
		UserID:         mustParse(t, seedUserID),
		StatusID:       mustParse(t, seedPaidSID),
		SubtotalAmount: 10001,
		TaxAmount:      1002,
		ShippingFee:    503,
		TotalAmount:    11504,
		OrderedAt:      at,
		PaidAt:         ptr.To(at.Add(time.Hour)),
		CreatedAt:      at.Add(5 * time.Hour),
		UpdatedAt:      at.Add(6 * time.Hour),
	}
}

func insertStoredPurchase(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, p storedPurchase, details ...storedDetail) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, "+
			"ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at, coupon_id, discount_amount) "+
			"VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)",
		id, p.Code, p.UserID, p.StatusID, p.SubtotalAmount, p.TaxAmount, p.ShippingFee, p.TotalAmount,
		p.OrderedAt, p.PaidAt, p.CanceledAt, p.ShippedAt, p.DeliveredAt, p.CreatedAt, p.UpdatedAt, p.CouponID, p.DiscountAmount,
	)
	require.NoError(t, err)
	for _, d := range details {
		_, err = db.Exec(ctx,
			"INSERT INTO purchase_details (id, purchase_id, product_id, quantity, unit_price) VALUES ($1,$2,$3,$4,$5::numeric)",
			d.ID, id, d.ProductID, d.Quantity, d.UnitPrice,
		)
		require.NoError(t, err)
	}
}

func readStoredPurchase(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) storedPurchase {
	t.Helper()
	var p storedPurchase
	require.NoError(t, db.QueryRow(ctx,
		"SELECT code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, "+
			"canceled_at, shipped_at, delivered_at, created_at, updated_at, coupon_id, discount_amount FROM purchases WHERE id = $1", id,
	).Scan(
		&p.Code, &p.UserID, &p.StatusID, &p.SubtotalAmount, &p.TaxAmount, &p.ShippingFee, &p.TotalAmount, &p.OrderedAt, &p.PaidAt,
		&p.CanceledAt, &p.ShippedAt, &p.DeliveredAt, &p.CreatedAt, &p.UpdatedAt, &p.CouponID, &p.DiscountAmount,
	))
	p.OrderedAt, p.CreatedAt, p.UpdatedAt = p.OrderedAt.UTC(), p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	p.PaidAt, p.CanceledAt = utcPtr(p.PaidAt), utcPtr(p.CanceledAt)
	p.ShippedAt, p.DeliveredAt = utcPtr(p.ShippedAt), utcPtr(p.DeliveredAt)
	return p
}

func readDBNow(ctx context.Context, t *testing.T, db driver.DBTX) time.Time {
	t.Helper()
	var now time.Time
	require.NoError(t, db.QueryRow(ctx, "SELECT NOW()").Scan(&now))
	return now.UTC()
}

func countRows(ctx context.Context, t *testing.T, db driver.DBTX, countSQL string, id uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(ctx, countSQL, id).Scan(&n))
	return n
}

func insertCoupon(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) {
	t.Helper()
	_, err := db.Exec(ctx,
		"INSERT INTO coupons (id, user_id, discount_kind, discount_value, scope_kind, expires_at, issued_at) VALUES ($1,$2,1,1,1,NOW(),NOW())",
		id, mustParse(t, seedUserID),
	)
	require.NoError(t, err)
}

// unassignStatusCode は、code を購入ステータスマスタから引けなくします。呼び出した tx のロールバックで戻ります。
func unassignStatusCode(ctx context.Context, t *testing.T, db driver.DBTX, code int) {
	t.Helper()
	_, err := db.Exec(ctx, "UPDATE purchase_statuses SET code = $1 WHERE code = $2", unassignedStatusCode, code)
	require.NoError(t, err)
}

func newDomainDetail(t *testing.T, d storedDetail) domainpurchase.PurchaseDetail {
	t.Helper()
	price, err := money.NewPrice(decimaltestkit.MustParse(t, d.UnitPrice))
	require.NoError(t, err)
	return domainpurchase.NewPurchaseDetail(d.ID, domainpurchase.PurchaseDetailAttributes{
		ProductID: d.ProductID, Quantity: d.Quantity, UnitPrice: price,
	})
}

func snapshotDetails(details []domainpurchase.PurchaseDetail) []storedDetail {
	out := make([]storedDetail, len(details))
	for i, d := range details {
		out[i] = storedDetail{ID: d.ID(), ProductID: d.ProductID(), Quantity: d.Quantity(), UnitPrice: d.UnitPrice().String()}
	}
	return out
}

func snapshotPurchase(p *domainpurchase.Purchase) purchaseSnapshot {
	return purchaseSnapshot{
		ID:             p.ID(),
		Code:           p.Code(),
		UserID:         p.UserID(),
		StatusID:       p.StatusID(),
		StatusCode:     p.StatusCode(),
		SubtotalAmount: p.SubtotalAmount(),
		DiscountAmount: p.DiscountAmount(),
		CouponID:       p.CouponID(),
		TaxAmount:      p.TaxAmount(),
		ShippingFee:    p.ShippingFee(),
		TotalAmount:    p.TotalAmount(),
		Details:        snapshotDetails(p.Details()),
		OrderedAt:      p.OrderedAt().UTC(),
		PaidAt:         utcPtr(p.PaidAt()),
		CanceledAt:     utcPtr(p.CanceledAt()),
		ShippedAt:      utcPtr(p.ShippedAt()),
		DeliveredAt:    utcPtr(p.DeliveredAt()),
	}
}

func newTransitioned(
	t *testing.T, id uuid.UUID, status domainpurchase.Status, at time.Time, quantity int,
) *domainpurchase.Purchase {
	t.Helper()
	attrs := domainpurchase.Attributes{
		Code:       "transitioned",
		UserID:     mustParse(t, seedUserID),
		StatusID:   mustParse(t, seedUnprocessedSID),
		StatusCode: status.Code(),
		Details: []domainpurchase.PurchaseDetail{newDomainDetail(t, storedDetail{
			ID:        mustParse(t, "ed000000-0000-4000-8000-0000000000ff"),
			ProductID: mustParse(t, shippableProductIDs[0]),
			Quantity:  quantity,
			UnitPrice: "1",
		})},
		OrderedAt: at,
		PaidAt:    ptr.To(at.Add(time.Hour)),
	}
	switch status {
	case domainpurchase.StatusCanceled:
		attrs.CanceledAt = ptr.To(at.Add(2 * time.Hour))
	case domainpurchase.StatusShipped:
		attrs.ShippedAt = ptr.To(at.Add(3 * time.Hour))
	case domainpurchase.StatusDelivered:
		attrs.ShippedAt, attrs.DeliveredAt = ptr.To(at.Add(3*time.Hour)), ptr.To(at.Add(4*time.Hour))
	}
	p, err := domainpurchase.Reconstruct(id, attrs)
	require.NoError(t, err)
	return p
}

// newFullStoredPurchase は、更新が触らない列まで見分けられるよう、NULL にできる列も全部埋めた購入を挿入して返します。
func newFullStoredPurchase(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) storedPurchase {
	t.Helper()
	couponID := mustParse(t, "ec000000-0000-4000-8000-0000000000ff")
	insertCoupon(ctx, t, db, couponID)
	p := newStoredPurchase(t, "full-"+id.String()[:8])
	p.StatusID = mustParse(t, seedUnprocessedSID)
	p.CanceledAt, p.ShippedAt = ptr.To(p.OrderedAt.Add(2*time.Hour)), ptr.To(p.OrderedAt.Add(3*time.Hour))
	p.DeliveredAt = ptr.To(p.OrderedAt.Add(4 * time.Hour))
	p.CouponID, p.DiscountAmount = &couponID, 77
	insertStoredPurchase(ctx, t, db, id, p)
	return p
}

// newStoredDetails は、ID の昇順に 2 件の明細を返します。seq は、試験の中で明細の ID を重ならせないための 1 文字です。
func newStoredDetails(t *testing.T, seq string) (storedDetail, storedDetail) {
	t.Helper()
	first := storedDetail{
		ID:        mustParse(t, "ed000000-0000-4000-8000-0000000000"+seq+"1"),
		ProductID: mustParse(t, shippableProductIDs[0]),
		Quantity:  2,
		UnitPrice: "12.34",
	}
	second := storedDetail{
		ID:        mustParse(t, "ed000000-0000-4000-8000-0000000000"+seq+"2"),
		ProductID: mustParse(t, shippableProductIDs[1]),
		Quantity:  5,
		UnitPrice: "0.5",
	}
	return first, second
}

// insertCommittedPurchase は、購入を確定させ、試験の終わりに明細ごと消します。
// 並列のサブテストでは、testkit.HoldSuiteSerialization をサブテストの t で先に取ってから呼びます。
func insertCommittedPurchase(t *testing.T, db driver.DatabaseDriver, id uuid.UUID, p storedPurchase, details ...storedDetail) {
	t.Helper()
	inserted := false
	// 確定の後に登録すると、確定の応答だけが失われたときに、行が残る。
	// 挿入に失敗したときに消さないのは、ID が重なった相手の、元からある行を消さないためである。
	t.Cleanup(func() {
		if inserted {
			deletePurchase(context.Background(), t, db, id)
		}
	})
	require.NoError(t, newTxManager(t, db).Do(context.Background(), func(ctx context.Context) error {
		insertStoredPurchase(ctx, t, driver.New(ctx, db), id, p, details...)
		inserted = true
		return nil
	}))
}

func deletePurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	_, err := driver.New(ctx, db).Exec(ctx, "DELETE FROM purchase_details WHERE purchase_id = $1", id)
	require.NoError(t, err)
	_, err = driver.New(ctx, db).Exec(ctx, "DELETE FROM purchases WHERE id = $1", id)
	require.NoError(t, err)
}

// callWhileLocked は、lockSQL のロックを別の tx が持っている間に、fn を短いロック待ちの tx で動かし、fn のエラーを返します。
// tx の結果でなく fn のエラーを返すのは、Repository が分類を付けなくても、tx の側が同じ分類を付けるためです。
func callWhileLocked(t *testing.T, db driver.DatabaseDriver, lockSQL string, fn func(ctx context.Context) error) error {
	t.Helper()
	txm, parent := newTxManager(t, db), t.Context()
	var got error
	require.NoError(t, txm.Do(parent, func(holder context.Context) error {
		if _, err := driver.New(holder, db).Exec(holder, lockSQL); err != nil {
			return err
		}
		// holder を渡すと、ロックしている tx の中で動いて待たないため、親の ctx から始める。
		require.ErrorIs(t, txm.Do(parent, func(ctx context.Context) error {
			if err := driver.SetLocalLockTimeout(driver.Gorm(ctx, db), 50*time.Millisecond); err != nil {
				return err
			}
			got = fn(ctx)
			return errRollbackTx
		}), errRollbackTx)
		return nil
	}))
	return got
}

// insertBystander は、更新の対象でない購入を挿入し、挿入した値を返します。
func insertBystander(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) storedPurchase {
	t.Helper()
	p := newStoredPurchase(t, "bystander")
	insertStoredPurchase(ctx, t, db, id, p)
	return p
}

func readBackendPID(ctx context.Context, db driver.DBTX) (int, error) {
	var pid int
	err := db.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid)
	return pid, err
}

// waitUntilBlocking は、ctx の tx が持つロックを、pid の接続が待ち始めるまで待ちます。
// 一定の時間だけ待つ形では、相手の開始が遅れたときに、競合が起きないまま試験が通ります。
func waitUntilBlocking(ctx context.Context, t *testing.T, db driver.DBTX, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var blocking bool
		require.NoError(t, db.QueryRow(ctx, "SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))", pid).Scan(&blocking))
		if blocking {
			return
		}
		require.True(t, time.Now().Before(deadline), "後続の接続がロックを待たない")
		time.Sleep(10 * time.Millisecond)
	}
}

// lockAfterShipped は、先の tx が購入をロックして発送済みに変え、確定するまでの間に、後の tx に LockByCode を呼ばせ、
// 後の tx が受け取った購入を返します。
func lockAfterShipped(t *testing.T, db driver.DatabaseDriver, repo *repository, code string, shippedAt time.Time) purchaseSnapshot {
	t.Helper()
	firstTx, secondTx := newTxManager(t, db), newTxManager(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	firstLocked, secondPID := make(chan struct{}), make(chan int, 1)
	secondErr, secondDone := make(chan error, 1), make(chan struct{})
	var got purchaseSnapshot
	go func() {
		defer close(secondDone)
		defer close(secondErr)
		select {
		case <-firstLocked:
		case <-ctx.Done():
			return
		}
		secondErr <- secondTx.Do(ctx, func(txCtx context.Context) error {
			pid, err := readBackendPID(txCtx, driver.New(txCtx, db))
			if err != nil {
				return err
			}
			secondPID <- pid
			locked, err := repo.LockByCode(txCtx, code)
			if err != nil {
				return err
			}
			got = snapshotPurchase(locked)
			return errRollbackTx
		})
	}()
	// 途中で失敗しても、後続の tx が終わってから購入を消す。
	t.Cleanup(func() {
		cancel()
		<-secondDone
	})

	require.NoError(t, firstTx.Do(ctx, func(txCtx context.Context) error {
		locked, err := repo.LockByCode(txCtx, code)
		if err != nil {
			return err
		}
		close(firstLocked)
		select {
		case pid := <-secondPID:
			waitUntilBlocking(txCtx, t, driver.New(txCtx, db), pid)
		case err = <-secondErr:
			return xerrors.Wrap(err, "second tx finished before locking")
		}
		if _, err = locked.Ship(shippedAt); err != nil {
			return err
		}
		return repo.UpdateShipped(txCtx, locked)
	}))

	require.ErrorIs(t, <-secondErr, errRollbackTx)
	return got
}

// reconstructWithStatusCode は、p の状態のコードだけを statusCode に替えて再構築し、そのエラーを返します。
func reconstructWithStatusCode(p *domainpurchase.Purchase, statusCode int) error {
	_, err := domainpurchase.Reconstruct(p.ID(), domainpurchase.Attributes{
		Code:           p.Code(),
		UserID:         p.UserID(),
		StatusID:       p.StatusID(),
		StatusCode:     statusCode,
		SubtotalAmount: p.SubtotalAmount(),
		TaxAmount:      p.TaxAmount(),
		ShippingFee:    p.ShippingFee(),
		TotalAmount:    p.TotalAmount(),
		Details:        p.Details(),
		OrderedAt:      p.OrderedAt(),
	})
	return err
}

// tryLock は、ctx の tx の外の接続で、行ロックを待たずに取ります。
// driver.New を通すと ctx の tx の接続を使い、自分のロックとは競合しないため、db へ直接送ります。
func tryLock(ctx context.Context, db driver.DatabaseDriver, lockSQL string, id uuid.UUID) error {
	var got uuid.UUID
	return db.QueryRow(ctx, lockSQL, id).Scan(&got)
}
