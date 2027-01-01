package cart

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincart "go-boilerplate/internal/domain/cart"
	"go-boilerplate/internal/domain/lexicon/money"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/cart/cartfixture"
	"go-boilerplate/internal/infrastructure/rdb/repository/product/productfixture"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	decimaltestkit "go-boilerplate/pkg/decimal/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedUserID は、既存 seed の FK 対象です。
const seedUserID = "550e8400-e29b-41d4-a716-446655440000"

// baseTime は、テストで用いる基準時刻です。
// carts.created_at は DB が NOW() を刻むため、集約の不変条件（有効期限は作成日時より後）を
// 満たすには基準を現在より後に置く必要があります。各ケースはこの値からの相対で時刻を組み立てます。
// マイクロ秒へ丸めるのは、保存された値と往復後の値を等価比較できるようにするためです。
var baseTime = time.Now().UTC().Truncate(time.Microsecond).Add(time.Hour)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)
	return id
}

func mustNewUUID(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

// newTestToken は、指定した接尾辞で終わる規定長のセッショントークンを作ります。
func newTestToken(t *testing.T, suffix string) domaincart.SessionToken {
	t.Helper()
	value := strings.Repeat("a", 43-len(suffix)) + suffix
	token, err := domaincart.NewSessionToken(value)
	require.NoError(t, err)
	return token
}

// insertProduct は、明細の FK を満たす商品を挿入し、その ID を返します。
func insertProduct(ctx context.Context, t *testing.T, db driver.DatabaseDriver, seed string) uuid.UUID {
	t.Helper()
	return productfixture.InsertProduct(ctx, t, db, productfixture.Product{
		ID: mustParse(t, seed), Name: "cart-repo-test-" + seed, Price: decimal.FromInt(1000), Quantity: 20,
	})
}

// canceledContext は、キャンセル済みのコンテキストを返します。
func canceledContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func readDBNow(ctx context.Context, t *testing.T, db driver.DatabaseDriver) time.Time {
	t.Helper()
	now, err := testkit.TransactionTime(ctx, db)
	require.NoError(t, err)
	return now
}

func readCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) *model.Cart {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart_test.read_cart")).Where(q.Cart.ID.Eq(id)).Take()
	require.NoError(t, err)
	return row
}

func readCartItem(ctx context.Context, t *testing.T, db driver.DatabaseDriver, cartID, productID uuid.UUID) *model.CartItem {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart_test.read_cart_item")).
		Where(q.CartItem.CartID.Eq(cartID), q.CartItem.ProductID.Eq(productID)).Take()
	require.NoError(t, err)
	return row
}

// insertBrokenCart は、ドメインが受け付けない値のゲストカートを、Repository を通さずに挿入し、その ID を返します。
func insertBrokenCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, sessionToken string, expiresAt time.Time) uuid.UUID {
	t.Helper()
	id := mustNewUUID(t)
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "cart_test.insert_broken_cart")).
		Omit(q.Cart.CreatedAt, q.Cart.UpdatedAt).
		Create(&model.Cart{ID: id, SessionToken: &sessionToken, ExpiresAt: expiresAt}))
	return id
}

func backdateCart(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID, at time.Time) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	res, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart_test.backdate_cart")).
		Where(q.Cart.ID.Eq(id)).
		UpdateSimple(q.Cart.CreatedAt.Value(at), q.Cart.UpdatedAt.Value(at))
	require.NoError(t, err)
	require.EqualValues(t, 1, res.RowsAffected)
}

// newGuestCart は、明細を持たないゲストカートを組み立てます（永続化はしません）。
func newGuestCart(t *testing.T, suffix string) *domaincart.Cart {
	t.Helper()
	return newGuestCartWithID(t, mustNewUUID(t), suffix)
}

// newGuestCartWithID は、id を指定してゲストカートを組み立てるテストヘルパーです。
func newGuestCartWithID(t *testing.T, id uuid.UUID, suffix string) *domaincart.Cart {
	t.Helper()
	c, err := domaincart.NewForGuest(id, newTestToken(t, suffix), baseTime.Add(24*time.Hour))
	require.NoError(t, err)
	return c
}

// newOwnerCart は、所有者が確定した空のカートを組み立てるテストヘルパーです。
func newOwnerCart(t *testing.T, ownerID uuid.UUID) *domaincart.Cart {
	t.Helper()
	c, err := domaincart.NewForOwner(mustNewUUID(t), domaincart.Attributes{
		OwnerID:   &ownerID,
		ExpiresAt: baseTime.Add(24 * time.Hour),
	})
	require.NoError(t, err)
	return c
}

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &repository{
		tracer: tf.Infra(),
		db:     testDB,
	}
	actual := New(testDB, tf)
	assert.Equal(t, expected, actual)
}

func Test_repository_Create(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ゲストカートを明細込みで登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c1000000-0000-4000-8000-000000000001")
				c := newGuestCart(t, "cr1")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 3}, baseTime))

				require.NoError(t, repo.Create(ctx, c))

				got, err := repo.FindBySessionToken(ctx, *c.SessionToken())
				require.NoError(t, err)
				assert.Equal(t, c.ID(), got.ID())
				assert.Nil(t, got.OwnerID())
				require.Len(t, got.Items(), 1)
				assert.Equal(t, productID, got.Items()[0].ProductID())
				assert.Equal(t, 3, got.Items()[0].Quantity())
			})
		})

		t.Run("所有者付きの空カートを登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				c, err := domaincart.NewForOwner(mustNewUUID(t), domaincart.Attributes{OwnerID: &ownerID, ExpiresAt: baseTime.Add(24 * time.Hour)})
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, c))

				got, ferr := repo.FindByOwnerID(ctx, ownerID)
				require.NoError(t, ferr)
				assert.Equal(t, ownerID, *got.OwnerID())
				assert.Nil(t, got.SessionToken())
				assert.Empty(t, got.Items())
			})
		})

		t.Run("提示価格を保存し復元できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c1000000-0000-4000-8000-000000000002")
				c := newGuestCart(t, "cr2")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
				price, err := money.NewPrice(decimal.FromInt(1234))
				require.NoError(t, err)
				c.MarkSeen(map[uuid.UUID]money.Price{productID: price})

				require.NoError(t, repo.Create(ctx, c))

				got, ferr := repo.FindBySessionToken(ctx, *c.SessionToken())
				require.NoError(t, ferr)
				require.NotNil(t, got.Items()[0].LastSeenPrice())
				assert.Equal(t, "1234", got.Items()[0].LastSeenPrice().String())
			})
		})

		t.Run("カートと明細の全ての列を書き監査日時はDBが決める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c1000000-0000-4000-8000-000000000003")
				c := newGuestCart(t, "cr3")
				itemID := mustNewUUID(t)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: itemID, ProductID: productID, Quantity: 4}, baseTime))
				price, err := money.NewPrice(decimal.FromInt(1234))
				require.NoError(t, err)
				c.MarkSeen(map[uuid.UUID]money.Price{productID: price})

				require.NoError(t, repo.Create(ctx, c))

				now := readDBNow(ctx, t, testDB)
				gotCart := readCart(ctx, t, testDB, c.ID())
				assert.Nil(t, gotCart.UserID)
				require.NotNil(t, gotCart.SessionToken)
				assert.Equal(t, c.SessionToken().Value(), *gotCart.SessionToken)
				assert.True(t, c.ExpiresAt().Equal(gotCart.ExpiresAt))
				assert.True(t, now.Equal(gotCart.CreatedAt))
				assert.True(t, now.Equal(gotCart.UpdatedAt))

				gotItem := readCartItem(ctx, t, testDB, c.ID(), productID)
				assert.Equal(t, itemID, gotItem.ID)
				assert.Equal(t, int32(4), gotItem.Quantity)
				require.NotNil(t, gotItem.LastSeenPrice)
				assert.Equal(t, decimaltestkit.MustParse(t, "1234"), *gotItem.LastSeenPrice)
				assert.True(t, baseTime.Equal(gotItem.AddedAt))
				assert.True(t, now.Equal(gotItem.CreatedAt))
				assert.True(t, now.Equal(gotItem.UpdatedAt))
			})
		})

		t.Run("明細が無ければカートだけを登録し、上限の件数の明細は1つの文で登録する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := New(observed, observability.NewNoopTracerFactory(t))

			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				const maxItems = 50
				full := newGuestCart(t, "cr5")
				for i := range maxItems {
					productID := insertProduct(ctx, t, observed, fmt.Sprintf("c1000000-0000-4000-8000-%012d", 500+i))
					item := domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: i + 1}
					require.NoError(t, full.SetItem(item, baseTime.Add(time.Duration(i)*time.Second)))
				}
				queries = nil

				require.NoError(t, observedRepo.Create(ctx, newGuestCart(t, "cr4")))
				require.NoError(t, observedRepo.Create(ctx, full))

				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "cart.create", Status: "success"},
					{Name: "cart.create", Status: "success"},
					{Name: "cart.create_items", Status: "success"},
				}, queries)
				got, err := observedRepo.LockByID(ctx, full.ID())
				require.NoError(t, err)
				require.Len(t, got.Items(), maxItems)
				for i, want := range full.Items() {
					item := got.Items()[i]
					assert.Equal(t, want.ID(), item.ID())
					assert.Equal(t, want.ProductID(), item.ProductID())
					assert.Equal(t, want.Quantity(), item.Quantity())
					assert.True(t, want.AddedAt().Equal(item.AddedAt()))
				}
				return errRollbackRaceTx
			})

			require.ErrorIs(t, err, errRollbackRaceTx)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同一セッショントークンの二重登録はConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first := newGuestCart(t, "dup")
				require.NoError(t, repo.Create(ctx, first))

				second, err := domaincart.NewForGuest(
					mustNewUUID(t), *first.SessionToken(), baseTime.Add(24*time.Hour),
				)
				require.NoError(t, err)

				require.ErrorIs(t, repo.Create(ctx, second), apperror.ErrConflict)
			})
		})

		t.Run("同一所有者の二重登録はConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				first, err := domaincart.NewForOwner(
					mustNewUUID(t),
					domaincart.Attributes{OwnerID: &ownerID, ExpiresAt: baseTime.Add(24 * time.Hour)},
				)
				require.NoError(t, err)
				require.NoError(t, repo.Create(ctx, first))

				second, nerr := domaincart.NewForOwner(
					mustNewUUID(t),
					domaincart.Attributes{OwnerID: &ownerID, ExpiresAt: baseTime.Add(24 * time.Hour)},
				)
				require.NoError(t, nerr)

				require.ErrorIs(t, repo.Create(ctx, second), apperror.ErrConflict)
			})
		})

		t.Run("存在しない商品の明細はエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newGuestCart(t, "fk1")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: mustNewUUID(t), Quantity: 1}, baseTime))

				require.Error(t, repo.Create(ctx, c))
			})
		})

		t.Run("明細の途中で失敗するとカートも先の明細も残らない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			productID := insertCommittedProduct(t, testDB, "cb000000-0000-4000-8000-000000000001")
			target := newGuestCart(t, "fla")
			deleteCartAtEnd(t, testDB, target.ID())
			require.NoError(t, target.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
			// 明細をまとめた INSERT が、存在しない商品の外部キー違反で失敗する。
			missing := domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: mustNewUUID(t), Quantity: 1}
			require.NoError(t, target.SetItem(missing, baseTime.Add(time.Minute)))

			err := newTxManager(t, testDB).Do(t.Context(), func(ctx context.Context) error { return repo.Create(ctx, target) })

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			_, err = repo.LockByID(t.Context(), target.ID())
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}

func Test_repository_FindGuestCartRef(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("明細のある期限切れのカートを親行だけの1文で取得する", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := New(db, observability.NewNoopTracerFactory(t))
			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				c, err := domaincart.NewForGuest(mustNewUUID(t), newTestToken(t, "ref"), baseTime.Add(-time.Hour))
				require.NoError(t, err)
				productID := insertProduct(ctx, t, db, "c4000000-0000-4000-8000-000000000012")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
				require.NoError(t, observedRepo.Create(ctx, c))
				require.NoError(t, observedRepo.Create(ctx, newGuestCart(t, "ref_other")))
				queries = nil

				got, err := observedRepo.FindGuestCartRef(ctx, *c.SessionToken())
				require.NoError(t, err)
				assert.Equal(t, c.ID(), got.ID())
				assert.False(t, got.IsExpired(c.ExpiresAt()))
				assert.True(t, got.IsExpired(c.ExpiresAt().Add(time.Nanosecond)))
				assert.Equal(t, []testkit.ObservedQuery{{Name: "cart.find_guest_cart_ref", Status: "success"}}, queries)
				return errRollbackRaceTx
			})
			require.ErrorIs(t, err, errRollbackRaceTx)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("別トークンのカートだけがあればNotFoundを返す", func(t *testing.T) {
			t.Parallel()
			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newGuestCart(t, "ref_unrelated")))
				_, err := repo.FindGuestCartRef(ctx, newTestToken(t, "ref_missing"))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
		t.Run("取得がキャンセルされた場合はErrCanceledを返す", func(t *testing.T) {
			t.Parallel()
			_, err := repo.FindGuestCartRef(canceledContext(t), newTestToken(t, "ref_canceled"))
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_FindBySessionToken(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("明細を追加日時の昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				older := insertProduct(ctx, t, testDB, "c2000000-0000-4000-8000-000000000001")
				newer := insertProduct(ctx, t, testDB, "c2000000-0000-4000-8000-000000000002")
				c := newGuestCart(t, "ord")
				require.NoError(
					t,
					c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: newer, Quantity: 1}, baseTime.Add(time.Hour)),
				)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: older, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				got, err := repo.FindBySessionToken(ctx, *c.SessionToken())

				require.NoError(t, err)
				require.Len(t, got.Items(), 2)
				assert.Equal(t, older, got.Items()[0].ProductID())
				assert.Equal(t, newer, got.Items()[1].ProductID())
			})
		})

		t.Run("期限切れのカートも取り除かずに返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c, err := domaincart.NewForGuest(mustNewUUID(t), newTestToken(t, "exp"), baseTime)
				require.NoError(t, err)
				require.NoError(t, repo.Create(ctx, c))

				got, ferr := repo.FindBySessionToken(ctx, *c.SessionToken())

				require.NoError(t, ferr)
				assert.True(t, got.IsExpired(baseTime.Add(time.Hour)))
			})
		})

		t.Run("ほかのカートがあっても指定したトークンのカートだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newGuestCart(t, "fsa")))
				target := newGuestCart(t, "fsb")
				require.NoError(t, repo.Create(ctx, target))

				got, err := repo.FindBySessionToken(ctx, *target.SessionToken())

				require.NoError(t, err)
				assert.Equal(t, target.ID(), got.ID())
			})
		})

		t.Run("追加日時が同じ明細はIDの昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				high := insertProduct(ctx, t, testDB, "c2000000-0000-4000-8000-000000000011")
				low := insertProduct(ctx, t, testDB, "c2000000-0000-4000-8000-000000000012")
				target := newGuestCart(t, "tie")
				highID := mustParse(t, "c9000000-0000-4000-8000-0000000000fe")
				require.NoError(t, target.SetItem(domaincart.SetItemAttributes{ItemID: highID, ProductID: high, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, target))
				cartfixture.InsertCartItem(ctx, t, testDB, cartfixture.CartItem{
					ID: mustParse(t, "c9000000-0000-4000-8000-000000000002"), CartID: target.ID(), ProductID: low, Quantity: 1, AddedAt: baseTime,
				})

				got, err := repo.FindBySessionToken(ctx, *target.SessionToken())

				require.NoError(t, err)
				require.Len(t, got.Items(), 2)
				assert.Equal(t, low, got.Items()[0].ProductID())
				assert.Equal(t, high, got.Items()[1].ProductID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないトークンはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.FindBySessionToken(ctx, newTestToken(t, "nfd"))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("ほかのカートがあっても存在しないトークンはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newGuestCart(t, "fsc")))

				_, err := repo.FindBySessionToken(ctx, newTestToken(t, "fsd"))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("キャンセル済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.FindBySessionToken(canceledContext(t), newTestToken(t, "fse"))
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_FindByOwnerID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有者のカートを明細込みで返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c3000000-0000-4000-8000-000000000001")
				ownerID := mustParse(t, seedUserID)
				c, err := domaincart.NewForOwner(mustNewUUID(t), domaincart.Attributes{OwnerID: &ownerID, ExpiresAt: baseTime.Add(24 * time.Hour)})
				require.NoError(t, err)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 2}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				got, ferr := repo.FindByOwnerID(ctx, ownerID)

				require.NoError(t, ferr)
				assert.Equal(t, c.ID(), got.ID())
				require.Len(t, got.Items(), 1)
				assert.Equal(t, 2, got.Items()[0].Quantity())
			})
		})

		t.Run("ほかのカートがあっても指定した所有者のカートだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newGuestCart(t, "foa")))
				ownerID := mustParse(t, seedUserID)
				target := newOwnerCart(t, ownerID)
				require.NoError(t, repo.Create(ctx, target))

				got, err := repo.FindByOwnerID(ctx, ownerID)

				require.NoError(t, err)
				assert.Equal(t, target.ID(), got.ID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しない所有者はNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.FindByOwnerID(ctx, mustNewUUID(t))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("ほかの所有者のカートがあっても存在しない所有者はNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newOwnerCart(t, mustParse(t, seedUserID))))

				_, err := repo.FindByOwnerID(ctx, mustNewUUID(t))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("キャンセル済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.FindByOwnerID(canceledContext(t), mustNewUUID(t))
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_LockByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDからカートを明細込みで返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c4000000-0000-4000-8000-000000000001")
				c := newGuestCart(t, "lck")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				got, err := repo.LockByID(ctx, c.ID())

				require.NoError(t, err)
				assert.Equal(t, c.ID(), got.ID())
				require.Len(t, got.Items(), 1)
			})
		})

		t.Run("ほかのカートがあっても指定したIDのカートだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newGuestCart(t, "lia")))
				target := newGuestCart(t, "lib")
				require.NoError(t, repo.Create(ctx, target))

				got, err := repo.LockByID(ctx, target.ID())

				require.NoError(t, err)
				assert.Equal(t, target.ID(), got.ID())
			})
		})

		t.Run("txが終わるまで対象の行だけを押さえる", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			target, other := newGuestCart(t, "lka"), newGuestCart(t, "lkb")
			createCommittedCart(t, repo, target)
			createCommittedCart(t, repo, other)

			outside := t.Context()
			require.NoError(t, newTxManager(t, testDB).Do(outside, func(ctx context.Context) error {
				_, err := repo.LockByID(ctx, target.ID())
				require.NoError(t, err)
				requireLockNotAvailable(t, testkit.TryKeyShareLock(outside, testDB, "carts", target.ID()))
				require.NoError(t, tryLockCart(outside, testDB, other.ID()))
				return nil
			}))
			require.NoError(t, tryLockCart(outside, testDB, target.ID()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないIDはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.LockByID(ctx, mustNewUUID(t))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("トークンの形式が壊れた行はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 規定長に満たないトークンは値オブジェクトの不変条件に違反する。
				id := insertBrokenCart(ctx, t, testDB, "too-short", baseTime.Add(24*time.Hour))

				_, lerr := repo.LockByID(ctx, id)
				require.ErrorIs(t, lerr, apperror.ErrInternal)
			})
		})

		t.Run("有効期限が作成日時より後でない行はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// created_at は DB が NOW() を刻むため、過去の有効期限は集約の不変条件に違反する。
				id := insertBrokenCart(ctx, t, testDB, newTestToken(t, "brk").Value(), time.Now().UTC().Add(-time.Hour))

				_, lerr := repo.LockByID(ctx, id)
				require.ErrorIs(t, lerr, apperror.ErrInternal)
			})
		})

		t.Run("数量が範囲外の明細を持つ行はErrInternalへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c4000000-0000-4000-8000-000000000002")
				c := newGuestCart(t, "qty")
				require.NoError(t, repo.Create(ctx, c))
				// 数量の上限はドメインだけが持ち、DB の CHECK は下限しか見ていない。
				q := query.Use(driver.Gorm(ctx, testDB))
				require.NoError(t, q.CartItem.WithContext(driver.WithQueryName(ctx, "cart_test.insert_broken_cart_item")).
					Omit(q.CartItem.AddedAt, q.CartItem.CreatedAt, q.CartItem.UpdatedAt).
					Create(&model.CartItem{ID: mustNewUUID(t), CartID: c.ID(), ProductID: productID, Quantity: 1000}))

				_, lerr := repo.LockByID(ctx, c.ID())
				require.ErrorIs(t, lerr, apperror.ErrInternal)
			})
		})

		t.Run("キャンセル済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.LockByID(canceledContext(t), mustNewUUID(t))
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_LockByIDs(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数のIDを親と明細の計2文で取得する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := New(observed, observability.NewNoopTracerFactory(t))
			err := newTxManager(t, observed).Do(t.Context(), func(ctx context.Context) error {
				productID := insertProduct(ctx, t, observed, "c4000000-0000-4000-8000-000000000011")
				a := newGuestCart(t, "lks1")
				require.NoError(t, a.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
				require.NoError(t, observedRepo.Create(ctx, a))
				b := newGuestCart(t, "lks2")
				require.NoError(t, observedRepo.Create(ctx, b))

				queries = nil
				got, err := observedRepo.LockByIDs(ctx, []uuid.UUID{a.ID(), b.ID()})

				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "cart.lock_by_ids", Status: "success"},
					{Name: "cart.lock_by_ids", Status: "success"},
				}, queries)
				byID := map[uuid.UUID]int{}
				for i, c := range got {
					byID[c.ID()] = i
				}
				require.Contains(t, byID, a.ID())
				require.Contains(t, byID, b.ID())
				assert.Len(t, got[byID[a.ID()]].Items(), 1)
				assert.Empty(t, got[byID[b.ID()]].Items())
				return errRollbackRaceTx
			})
			require.ErrorIs(t, err, errRollbackRaceTx)
		})

		t.Run("作成順がid順と逆でもid昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// UUIDv7 は採番順に増えるため、採番した順に作ると挿入順と id 順が一致し、
				// ORDER BY を外してもヒープ順が偶然昇順になる。id を固定して逆順に作る。
				high := newGuestCartWithID(t, mustParse(t, "c9000000-0000-4000-8000-0000000000ff"), "lko1")
				require.NoError(t, repo.Create(ctx, high))
				low := newGuestCartWithID(t, mustParse(t, "c9000000-0000-4000-8000-000000000001"), "lko2")
				require.NoError(t, repo.Create(ctx, low))

				got, err := repo.LockByIDs(ctx, []uuid.UUID{high.ID(), low.ID()})

				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, low.ID(), got[0].ID())
				assert.Equal(t, high.ID(), got[1].ID())
			})
		})

		t.Run("不存在のIDは結果に現れず件数が減る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				a := newGuestCart(t, "lkm")
				require.NoError(t, repo.Create(ctx, a))

				got, err := repo.LockByIDs(ctx, []uuid.UUID{a.ID(), mustNewUUID(t)})

				require.NoError(t, err)
				assert.Len(t, got, 1)
			})
		})

		t.Run("空のIDでは空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.LockByIDs(ctx, []uuid.UUID{})

				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("渡していないIDのカートは返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				target := newGuestCart(t, "lsa")
				require.NoError(t, repo.Create(ctx, target))
				require.NoError(t, repo.Create(ctx, newGuestCart(t, "lsb")))

				got, err := repo.LockByIDs(ctx, []uuid.UUID{target.ID()})

				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, target.ID(), got[0].ID())
			})
		})

		t.Run("カートがあっても空のIDでは空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newGuestCart(t, "lsc")))

				got, err := repo.LockByIDs(ctx, []uuid.UUID{})

				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})

		t.Run("txが終わるまで渡した全ての行だけを押さえる", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			first, second, other := newGuestCart(t, "lkc"), newGuestCart(t, "lkd"), newGuestCart(t, "lke")
			createCommittedCart(t, repo, first)
			createCommittedCart(t, repo, second)
			createCommittedCart(t, repo, other)

			outside := t.Context()
			require.NoError(t, newTxManager(t, testDB).Do(outside, func(ctx context.Context) error {
				_, err := repo.LockByIDs(ctx, []uuid.UUID{first.ID(), second.ID()})
				require.NoError(t, err)
				requireLockNotAvailable(t, testkit.TryKeyShareLock(outside, testDB, "carts", first.ID()))
				requireLockNotAvailable(t, testkit.TryKeyShareLock(outside, testDB, "carts", second.ID()))
				require.NoError(t, tryLockCart(outside, testDB, other.ID()))
				return nil
			}))
			require.NoError(t, tryLockCart(outside, testDB, first.ID()))
			require.NoError(t, tryLockCart(outside, testDB, second.ID()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1件でも再構築に失敗すれば正常な行も返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ok := newGuestCart(t, "lkerr")
				require.NoError(t, repo.Create(ctx, ok))

				broken := insertBrokenCart(ctx, t, testDB, "too-short", baseTime.Add(24*time.Hour))

				got, lerr := repo.LockByIDs(ctx, []uuid.UUID{ok.ID(), broken})

				require.ErrorIs(t, lerr, apperror.ErrInternal)
				assert.Nil(t, got)
			})
		})

		t.Run("キャンセル済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.LockByIDs(canceledContext(t), []uuid.UUID{mustNewUUID(t)})
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_ensureOwnerCartRow(t *testing.T) {
	t.Parallel()
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("キャンセルされた確保はエラーを返す", func(t *testing.T) {
			t.Parallel()
			repo := &repository{db: testkit.NewTestDB(t)}
			c := newOwnerCart(t, mustParse(t, seedUserID))
			row, err := repo.ensureOwnerCartRow(canceledContext(t), c)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, row)
		})
	})
}

func Test_repository_EnsureOwnerCartID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("初回は作成したID、競合時は既存IDを返す", func(t *testing.T) {
			t.Parallel()
			testkit.HoldSuiteSerialization(t, testDB)
			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := New(db, observability.NewNoopTracerFactory(t))
			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				ownerID := mustParse(t, seedUserID)
				candidate := newOwnerCart(t, ownerID)
				queries = nil
				created, err := observedRepo.EnsureOwnerCartID(ctx, candidate)
				require.NoError(t, err)
				assert.Equal(t, candidate.ID(), created)
				assert.Equal(t, []testkit.ObservedQuery{{Name: "cart.create_owner_if_absent", Status: "success"}}, queries)

				productID := insertProduct(ctx, t, db, "c4000000-0000-4000-8000-000000000013")
				attrs := domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}
				require.NoError(t, candidate.SetItem(attrs, baseTime))
				require.NoError(t, observedRepo.Update(ctx, candidate))

				queries = nil
				existing, err := observedRepo.EnsureOwnerCartID(ctx, newOwnerCart(t, ownerID))
				require.NoError(t, err)
				assert.Equal(t, created, existing)
				assert.Equal(t, []testkit.ObservedQuery{{Name: "cart.create_owner_if_absent", Status: "success"}}, queries)
				return errRollbackRaceTx
			})
			require.ErrorIs(t, err, errRollbackRaceTx)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("所有者が存在しなければゼロIDとErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()
			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				id, err := repo.EnsureOwnerCartID(ctx, newOwnerCart(t, mustNewUUID(t)))
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				assert.Equal(t, uuid.UUID{}, id)
			})
		})
	})
}

func Test_repository_CreateOwnerIfAbsent(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有者のカートが無ければ作って返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				c := newOwnerCart(t, ownerID)

				got, err := repo.CreateOwnerIfAbsent(ctx, c)
				require.NoError(t, err)
				assert.Equal(t, c.ID(), got.ID())
				assert.Nil(t, got.SessionToken())
				assert.Empty(t, got.Items())

				persisted, ferr := repo.FindByOwnerID(ctx, ownerID)
				require.NoError(t, ferr)
				assert.Equal(t, c.ID(), persisted.ID())
			})
		})

		t.Run("既にある場合は衝突にせず既存を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				existing := newOwnerCart(t, ownerID)
				require.NoError(t, repo.Create(ctx, existing))

				got, err := repo.CreateOwnerIfAbsent(ctx, newOwnerCart(t, ownerID))
				require.NoError(t, err)
				assert.Equal(t, existing.ID(), got.ID())
			})
		})

		t.Run("返した既存のカートは、確定するまで、別の tx が更新できない", func(t *testing.T) {
			t.Parallel()

			requireExistingCartHeldUntilCommit(t)
		})

		t.Run("既存カートの明細を追加順で返し親行の再取得を行わない", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := New(db, observability.NewNoopTracerFactory(t))
			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				firstProductID := insertProduct(ctx, t, db, "c8000000-0000-4000-8000-000000000001")
				secondProductID := insertProduct(ctx, t, db, "c8000000-0000-4000-8000-000000000002")
				ownerID := mustParse(t, seedUserID)
				existing := newOwnerCart(t, ownerID)
				require.NoError(t, existing.SetItem(domaincart.SetItemAttributes{
					ItemID: mustNewUUID(t), ProductID: secondProductID, Quantity: 5,
				}, baseTime.Add(time.Minute)))
				require.NoError(t, existing.SetItem(domaincart.SetItemAttributes{
					ItemID: mustNewUUID(t), ProductID: firstProductID, Quantity: 3,
				}, baseTime))
				require.NoError(t, observedRepo.Create(ctx, existing))

				queries = nil
				got, err := observedRepo.CreateOwnerIfAbsent(ctx, newOwnerCart(t, ownerID))

				require.NoError(t, err)
				assert.Equal(t, existing.ID(), got.ID())
				items := got.Items()
				require.Len(t, items, 2)
				assert.Equal(t, firstProductID, items[0].ProductID())
				assert.Equal(t, secondProductID, items[1].ProductID())
				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "cart.create_owner_if_absent", Status: "success"},
					{Name: "cart.find_items", Status: "success"},
				}, queries)
				return errRollbackRaceTx
			})
			require.ErrorIs(t, err, errRollbackRaceTx)
		})

		t.Run("既にある行の全ての列を渡した値でなくDBの値で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				existing := newOwnerCart(t, ownerID)
				require.NoError(t, repo.Create(ctx, existing))
				expiresAt := baseTime.Add(-10 * time.Hour)
				createdAt := baseTime.Add(-30 * time.Hour)
				updatedAt := baseTime.Add(-20 * time.Hour)
				q := query.Use(driver.Gorm(ctx, testDB))
				res, err := q.Cart.WithContext(driver.WithQueryName(ctx, "cart_test.rewrite_cart_times")).
					Where(q.Cart.ID.Eq(existing.ID())).
					UpdateSimple(q.Cart.ExpiresAt.Value(expiresAt), q.Cart.CreatedAt.Value(createdAt), q.Cart.UpdatedAt.Value(updatedAt))
				require.NoError(t, err)
				require.EqualValues(t, 1, res.RowsAffected)

				got, err := repo.CreateOwnerIfAbsent(ctx, newOwnerCart(t, ownerID))

				require.NoError(t, err)
				assert.Equal(t, existing.ID(), got.ID())
				require.NotNil(t, got.OwnerID())
				assert.Equal(t, ownerID, *got.OwnerID())
				assert.Nil(t, got.SessionToken())
				assert.True(t, expiresAt.Equal(got.ExpiresAt()))
				assert.True(t, createdAt.Equal(got.CreatedAt()))
				assert.True(t, updatedAt.Equal(got.UpdatedAt()))
			})
		})

		t.Run("新しい行の期限は渡した値で監査日時はDBが決める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				target := newOwnerCart(t, mustParse(t, seedUserID))

				_, err := repo.CreateOwnerIfAbsent(ctx, target)
				require.NoError(t, err)

				now := readDBNow(ctx, t, testDB)
				got := readCart(ctx, t, testDB, target.ID())
				assert.True(t, target.ExpiresAt().Equal(got.ExpiresAt))
				assert.True(t, now.Equal(got.CreatedAt))
				assert.True(t, now.Equal(got.UpdatedAt))
			})
		})

		t.Run("既にある行をtxが終わるまで押さえる", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			ownerID := mustParse(t, seedUserID)
			existing := newOwnerCart(t, ownerID)
			createCommittedCart(t, repo, existing)

			outside := t.Context()
			require.NoError(t, newTxManager(t, testDB).Do(outside, func(ctx context.Context) error {
				got, err := repo.CreateOwnerIfAbsent(ctx, newOwnerCart(t, ownerID))
				require.NoError(t, err)
				assert.Equal(t, existing.ID(), got.ID())
				requireLockNotAvailable(t, tryLockCart(outside, testDB, existing.ID()))
				return nil
			}))
			require.NoError(t, tryLockCart(outside, testDB, existing.ID()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないユーザーは外部キー違反としてErrInvalidArgumentへ正規化する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.CreateOwnerIfAbsent(ctx, newOwnerCart(t, mustNewUUID(t)))

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				assert.Nil(t, got)
			})
		})
	})
}

func Test_repository_Update(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("他カートから移ってきた明細は元の行を消してあれば保存できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "ca000000-0000-4000-8000-000000000001")
				ownerID := mustParse(t, seedUserID)
				itemID := mustNewUUID(t)

				source := newGuestCart(t, "mvok")
				require.NoError(t, source.SetItem(domaincart.SetItemAttributes{
					ItemID: itemID, ProductID: productID, Quantity: 2,
				}, baseTime))
				require.NoError(t, repo.Create(ctx, source))

				target := newOwnerCart(t, ownerID)
				require.NoError(t, repo.Create(ctx, target))
				require.NoError(t, target.SetItem(domaincart.SetItemAttributes{
					ItemID: itemID, ProductID: productID, Quantity: 2,
				}, baseTime))

				require.NoError(t, repo.Delete(ctx, source.ID()))
				require.NoError(t, repo.Update(ctx, target))

				got, err := repo.FindByOwnerID(ctx, ownerID)
				require.NoError(t, err)
				require.Len(t, got.Items(), 1)
				assert.Equal(t, itemID, got.Items()[0].ID())
			})
		})

		t.Run("空にしてから他カートの明細を取り込むと古い明細は残らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				shared := insertProduct(ctx, t, testDB, "ca000000-0000-4000-8000-000000000003")
				staleOnly := insertProduct(ctx, t, testDB, "ca000000-0000-4000-8000-000000000004")
				ownerID := mustParse(t, seedUserID)
				stalePrice, err := money.NewPrice(decimal.FromInt(100))
				require.NoError(t, err)
				currentPrice, err := money.NewPrice(decimal.FromInt(200))
				require.NoError(t, err)

				guest := newGuestCart(t, "mvclr")
				require.NoError(t, guest.SetItem(domaincart.SetItemAttributes{
					ItemID: mustNewUUID(t), ProductID: shared, Quantity: 2,
				}, baseTime))
				guest.MarkSeen(map[uuid.UUID]money.Price{shared: currentPrice})
				require.NoError(t, repo.Create(ctx, guest))

				owner := newOwnerCart(t, ownerID)
				for _, productID := range []uuid.UUID{shared, staleOnly} {
					require.NoError(t, owner.SetItem(domaincart.SetItemAttributes{
						ItemID: mustNewUUID(t), ProductID: productID, Quantity: 99,
					}, baseTime))
				}
				owner.MarkSeen(map[uuid.UUID]money.Price{shared: stalePrice})
				require.NoError(t, repo.Create(ctx, owner))

				owner.Clear()
				owner.Merge(guest, baseTime)
				require.NoError(t, repo.Delete(ctx, guest.ID()))
				require.NoError(t, repo.Update(ctx, owner))

				got, err := repo.FindByOwnerID(ctx, ownerID)
				require.NoError(t, err)
				assert.Equal(t, owner.ID(), got.ID())
				require.Len(t, got.Items(), 1)
				assert.Equal(t, shared, got.Items()[0].ProductID())
				assert.Equal(t, 2, got.Items()[0].Quantity())
				require.NotNil(t, got.Items()[0].LastSeenPrice())
				assert.True(t, currentPrice.Decimal().Equal(got.Items()[0].LastSeenPrice().Decimal()))
			})
		})

		t.Run("既存と新規の明細を1文で保存し不要な明細を削除する", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)
			var queries []testkit.ObservedQuery
			db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			observedRepo := New(db, observability.NewNoopTracerFactory(t))
			err := newTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
				kept := insertProduct(ctx, t, db, "c5000000-0000-4000-8000-000000000051")
				removed := insertProduct(ctx, t, db, "c5000000-0000-4000-8000-000000000052")
				added := insertProduct(ctx, t, db, "c5000000-0000-4000-8000-000000000053")
				c := newGuestCart(t, "upbatch")
				keptID := mustNewUUID(t)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: keptID, ProductID: kept, Quantity: 1}, baseTime))
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: removed, Quantity: 2}, baseTime))
				require.NoError(t, observedRepo.Create(ctx, c))

				changedAt := baseTime.Add(time.Minute)
				addedID := mustNewUUID(t)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: kept, Quantity: 3}, changedAt))
				require.NoError(t, c.RemoveItem(removed))
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: addedID, ProductID: added, Quantity: 4}, changedAt))

				queries = nil
				require.NoError(t, observedRepo.Update(ctx, c))
				assert.Equal(t, []testkit.ObservedQuery{
					{Name: "cart.update", Status: "success"},
					{Name: "cart.upsert_item", Status: "success"},
					{Name: "cart.delete_items_except", Status: "success"},
				}, queries)

				result, err := observedRepo.FindBySessionToken(ctx, *c.SessionToken())
				require.NoError(t, err)
				items := result.Items()
				require.Len(t, items, 2)
				assert.Equal(t, keptID, items[0].ID())
				assert.Equal(t, kept, items[0].ProductID())
				assert.Equal(t, 3, items[0].Quantity())
				assert.Equal(t, baseTime, items[0].AddedAt().UTC())
				assert.Equal(t, addedID, items[1].ID())
				assert.Equal(t, added, items[1].ProductID())
				assert.Equal(t, 4, items[1].Quantity())
				assert.Equal(t, changedAt, items[1].AddedAt().UTC())
				return errRollbackRaceTx
			})
			require.ErrorIs(t, err, errRollbackRaceTx)
		})

		t.Run("明細の置換で追加日時を保持する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000001")
				c := newGuestCart(t, "up1")
				itemID := mustNewUUID(t)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: itemID, ProductID: productID, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				require.NoError(
					t,
					c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 9}, baseTime.Add(time.Hour)),
				)
				require.NoError(t, repo.Update(ctx, c))

				got, err := repo.FindBySessionToken(ctx, *c.SessionToken())
				require.NoError(t, err)
				require.Len(t, got.Items(), 1)
				assert.Equal(t, 9, got.Items()[0].Quantity())
				assert.Equal(t, itemID, got.Items()[0].ID())
				assert.Equal(t, baseTime.UTC(), got.Items()[0].AddedAt().UTC())
			})
		})

		t.Run("集合から消えた明細を取り除く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				kept := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000002")
				removed := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000003")
				c := newGuestCart(t, "up2")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: kept, Quantity: 1}, baseTime))
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: removed, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				require.NoError(t, c.RemoveItem(removed))
				require.NoError(t, repo.Update(ctx, c))

				got, err := repo.FindBySessionToken(ctx, *c.SessionToken())
				require.NoError(t, err)
				require.Len(t, got.Items(), 1)
				assert.Equal(t, kept, got.Items()[0].ProductID())
			})
		})

		t.Run("明細を空にすると全て取り除かれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000004")
				c := newGuestCart(t, "up3")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				c.Clear()
				require.NoError(t, repo.Update(ctx, c))

				got, err := repo.FindBySessionToken(ctx, *c.SessionToken())
				require.NoError(t, err)
				assert.Empty(t, got.Items())
			})
		})

		t.Run("有効期限の延長を反映する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newGuestCart(t, "up5")
				require.NoError(t, repo.Create(ctx, c))

				extended := baseTime.Add(72 * time.Hour)
				c.Touch(extended, 0)
				require.NoError(t, repo.Update(ctx, c))

				got, err := repo.FindBySessionToken(ctx, *c.SessionToken())
				require.NoError(t, err)
				assert.Equal(t, extended.UTC(), got.ExpiresAt().UTC())
			})
		})

		t.Run("所有者が決まるとトークンをNULLにし作成日時は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				guest := newGuestCart(t, "up6")
				require.NoError(t, repo.Create(ctx, guest))
				past := baseTime.Add(-48 * time.Hour)
				backdateCart(ctx, t, testDB, guest.ID(), past)
				expiresAt := baseTime.Add(72 * time.Hour)
				// 作成日時は書かない列なので、行と違う値を渡して確かめる。
				owned, err := domaincart.Reconstruct(guest.ID(), domaincart.Attributes{
					OwnerID: &ownerID, ExpiresAt: expiresAt, CreatedAt: baseTime, UpdatedAt: baseTime,
				})
				require.NoError(t, err)

				require.NoError(t, repo.Update(ctx, owned))

				got := readCart(ctx, t, testDB, guest.ID())
				require.NotNil(t, got.UserID)
				assert.Equal(t, ownerID, *got.UserID)
				assert.Nil(t, got.SessionToken)
				assert.True(t, expiresAt.Equal(got.ExpiresAt))
				assert.True(t, past.Equal(got.CreatedAt))
				assert.True(t, readDBNow(ctx, t, testDB).Equal(got.UpdatedAt))
			})
		})

		t.Run("所有者の無いカートで更新すると所有者をNULLにしトークンを書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				guest := newGuestCart(t, "up12")
				owned, err := domaincart.Reconstruct(guest.ID(), domaincart.Attributes{OwnerID: &ownerID, ExpiresAt: guest.ExpiresAt()})
				require.NoError(t, err)
				require.NoError(t, repo.Create(ctx, owned))

				require.NoError(t, repo.Update(ctx, guest))

				got := readCart(ctx, t, testDB, guest.ID())
				assert.Nil(t, got.UserID)
				require.NotNil(t, got.SessionToken)
				assert.Equal(t, guest.SessionToken().Value(), *got.SessionToken)
			})
		})

		t.Run("明細の置換は数量と提示価格と更新日時だけを変える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000007")
				c := newGuestCart(t, "up7")
				itemID := mustNewUUID(t)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: itemID, ProductID: productID, Quantity: 1}, baseTime))
				price, err := money.NewPrice(decimal.FromInt(500))
				require.NoError(t, err)
				c.MarkSeen(map[uuid.UUID]money.Price{productID: price})
				require.NoError(t, repo.Create(ctx, c))
				past := baseTime.Add(-48 * time.Hour)
				q := query.Use(driver.Gorm(ctx, testDB))
				res, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart_test.backdate_cart_items")).
					Where(q.CartItem.CartID.Eq(c.ID())).
					UpdateSimple(q.CartItem.CreatedAt.Value(past), q.CartItem.UpdatedAt.Value(past))
				require.NoError(t, err)
				require.EqualValues(t, 1, res.RowsAffected)

				// 集約は同じ商品の ID と追加日時を保つので、書き換えないことは、違う値を渡して確かめる。
				replaced, err := domaincart.Reconstruct(c.ID(), domaincart.Attributes{
					SessionToken: c.SessionToken(),
					Items: []domaincart.CartItem{domaincart.NewCartItem(mustNewUUID(t), domaincart.CartItemAttributes{
						ProductID: productID, Quantity: 9, AddedAt: baseTime.Add(time.Hour),
					})},
					ExpiresAt: c.ExpiresAt(),
				})
				require.NoError(t, err)

				require.NoError(t, repo.Update(ctx, replaced))

				got := readCartItem(ctx, t, testDB, c.ID(), productID)
				assert.Equal(t, int32(9), got.Quantity)
				assert.Nil(t, got.LastSeenPrice)
				assert.True(t, readDBNow(ctx, t, testDB).Equal(got.UpdatedAt))
				assert.Equal(t, itemID, got.ID)
				assert.True(t, baseTime.Equal(got.AddedAt))
				assert.True(t, past.Equal(got.CreatedAt))
			})
		})

		t.Run("ほかのカートの行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				other := newGuestCart(t, "upo1")
				require.NoError(t, repo.Create(ctx, other))
				past := baseTime.Add(-48 * time.Hour)
				backdateCart(ctx, t, testDB, other.ID(), past)
				before := readCart(ctx, t, testDB, other.ID())
				target := newGuestCart(t, "upo2")
				require.NoError(t, repo.Create(ctx, target))
				target.Touch(baseTime.Add(72*time.Hour), 0)

				require.NoError(t, repo.Update(ctx, target))

				assert.Equal(t, before, readCart(ctx, t, testDB, other.ID()))
			})
		})

		t.Run("ほかのカートの明細は取り除かない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				kept := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000008")
				removed := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000009")
				other := newGuestCart(t, "up8")
				require.NoError(t, other.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: removed, Quantity: 2}, baseTime))
				require.NoError(t, repo.Create(ctx, other))
				c := newGuestCart(t, "up9")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: kept, Quantity: 1}, baseTime))
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: removed, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				// 残す明細がある場合と無い場合は、別の文で消す。
				require.NoError(t, c.RemoveItem(removed))
				require.NoError(t, repo.Update(ctx, c))
				assert.Equal(t, int32(2), readCartItem(ctx, t, testDB, other.ID(), removed).Quantity)

				c.Clear()
				require.NoError(t, repo.Update(ctx, c))
				assert.Equal(t, int32(2), readCartItem(ctx, t, testDB, other.ID(), removed).Quantity)
			})
		})

		t.Run("新しく足した明細は全ての列を書き監査日時はDBが決める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c5000000-0000-4000-8000-000000000021")
				target := newGuestCart(t, "upn")
				require.NoError(t, repo.Create(ctx, target))
				itemID := mustNewUUID(t)
				require.NoError(t, target.SetItem(domaincart.SetItemAttributes{ItemID: itemID, ProductID: productID, Quantity: 6}, baseTime))
				price, err := money.NewPrice(decimal.FromInt(700))
				require.NoError(t, err)
				target.MarkSeen(map[uuid.UUID]money.Price{productID: price})

				require.NoError(t, repo.Update(ctx, target))

				now := readDBNow(ctx, t, testDB)
				got := readCartItem(ctx, t, testDB, target.ID(), productID)
				assert.Equal(t, itemID, got.ID)
				assert.Equal(t, int32(6), got.Quantity)
				require.NotNil(t, got.LastSeenPrice)
				assert.Equal(t, decimaltestkit.MustParse(t, "700"), *got.LastSeenPrice)
				assert.True(t, baseTime.Equal(got.AddedAt))
				assert.True(t, now.Equal(got.CreatedAt))
				assert.True(t, now.Equal(got.UpdatedAt))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既にカートを持つ利用者を所有者にするとErrConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ownerID := mustParse(t, seedUserID)
				require.NoError(t, repo.Create(ctx, newOwnerCart(t, ownerID)))
				guest := newGuestCart(t, "upc")
				require.NoError(t, repo.Create(ctx, guest))
				owned, err := domaincart.Reconstruct(guest.ID(), domaincart.Attributes{OwnerID: &ownerID, ExpiresAt: guest.ExpiresAt()})
				require.NoError(t, err)

				err = repo.Update(ctx, owned)

				require.ErrorIs(t, err, apperror.ErrConflict)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, "carts_user_id_unique", pgErr.ConstraintName)
			})
		})

		t.Run("存在しない利用者を所有者にするとErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				guest := newGuestCart(t, "upf")
				require.NoError(t, repo.Create(ctx, guest))
				missing := mustNewUUID(t)
				owned, err := domaincart.Reconstruct(guest.ID(), domaincart.Attributes{OwnerID: &missing, ExpiresAt: guest.ExpiresAt()})
				require.NoError(t, err)

				err = repo.Update(ctx, owned)

				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, "carts_user_id_foreign", pgErr.ConstraintName)
			})
		})

		t.Run("存在しないカートはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newGuestCart(t, "nf2")
				require.ErrorIs(t, repo.Update(ctx, c), apperror.ErrNotFound)
			})
		})

		t.Run("移ってきた明細の元の行が残っていればConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "ca000000-0000-4000-8000-000000000002")
				ownerID := mustParse(t, seedUserID)
				itemID := mustNewUUID(t)

				source := newGuestCart(t, "mvng")
				require.NoError(t, source.SetItem(domaincart.SetItemAttributes{
					ItemID: itemID, ProductID: productID, Quantity: 2,
				}, baseTime))
				require.NoError(t, repo.Create(ctx, source))

				target := newOwnerCart(t, ownerID)
				require.NoError(t, repo.Create(ctx, target))
				require.NoError(t, target.SetItem(domaincart.SetItemAttributes{
					ItemID: itemID, ProductID: productID, Quantity: 2,
				}, baseTime))

				// 明細の一意制約は (cart_id, product_id) のため、移動先では衝突せず INSERT 経路に入り、
				// 主キーが元の行と衝突する。引き継ぎで先に元を消すのはこのため。
				require.ErrorIs(t, repo.Update(ctx, target), apperror.ErrConflict)
			})
		})

		t.Run("明細の途中で失敗すると期限も明細も元のまま残る", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testDB)

			productID := insertCommittedProduct(t, testDB, "cb000000-0000-4000-8000-000000000002")
			target := newGuestCart(t, "flb")
			require.NoError(t, target.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
			createCommittedCart(t, repo, target)
			before := target.ExpiresAt()

			target.Touch(baseTime.Add(72*time.Hour), 0)
			require.NoError(t, target.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 7}, baseTime))
			// 2 件目は、存在しない商品の外部キー違反で失敗する。
			missing := domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: mustNewUUID(t), Quantity: 1}
			require.NoError(t, target.SetItem(missing, baseTime.Add(time.Minute)))
			err := newTxManager(t, testDB).Do(t.Context(), func(ctx context.Context) error {
				updateErr := repo.Update(ctx, target)
				require.ErrorIs(t, updateErr, apperror.ErrInvalidArgument)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, updateErr, &pgErr)
				assert.Equal(t, "cart_items_product_id_foreign", pgErr.ConstraintName)
				return updateErr
			})

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			got, err := repo.LockByID(t.Context(), target.ID())
			require.NoError(t, err)
			assert.True(t, before.Equal(got.ExpiresAt()))
			require.Len(t, got.Items(), 1)
			assert.Equal(t, 1, got.Items()[0].Quantity())
		})
	})
}

func Test_repository_Delete(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カートを明細ごと削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c6000000-0000-4000-8000-000000000001")
				c := newGuestCart(t, "del")
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				require.NoError(t, repo.Delete(ctx, c.ID()))

				_, err := repo.FindBySessionToken(ctx, *c.SessionToken())
				require.ErrorIs(t, err, apperror.ErrNotFound)

				q := query.Use(driver.Gorm(ctx, testDB))
				remaining, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "cart_test.count_cart_items")).
					Where(q.CartItem.CartID.Eq(c.ID())).
					Count()
				require.NoError(t, err)
				assert.Zero(t, remaining)
			})
		})

		t.Run("ほかのカートと、その明細は残す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c6000000-0000-4000-8000-000000000002")
				target, other := newGuestCart(t, "del2"), newGuestCart(t, "del3")
				for _, c := range []*domaincart.Cart{target, other} {
					require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}, baseTime))
					require.NoError(t, repo.Create(ctx, c))
				}
				before, err := repo.FindBySessionToken(ctx, *other.SessionToken())
				require.NoError(t, err)
				require.Len(t, before.Items(), 1)

				require.NoError(t, repo.Delete(ctx, target.ID()))

				_, err = repo.FindBySessionToken(ctx, *target.SessionToken())
				require.ErrorIs(t, err, apperror.ErrNotFound)
				after, err := repo.FindBySessionToken(ctx, *other.SessionToken())
				require.NoError(t, err)
				assert.Equal(t, before, after)
			})
		})

		t.Run("存在しないカートでもエラーにしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Delete(ctx, mustNewUUID(t)))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, repo.Delete(canceledContext(t), mustNewUUID(t)), apperror.ErrCanceled)
		})
	})
}

func Test_repository_DeleteExpired(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	// insertCartExpiringAt は、指定した有効期限のゲストカートを永続化します。
	insertCartExpiringAt := func(ctx context.Context, t *testing.T, suffix string, expiresAt time.Time) uuid.UUID {
		t.Helper()
		c, err := domaincart.NewForGuest(mustNewUUID(t), newTestToken(t, suffix), expiresAt)
		require.NoError(t, err)
		require.NoError(t, repo.Create(ctx, c))
		return c.ID()
	}

	// exists は、カートが残っているかを返します。
	exists := func(ctx context.Context, t *testing.T, id uuid.UUID) bool {
		t.Helper()
		q := query.Use(driver.Gorm(ctx, testDB))
		count, err := q.Cart.WithContext(driver.WithQueryName(ctx, "test.count_carts")).Where(q.Cart.ID.Eq(id)).Count()
		require.NoError(t, err)
		return count > 0
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効期限ちょうどのカートは削除しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := insertCartExpiringAt(ctx, t, "eq1", baseTime)

				deleted, err := repo.DeleteExpired(ctx, baseTime, 10)

				require.NoError(t, err)
				assert.Equal(t, 0, deleted)
				assert.True(t, exists(ctx, t, id))
			})
		})

		t.Run("有効期限を過ぎたカートを削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := insertCartExpiringAt(ctx, t, "ex1", baseTime)

				// 保存される時刻はマイクロ秒までしか刻まれないため、それより細かい差は同時刻に丸められる。
				deleted, err := repo.DeleteExpired(ctx, baseTime.Add(time.Microsecond), 10)

				require.NoError(t, err)
				assert.Positive(t, deleted)
				assert.False(t, exists(ctx, t, id))
			})
		})

		t.Run("削除件数は上限で区切られる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertCartExpiringAt(ctx, t, "lm1", baseTime.Add(time.Minute))
				insertCartExpiringAt(ctx, t, "lm2", baseTime.Add(2*time.Minute))
				insertCartExpiringAt(ctx, t, "lm3", baseTime.Add(3*time.Minute))

				deleted, err := repo.DeleteExpired(ctx, baseTime.Add(time.Hour), 2)

				require.NoError(t, err)
				assert.Equal(t, 2, deleted)
			})
		})

		t.Run("期限切れが無ければ0件を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertCartExpiringAt(ctx, t, "nx1", baseTime.Add(24*time.Hour))

				deleted, err := repo.DeleteExpired(ctx, baseTime, 10)

				require.NoError(t, err)
				assert.Equal(t, 0, deleted)
			})
		})

		t.Run("削除は明細ごと行われる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				q := query.Use(driver.Gorm(ctx, testDB))
				product, err := q.Product.WithContext(driver.WithQueryName(ctx, "test.take_product")).Order(q.Product.ID).Take()
				require.NoError(t, err)
				c, err := domaincart.NewForGuest(mustNewUUID(t), newTestToken(t, "di1"), baseTime)
				require.NoError(t, err)
				require.NoError(t, c.SetItem(domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: product.ID, Quantity: 1}, baseTime))
				require.NoError(t, repo.Create(ctx, c))

				countItems := func() int64 {
					count, err := q.CartItem.WithContext(driver.WithQueryName(ctx, "test.count_cart_items")).
						Where(q.CartItem.CartID.Eq(c.ID())).
						Count()
					require.NoError(t, err)
					return count
				}
				require.Equal(t, int64(1), countItems())

				_, derr := repo.DeleteExpired(ctx, baseTime.Add(time.Hour), 10)
				require.NoError(t, derr)
				assert.Zero(t, countItems())
			})
		})

		t.Run("有効期限の古い順に削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 作る順を期限の順と変え、作成順で消える実装を見分ける。
				newest := insertCartExpiringAt(ctx, t, "od3", baseTime.Add(-10*time.Minute))
				oldest := insertCartExpiringAt(ctx, t, "od1", baseTime.Add(-30*time.Minute))
				middle := insertCartExpiringAt(ctx, t, "od2", baseTime.Add(-20*time.Minute))

				deleted, err := repo.DeleteExpired(ctx, baseTime, 2)

				require.NoError(t, err)
				assert.Equal(t, 2, deleted)
				assert.False(t, exists(ctx, t, oldest))
				assert.False(t, exists(ctx, t, middle))
				assert.True(t, exists(ctx, t, newest))
			})
		})

		t.Run("上限が0なら削除しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := insertCartExpiringAt(ctx, t, "zr1", baseTime)

				deleted, err := repo.DeleteExpired(ctx, baseTime.Add(time.Hour), 0)

				require.NoError(t, err)
				assert.Equal(t, 0, deleted)
				assert.True(t, exists(ctx, t, id))
			})
		})

		t.Run("待っている間に期限の延長が確定したカートは、明細ごと残し、件数に入れない", func(t *testing.T) {
			t.Parallel()

			race := raceDeleteExpiredWithExtension(t, nil, 10)

			assert.Equal(t, 0, race.deleted)
			require.Len(t, race.remaining, 1)
			assert.Equal(t, race.extended.ID(), race.remaining[0].ID())
			assert.Len(t, race.remaining[0].Items(), 1)
		})

		t.Run("待っている間に期限の延長がロールバックされたカートは、明細ごと削除する", func(t *testing.T) {
			t.Parallel()

			race := raceDeleteExpiredWithExtension(t, errRollbackRaceTx, 10)

			assert.Equal(t, 1, race.deleted)
			assert.Empty(t, race.remaining)
			assert.Zero(t, race.remainingItems)
		})

		t.Run("待った末に残したカートの分を、上限の外のカートで埋めない", func(t *testing.T) {
			t.Parallel()

			next, beyond := newGuestCart(t, "rdn"), newGuestCart(t, "rdb")
			next.Touch(baseTime.Add(25*time.Hour), 0)
			beyond.Touch(baseTime.Add(26*time.Hour), 0)

			race := raceDeleteExpiredWithExtension(t, nil, 2, next, beyond)

			assert.Equal(t, 1, race.deleted)
			ids := make([]uuid.UUID, 0, len(race.remaining))
			for _, c := range race.remaining {
				ids = append(ids, c.ID())
			}
			assert.ElementsMatch(t, []uuid.UUID{race.extended.ID(), beyond.ID()}, ids)
		})

		t.Run("期限が同じカートはIDの小さい順に削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				high := newGuestCartWithID(t, mustParse(t, "c9000000-0000-4000-8000-0000000000fd"), "dth")
				require.NoError(t, repo.Create(ctx, high))
				low := newGuestCartWithID(t, mustParse(t, "c9000000-0000-4000-8000-000000000003"), "dtl")
				require.NoError(t, repo.Create(ctx, low))

				deleted, err := repo.DeleteExpired(ctx, baseTime.Add(48*time.Hour), 1)

				require.NoError(t, err)
				assert.Equal(t, 1, deleted)
				assert.False(t, exists(ctx, t, low.ID()))
				assert.True(t, exists(ctx, t, high.ID()))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限が負の場合は、期限切れのカートを残してErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := insertCartExpiringAt(ctx, t, "ng1", baseTime.Add(-time.Hour))

				deleted, err := repo.DeleteExpired(ctx, baseTime, -1)

				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Equal(t, 0, deleted)
				assert.True(t, exists(ctx, t, id))
			})
		})

		t.Run("キャンセル済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			deleted, err := repo.DeleteExpired(ctx, baseTime, 10)

			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Equal(t, 0, deleted)
		})
	})
}

func Test_repository_insertItems(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("提示価格のある明細と無い明細を、カートへ紐づけて登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				pricedID := insertProduct(ctx, t, testDB, "c9000000-0000-4000-8000-000000000001")
				unpricedID := insertProduct(ctx, t, testDB, "c9000000-0000-4000-8000-000000000002")
				price, err := money.NewPrice(decimaltestkit.MustParse(t, "1500.25"))
				require.NoError(t, err)
				guest := newGuestCart(t, "ii1")
				priced := domaincart.NewCartItem(mustNewUUID(t), domaincart.CartItemAttributes{
					ProductID: pricedID, Quantity: 2, AddedAt: baseTime, LastSeenPrice: &price,
				})
				unpriced := domaincart.NewCartItem(mustNewUUID(t), domaincart.CartItemAttributes{
					ProductID: unpricedID, Quantity: 3, AddedAt: baseTime.Add(time.Minute),
				})
				target, err := domaincart.Reconstruct(guest.ID(), domaincart.Attributes{
					SessionToken: guest.SessionToken(), ExpiresAt: guest.ExpiresAt(), Items: []domaincart.CartItem{priced, unpriced},
				})
				require.NoError(t, err)
				require.NoError(t, repo.Create(ctx, guest))

				require.NoError(t, repo.insertItems(ctx, target))

				now := readDBNow(ctx, t, testDB)
				gotPriced := readCartItem(ctx, t, testDB, target.ID(), pricedID)
				assert.Equal(t, priced.ID(), gotPriced.ID)
				assert.Equal(t, int32(2), gotPriced.Quantity)
				require.NotNil(t, gotPriced.LastSeenPrice)
				assert.Equal(t, decimaltestkit.MustParse(t, "1500.25"), *gotPriced.LastSeenPrice)
				assert.True(t, baseTime.Equal(gotPriced.AddedAt))
				assert.True(t, now.Equal(gotPriced.CreatedAt))
				assert.True(t, now.Equal(gotPriced.UpdatedAt))
				gotUnpriced := readCartItem(ctx, t, testDB, target.ID(), unpricedID)
				assert.Equal(t, unpriced.ID(), gotUnpriced.ID)
				assert.Equal(t, int32(3), gotUnpriced.Quantity)
				assert.Nil(t, gotUnpriced.LastSeenPrice)
				assert.True(t, baseTime.Add(time.Minute).Equal(gotUnpriced.AddedAt))
			})
		})

		t.Run("明細が無ければ何もしない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, repo.insertItems(canceledContext(t), newGuestCart(t, "ii2")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのカートの明細とIDが重なるとErrConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c9000000-0000-4000-8000-000000000004")
				item := domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}
				holder := newGuestCart(t, "ii4")
				require.NoError(t, holder.SetItem(item, baseTime))
				require.NoError(t, repo.Create(ctx, holder))
				target := newGuestCart(t, "ii5")
				require.NoError(t, repo.Create(ctx, target))
				require.NoError(t, target.SetItem(item, baseTime))

				require.ErrorIs(t, repo.insertItems(ctx, target), apperror.ErrConflict)
			})
		})

		t.Run("カート行が存在しない明細は外部キー違反として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				productID := insertProduct(ctx, t, testDB, "c9000000-0000-4000-8000-000000000003")
				orphan := newGuestCart(t, "ii3")
				item := domaincart.SetItemAttributes{ItemID: mustNewUUID(t), ProductID: productID, Quantity: 1}
				require.NoError(t, orphan.SetItem(item, baseTime))

				require.ErrorIs(t, repo.insertItems(ctx, orphan), apperror.ErrInvalidArgument)
			})
		})
	})
}

func Test_rowToCart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成時刻と更新時刻を取り違えずに復元する", func(t *testing.T) {
			t.Parallel()
			ownerID := mustNewUUID(t)
			row := &model.Cart{
				ID:        mustNewUUID(t),
				UserID:    &ownerID,
				CreatedAt: baseTime,
				UpdatedAt: baseTime.Add(time.Hour),
				ExpiresAt: baseTime.Add(24 * time.Hour),
			}

			got, err := rowToCart(row)

			require.NoError(t, err)
			assert.Equal(t, row.CreatedAt, got.CreatedAt())
			assert.Equal(t, row.UpdatedAt, got.UpdatedAt())
		})
	})
}

func Test_toCartItems(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行が無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			items, err := toCartItems(nil)
			require.NoError(t, err)
			assert.Empty(t, items)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("提示価格が負の行はErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			price := decimal.FromInt(-1)
			items, err := toCartItems([]*model.CartItem{{ID: mustNewUUID(t), ProductID: mustNewUUID(t), Quantity: 1, LastSeenPrice: &price}})
			assert.Nil(t, items)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func Test_toSessionToken(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULLならnilを返す", func(t *testing.T) {
			t.Parallel()
			token, err := toSessionToken(nil)
			require.NoError(t, err)
			assert.Nil(t, token)
		})

		t.Run("規定の形式ならトークンを返す", func(t *testing.T) {
			t.Parallel()
			value := newTestToken(t, "ok1").Value()

			token, err := toSessionToken(&value)

			require.NoError(t, err)
			require.NotNil(t, token)
			assert.Equal(t, value, token.Value())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形式が不正ならエラーを返す", func(t *testing.T) {
			t.Parallel()
			value := "too-short"

			_, err := toSessionToken(&value)

			require.ErrorIs(t, err, domaincart.ErrInvalidSessionToken)
		})
	})
}

func Test_toPrice(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULLならnilを返す", func(t *testing.T) {
			t.Parallel()
			price, err := toPrice(nil)
			require.NoError(t, err)
			assert.Nil(t, price)
		})

		t.Run("値があれば価格を返す", func(t *testing.T) {
			t.Parallel()
			value := decimal.FromInt(1234)

			price, err := toPrice(&value)

			require.NoError(t, err)
			require.NotNil(t, price)
			assert.Equal(t, "1234", price.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負の値はエラーを返す", func(t *testing.T) {
			t.Parallel()
			value := decimal.FromInt(-1)

			_, err := toPrice(&value)

			require.Error(t, err)
		})
	})
}

func Test_sessionTokenValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トークンを持たないカートはnilを返す", func(t *testing.T) {
			t.Parallel()
			c, err := domaincart.NewForOwner(
				mustNewUUID(t),
				domaincart.Attributes{OwnerID: new(mustNewUUID(t)), ExpiresAt: baseTime.Add(time.Hour)},
			)
			require.NoError(t, err)

			assert.Nil(t, sessionTokenValue(c))
		})

		t.Run("トークンを持つカートはその文字列を返す", func(t *testing.T) {
			t.Parallel()
			c := newGuestCart(t, "stv")

			got := sessionTokenValue(c)

			require.NotNil(t, got)
			assert.Equal(t, c.SessionToken().Value(), *got)
		})
	})
}

func Test_lastSeenPriceValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未提示ならnilを返す", func(t *testing.T) {
			t.Parallel()
			item := domaincart.NewCartItem(mustNewUUID(t), domaincart.CartItemAttributes{Quantity: 1})

			assert.Nil(t, lastSeenPriceValue(item))
		})

		t.Run("提示済みならその値を返す", func(t *testing.T) {
			t.Parallel()
			price, err := money.NewPrice(decimal.FromInt(500))
			require.NoError(t, err)
			item := domaincart.NewCartItem(mustNewUUID(t), domaincart.CartItemAttributes{
				Quantity: 1, LastSeenPrice: &price,
			})

			got := lastSeenPriceValue(item)

			require.NotNil(t, got)
			assert.Equal(t, "500", got.String())
		})
	})
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(context.Background(), 0))
			require.NoError(t, checkLimit(context.Background(), 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(context.Background(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.ErrorIs(t, checkLimit(ctx, -1), apperror.ErrCanceled)
		})
	})
}
