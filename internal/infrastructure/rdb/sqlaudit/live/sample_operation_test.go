package live_test

// sample-api:begin

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/domain/cart"
	domaincoupon "go-boilerplate/internal/domain/coupon"
	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/domain/purchase"
	couponcs "go-boilerplate/internal/infrastructure/rdb/command_service/coupon"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	cartrepo "go-boilerplate/internal/infrastructure/rdb/repository/cart"
	"go-boilerplate/internal/infrastructure/rdb/repository/cart/cartfixture"
	inquiryrepo "go-boilerplate/internal/infrastructure/rdb/repository/inquiry"
	productrepo "go-boilerplate/internal/infrastructure/rdb/repository/product"
	"go-boilerplate/internal/infrastructure/rdb/repository/product/productfixture"
	purchaserepo "go-boilerplate/internal/infrastructure/rdb/repository/purchase"
	userrepo "go-boilerplate/internal/infrastructure/rdb/repository/user"
	"go-boilerplate/internal/infrastructure/rdb/repository/user/userfixture"
	idempotencysq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/idempotency"
	outboxsq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/outbox"
	realtimesq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/realtime"
	rdbtestkit "go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	"go-boilerplate/internal/usecase/coupon/command"
	"go-boilerplate/internal/usecase/idempotency"
	inquiryuc "go-boilerplate/internal/usecase/inquiry"
	ucoutbox "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
)

const (
	sampleCategoryCode = int16(1)
	otherCategoryCode  = int16(2)
	sampleStatusCode   = int16(1)
)

var errInjected = xerrors.New("injected fault")

type postingFault struct {
	emitAt   int64
	complete bool
}

type faultyEmit struct {
	ucoutbox.EmitUsecase

	failAt int64
	calls  atomic.Int64
}

type faultyStore struct {
	idempotencybndry.Store

	fails bool
}

type sampleCatalog struct {
	statusID, categoryID, otherCategoryID uuid.UUID
	products                              []uuid.UUID
}

func TestSQLAuditSampleOperation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Q01 投稿と、同じキーの再送を記録する", auditPosting)
		t.Run("Q04 2 件目のイベントの登録の 40001 の後に、投稿の全部をやり直す", auditPostingRetry)
		t.Run("Q05 カートを明細込みで更新する", auditCartUpdate)
		t.Run("Q06 利用者を取得して更新する", auditUserUpdate)
		t.Run("Q07 公開中の商品の一覧と件数を取る", auditProductSearch)
		t.Run("Q08 クーポンを一括で発行する", auditBulkIssue)
		t.Run("Q09 購入を明細込みで登録する", auditPurchaseCreate)
		t.Run("Q10 商品の行をロックして取る", auditProductLock)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Q02 2 件目のイベントの登録の前の失敗で、投稿を取り消す", auditPostingEmitFault)
		t.Run("Q03 結果の保存の前の失敗で、投稿を取り消す", auditPostingCompleteFault)
	})
}

func (e *faultyEmit) Emit(ctx context.Context, in ucoutbox.EmitInput) (uuid.UUID, error) {
	if e.calls.Add(1) == e.failAt {
		return uuid.UUID{}, errInjected
	}
	return e.EmitUsecase.Emit(ctx, in)
}

func (s faultyStore) Complete(ctx context.Context, p idempotencybndry.CompleteParams) error {
	if s.fails {
		return errInjected
	}
	return s.Store.Complete(ctx, p)
}

func newPrice(t *testing.T, amount int64) money.Price {
	t.Helper()
	price, err := money.NewPrice(decimal.FromInt(amount))
	require.NoError(t, err)
	return price
}

// setupDB は、準備の文を流す、監査の外の接続です。
func (e *auditEnv) setupDB(t *testing.T) driver.DatabaseDriver {
	t.Helper()
	return e.isolated.Open(t, logging.NewTestLogger(t), func(rdbtestkit.StatementRecord) {})
}

func postingTables() []string {
	return []string{"inquiries", "inquiry_messages", "realtime_stream_sequences", "outbox", "idempotency_keys"}
}

func (e *auditEnv) posting(t *testing.T, fault postingFault) func(ctx context.Context) (map[string]any, error) {
	t.Helper()
	tf := e.tracerFactory()
	uc := inquiryuc.New(inquiryuc.Deps{
		Txm: e.mgr, Clock: system.NewClock(), Repo: inquiryrepo.New(e.measured, tf), Tracer: tf,
		Sequences: realtimesq.NewSequenceAllocator(e.measured, tf),
		Emit:      &faultyEmit{EmitUsecase: ucoutbox.NewEmit(outboxsq.New(e.measured, tf), tf), failAt: fault.emitAt},
	})
	store := faultyStore{Store: idempotencysq.New(e.measured, tf), fails: fault.complete}
	deps := idempotency.NewDeps(e.mgr, store, system.NewClock(), nil)
	userID, key := newID(t), uniqueKey(t)

	return func(ctx context.Context) (map[string]any, error) {
		ctx = idempotency.WithRequest(ctx, idempotency.Request{
			Scope: userID.String(), Key: key, Fingerprint: make([]byte, fingerprintSize),
			Method: "POST", Path: "/sqlaudit", OperationID: "sqlaudit",
		})
		view, replayed, err := idempotency.Run(ctx, deps, 201, func(ctx context.Context) (inquiryuc.MessageView, error) {
			return uc.AppendMessage(ctx, inquiryuc.AppendMessageParams{UserID: userID, Body: "sqlaudit"})
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"received": countOf(view.Body == "sqlaudit"), "business": countOf(!replayed)}, nil
	}
}

func auditPosting(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q01", envOptions{tables: postingTables()})
	post := env.posting(t, postingFault{})
	env.operate(
		t,
		productOperation{subCaseID: "first", tables: postingTables(), run: post},
		productOperation{subCaseID: "replay", tables: postingTables(), run: post},
	)
}

func auditPostingEmitFault(t *testing.T) {
	t.Parallel()
	runPostingFault(t, "Q02", postingFault{emitAt: 2})
}

func auditPostingCompleteFault(t *testing.T) {
	t.Parallel()
	runPostingFault(t, "Q03", postingFault{complete: true})
}

func runPostingFault(t *testing.T, caseID string, fault postingFault) {
	t.Helper()
	env := newAuditEnv(t, caseID, envOptions{tables: postingTables()})
	post := env.posting(t, fault)
	env.operate(t, productOperation{
		subCaseID: mainSection, tables: postingTables(),
		run: func(ctx context.Context) (map[string]any, error) {
			facts, err := post(ctx)
			require.ErrorIs(t, err, errInjected)
			return facts, err
		},
	})
}

func auditPostingRetry(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q04", envOptions{tables: postingTables()})
	for _, s := range []string{
		"CREATE SEQUENCE " + env.table("fail_once_calls"),
		"CREATE FUNCTION " + env.table("fail_once") + "() RETURNS trigger LANGUAGE plpgsql AS " +
			"$$ BEGIN IF nextval('fail_once_calls') = 1 THEN RAISE EXCEPTION 'injected fault' USING ERRCODE = '40001'; END IF; RETURN NEW; END $$",
		"CREATE TRIGGER fail_once AFTER INSERT ON " + env.table("outbox") +
			" FOR EACH ROW WHEN (NEW.event_type = 'inquiry.thread.updated.v1') EXECUTE FUNCTION " + env.table("fail_once") + "()",
	} {
		_, err := env.admin.Exec(context.Background(), s)
		require.NoError(t, err)
	}
	env.operate(t, productOperation{subCaseID: mainSection, tables: postingTables(), run: env.posting(t, postingFault{})})
	require.EqualValues(t, 1, env.sleeper.waits.Load())
}

func (e *auditEnv) inTx(run func(ctx context.Context) error) func(context.Context) (map[string]any, error) {
	return func(ctx context.Context) (map[string]any, error) { return nil, e.mgr.Do(ctx, run) }
}

func auditCartUpdate(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q05", envOptions{tables: []string{"carts", "cart_items"}})
	setup := env.setupDB(t)
	ownerID, kept, added := newID(t), newID(t), newID(t)
	cartID := cartfixture.InsertCartWithItem(context.Background(), t, setup, cartfixture.Cart{}, kept)
	cartfixture.InsertCartItem(context.Background(), t, setup, cartfixture.CartItem{CartID: cartID, ProductID: newID(t)})
	repo := cartrepo.New(env.measured, env.tracerFactory())
	update := func(items ...cart.CartItem) func(context.Context) (map[string]any, error) {
		c, err := cart.Reconstruct(cartID, cart.Attributes{OwnerID: &ownerID, Items: items, ExpiresAt: time.Now().Add(time.Hour)})
		require.NoError(t, err)
		return env.inTx(func(ctx context.Context) error { return repo.Update(ctx, c) })
	}
	item := func(productID uuid.UUID) cart.CartItem {
		return cart.NewCartItem(newID(t), cart.CartItemAttributes{ProductID: productID, Quantity: 2, AddedAt: time.Now()})
	}
	tables := []string{"cart_items"}

	env.operate(
		t,
		productOperation{subCaseID: "kept", tables: tables, run: update(item(kept), item(added))},
		productOperation{subCaseID: "emptied", tables: tables, run: update()},
	)
}

func auditUserUpdate(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q06", envOptions{tables: []string{"users"}})
	userID := userfixture.InsertUser(context.Background(), t, env.setupDB(t), userfixture.User{})
	repo := userrepo.New(env.measured, env.tracerFactory())

	env.operate(t, productOperation{
		subCaseID: mainSection, tables: []string{"users"},
		run: func(ctx context.Context) (map[string]any, error) {
			found := false
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				u, err := repo.FindByID(ctx, userID)
				if err != nil {
					return err
				}
				found = u.ID() == userID
				return repo.Update(ctx, u)
			})
			return map[string]any{"received": countOf(found)}, err
		},
	})
}

func catalogTables() []string {
	return []string{"products", "product_images", "product_statuses", "product_categories"}
}

func (e *auditEnv) seedCatalog(t *testing.T) sampleCatalog {
	t.Helper()
	ctx := context.Background()
	c := sampleCatalog{statusID: newID(t), categoryID: newID(t), otherCategoryID: newID(t)}
	for _, row := range []struct {
		table string
		id    uuid.UUID
		name  string
		code  int16
	}{
		{"product_statuses", c.statusID, "status", sampleStatusCode},
		{"product_categories", c.categoryID, "category", sampleCategoryCode},
		{"product_categories", c.otherCategoryID, "other", otherCategoryCode},
	} {
		insert := "INSERT INTO " + e.table(row.table) + " (id, name, code, sort_key) VALUES ($1, $2, $3, $3)"
		_, err := e.admin.Exec(ctx, insert, row.id, row.name, row.code)
		require.NoError(t, err)
	}
	setup, now := e.setupDB(t), time.Now()
	for i, p := range []productfixture.Product{
		{Name: "needle", CategoryID: c.categoryID, PublishedAt: new(now.Add(-time.Hour))},
		{Name: "second", CategoryID: c.categoryID, PublishedAt: new(now.Add(-2 * time.Hour))},
		{Name: "third", CategoryID: c.otherCategoryID, PublishedAt: new(now.Add(-3 * time.Hour))},
		{Name: "unpublished", CategoryID: c.categoryID},
	} {
		p.StatusID, p.Price, p.Quantity = c.statusID, decimal.FromInt(int64(100+i)), 5
		c.products = append(c.products, productfixture.InsertProduct(ctx, t, setup, p))
	}
	return c
}

func auditProductSearch(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q07", envOptions{tables: catalogTables()})
	catalog := env.seedCatalog(t)
	repo := productrepo.New(env.measured, env.tracerFactory())
	var last *product.Product
	list := func(params func() product.ListParams) func(context.Context) (map[string]any, error) {
		return func(ctx context.Context) (map[string]any, error) {
			found, err := repo.FindPublishedList(ctx, params())
			if len(found) > 0 {
				last = found[len(found)-1]
			}
			return map[string]any{"received": len(found)}, err
		}
	}
	count := func(filter product.SearchFilter) func(context.Context) (map[string]any, error) {
		return func(ctx context.Context) (map[string]any, error) {
			n, err := repo.CountPublished(ctx, filter)
			return map[string]any{"business": n}, err
		}
	}
	var boundary product.ListParams

	env.operate(
		t,
		productOperation{subCaseID: "first", noTx: true, run: func(ctx context.Context) (map[string]any, error) {
			facts, err := list(func() product.ListParams { return product.ListParams{Limit: 2} })(ctx)
			if last != nil {
				boundary = product.ListParams{Limit: 2, AfterPublishedAt: last.PublishedAt(), AfterID: new(last.ID())}
			}
			return facts, err
		}},
		productOperation{subCaseID: "filtered", noTx: true, run: list(func() product.ListParams {
			return product.ListParams{
				Limit:      2,
				CategoryID: &catalog.categoryID, StatusID: &catalog.statusID, Keyword: new("needle"),
				CategoryCodes: []int16{sampleCategoryCode, otherCategoryCode}, StatusCodes: []int16{sampleStatusCode, sampleStatusCode + 1},
				MinPrice: new(newPrice(t, 1)), MaxPrice: new(newPrice(t, 1000)),
				MinQuantity: new(int32(1)), MaxQuantity: new(int32(10)), Discontinued: new(false),
			}
		})},
		productOperation{subCaseID: "next", noTx: true, run: list(func() product.ListParams { return boundary })},
		productOperation{subCaseID: "count", noTx: true, run: count(product.SearchFilter{})},
		productOperation{subCaseID: "countJoined", noTx: true, run: count(product.SearchFilter{CategoryCodes: []int16{sampleCategoryCode}})},
	)
}

func auditBulkIssue(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q08", envOptions{tables: []string{"users", "coupons"}})
	setup := env.setupDB(t)
	discount, err := domaincoupon.NewRateDiscount(decimal.FromInt(1))
	require.NoError(t, err)
	service := couponcs.New(env.measured, env.tracerFactory())
	issue := func(ctx context.Context) (map[string]any, error) {
		var result command.IssuePromotionalCouponsResult
		err := env.mgr.Do(ctx, func(ctx context.Context) error {
			var err error
			now := time.Now()
			result, err = service.IssuePromotionalCoupons(ctx, command.IssuePromotionalCouponsParams{
				Scope: domaincoupon.NewAllScope(), Discount: discount, ExpiresAt: now.Add(time.Hour), IssuedAt: now,
			})
			return err
		})
		return map[string]any{"received": result.RecipientCount, "business": result.IssuedCouponCount}, err
	}
	tables := []string{"coupons"}

	env.operate(
		t,
		productOperation{subCaseID: "nobody", tables: tables, run: issue},
		productOperation{subCaseID: "three", tables: tables, run: func(ctx context.Context) (map[string]any, error) {
			for range 3 {
				userfixture.InsertUser(context.WithoutCancel(ctx), t, setup, userfixture.User{})
			}
			return issue(ctx)
		}},
	)
}

func auditPurchaseCreate(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q09", envOptions{tables: []string{"purchases", "purchase_details", "purchase_statuses"}})
	copyStatuses := "INSERT INTO " + env.table("purchase_statuses") +
		" (id, name, code, sort_key) SELECT id, name, code, sort_key FROM public.purchase_statuses"
	_, err := env.admin.Exec(context.Background(), copyStatuses)
	require.NoError(t, err)
	repo := purchaserepo.New(env.measured, env.tracerFactory())
	create := func(details int) func(context.Context) (map[string]any, error) {
		inputs, locked := make([]purchase.DetailInput, details), make([]purchase.LockedProduct, details)
		for i := range details {
			productID := newID(t)
			inputs[i] = purchase.DetailInput{ID: newID(t), ProductID: productID, Quantity: 1}
			locked[i] = purchase.NewLockedProduct(productID, purchase.LockedProductAttributes{
				Price:     newPrice(t, 800),
				Quantity:  10,
				Published: true,
			})
		}
		p, err := purchase.New(newID(t), uniqueKey(t), newID(t), inputs, locked)
		require.NoError(t, err)
		return env.inTx(func(ctx context.Context) error { return repo.Create(ctx, p) })
	}
	tables := []string{"purchases", "purchase_details"}

	env.operate(
		t,
		productOperation{subCaseID: "one", tables: tables, run: create(1)},
		productOperation{subCaseID: "two", tables: tables, run: create(2)},
	)
}

func auditProductLock(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q10", envOptions{tables: catalogTables()})
	catalog := env.seedCatalog(t)
	repo := productrepo.New(env.measured, env.tracerFactory())

	env.operate(
		t,
		productOperation{subCaseID: "one", run: func(ctx context.Context) (map[string]any, error) {
			found := false
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				p, err := repo.LockByID(ctx, catalog.products[0])
				if err != nil {
					return err
				}
				found = p.ID() == catalog.products[0]
				return nil
			})
			return map[string]any{"received": countOf(found)}, err
		}},
		productOperation{subCaseID: "many", run: func(ctx context.Context) (map[string]any, error) {
			received := 0
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				found, err := repo.LockByIDs(ctx, catalog.products[:2])
				received = len(found)
				return err
			})
			return map[string]any{"received": received}, err
		}},
	)
}

// sample-api:end
