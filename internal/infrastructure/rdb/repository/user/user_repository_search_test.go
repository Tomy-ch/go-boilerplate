package user

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errRollbackSearchFixture = xerrors.New("検索の試験の行を戻す")

// withinHeldTx は、HoldSuiteSerialization の占有中に、fn を tx の中で走らせて戻します。
// testkit の WithinTx は同じ占有を待つので、占有したままでは使えません。
func withinHeldTx(t *testing.T, testDB driver.DatabaseDriver, fn func(ctx context.Context)) {
	t.Helper()

	txm := driver.NewTransactionManager(
		testDB, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), system.NewSleeper(),
	)
	require.ErrorIs(t, txm.Do(context.Background(), func(ctx context.Context) error {
		fn(ctx)
		return errRollbackSearchFixture
	}), errRollbackSearchFixture)
}

func Test_buildLikeTokens(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーワードを部分一致のLIKEパターンへ変換する", func(t *testing.T) {
			t.Parallel()

			actual := buildLikeTokens([]string{"Grace", "Lee"})
			require.Len(t, actual, 2)
			assert.Equal(t, "%Grace%", actual[0])
			assert.Equal(t, "%Lee%", actual[1])
		})

		t.Run("LIKEワイルドカードを含むキーワードはエスケープされる", func(t *testing.T) {
			t.Parallel()

			actual := buildLikeTokens([]string{"50%_off"})
			require.Len(t, actual, 1)
			assert.Equal(t, `%50\%\_off%`, actual[0])
		})
	})
}

//nolint:tparallel // 最上位で t.Parallel() を呼べない理由は関数内のコメントを参照。
func Test_repository_SearchByKeyword(t *testing.T) {
	testDB := testkit.NewTestDB(t)

	// 期待値をシードの総件数で固定しているため、コミット済みの行を足し引きする他テスト
	// （user_repository_lock_race_test.go は検証用ユーザーを実コミットする）と重なると件数がずれる。
	// 直列化スイートを占有して重なりを防ぐ。行を足す場合は withinHeldTx の中で行い、必ず戻す。
	//
	// t.Parallel() を呼ばないのは、同じロックを待つ他の並列テストが並列スロットを使い切ると、
	// ロックを保持したこのテストのサブテストが始まらず、互いに待ち続けるため。
	// 逐次フェーズで走らせれば、他の並列テストが再開する前にロックを解放して終えられる。
	testkit.HoldSuiteSerialization(t, testDB)

	lt := observability.NewMockInfraLayerTracer(t)

	repo := &repository{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("activeがnilの場合、全ての状態のユーザーが対象になり作成日時の降順で返る", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			// Grace(アクティブ) は Charlie(削除済み) より後に作成されており、created_at DESC で先頭に来る。
			// = キーワードフィルタと並び順（created_at DESC）を同時に検証する。
			actual, err := repo.SearchByKeyword(ctx, []string{"Grace", "Charlie"}, nil, 10, 0)
			require.NoError(t, err)

			require.Len(t, actual, 2)
			assert.Equal(t, "Grace", actual[0].FirstName())
			assert.Equal(t, "Lee", actual[0].LastName())
			assert.Equal(t, "Charlie", actual[1].FirstName())
			assert.Equal(t, "Davis", actual[1].LastName())
		})

		t.Run("activeがtrueの場合、アクティブなユーザーのみが対象になる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.SearchByKeyword(ctx, []string{"Grace"}, new(true), 10, 0)
			require.NoError(t, err)

			require.Len(t, actual, 1)
			assert.Equal(t, "Grace", actual[0].FirstName())
			assert.Nil(t, actual[0].DeletedAt())
		})

		t.Run("activeがfalseの場合、削除済みのユーザーのみが対象になる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.SearchByKeyword(ctx, []string{"Charlie"}, new(false), 10, 0)
			require.NoError(t, err)

			require.Len(t, actual, 1)
			assert.Equal(t, "Charlie", actual[0].FirstName())
			assert.NotNil(t, actual[0].DeletedAt())
		})

		t.Run("keywordsが空の場合、全ユーザーが対象になる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.SearchByKeyword(ctx, []string{}, nil, 100, 0)
			require.NoError(t, err)
			assert.Len(t, actual, 50)
		})

		t.Run("keywordsが空かつactive=trueの場合、アクティブのみが対象になる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.SearchByKeyword(ctx, []string{}, new(true), 100, 0)
			require.NoError(t, err)
			assert.Len(t, actual, 45)
		})

		t.Run("keywordsが空かつactive=falseの場合、削除済みのみが対象になる", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.SearchByKeyword(ctx, []string{}, new(false), 100, 0)
			require.NoError(t, err)
			assert.Len(t, actual, 5)
		})

		t.Run("どの在籍条件でも、大文字と小文字の違う語で一致する", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			keywords := []string{"gRACE", "cHARLIE"}

			all, err := repo.SearchByKeyword(ctx, keywords, nil, 10, 0)
			require.NoError(t, err)
			require.Len(t, all, 2)
			assert.Equal(t, "Grace", all[0].FirstName())
			assert.Equal(t, "Charlie", all[1].FirstName())

			active, err := repo.SearchByKeyword(ctx, keywords, new(true), 10, 0)
			require.NoError(t, err)
			require.Len(t, active, 1)
			assert.Equal(t, "Grace", active[0].FirstName())

			deleted, err := repo.SearchByKeyword(ctx, keywords, new(false), 10, 0)
			require.NoError(t, err)
			require.Len(t, deleted, 1)
			assert.Equal(t, "Charlie", deleted[0].FirstName())
		})

		t.Run("すべての列に値のあるユーザーを、どの値も欠けずに返す", func(t *testing.T) {
			t.Parallel()

			withinHeldTx(t, testDB, func(ctx context.Context) {
				want := insertFilledUser(ctx, t, testDB)
				actual, err := repo.SearchByKeyword(ctx, []string{"FilledBuilding"}, nil, 10, 0)
				require.NoError(t, err)
				require.Len(t, actual, 1)
				assertSameUser(t, want, actual[0])
			})
		})

		t.Run("バックスラッシュとパーセントと下線を含む語は、文字どおりに一致する", func(t *testing.T) {
			t.Parallel()

			withinHeldTx(t, testDB, func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				literalID := insertPurgeUser(ctx, t, drv, "eeeeeeee-8888-4000-8000-000000000011", nil)
				percentID := insertPurgeUser(ctx, t, drv, "eeeeeeee-8888-4000-8000-000000000012", nil)
				underscoreID := insertPurgeUser(ctx, t, drv, "eeeeeeee-8888-4000-8000-000000000013", nil)
				q := query.Use(driver.Gorm(ctx, testDB))
				setStreet := func(id uuid.UUID, street string) {
					_, err := q.User.WithContext(driver.WithQueryName(ctx, "user.test_set_street")).
						Where(q.User.ID.Eq(id)).
						UpdateSimple(q.User.Street.Value(street))
					require.NoError(t, err)
				}
				setStreet(literalID, `escape\%_end`)
				setStreet(percentID, `escape\x_end`)
				setStreet(underscoreID, `escape\%xend`)

				actual, err := repo.SearchByKeyword(ctx, []string{`escape\%_`}, nil, 10, 0)
				require.NoError(t, err)
				require.Len(t, actual, 1)
				assert.Equal(t, literalID, actual[0].ID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストでは各Active分岐がErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, allErr := repo.SearchByKeyword(ctx, []string{"x"}, nil, 10, 0)
			require.ErrorIs(t, allErr, apperror.ErrCanceled)

			_, activeErr := repo.SearchByKeyword(ctx, []string{"x"}, new(true), 10, 0)
			require.ErrorIs(t, activeErr, apperror.ErrCanceled)

			_, deletedErr := repo.SearchByKeyword(ctx, []string{"x"}, new(false), 10, 0)
			require.ErrorIs(t, deletedErr, apperror.ErrCanceled)
		})

		t.Run("limitが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.SearchByKeyword(ctx, []string{}, nil, -1, 0)
			require.Nil(t, actual)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("offsetが負数の場合、ErrInternalへ正規化される", func(t *testing.T) {
			t.Parallel()

			actual, err := repo.SearchByKeyword(context.Background(), []string{}, nil, 10, -1)
			require.Nil(t, actual)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

//nolint:tparallel // 最上位で t.Parallel() を呼べない理由は関数内のコメントを参照。
func Test_repository_CountByKeyword(t *testing.T) {
	testDB := testkit.NewTestDB(t)

	// 直列化・非並列化の理由は Test_repository_SearchByKeyword のコメントと同じ。
	testkit.HoldSuiteSerialization(t, testDB)

	lt := observability.NewMockInfraLayerTracer(t)

	repo := &repository{tracer: lt, db: testDB}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("activeがnilかつkeywordsが空の場合、全ユーザーの件数が返る", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.CountByKeyword(ctx, []string{}, nil)
			require.NoError(t, err)
			assert.Equal(t, int64(50), actual)
		})

		t.Run("activeがtrueかつkeywordsが空の場合、アクティブなユーザーの件数が返る", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.CountByKeyword(ctx, []string{}, new(true))
			require.NoError(t, err)
			assert.Equal(t, int64(45), actual)
		})

		t.Run("activeがfalseかつkeywordsが空の場合、削除済みユーザーの件数が返る", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.CountByKeyword(ctx, []string{}, new(false))
			require.NoError(t, err)
			assert.Equal(t, int64(5), actual)
		})

		t.Run("キーワードにマッチするユーザーの件数が返る", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			actual, err := repo.CountByKeyword(ctx, []string{"Grace"}, nil)
			require.NoError(t, err)
			assert.Equal(t, int64(1), actual)
		})

		t.Run("在籍条件ごとに、大文字と小文字を区別せずいずれかの語に一致したユーザーを重複なく数える", func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			keywords := []string{"gRACE", "gRAC", "cHARLIE"}

			all, err := repo.CountByKeyword(ctx, keywords, nil)
			require.NoError(t, err)
			active, err := repo.CountByKeyword(ctx, keywords, new(true))
			require.NoError(t, err)
			deleted, err := repo.CountByKeyword(ctx, keywords, new(false))
			require.NoError(t, err)

			assert.Equal(t, int64(2), all)
			assert.Equal(t, int64(1), active)
			assert.Equal(t, int64(1), deleted)
		})

		t.Run("同じトランザクションの確定前の在籍中と退会済みの行を件数に反映する", func(t *testing.T) {
			t.Parallel()

			withinHeldTx(t, testDB, func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				insertPurgeUser(ctx, t, drv, "eeeeeeee-8888-4000-8000-000000000021", nil)
				insertPurgeUser(ctx, t, drv, "eeeeeeee-8888-4000-8000-000000000022", nil)
				insertPurgeUser(ctx, t, drv, "eeeeeeee-8888-4000-8000-000000000023", new(time.Now()))
				keywords := []string{"purge-eeeeeeee-8888-4000-8000-00000000002"}

				all, err := repo.CountByKeyword(ctx, keywords, nil)
				require.NoError(t, err)
				active, err := repo.CountByKeyword(ctx, keywords, new(true))
				require.NoError(t, err)
				deleted, err := repo.CountByKeyword(ctx, keywords, new(false))
				require.NoError(t, err)

				assert.Equal(t, int64(3), all)
				assert.Equal(t, int64(2), active)
				assert.Equal(t, int64(1), deleted)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストでは各Active分岐がErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, allErr := repo.CountByKeyword(ctx, []string{"x"}, nil)
			require.ErrorIs(t, allErr, apperror.ErrCanceled)

			_, activeErr := repo.CountByKeyword(ctx, []string{"x"}, new(true))
			require.ErrorIs(t, activeErr, apperror.ErrCanceled)

			_, deletedErr := repo.CountByKeyword(ctx, []string{"x"}, new(false))
			require.ErrorIs(t, deletedErr, apperror.ErrCanceled)
		})
	})
}
