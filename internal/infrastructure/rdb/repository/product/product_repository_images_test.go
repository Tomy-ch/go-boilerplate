package product

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/lexicon/money"
	domainproduct "go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newProductWithImages は、指定した画像を持つ商品エンティティを構築します。
// 画像以外の属性は固定値で、画像の入れ替えだけを差分にできます。
func newProductWithImages(t *testing.T, id uuid.UUID, images []domainproduct.Image) *domainproduct.Product {
	t.Helper()

	statusRef, err := domainproduct.NewStatusRef(mustParse(t, statusInStock), "在庫あり")
	require.NoError(t, err)
	categoryRef, err := domainproduct.NewCategoryRef(mustParse(t, categoryElectronics), "電子機器")
	require.NoError(t, err)
	price, err := money.NewPrice(decimal.FromInt(1999))
	require.NoError(t, err)

	entity, err := domainproduct.New(id, domainproduct.Attributes{
		Name:     "画像付き商品",
		Price:    price,
		Quantity: 10,
		Status:   statusRef,
		Category: categoryRef,
		Images:   images,
	}, testCreatedAt)
	require.NoError(t, err)

	return entity
}

func newImage(t *testing.T, salt, path string, displaySort int) domainproduct.Image {
	t.Helper()
	return domainproduct.NewImage(
		uuidtestkit.NewTestFromSalt(t, salt),
		domainproduct.ImageAttributes{ImagePath: path, DisplaySort: displaySort},
	)
}

// productsRow は、ドメインへの変換元となる商品行を構築します。
func productsRow(t *testing.T, id uuid.UUID) model.Product {
	t.Helper()
	return model.Product{
		ID:          id,
		Name:        "画像付き商品",
		Price:       decimal.FromInt(1999),
		Quantity:    10,
		StatusID:    mustParse(t, statusInStock),
		CategoryID:  mustParse(t, categoryElectronics),
		LockVersion: 1,
		CreatedAt:   testCreatedAt,
	}
}

func countProductImages(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) (int, int) {
	t.Helper()

	var live, deleted int
	for _, row := range findImageRows(ctx, t, db, id) {
		if row.DeletedAt == nil {
			live++
		} else {
			deleted++
		}
	}

	return live, deleted
}

// findImageRows は、指定した商品の画像の行を、論理削除されたものも含めて、ID ごとに返します。日時は UTC にそろえます。
func findImageRows(ctx context.Context, t *testing.T, db driver.DatabaseDriver, productIDs ...uuid.UUID) map[uuid.UUID]model.ProductImage {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	rows, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_find_images")).
		Where(q.ProductImage.ProductID.In(productIDs...)).Find()
	require.NoError(t, err)

	out := make(map[uuid.UUID]model.ProductImage, len(rows))
	for _, row := range rows {
		row.CreatedAt, row.UpdatedAt = row.CreatedAt.UTC(), row.UpdatedAt.UTC()
		if row.DeletedAt != nil {
			row.DeletedAt = new(row.DeletedAt.UTC())
		}
		out[row.ID] = *row
	}

	return out
}

func requireSameImageRow(t *testing.T, before, after map[uuid.UUID]model.ProductImage, id uuid.UUID) {
	t.Helper()

	require.Contains(t, before, id)
	require.Contains(t, after, id)
	assert.Equal(t, before[id], after[id])
}

func displaySorts(images []domainproduct.Image) []int {
	out := make([]int, len(images))
	for i, img := range images {
		out[i] = img.DisplaySort()
	}
	return out
}

func Test_repository_findImagesByProductIDs(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("商品IDごとの画像を表示順の昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "find_images_product")
				entity := newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "find_images_2", "products/b.png", 2),
					newImage(t, "find_images_1", "products/a.png", 1),
				})
				require.NoError(t, repo.Create(ctx, entity))

				got, err := repo.findImagesByProductIDs(ctx, []uuid.UUID{id})

				require.NoError(t, err)
				require.Len(t, got[id], 2)
				assert.Equal(t, "products/a.png", got[id][0].ImagePath())
				assert.Equal(t, "products/b.png", got[id][1].ImagePath())
			})
		})

		t.Run("複数商品が存在する場合、指定したIDの画像だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				idA := uuidtestkit.NewTestFromSalt(t, "find_images_isolation_a")
				idB := uuidtestkit.NewTestFromSalt(t, "find_images_isolation_b")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, idA, []domainproduct.Image{
					newImage(t, "find_images_isolation_a_1", "products/a.png", 1),
				})))
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, idB, []domainproduct.Image{
					newImage(t, "find_images_isolation_b_1", "products/b.png", 1),
				})))

				got, err := repo.findImagesByProductIDs(ctx, []uuid.UUID{idA})

				require.NoError(t, err)
				require.Len(t, got[idA], 1)
				assert.Equal(t, "products/a.png", got[idA][0].ImagePath())
				assert.NotContains(t, got, idB)
			})
		})

		t.Run("複数の商品の画像を、商品ごとに表示順の昇順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				idA := uuidtestkit.NewTestFromSalt(t, "find_images_order_a")
				idB := uuidtestkit.NewTestFromSalt(t, "find_images_order_b")
				q := query.Use(driver.Gorm(ctx, testDB))
				for _, id := range []uuid.UUID{idA, idB} {
					require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, nil)))
				}
				for _, displaySort := range []int16{3, 1, 2} {
					for _, id := range []uuid.UUID{idA, idB} {
						path := "products/a.png"
						if id == idB {
							path = "products/b.png"
						}
						imageID, err := uuid.New()
						require.NoError(t, err)
						require.NoError(t, q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_insert_image")).
							Omit(q.ProductImage.CreatedAt, q.ProductImage.UpdatedAt).
							Create(&model.ProductImage{ID: imageID, ProductID: id, ImagePath: path, DisplaySort: displaySort}))
					}
				}

				got, err := repo.findImagesByProductIDs(ctx, []uuid.UUID{idB, idA})

				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, []int{1, 2, 3}, displaySorts(got[idA]))
				assert.Equal(t, []int{1, 2, 3}, displaySorts(got[idB]))
				assert.Equal(t, 3, cap(got[idA]))
				assert.Equal(t, 3, cap(got[idB]))
				for _, img := range got[idA] {
					assert.Equal(t, "products/a.png", img.ImagePath())
				}
				for _, img := range got[idB] {
					assert.Equal(t, "products/b.png", img.ImagePath())
				}
			})
		})

		t.Run("論理削除された画像は返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "find_images_deleted_product")
				entity := newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "find_images_deleted", "products/old.png", 1),
				})
				require.NoError(t, repo.Create(ctx, entity))
				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, nil)))

				got, err := repo.findImagesByProductIDs(ctx, []uuid.UUID{id})

				require.NoError(t, err)
				assert.Empty(t, got[id])
			})
		})

		t.Run("IDが空なら問い合わせず空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.findImagesByProductIDs(ctx, nil)

				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			got, err := repo.findImagesByProductIDs(ctx, []uuid.UUID{uuidtestkit.NewTestFromSalt(t, "canceled")})

			assert.Nil(t, got)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_syncImages(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集合から外れた画像を論理削除し、集合の新しい画像を登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_before", "products/before.png", 1),
				})))

				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_after", "products/after.png", 1),
				})))

				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				require.Len(t, got.Images(), 1)
				assert.Equal(t, "products/after.png", got.Images()[0].ImagePath())

				live, deleted := countProductImages(ctx, t, testDB, id)
				assert.Equal(t, 1, live)
				assert.Equal(t, 1, deleted)
			})
		})

		t.Run("空の集合を渡すと現在の画像がすべて外れる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_clear_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_clear", "products/clear.png", 1),
				})))

				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, nil)))

				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				assert.Empty(t, got.Images())
			})
		})

		t.Run("現在の画像と同じ集合を渡すと行が一切変化しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_noop_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_noop_1", "products/keep1.png", 1),
					newImage(t, "sync_noop_2", "products/keep2.png", 2),
				})))

				loaded, err := repo.FindByID(ctx, id)
				require.NoError(t, err)

				require.NoError(t, repo.syncImages(ctx, loaded))

				live, deleted := countProductImages(ctx, t, testDB, id)
				assert.Equal(t, 2, live)
				assert.Equal(t, 0, deleted)

				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				require.Len(t, got.Images(), 2)
				assert.Equal(t, loaded.Images()[0].ID(), got.Images()[0].ID())
				assert.Equal(t, loaded.Images()[1].ID(), got.Images()[1].ID())
			})
		})

		t.Run("既にある画像のIDを違うパスと表示順で渡しても、その行は変わらない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_existing_product")
				existing := newImage(t, "sync_existing", "products/existing.png", 1)
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{existing})))
				// tx の中では NOW() が変わらないので、書き込みを見分けられるように日時を過去へ動かす。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_set_existing_image_times")).
					Where(q.ProductImage.ProductID.Eq(id)).
					UpdateSimple(q.ProductImage.CreatedAt.Value(testCreatedAt), q.ProductImage.UpdatedAt.Value(testCreatedAt))
				require.NoError(t, err)
				before := findImageRows(ctx, t, testDB, id)

				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_existing", "products/changed.png", 2),
				})))

				after := findImageRows(ctx, t, testDB, id)
				assert.Len(t, after, 1)
				requireSameImageRow(t, before, after, existing.ID())
			})
		})

		t.Run("集合から外れた画像を論理削除し、複数の新しい画像をまとめて登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_multi_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_multi_before", "products/before.png", 1),
				})))

				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_multi_a", "products/a.png", 1),
					newImage(t, "sync_multi_b", "products/b.png", 2),
					newImage(t, "sync_multi_c", "products/c.png", 3),
				})))

				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				require.Len(t, got.Images(), 3)
				assert.Equal(t, "products/a.png", got.Images()[0].ImagePath())
				assert.Equal(t, 1, got.Images()[0].DisplaySort())
				assert.Equal(t, "products/b.png", got.Images()[1].ImagePath())
				assert.Equal(t, 2, got.Images()[1].DisplaySort())
				assert.Equal(t, "products/c.png", got.Images()[2].ImagePath())
				assert.Equal(t, 3, got.Images()[2].DisplaySort())
			})
		})

		t.Run("外した画像の 2 つの日時だけを同じ時刻にし、残す画像・前に外した画像・別の商品の画像は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_untouched_product")
				otherID := uuidtestkit.NewTestFromSalt(t, "sync_images_untouched_other")
				kept := newImage(t, "sync_untouched_kept", "products/kept.png", 1)
				removed := newImage(t, "sync_untouched_removed", "products/removed.png", 2)
				past := newImage(t, "sync_untouched_past", "products/past.png", 3)
				other := newImage(t, "sync_untouched_other_image", "products/other.png", 1)
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{kept, removed, past})))
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, otherID, []domainproduct.Image{other})))
				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{kept, removed})))
				// tx の中では NOW() が変わらないので、書き込みを見分けられるように日時を過去へ動かす。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_set_image_times")).
					Where(q.ProductImage.ProductID.In(id, otherID)).
					UpdateSimple(q.ProductImage.CreatedAt.Value(testCreatedAt), q.ProductImage.UpdatedAt.Value(testCreatedAt))
				require.NoError(t, err)
				_, err = q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_set_image_deleted_at")).
					Where(q.ProductImage.ProductID.In(id, otherID), q.ProductImage.DeletedAt.IsNotNull()).
					UpdateSimple(q.ProductImage.DeletedAt.Value(testCreatedAt))
				require.NoError(t, err)
				before := findImageRows(ctx, t, testDB, id, otherID)

				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					kept, newImage(t, "sync_untouched_new", "products/new.png", 2),
				})))

				after := findImageRows(ctx, t, testDB, id, otherID)
				require.Len(t, after, 5)
				requireSameImageRow(t, before, after, kept.ID())
				requireSameImageRow(t, before, after, past.ID())
				requireSameImageRow(t, before, after, other.ID())

				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				assert.Equal(t, model.ProductImage{
					ID: removed.ID(), ProductID: id, ImagePath: "products/removed.png", DisplaySort: 2,
					DeletedAt: new(now.UTC()), CreatedAt: testCreatedAt, UpdatedAt: now.UTC(),
				}, after[removed.ID()])
			})
		})

		t.Run("同じ表示順へ差し替えても部分UNIQUEに衝突しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_same_display_sort_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "same_display_sort_1", "products/first.png", 1),
				})))

				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "same_display_sort_2", "products/second.png", 1),
				})))
				require.NoError(t, repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "same_display_sort_3", "products/third.png", 1),
				})))

				got, err := repo.FindByID(ctx, id)
				require.NoError(t, err)
				require.Len(t, got.Images(), 1)
				assert.Equal(t, "products/third.png", got.Images()[0].ImagePath())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生存し続ける画像の表示順を別の画像が奪う場合は衝突として返す", func(t *testing.T) {
			t.Parallel()

			// 同じ ID の画像は生存したまま表示順も据え置かれるため、その表示順を新しい画像へ回すと
			// 生存行どうしが部分 UNIQUE で衝突する。衝突判定を主キーに限定していることの裏返しで、
			// 内容の差し替えを新しい ID で表現するという契約はここが最後の砦になる。
			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "sync_images_steal_display_sort_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_steal_kept", "products/kept.png", 1),
				})))

				err := repo.syncImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "sync_steal_kept", "products/kept.png", 2),
					newImage(t, "sync_steal_new", "products/new.png", 1),
				}))

				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := repo.syncImages(ctx, newProductWithImages(t, uuidtestkit.NewTestFromSalt(t, "canceled"), nil))

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_insertImages(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生存行の表示順が重複する場合は衝突として返す", func(t *testing.T) {
			t.Parallel()

			// ドメインが同一集約内の重複を弾くため通常は到達しないが、DB 側の部分 UNIQUE が
			// 最後の砦として効いていることを固定する。
			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "insert_images_duplicate_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "duplicate_1", "products/first.png", 1),
				})))

				err := repo.insertImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "duplicate_2", "products/second.png", 1),
				}))

				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("画像のIDが登録済みの画像と重なる場合は衝突として返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "insert_images_same_id_product")
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "insert_images_same_id", "products/first.png", 1),
				})))

				err := repo.insertImages(ctx, newProductWithImages(t, id, []domainproduct.Image{
					newImage(t, "insert_images_same_id", "products/second.png", 2),
				}))

				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})
	})
}

func Test_repository_buildProducts(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行が空なら空の列を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.buildProducts(ctx, nil)

				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変換失敗があれば nil とエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				invalid := productRow{
					Product:      productsRow(t, uuidtestkit.NewTestFromSalt(t, "build_products_invalid")),
					StatusName:   "", // status 名が空だと rowToProduct が検証失敗する
					CategoryName: "電子機器",
				}

				got, err := repo.buildProducts(ctx, []productRow{invalid})

				require.Error(t, err)
				assert.Nil(t, got)
			})
		})
	})
}

func insertProductImagesForRead(ctx context.Context, t *testing.T, db driver.DatabaseDriver, productID uuid.UUID) {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, db))
	require.NoError(t, q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_insert_read_images")).
		Omit(q.ProductImage.CreatedAt, q.ProductImage.UpdatedAt).
		Create(
			&model.ProductImage{
				ID: uuidtestkit.NewTestFromSalt(t, "read_last"), ProductID: productID,
				ImagePath: "products/read-last.png", DisplaySort: 2,
			},
			&model.ProductImage{
				ID: uuidtestkit.NewTestFromSalt(t, "read_first"), ProductID: productID,
				ImagePath: "products/read-first.png", DisplaySort: 1,
			},
			&model.ProductImage{
				ID: uuidtestkit.NewTestFromSalt(t, "read_deleted"), ProductID: productID,
				ImagePath: "products/read-deleted.png", DisplaySort: 3, DeletedAt: new(testCreatedAt),
			},
		))
}

func assertProductImagesPreloaded(t *testing.T) {
	t.Helper()

	t.Run("複数の商品と有効な画像を計2文で表示順どおりに読む", func(t *testing.T) {
		t.Parallel()
		testkit.HoldSuiteSerialization(t, testkit.NewTestDB(t))
		var observed []testkit.ObservedQuery
		db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { observed = append(observed, q) })
		repo := New(db, observability.NewNoopTracerFactory(t))
		err := newRaceTxManager(t, db).Do(t.Context(), func(ctx context.Context) error {
			first := uuidtestkit.NewTestFromSalt(t, "preload_images_first")
			second := uuidtestkit.NewTestFromSalt(t, "preload_images_second")
			removed := newImage(t, "preload_images_removed", "products/removed.png", 3)
			require.NoError(t, repo.Create(ctx, newProductWithImages(t, first, []domainproduct.Image{
				newImage(t, "preload_images_last", "products/last.png", 2),
				newImage(t, "preload_images_first_image", "products/first.png", 1),
				removed,
			})))
			require.NoError(t, repo.Create(ctx, newProductWithImages(t, second, nil)))
			q := query.Use(driver.Gorm(ctx, db))
			_, deleteErr := q.ProductImage.WithContext(driver.WithQueryName(ctx, "test.mark_image_deleted")).
				Where(q.ProductImage.ID.Eq(removed.ID())).
				UpdateSimple(q.ProductImage.DeletedAt.Value(testCreatedAt))
			require.NoError(t, deleteErr)

			observed = nil
			products, findErr := repo.FindByIDs(ctx, []uuid.UUID{first, second})
			require.NoError(t, findErr)
			assert.Len(t, products, 2)
			assert.Equal(t, []testkit.ObservedQuery{
				{Name: "product.find_by_ids", Status: "success"},
				{Name: "product.find_by_ids", Status: "success"},
			}, observed)

			byID := make(map[uuid.UUID]*domainproduct.Product, len(products))
			for _, p := range products {
				byID[p.ID()] = p
			}
			require.Contains(t, byID, first)
			require.Contains(t, byID, second)
			images := byID[first].Images()
			require.Len(t, images, 2)
			assert.Equal(t, "products/first.png", images[0].ImagePath())
			assert.Equal(t, "products/last.png", images[1].ImagePath())
			assert.Empty(t, byID[second].Images())
			return errRollbackHolderTx
		})
		require.ErrorIs(t, err, errRollbackHolderTx)
	})
}

func Test_relatedRowToProduct(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("生成された関連を画像と参照マスタに変換する", func(t *testing.T) {
			t.Parallel()
			id := uuidtestkit.NewTestFromSalt(t, "related_product")
			row := productsRow(t, id)
			row.Status = &model.ProductStatus{Name: "在庫あり"}
			row.Category = &model.ProductCategory{Name: "電子機器"}
			row.Images = []*model.ProductImage{{
				ID: uuidtestkit.NewTestFromSalt(t, "related_image"), ImagePath: "products/related.png", DisplaySort: 1,
			}}

			got, err := relatedRowToProduct(&row)
			require.NoError(t, err)
			assert.Equal(t, id, got.ID())
			assert.Equal(t, "在庫あり", got.Status().Name())
			assert.Equal(t, "電子機器", got.Category().Name())
			require.Len(t, got.Images(), 1)
			assert.Equal(t, "products/related.png", got.Images()[0].ImagePath())
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("カテゴリだけが欠けていればErrInternalを返す", func(t *testing.T) {
			t.Parallel()
			row := productsRow(t, uuidtestkit.NewTestFromSalt(t, "missing_category"))
			row.Status = &model.ProductStatus{Name: "在庫あり"}
			_, err := relatedRowToProduct(&row)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
		t.Run("状態だけが欠けていればErrInternalを返す", func(t *testing.T) {
			t.Parallel()
			row := productsRow(t, uuidtestkit.NewTestFromSalt(t, "missing_status"))
			row.Category = &model.ProductCategory{Name: "電子機器"}
			_, err := relatedRowToProduct(&row)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func Test_relatedRowsToProducts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("行が無ければ空の商品一覧を返す", func(t *testing.T) {
			t.Parallel()
			got, err := relatedRowsToProducts(nil)
			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("行の変換に失敗したらエラーを返す", func(t *testing.T) {
			t.Parallel()
			row := productsRow(t, uuidtestkit.NewTestFromSalt(t, "related_products_invalid"))
			got, err := relatedRowsToProducts([]*model.Product{&row})
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Nil(t, got)
		})
	})
}

func Test_rowToProductImage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("IDとパスと表示順を保持する", func(t *testing.T) {
			t.Parallel()
			id := uuidtestkit.NewTestFromSalt(t, "product_image_row")
			image := rowToProductImage(&model.ProductImage{ID: id, ImagePath: "products/test.png", DisplaySort: 2})
			assert.Equal(t, id, image.ID())
			assert.Equal(t, "products/test.png", image.ImagePath())
			assert.Equal(t, 2, image.DisplaySort())
		})
	})
}

func Test_repository_removeImagesExcept(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残す画像と別の商品の画像には触れず、ほかの画像だけを論理削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "remove_images_target")
				otherID := uuidtestkit.NewTestFromSalt(t, "remove_images_other")
				kept := newImage(t, "remove_images_kept", "products/kept.png", 1)
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					kept, newImage(t, "remove_images_removed", "products/removed.png", 2),
				})))
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, otherID, []domainproduct.Image{
					newImage(t, "remove_images_other_image", "products/other.png", 1),
				})))

				require.NoError(t, repo.removeImagesExcept(ctx, id, []*model.ProductImage{{ID: kept.ID()}}))

				got, err := repo.findImagesByProductIDs(ctx, []uuid.UUID{id, otherID})
				require.NoError(t, err)
				require.Len(t, got[id], 1)
				assert.Equal(t, kept.ID(), got[id][0].ID())
				assert.Len(t, got[otherID], 1)
			})
		})

		t.Run("残す画像が無い場合、その商品の生存している画像だけをすべて論理削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id := uuidtestkit.NewTestFromSalt(t, "remove_all_images_target")
				otherID := uuidtestkit.NewTestFromSalt(t, "remove_all_images_other")
				live := newImage(t, "remove_all_images_1", "products/a.png", 1)
				past := newImage(t, "remove_all_images_2", "products/b.png", 2)
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, id, []domainproduct.Image{
					live, past,
				})))
				require.NoError(t, repo.Create(ctx, newProductWithImages(t, otherID, []domainproduct.Image{
					newImage(t, "remove_all_images_other_image", "products/other.png", 1),
				})))

				q := query.Use(driver.Gorm(ctx, testDB))
				_, err := q.ProductImage.WithContext(driver.WithQueryName(ctx, "product.test_delete_image")).
					Where(q.ProductImage.ID.Eq(past.ID())).
					UpdateSimple(q.ProductImage.DeletedAt.Value(testCreatedAt), q.ProductImage.UpdatedAt.Value(testCreatedAt))
				require.NoError(t, err)
				before := findImageRows(ctx, t, testDB, id, otherID)

				require.NoError(t, repo.removeImagesExcept(ctx, id, nil))

				liveCount, deletedCount := countProductImages(ctx, t, testDB, id)
				assert.Equal(t, 0, liveCount)
				assert.Equal(t, 2, deletedCount)
				liveCount, deletedCount = countProductImages(ctx, t, testDB, otherID)
				assert.Equal(t, 1, liveCount)
				assert.Equal(t, 0, deletedCount)
				requireSameImageRow(t, before, findImageRows(ctx, t, testDB, id), past.ID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残す画像がある場合も、キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := repo.removeImagesExcept(ctx, uuidtestkit.NewTestFromSalt(t, "canceled"),
				[]*model.ProductImage{{ID: uuidtestkit.NewTestFromSalt(t, "canceled_image")}})

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_toImageRows(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("画像ごとに、商品のIDを付けた行を同じ順で返す", func(t *testing.T) {
			t.Parallel()

			id := uuidtestkit.NewTestFromSalt(t, "image_rows")
			first := newImage(t, "image_rows_1", "products/a.png", 1)
			second := newImage(t, "image_rows_2", "products/b.png", 2)

			got, err := toImageRows(newProductWithImages(t, id, []domainproduct.Image{first, second}))

			require.NoError(t, err)
			assert.Equal(t, []*model.ProductImage{
				{ID: first.ID(), ProductID: id, ImagePath: "products/a.png", DisplaySort: 1},
				{ID: second.ID(), ProductID: id, ImagePath: "products/b.png", DisplaySort: 2},
			}, got)
		})
	})
}
