package product

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	mock_category "go-boilerplate/internal/domain/product/category/mock"
	mock_product "go-boilerplate/internal/domain/product/mock"
	mock_status "go-boilerplate/internal/domain/product/status/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/objectstorage"
	mock_objectstorage "go-boilerplate/internal/usecase/boundary/objectstorage/mock"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	mock_productquery "go-boilerplate/internal/usecase/product/query/mock"
	"go-boilerplate/internal/usecase/testkit"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestNewImageGC(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	tf := observability.NewNoopTracerFactory(t)

	uc := NewImageGC(tf, clocktest.NewMockClock(t, time.Time{}),
		mock_objectstorage.NewMockStorage(ctrl), mock_productquery.NewMockProductImageQueryService(ctrl))
	assert.NotNil(t, uc)
}

func Test_imageGCUsecase_SweepOrphans(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	grace := 24 * time.Hour
	cutoff := now.Add(-grace)

	aged := cutoff.Add(-time.Minute)
	fresh := cutoff.Add(time.Minute)

	newUsecase := func(t *testing.T, ctrl *gomock.Controller) (
		*imageGCUsecase, *mock_objectstorage.MockStorage, *mock_productquery.MockProductImageQueryService,
	) {
		t.Helper()
		storage := mock_objectstorage.NewMockStorage(ctrl)
		repo := mock_productquery.NewMockProductImageQueryService(ctrl)
		return &imageGCUsecase{
			tracer:  observability.NewNoopTracerFactory(t).Usecase(),
			clock:   clocktest.NewMockClock(t, now),
			storage: storage,
			images:  repo,
		}, storage, repo
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("猶予期間を過ぎた未参照オブジェクトを削除して件数を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Limit: 2}).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/a.png", ModifiedAt: aged},
					{Key: "products/b.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{"products/a.png", "products/b.png"}).
				Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{"products/a.png", "products/b.png"}).Return(nil)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Deleted: 2, Scanned: 2}, got)
		})

		t.Run("商品が参照しているオブジェクトは削除しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			used, orphan := imageKeyAt(t, aged, 1), imageKeyAt(t, aged, 2)
			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: used, ModifiedAt: aged},
					{Key: orphan, ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{used, orphan}).
				Return([]string{used}, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{orphan}).Return(nil)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 2}, got)
		})

		t.Run("猶予期間内のオブジェクトは未参照でも照合対象にしない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/fresh.png", ModifiedAt: fresh},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Times(0)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("猶予期間ちょうどのオブジェクトは削除しない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/edge.png", ModifiedAt: cutoff},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Times(0)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("照合の後と削除の後に始まった商品の作成は、回収する画像を参照できない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)
			orphan := imageKeyAt(t, aged, 1)

			statusID := uuidtestkit.NewTestFromSalt(t, "gc_race_status")
			categoryID := uuidtestkit.NewTestFromSalt(t, "gc_race_category")
			txm := mock_tx.NewMockManager(ctrl)
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runInTx).Times(2)
			statusRepo := mock_status.NewMockRepository(ctrl)
			statusRepo.EXPECT().FindByID(gomock.Any(), statusID).Return(mustStatus(t, statusID), nil).Times(2)
			categoryRepo := mock_category.NewMockRepository(ctrl)
			categoryRepo.EXPECT().FindByID(gomock.Any(), categoryID).Return(mustCategory(t, categoryID), nil).Times(2)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			products := mock_product.NewMockRepository(ctrl)
			products.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
			creator := &usecase{
				tracer: observability.NewMockUsecaseLayerTracer(t), txm: txm, repo: products,
				categoryRepo: categoryRepo, statusRepo: statusRepo, authorizer: authorizer, clock: uc.clock,
			}
			createWithOrphan := func(ctx context.Context) error {
				_, err := creator.CreateProduct(ctx, &auth.Authn{}, CreateProductParams{
					Name: "回収する画像を使う商品", Price: "1", StatusID: statusID, CategoryID: categoryID,
					Images: []ProductImageParams{{ImagePath: orphan, DisplaySort: 1}},
				})
				return err
			}

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{{Key: orphan, ModifiedAt: aged}}}, nil)
			lookup := repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{orphan}).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{orphan}).After(lookup).DoAndReturn(
				func(ctx context.Context, _ []string) error {
					require.ErrorIs(t, createWithOrphan(ctx), apperror.ErrValidation)
					return nil
				},
			)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			require.ErrorIs(t, createWithOrphan(context.Background()), apperror.ErrValidation)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 1}, got)
		})

		t.Run("接頭辞の異なるオブジェクトは照合も削除もしない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "invoices/2026.pdf", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Times(0)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("次カーソルがある限り反復し合計件数を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)
			uc.clock = clocktest.NewMockClockOnce(t, now)

			gomock.InOrder(
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Limit: 1}).
					Return(objectstorage.ListResult{
						Objects:    []objectstorage.Object{{Key: "products/p1.png", ModifiedAt: aged}},
						NextCursor: "cursor-1",
					}, nil),
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Cursor: "cursor-1", Limit: 1}).
					Return(objectstorage.ListResult{
						Objects: []objectstorage.Object{{Key: "products/p2.png", ModifiedAt: aged}},
					}, nil),
			)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Return(nil, nil).Times(2)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Return(nil).Times(2)

			got, err := uc.SweepOrphans(context.Background(), grace, 1, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Deleted: 2, Scanned: 2}, got)
		})

		t.Run("dryRunでは削除せず対象件数だけを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/orphan.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, true)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 1}, got)
		})

		t.Run("graceが0なら24時間で打ち切り時刻を決める", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/old.png", ModifiedAt: now.Add(-25 * time.Hour)},
					{Key: "products/young.png", ModifiedAt: now.Add(-23 * time.Hour)},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{"products/old.png"}).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{"products/old.png"}).Return(nil)

			got, err := uc.SweepOrphans(context.Background(), 0, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 1}, got)
		})

		t.Run("graceが負でも24時間で打ち切り時刻を決める", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/old.png", ModifiedAt: now.Add(-25 * time.Hour)},
					{Key: "products/young.png", ModifiedAt: now.Add(-23 * time.Hour)},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{"products/old.png"}).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{"products/old.png"}).Return(nil)

			got, err := uc.SweepOrphans(context.Background(), -time.Hour, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 1}, got)
		})

		t.Run("graceが24時間より長ければ、指定した長さで打ち切り時刻を決める", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/old.png", ModifiedAt: now.Add(-49 * time.Hour)},
					{Key: "products/young.png", ModifiedAt: now.Add(-47 * time.Hour)},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{"products/old.png"}).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{"products/old.png"}).Return(nil)

			got, err := uc.SweepOrphans(context.Background(), 48*time.Hour, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 1}, got)
		})

		t.Run("batchSizeが0以下なら既定のページ件数を使う", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, _ := newUsecase(t, ctrl)

			storage.EXPECT().
				List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Limit: DefaultImageGCBatchSize}).
				Return(objectstorage.ListResult{}, nil)

			got, err := uc.SweepOrphans(context.Background(), grace, 0, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("オブジェクトが1件も無ければ照合も削除も行わない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).Return(objectstorage.ListResult{}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Times(0)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("全件が参照済みなら削除を呼ばない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/used.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).
				Return([]string{"products/used.png"}, nil)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.NoError(t, err)
			assert.Equal(t, ImageGCResult{Scanned: 1}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		page := func(key, next string) objectstorage.ListResult {
			return objectstorage.ListResult{
				Objects:    []objectstorage.Object{{Key: key, ModifiedAt: aged}},
				NextCursor: next,
			}
		}

		t.Run("同じ位置が続けて返ったら、そのページを消さず、前のページまでの件数とエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			gomock.InOrder(
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Limit: 1}).
					Return(page("products/p1.png", "a"), nil),
				repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{"products/p1.png"}).Return(nil, nil),
				storage.EXPECT().Delete(gomock.Any(), []string{"products/p1.png"}).Return(nil),
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Cursor: "a", Limit: 1}).
					Return(page("products/p2.png", "a"), nil),
			)

			got, err := uc.SweepOrphans(context.Background(), grace, 1, false)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 1}, got)
		})

		t.Run("前に使った位置へ戻ったら、dryRunでも前のページまでの件数とエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			gomock.InOrder(
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Limit: 1}).
					Return(page("products/p1.png", "a"), nil),
				repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{"products/p1.png"}).Return(nil, nil),
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Cursor: "a", Limit: 1}).
					Return(page("products/p2.png", "b"), nil),
				repo.EXPECT().FilterExistingImagePaths(gomock.Any(), []string{"products/p2.png"}).
					Return([]string{"products/p2.png"}, nil),
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Cursor: "b", Limit: 1}).
					Return(page("products/p3.png", "a"), nil),
			)

			got, err := uc.SweepOrphans(context.Background(), grace, 1, true)

			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 2}, got)
		})

		t.Run("graceが24時間より短ければ、列挙せず拒否する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, _ := newUsecase(t, ctrl)
			storage.EXPECT().List(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), 24*time.Hour-time.Nanosecond, 2, false)

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("graceが24時間より短ければ、dryRunでも列挙せず拒否する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, _ := newUsecase(t, ctrl)
			storage.EXPECT().List(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), 24*time.Hour-time.Nanosecond, 2, true)

			require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("列挙の失敗はゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, _ := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{}, testkit.ExpectedDBError())

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("参照照合の失敗ではオブジェクトを1件も削除しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/a.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).
				Return(nil, testkit.ExpectedDBError())
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("削除の失敗はゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/a.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Return(testkit.ExpectedDBError())

			got, err := uc.SweepOrphans(context.Background(), grace, 2, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, ImageGCResult{}, got)
		})

		t.Run("2ページ目が失敗しても1ページ目の削除済み件数はエラーと併せて返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)
			uc.clock = clocktest.NewMockClockOnce(t, now)

			gomock.InOrder(
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Limit: 1}).
					Return(objectstorage.ListResult{
						Objects:    []objectstorage.Object{{Key: "products/p1.png", ModifiedAt: aged}},
						NextCursor: "cursor-1",
					}, nil),
				storage.EXPECT().List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Cursor: "cursor-1", Limit: 1}).
					Return(objectstorage.ListResult{}, testkit.ExpectedDBError()),
			)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{"products/p1.png"}).Return(nil)

			got, err := uc.SweepOrphans(context.Background(), grace, 1, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, ImageGCResult{Deleted: 1, Scanned: 1}, got)
		})
	})
}

func Test_imageGCUsecase_sweepPage(t *testing.T) {
	t.Parallel()

	cutoff := time.Date(2026, time.June, 1, 11, 0, 0, 0, time.UTC)
	aged := cutoff.Add(-time.Minute)

	newUsecase := func(t *testing.T, ctrl *gomock.Controller) (
		*imageGCUsecase, *mock_objectstorage.MockStorage, *mock_productquery.MockProductImageQueryService,
	) {
		t.Helper()
		storage := mock_objectstorage.NewMockStorage(ctrl)
		repo := mock_productquery.NewMockProductImageQueryService(ctrl)
		return &imageGCUsecase{
			tracer:  observability.NewNoopTracerFactory(t).Usecase(),
			clock:   clocktest.NewMockClock(t, cutoff),
			storage: storage,
			images:  repo,
		}, storage, repo
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け取ったカーソルをそのまま列挙条件へ渡す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, _ := newUsecase(t, ctrl)

			storage.EXPECT().
				List(gomock.Any(), objectstorage.ListQuery{Prefix: imageKeyPrefix, Cursor: "c1", Limit: 5}).
				Return(objectstorage.ListResult{}, nil)

			_, err := uc.sweepPage(context.Background(), cutoff, "c1", nil, 5, false)

			require.NoError(t, err)
		})

		t.Run("列挙の次カーソルをそのまま結果へ載せる", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, _ := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{NextCursor: "c2"}, nil)

			got, err := uc.sweepPage(context.Background(), cutoff, "", nil, 5, false)

			require.NoError(t, err)
			assert.Equal(t, "c2", got.nextCursor)
		})

		t.Run("候補が無ければ照合も削除も行わず次カーソルだけを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{NextCursor: "c2"}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Times(0)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.sweepPage(context.Background(), cutoff, "", nil, 5, false)

			require.NoError(t, err)
			assert.Equal(t, imageGCPageResult{nextCursor: "c2"}, got)
		})

		t.Run("削除件数と検査件数を分けて数える", func(t *testing.T) {
			t.Parallel()

			// 検査件数は候補の全件、削除件数は参照済みを除いた分。片方に寄せると
			// 「照合したが消さなかった」量が運用者から見えなくなる。
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/used.png", ModifiedAt: aged},
					{Key: "products/orphan.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).
				Return([]string{"products/used.png"}, nil)
			storage.EXPECT().Delete(gomock.Any(), []string{"products/orphan.png"}).Return(nil)

			got, err := uc.sweepPage(context.Background(), cutoff, "", nil, 5, false)

			require.NoError(t, err)
			assert.Equal(t, imageGCPageResult{scanned: 2, deleted: 1}, got)
		})

		t.Run("dryRunでは削除を呼ばず対象件数だけを数える", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/orphan.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.sweepPage(context.Background(), cutoff, "", nil, 5, true)

			require.NoError(t, err)
			assert.Equal(t, imageGCPageResult{scanned: 1, deleted: 1}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("更新時刻の分からない画像が混じれば、同じページのほかの画像も照合も削除もせずエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{
					Objects:    []objectstorage.Object{{Key: "products/a.png", ModifiedAt: aged}, {Key: "products/undated.png"}},
					NextCursor: "c1",
				}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Times(0)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.sweepPage(context.Background(), cutoff, "", nil, 5, false)

			require.ErrorIs(t, err, errImageListingUndated)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, imageGCPageResult{}, got)
		})

		t.Run("使用済みの位置が返ったら照合も削除もせずエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{
					Objects:    []objectstorage.Object{{Key: "products/a.png", ModifiedAt: aged}},
					NextCursor: "c1",
				}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Times(0)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.sweepPage(context.Background(), cutoff, "c2", map[string]struct{}{"c1": {}, "c2": {}}, 5, false)

			require.ErrorIs(t, err, errImageListingStalled)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
			assert.Equal(t, imageGCPageResult{}, got)
		})

		t.Run("参照照合の失敗では次カーソルも返さずゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()

			// 次カーソルを返すと呼び手が前進してしまい、照合できなかったページを飛ばすことになる。
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{
					Objects:    []objectstorage.Object{{Key: "products/a.png", ModifiedAt: aged}},
					NextCursor: "c2",
				}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).
				Return(nil, testkit.ExpectedDBError())
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Times(0)

			got, err := uc.sweepPage(context.Background(), cutoff, "", nil, 5, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, imageGCPageResult{}, got)
		})

		t.Run("削除の失敗はゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			uc, storage, repo := newUsecase(t, ctrl)

			storage.EXPECT().List(gomock.Any(), gomock.Any()).
				Return(objectstorage.ListResult{Objects: []objectstorage.Object{
					{Key: "products/a.png", ModifiedAt: aged},
				}}, nil)
			repo.EXPECT().FilterExistingImagePaths(gomock.Any(), gomock.Any()).Return(nil, nil)
			storage.EXPECT().Delete(gomock.Any(), gomock.Any()).Return(testkit.ExpectedDBError())

			got, err := uc.sweepPage(context.Background(), cutoff, "", nil, 5, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, imageGCPageResult{}, got)
		})
	})
}

func Test_agedImageKeys(t *testing.T) {
	t.Parallel()

	cutoff := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞が一致し打ち切り時刻より古いキーだけを返す", func(t *testing.T) {
			t.Parallel()
			got := agedImageKeys([]objectstorage.Object{
				{Key: "products/old.png", ModifiedAt: cutoff.Add(-time.Second)},
				{Key: "products/new.png", ModifiedAt: cutoff.Add(time.Second)},
				{Key: "invoices/old.pdf", ModifiedAt: cutoff.Add(-time.Second)},
			}, cutoff)
			assert.Equal(t, []string{"products/old.png"}, got)
		})

		t.Run("打ち切り時刻ちょうどのキーは含まない", func(t *testing.T) {
			t.Parallel()
			got := agedImageKeys([]objectstorage.Object{
				{Key: "products/edge.png", ModifiedAt: cutoff},
			}, cutoff)
			assert.Empty(t, got)
		})

		t.Run("更新時刻と採番時刻の両方が打ち切り時刻より古いキーだけを返す", func(t *testing.T) {
			t.Parallel()
			old, fresh := cutoff.Add(-time.Second), cutoff.Add(time.Second)
			both := imageKeyAt(t, old, 1)
			got := agedImageKeys([]objectstorage.Object{
				{Key: both, ModifiedAt: old},
				{Key: imageKeyAt(t, old, 2), ModifiedAt: fresh},
				{Key: imageKeyAt(t, fresh, 3), ModifiedAt: old},
				{Key: imageKeyAt(t, cutoff, 4), ModifiedAt: old},
				{Key: imageKeyAt(t, fresh, 5), ModifiedAt: time.Time{}},
			}, cutoff)
			assert.Equal(t, []string{both}, got)
		})

		t.Run("対象が無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, agedImageKeys(nil, cutoff))
		})
	})
}

func Test_excludeKeys(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外が空なら元の並びをそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"a", "b"}, excludeKeys([]string{"a", "b"}, nil))
		})

		t.Run("除外に含まれるキーだけを順序を保って取り除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"a", "c"}, excludeKeys([]string{"a", "b", "c"}, []string{"b"}))
		})

		t.Run("全件が除外対象なら空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, excludeKeys([]string{"a"}, []string{"a"}))
		})

		t.Run("元の並びに無いキーが除外に含まれても影響しない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"a"}, excludeKeys([]string{"a"}, []string{"z"}))
		})
	})
}
