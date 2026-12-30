package user

import (
	"context"
	"testing"
	"time"

	mock_inquiry "go-boilerplate/internal/domain/inquiry/mock"
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"
	mock_user "go-boilerplate/internal/domain/user/mock"
	"go-boilerplate/internal/observability"
	clocktest "go-boilerplate/internal/usecase/boundary/clock/testkit"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/testkit"
	mock_command "go-boilerplate/internal/usecase/user/command/mock"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestNewPurge(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を渡すと同じ依存を保持したPurgeUsecaseを生成する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)
			txm := mock_tx.NewMockManager(ctrl)
			clk := clocktest.NewMockClock(t, time.Time{})
			userRepo := mock_user.NewMockRepository(ctrl)
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			inquiryRepo := mock_inquiry.NewMockRepository(ctrl)
			purgeCmd := mock_command.NewMockCommandService(ctrl)

			expected := &purgeUsecase{
				tracer:       tf.Usecase(),
				txm:          txm,
				clock:        clk,
				userRepo:     userRepo,
				purchaseRepo: purchaseRepo,
				inquiryRepo:  inquiryRepo,
				purgeCmd:     purgeCmd,
			}

			assert.Equal(t, expected, NewPurge(tf, txm, clk, userRepo, purchaseRepo, inquiryRepo, purgeCmd))
		})
	})
}

func Test_purgeUsecase_PurgeDeleted(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	retention := 24 * time.Hour
	cutoff := now.Add(-retention)

	// ID の昇順が keyset の前進順になるよう、明示的に順序付けた候補 ID を用意する。
	id1 := uuidtestkit.NewTestFromSalt(t, "purge_user_1")
	id2 := uuidtestkit.NewTestFromSalt(t, "purge_user_2")
	id3 := uuidtestkit.NewTestFromSalt(t, "purge_user_3")
	id4 := uuidtestkit.NewTestFromSalt(t, "purge_user_4")
	id5 := uuidtestkit.NewTestFromSalt(t, "purge_user_5")

	newUsecase := func(t *testing.T, ctrl *gomock.Controller, currentTime time.Time) (
		*purgeUsecase, *mock_user.MockRepository, *mock_purchase.MockRepository, *mock_inquiry.MockRepository,
		*mock_command.MockCommandService,
	) {
		t.Helper()
		userRepo := mock_user.NewMockRepository(ctrl)
		purchaseRepo := mock_purchase.NewMockRepository(ctrl)
		inquiryRepo := mock_inquiry.NewMockRepository(ctrl)
		purgeCmd := mock_command.NewMockCommandService(ctrl)
		return &purgeUsecase{
			tracer:       observability.NewMockUsecaseLayerTracer(t),
			txm:          testkit.NewMockTransactionManager(t),
			clock:        clocktest.NewMockClock(t, currentTime),
			userRepo:     userRepo,
			purchaseRepo: purchaseRepo,
			inquiryRepo:  inquiryRepo,
			purgeCmd:     purgeCmd,
		}, userRepo, purchaseRepo, inquiryRepo, purgeCmd
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("購入を持たない候補をすべて物理削除して件数を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return([]uuid.UUID{id1}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1}).Return(int64(1), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 1}, got)
		})

		t.Run("購入を持つ候補は削除せずスキップ件数に計上する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(3)).
				Return([]uuid.UUID{id1, id2}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1, id2}).
				Return([]uuid.UUID{id2}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1, id2}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1}).Return(int64(1), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 3, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 1, Skipped: 1, SkippedWithPurchases: 1}, got)
		})

		t.Run("購入か問い合わせを持つ候補を除いて削除し、両方を持つ候補は合計で1件と数える", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)
			candidates := []uuid.UUID{id1, id2, id3, id4, id5}

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(6)).
				Return(candidates, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), candidates).
				Return([]uuid.UUID{id2}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), candidates).
				Return([]uuid.UUID{id4, id2, id3}, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1, id5}).Return(int64(2), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 6, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 2, Skipped: 3, SkippedWithPurchases: 1, SkippedWithInquiries: 3}, got)
		})

		t.Run("購入を持つ候補がいないバッチでも、問い合わせを持つ候補は削除しない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(3)).
				Return([]uuid.UUID{id1, id2}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1, id2}).
				Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1, id2}).
				Return([]uuid.UUID{id2}, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1}).Return(int64(1), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 3, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 1, Skipped: 1, SkippedWithInquiries: 1}, got)
		})

		t.Run("削除件数には、対象の人数ではなく実際に削除された件数を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(3)).
				Return([]uuid.UUID{id1, id2}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1, id2}).
				Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1, id2}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1, id2}).Return(int64(1), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 3, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 1}, got)
		})

		t.Run("1バッチが全件スキップでも境界を進めて次バッチへ移り無限ループしない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)
			// 打ち切り時刻はバッチ数によらず 1 度だけ決める。反復中に取り直すと保持期間の境界が
			// 実行中に前進し、削除対象がジョブの途中で変わってしまう。
			uc.clock = clocktest.NewMockClockOnce(t, now)

			gomock.InOrder(
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
					Return([]uuid.UUID{id1, id2}, nil),
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, &id2, int32(2)).
					Return([]uuid.UUID{id3}, nil),
			)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1, id2}).
				Return([]uuid.UUID{id1}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1, id2}).
				Return([]uuid.UUID{id2}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id3}).
				Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id3}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{}).Return(int64(0), nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id3}).Return(int64(1), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 1, Skipped: 2, SkippedWithPurchases: 1, SkippedWithInquiries: 1}, got)
		})

		t.Run("バッチが満ちる限り境界を進めて反復し、バッチごとに別のトランザクションで処理した合計件数を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)
			uc.clock = clocktest.NewMockClockOnce(t, now)
			txm := mock_tx.NewMockManager(ctrl)
			uc.txm = txm
			type txNumber struct{}
			started := 0
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
					started++
					return fn(context.WithValue(ctx, txNumber{}, started))
				}).Times(2)
			inTx := func(number int) gomock.Matcher {
				return gomock.Cond(func(ctx context.Context) bool { return ctx.Value(txNumber{}) == number })
			}

			gomock.InOrder(
				userRepo.EXPECT().FindDeletedBefore(inTx(1), cutoff, nil, int32(2)).
					Return([]uuid.UUID{id1, id2}, nil),
				purgeCmd.EXPECT().PurgeWithdrawnUsers(inTx(1), []uuid.UUID{id1, id2}).Return(int64(2), nil),
				userRepo.EXPECT().FindDeletedBefore(inTx(2), cutoff, &id2, int32(2)).
					Return([]uuid.UUID{id3}, nil),
				purgeCmd.EXPECT().PurgeWithdrawnUsers(inTx(2), []uuid.UUID{id3}).Return(int64(1), nil),
			)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(inTx(1), []uuid.UUID{id1, id2}).Return(nil, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(inTx(2), []uuid.UUID{id3}).Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(inTx(1), []uuid.UUID{id1, id2}).Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(inTx(2), []uuid.UUID{id3}).Return(nil, nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 3}, got)
		})

		t.Run("retentionが0以下なら既定の保持期間で打ち切り時刻を決める", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, _, _, _ := newUsecase(t, ctrl, now)

			userRepo.EXPECT().
				FindDeletedBefore(gomock.Any(), now.Add(-DefaultPurgeRetention), nil, int32(1)).
				Return(nil, nil)

			got, err := uc.PurgeDeleted(context.Background(), 0, 1, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{}, got)
		})

		t.Run("batchSizeが0以下なら既定のバッチサイズを使う", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, _, _, _ := newUsecase(t, ctrl, now)

			userRepo.EXPECT().
				FindDeletedBefore(gomock.Any(), cutoff, nil, DefaultPurgeBatchSize).
				Return(nil, nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 0, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{}, got)
		})

		t.Run("dryRunでは削除せず対象件数だけを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, _ := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(5)).
				Return([]uuid.UUID{id1, id2, id3, id4}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1, id2, id3, id4}).
				Return([]uuid.UUID{id2, id4}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1, id2, id3, id4}).
				Return([]uuid.UUID{id3, id4}, nil)
			// PurgeWithdrawnUsers の EXPECT を置かないため、呼ばれた時点で gomock が失敗させる。

			got, err := uc.PurgeDeleted(context.Background(), retention, 5, true)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 1, Skipped: 3, SkippedWithPurchases: 2, SkippedWithInquiries: 2}, got)
		})

		t.Run("dryRunでも、バッチが満ちる限り反復して合計件数を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, _ := newUsecase(t, ctrl, now)

			gomock.InOrder(
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
					Return([]uuid.UUID{id1, id2}, nil),
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, &id2, int32(2)).
					Return([]uuid.UUID{id3}, nil),
			)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1, id2}).
				Return([]uuid.UUID{id1}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id3}).Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1, id2}).Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id3}).Return(nil, nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, true)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{Purged: 2, Skipped: 1, SkippedWithPurchases: 1}, got)
		})

		t.Run("候補が1件も無ければ何も削除せずゼロ件を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, _, _, _ := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(5)).
				Return(nil, nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 5, false)

			require.NoError(t, err)
			assert.Equal(t, PurgeResult{}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("候補列挙の失敗はゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, _, _, _ := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return(nil, testkit.ExpectedDBError())

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, PurgeResult{}, got)
		})

		t.Run("購入照会の失敗はゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, _, _ := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return([]uuid.UUID{id1}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, testkit.ExpectedDBError())

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, PurgeResult{}, got)
		})

		t.Run("問い合わせ照会の失敗は削除せずゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, _ := newUsecase(t, ctrl, now)

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return([]uuid.UUID{id1}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return([]uuid.UUID{id1}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, testkit.ExpectedDBError())

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, PurgeResult{}, got)
		})

		t.Run("物理削除の失敗はトランザクションにも伝え、ゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)
			txm := mock_tx.NewMockManager(ctrl)
			uc.txm = txm
			var txErr error
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
					txErr = fn(ctx)
					return txErr
				})

			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return([]uuid.UUID{id1}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1}).
				Return(int64(0), testkit.ExpectedDBError())

			got, err := uc.PurgeDeleted(context.Background(), retention, 2, false)

			require.ErrorIs(t, txErr, testkit.ExpectedDBError())
			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, PurgeResult{}, got)
		})

		t.Run("2バッチ目が失敗しても1バッチ目のコミット済み件数はエラーと併せて返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)

			gomock.InOrder(
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(1)).
					Return([]uuid.UUID{id1}, nil),
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, &id1, int32(1)).
					Return(nil, testkit.ExpectedDBError()),
			)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1}).Return(int64(1), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 1, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, PurgeResult{Purged: 1}, got)
		})

		t.Run("2バッチ目が失敗しても1バッチ目のスキップ件数はエラーと併せて返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)

			gomock.InOrder(
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(1)).
					Return([]uuid.UUID{id1}, nil),
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, &id1, int32(1)).
					Return(nil, testkit.ExpectedDBError()),
			)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return([]uuid.UUID{id1}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{}).Return(int64(0), nil)

			got, err := uc.PurgeDeleted(context.Background(), retention, 1, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, PurgeResult{Skipped: 1, SkippedWithPurchases: 1}, got)
		})

		t.Run("3バッチ目が失敗しても、それまでの理由別のスキップ件数を足し合わせてエラーと併せて返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			uc, userRepo, purchaseRepo, inquiryRepo, purgeCmd := newUsecase(t, ctrl, now)

			gomock.InOrder(
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(1)).
					Return([]uuid.UUID{id1}, nil),
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, &id1, int32(1)).
					Return([]uuid.UUID{id2}, nil),
				userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, &id2, int32(1)).
					Return(nil, testkit.ExpectedDBError()),
			)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return([]uuid.UUID{id1}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id2}).
				Return([]uuid.UUID{id2}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1}).
				Return([]uuid.UUID{id1}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id2}).
				Return([]uuid.UUID{id2}, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{}).Return(int64(0), nil).Times(2)

			got, err := uc.PurgeDeleted(context.Background(), retention, 1, false)

			require.ErrorIs(t, err, testkit.ExpectedDBError())
			assert.Equal(t, PurgeResult{Skipped: 2, SkippedWithPurchases: 2, SkippedWithInquiries: 2}, got)
		})
	})
}

func Test_purgeUsecase_purgeBatch(t *testing.T) {
	t.Parallel()

	cutoff := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	id1 := uuidtestkit.NewTestFromSalt(t, "purge_batch_user_1")
	id2 := uuidtestkit.NewTestFromSalt(t, "purge_batch_user_2")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("候補が無ければ履歴の照会も削除も行わず空の結果を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userRepo := mock_user.NewMockRepository(ctrl)
			// 購入と問い合わせの Repository に EXPECT を置かないため、空の候補で照会した時点で失敗する。
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			inquiryRepo := mock_inquiry.NewMockRepository(ctrl)
			purgeCmd := mock_command.NewMockCommandService(ctrl)
			uc := &purgeUsecase{
				tracer:       observability.NewMockUsecaseLayerTracer(t),
				txm:          testkit.NewMockTransactionManager(t),
				clock:        clocktest.NewMockClock(t, cutoff),
				userRepo:     userRepo,
				purchaseRepo: purchaseRepo,
				inquiryRepo:  inquiryRepo,
				purgeCmd:     purgeCmd,
			}
			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return(nil, nil)

			got, err := uc.purgeBatch(context.Background(), cutoff, nil, 2, false)

			require.NoError(t, err)
			assert.Equal(t, purgeBatchResult{}, got)
		})

		t.Run("次バッチの境界に候補の末尾を返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			userRepo := mock_user.NewMockRepository(ctrl)
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			inquiryRepo := mock_inquiry.NewMockRepository(ctrl)
			purgeCmd := mock_command.NewMockCommandService(ctrl)
			uc := &purgeUsecase{
				tracer:       observability.NewMockUsecaseLayerTracer(t),
				txm:          testkit.NewMockTransactionManager(t),
				clock:        clocktest.NewMockClock(t, cutoff),
				userRepo:     userRepo,
				purchaseRepo: purchaseRepo,
				inquiryRepo:  inquiryRepo,
				purgeCmd:     purgeCmd,
			}
			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return([]uuid.UUID{id1, id2}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1, id2}).
				Return([]uuid.UUID{id1}, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1, id2}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id2}).Return(int64(1), nil)

			got, err := uc.purgeBatch(context.Background(), cutoff, nil, 2, false)

			require.NoError(t, err)
			assert.Equal(t, purgeBatchResult{candidates: 2, purged: 1, skipped: 1, skippedWithPurchases: 1, nextAfter: &id2}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("トランザクションのコミット失敗はゼロ値とエラーを返す", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("commit failed")
			ctrl := gomock.NewController(t)
			userRepo := mock_user.NewMockRepository(ctrl)
			purchaseRepo := mock_purchase.NewMockRepository(ctrl)
			inquiryRepo := mock_inquiry.NewMockRepository(ctrl)
			purgeCmd := mock_command.NewMockCommandService(ctrl)
			txm := mock_tx.NewMockManager(ctrl)
			txm.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, fn func(ctx context.Context) error) error {
					if err := fn(ctx); err != nil {
						return err
					}
					return wantErr
				},
			)
			uc := &purgeUsecase{
				tracer:       observability.NewMockUsecaseLayerTracer(t),
				txm:          txm,
				clock:        clocktest.NewMockClock(t, cutoff),
				userRepo:     userRepo,
				purchaseRepo: purchaseRepo,
				inquiryRepo:  inquiryRepo,
				purgeCmd:     purgeCmd,
			}
			userRepo.EXPECT().FindDeletedBefore(gomock.Any(), cutoff, nil, int32(2)).
				Return([]uuid.UUID{id1}, nil)
			purchaseRepo.EXPECT().FindUserIDsWithPurchases(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			inquiryRepo.EXPECT().FindUserIDsWithInquiries(gomock.Any(), []uuid.UUID{id1}).
				Return(nil, nil)
			purgeCmd.EXPECT().PurgeWithdrawnUsers(gomock.Any(), []uuid.UUID{id1}).Return(int64(1), nil)

			got, err := uc.purgeBatch(context.Background(), cutoff, nil, 2, false)

			require.ErrorIs(t, err, wantErr)
			assert.Equal(t, purgeBatchResult{}, got)
		})
	})
}

func Test_excludeIDs(t *testing.T) {
	t.Parallel()

	id1 := uuidtestkit.NewTestFromSalt(t, "exclude_id_1")
	id2 := uuidtestkit.NewTestFromSalt(t, "exclude_id_2")
	id3 := uuidtestkit.NewTestFromSalt(t, "exclude_id_3")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外が空なら元の並びをそのまま返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []uuid.UUID{id1, id2}, excludeIDs([]uuid.UUID{id1, id2}, nil))
		})

		t.Run("除外に含まれるIDだけを順序を保って取り除く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []uuid.UUID{id1, id3}, excludeIDs([]uuid.UUID{id1, id2, id3}, []uuid.UUID{id2}))
		})

		t.Run("全件が除外対象なら空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, excludeIDs([]uuid.UUID{id1, id2}, []uuid.UUID{id2, id1}))
		})

		t.Run("元の並びに無いIDが除外に含まれても影響しない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []uuid.UUID{id1}, excludeIDs([]uuid.UUID{id1}, []uuid.UUID{id2, id3}))
		})
	})
}
