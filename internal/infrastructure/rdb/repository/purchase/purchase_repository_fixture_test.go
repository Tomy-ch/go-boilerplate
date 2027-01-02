package purchase

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/domain/lexicon/money"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/coupon/couponfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/purchase/purchasefixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

const (
	seedCanceledID  = "e9d72547-adfe-48d9-9037-bd1f55d4158b"
	seedDeliveredID = "6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e"
	// unassignedStatusCode は、購入ステータスマスタから code を引けない状態を作るための退避先です。
	unassignedStatusCode = 98
	// lockNotAvailable は、NOWAIT で行のロックを取れなかったときの PostgreSQL のエラーコードです。
	lockNotAvailable = "55P03"
	bystanderID      = "ee000000-0000-4000-8000-0000000000dd"

	// 表のロックは DAO で書けない。
	lockDetailsSQL  = "LOCK TABLE purchase_details IN ACCESS EXCLUSIVE MODE"
	lockStatusesSQL = "LOCK TABLE purchase_statuses IN ACCESS EXCLUSIVE MODE"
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
	return new(at.UTC())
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
		PaidAt:         new(at.Add(time.Hour)),
		CreatedAt:      at.Add(5 * time.Hour),
		UpdatedAt:      at.Add(6 * time.Hour),
	}
}

func insertStoredPurchase(
	ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, p storedPurchase, details ...storedDetail,
) {
	t.Helper()
	purchasefixture.InsertPurchase(ctx, t, db, purchasefixture.Purchase{
		ID:             id,
		Code:           p.Code,
		UserID:         p.UserID,
		StatusID:       p.StatusID,
		SubtotalAmount: p.SubtotalAmount,
		TaxAmount:      p.TaxAmount,
		ShippingFee:    p.ShippingFee,
		TotalAmount:    p.TotalAmount,
		DiscountAmount: p.DiscountAmount,
		CouponID:       p.CouponID,
		OrderedAt:      p.OrderedAt,
		PaidAt:         p.PaidAt,
		CanceledAt:     p.CanceledAt,
		ShippedAt:      p.ShippedAt,
		DeliveredAt:    p.DeliveredAt,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
	})
	for _, d := range details {
		quantity, err := safecast.IntToInt32(d.Quantity)
		require.NoError(t, err)
		purchasefixture.InsertPurchaseDetail(ctx, t, db, purchasefixture.PurchaseDetail{
			ID:         d.ID,
			PurchaseID: id,
			ProductID:  d.ProductID,
			Quantity:   quantity,
			UnitPrice:  decimaltestkit.MustParse(t, d.UnitPrice),
		})
	}
}

func readStoredPurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) storedPurchase {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase_test.read_purchase")).Where(q.Purchase.ID.Eq(id)).Take()
	require.NoError(t, err)
	return storedPurchase{
		Code:           row.Code,
		UserID:         row.UserID,
		StatusID:       row.StatusID,
		SubtotalAmount: row.SubtotalAmount,
		TaxAmount:      row.TaxAmount,
		ShippingFee:    row.ShippingFee,
		TotalAmount:    row.TotalAmount,
		OrderedAt:      row.OrderedAt.UTC(),
		PaidAt:         utcPtr(row.PaidAt),
		CanceledAt:     utcPtr(row.CanceledAt),
		ShippedAt:      utcPtr(row.ShippedAt),
		DeliveredAt:    utcPtr(row.DeliveredAt),
		CreatedAt:      row.CreatedAt.UTC(),
		UpdatedAt:      row.UpdatedAt.UTC(),
		CouponID:       row.CouponID,
		DiscountAmount: row.DiscountAmount,
	}
}

func readDBNow(ctx context.Context, t *testing.T, db driver.DatabaseDriver) time.Time {
	t.Helper()
	now, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)
	return now.UTC()
}

func readProductQuantity(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) int {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Product.WithContext(driver.WithQueryName(ctx, "purchase_test.read_product")).Where(q.Product.ID.Eq(id)).Take()
	require.NoError(t, err)
	return int(row.Quantity)
}

func readDetails(ctx context.Context, t *testing.T, db driver.DatabaseDriver, purchaseID uuid.UUID) []*model.PurchaseDetail {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	rows, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_test.read_details")).
		Where(q.PurchaseDetail.PurchaseID.Eq(purchaseID)).Find()
	require.NoError(t, err)
	return rows
}

// unassignStatusCode は、code を購入ステータスマスタから引けなくします。呼び出した tx のロールバックで戻ります。
func unassignStatusCode(ctx context.Context, t *testing.T, db driver.DatabaseDriver, status domainpurchase.Status) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.PurchaseStatus.WithContext(driver.WithQueryName(ctx, "purchase_test.unassign_status_code")).
		Where(q.PurchaseStatus.Code.Eq(statusCodeOf(t, status))).
		UpdateSimple(q.PurchaseStatus.Code.Value(unassignedStatusCode))
	require.NoError(t, err)
}

func statusCodeOf(t *testing.T, status domainpurchase.Status) int16 {
	t.Helper()
	code, err := safecast.IntToInt16(status.Code())
	require.NoError(t, err)
	return code
}

func insertUnknownStatus(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id string) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.PurchaseStatus.WithContext(driver.WithQueryName(ctx, "purchase_test.insert_status")).
		Omit(q.PurchaseStatus.CreatedAt, q.PurchaseStatus.UpdatedAt).
		Create(&model.PurchaseStatus{ID: mustParse(t, id), Code: unknownStatusCode, Name: "未知", SortKey: 99}))
}

// makeUnitPriceNegative は、明細の単価を、ドメインが受け付けない負の値に変えます。
func makeUnitPriceNegative(ctx context.Context, t *testing.T, db driver.DatabaseDriver, detailID uuid.UUID) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	res, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_test.make_unit_price_negative")).
		Where(q.PurchaseDetail.ID.Eq(detailID)).
		UpdateSimple(q.PurchaseDetail.UnitPrice.Value(decimal.FromInt(-1)))
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RowsAffected)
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
		PaidAt:    new(at.Add(time.Hour)),
	}
	switch status {
	case domainpurchase.StatusCanceled:
		attrs.CanceledAt = new(at.Add(2 * time.Hour))
	case domainpurchase.StatusShipped:
		attrs.ShippedAt = new(at.Add(3 * time.Hour))
	case domainpurchase.StatusDelivered:
		attrs.ShippedAt, attrs.DeliveredAt = new(at.Add(3*time.Hour)), new(at.Add(4*time.Hour))
	}
	p, err := domainpurchase.Reconstruct(id, attrs)
	require.NoError(t, err)
	return p
}

// newFullStoredPurchase は、更新が触らない列まで見分けられるよう、NULL にできる列も全部埋めた購入を挿入して返します。
func newFullStoredPurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) storedPurchase {
	t.Helper()
	couponID := mustParse(t, "ec000000-0000-4000-8000-0000000000ff")
	couponfixture.InsertCoupon(ctx, t, db, couponfixture.Coupon{ID: couponID})
	p := newStoredPurchase(t, "full-"+id.String()[:8])
	p.StatusID = mustParse(t, seedUnprocessedSID)
	p.CanceledAt, p.ShippedAt = new(p.OrderedAt.Add(2*time.Hour)), new(p.OrderedAt.Add(3*time.Hour))
	p.DeliveredAt = new(p.OrderedAt.Add(4 * time.Hour))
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
		insertStoredPurchase(ctx, t, db, id, p, details...)
		inserted = true
		return nil
	}))
}

func deletePurchase(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_test.delete_details")).
		Where(q.PurchaseDetail.PurchaseID.Eq(id)).Delete()
	require.NoError(t, err)
	_, err = q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase_test.delete_purchase")).Where(q.Purchase.ID.Eq(id)).Delete()
	require.NoError(t, err)
}

// callWhileLocked は、lock が取るロックを別の tx が持っている間に、fn を短いロック待ちの tx で動かし、fn のエラーを返します。
// tx の結果でなく fn のエラーを返すのは、Repository が分類を付けなくても、tx の側が同じ分類を付けるためです。
func callWhileLocked(t *testing.T, db driver.DatabaseDriver, lock, fn func(ctx context.Context) error) error {
	t.Helper()
	txm, parent := newTxManager(t, db), t.Context()
	var got error
	require.NoError(t, txm.Do(parent, func(holder context.Context) error {
		if err := lock(holder); err != nil {
			return err
		}
		// holder を渡すと、ロックしている tx の中で動いて待たないため、親の ctx から始める。
		require.ErrorIs(t, txm.Do(parent, func(ctx context.Context) error {
			if err := testkit.SetLocal(ctx, db, testkit.LocalSetting{Name: "lock_timeout", Value: "50ms"}); err != nil {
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
func insertBystander(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) storedPurchase {
	t.Helper()
	p := newStoredPurchase(t, "bystander")
	insertStoredPurchase(ctx, t, db, id, p)
	return p
}

// lockDetails は、ctx の tx が終わるまで、ほかの tx が明細の表を読むのを待たせます。
func lockDetails(ctx context.Context, db driver.DatabaseDriver) error {
	return driver.Gorm(driver.WithQueryName(ctx, "purchase_test.lock_details"), db).Exec(lockDetailsSQL).Error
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
			if err := testkit.SendBackendPID(txCtx, db, secondPID); err != nil {
				return err
			}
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

	firstErr := firstTx.Do(ctx, func(txCtx context.Context) error {
		locked, err := repo.LockByCode(txCtx, code)
		if err != nil {
			return err
		}
		close(firstLocked)
		if err = testkit.WaitUntilBlocked(txCtx, db, secondPID, secondDone); err != nil {
			return err
		}
		if _, err = locked.Ship(shippedAt); err != nil {
			return err
		}
		return repo.UpdateShipped(txCtx, locked)
	})
	if firstErr != nil {
		cancel()
	}
	secondResult := <-secondErr
	require.NoError(t, firstErr, "後の tx のエラー: %v", secondResult)

	require.ErrorIs(t, secondResult, errRollbackTx)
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

// ほかの tx のロックを確かめるときは、その tx の外の ctx を渡します。tx の中の ctx では、自分のロックと競合しません。
func tryLockPurchase(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) error {
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.Purchase.WithContext(driver.WithQueryName(ctx, "purchase_test.lock_purchase")).
		Select(q.Purchase.ID).
		Where(q.Purchase.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Take()
	return err
}

func tryLockDetail(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) error {
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.PurchaseDetail.WithContext(driver.WithQueryName(ctx, "purchase_test.lock_detail")).
		Select(q.PurchaseDetail.ID).
		Where(q.PurchaseDetail.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Take()
	return err
}

func tryLockStatus(ctx context.Context, db driver.DatabaseDriver, id uuid.UUID) error {
	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.PurchaseStatus.WithContext(driver.WithQueryName(ctx, "purchase_test.lock_status")).
		Select(q.PurchaseStatus.ID).
		Where(q.PurchaseStatus.ID.Eq(id)).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Take()
	return err
}
