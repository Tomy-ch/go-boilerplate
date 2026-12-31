package prefecture

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/prefecture"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func Test_repository_FindByName(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効な都道府県名の場合、都道府県エンティティが取得できる", func(t *testing.T) {
			t.Parallel()

			expectedID, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)

			expectedName := "東京都"
			expectedCode := 8

			txm.WithinTx(func(ctx context.Context) {
				expected, err := prefecture.New(
					expectedID,
					expectedName,
					expectedCode,
				)
				require.NoError(t, err)

				actual, err := repo.FindByName(ctx, expectedName)
				require.NoError(t, err)
				assert.Equal(t, expected, actual)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しない都道府県名の場合、ErrNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByName(ctx, "存在しない県")
				require.ErrorIs(t, err, apperror.ErrNotFound)
				assert.Nil(t, actual)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := repo.FindByName(ctx, "東京都")
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, actual)
		})
	})
}

func Test_repository_FindByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効な都道府県IDの場合、都道府県エンティティが取得できる", func(t *testing.T) {
			t.Parallel()

			expectedID, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)

			expectedName := "東京都"
			expectedCode := 8

			txm.WithinTx(func(ctx context.Context) {
				expected, err := prefecture.New(
					expectedID,
					expectedName,
					expectedCode,
				)
				require.NoError(t, err)

				actual, err := repo.FindByID(ctx, expectedID)
				require.NoError(t, err)
				assert.Equal(t, expected, actual)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しない都道府県IDの場合、ErrNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			notExistID, err := uuid.Parse("00000000-0000-0000-0000-000000000000")
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByID(ctx, notExistID)
				require.ErrorIs(t, err, apperror.ErrNotFound)
				assert.Nil(t, actual)
			})
		})

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			tokyoID, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)

			actual, err := repo.FindByID(ctx, tokyoID)
			require.ErrorIs(t, err, apperror.ErrCanceled)
			assert.Nil(t, actual)
		})
	})
}

func Test_repository_FindAll(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全都道府県が47件、既定seedの順で取得できる", func(t *testing.T) {
			t.Parallel()

			tokyoID, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				expectedTokyo, err := prefecture.New(tokyoID, "東京都", 8)
				require.NoError(t, err)

				actual, err := repo.FindAll(ctx)
				require.NoError(t, err)
				assert.Len(t, actual, 47)

				// seed は sort_key と code を同じ値で入れているため、既定の並びは code 昇順にも一致する。
				// 並び順の出所が sort_key であることは、直後のケースが両者を食い違わせて確かめる。
				for i := 1; i < len(actual); i++ {
					assert.Less(t, actual[i-1].Code(), actual[i].Code())
				}

				var actualTokyo *prefecture.Prefecture
				for _, p := range actual {
					if p.ID() == tokyoID {
						actualTokyo = p
						break
					}
				}
				require.NotNil(t, actualTokyo)
				assert.Equal(t, expectedTokyo, actualTokyo)
			})
		})

		t.Run("並び順はcodeではなくsort_keyが決める", func(t *testing.T) {
			t.Parallel()

			hokkaidoID, err := uuid.Parse("faba7bb2-f5a0-4a51-adae-1564929077b2")
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				// seed では code=1 / sort_key=1 で先頭に来る北海道の sort_key だけを最後尾へ動かす。
				// code は動かさないため、並びが code に従っていればこの更新では何も変わらない。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.test_set_sort_key")).
					Where(q.Prefecture.ID.Eq(hokkaidoID)).
					UpdateSimple(q.Prefecture.SortKey.Value(999))
				require.NoError(t, err)

				actual, err := repo.FindAll(ctx)
				require.NoError(t, err)
				require.Len(t, actual, 47)

				assert.Equal(t, hokkaidoID, actual[len(actual)-1].ID())
				assert.NotEqual(t, hokkaidoID, actual[0].ID())
			})
		})

		t.Run("テーブルが空の場合、nilではない空一覧を返す", func(t *testing.T) {
			t.Parallel()

			// TRUNCATE は依存表ごと ACCESS EXCLUSIVE を取るため、直列化の外側で走る tx と
			// deadlock（40P01）しうる。require で即死させるとトランザクションマネージャーが
			// 戻り値を受け取れず、リトライ可能と宣言済みのエラーが恒久的な失敗になるため、
			// エラーは返して再試行に委ねる（WithinTxE の doc 参照）。
			txm.WithinTxE(func(ctx context.Context) error {
				// prefectures を参照する依存行（users など）ごと空にする（tx はロールバックされる）。
				if err := testkit.TruncateCascade(ctx, testDB, "prefectures"); err != nil {
					return err
				}

				actual, err := repo.FindAll(ctx)
				require.NoError(t, err)
				assert.NotNil(t, actual)
				assert.Empty(t, actual)

				return nil
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := repo.FindAll(ctx)
			assert.Nil(t, actual)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("取得行のドメイン化に失敗した場合、データ不整合としてErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				invalidID, err := uuid.Parse("00000000-0000-0000-0000-0000000000fe")
				require.NoError(t, err)

				// code=99 は都道府県コードの有効範囲(1..47)外のため、ドメイン化に失敗する。
				q := query.Use(driver.Gorm(ctx, testDB))
				require.NoError(t, q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.test_insert_invalid")).
					Omit(q.Prefecture.CreatedAt, q.Prefecture.UpdatedAt).
					Create(&model.Prefecture{ID: invalidID, Name: "テスト無効県", Code: 99, SortKey: 99}))

				actual, err := repo.FindAll(ctx)
				assert.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
				require.NotErrorIs(t, err, prefecture.ErrInvalidCode)
			})
		})
	})
}

func Test_repository_FindByIDs(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)

	txm := testkit.NewTestTransactionRunner(t)

	repo := &repository{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("並び順はcodeではなくsort_keyが決める", func(t *testing.T) {
			t.Parallel()

			tokyoID, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)
			osakaID, err := uuid.Parse("d647fc85-ff46-4530-88cb-198f4a68a9d7")
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				// seed では東京(code=8) が大阪(code=27) より先に来る。東京の sort_key だけを後ろへ動かし、
				// code を据え置くことで、並びが code に従っていればこの更新で何も変わらない状態を作る。
				q := query.Use(driver.Gorm(ctx, testDB))
				_, err := q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.test_set_sort_key")).
					Where(q.Prefecture.ID.Eq(tokyoID)).
					UpdateSimple(q.Prefecture.SortKey.Value(998))
				require.NoError(t, err)

				actual, err := repo.FindByIDs(ctx, []uuid.UUID{tokyoID, osakaID})
				require.NoError(t, err)
				require.Len(t, actual, 2)

				assert.Equal(t, osakaID, actual[0].ID())
				assert.Equal(t, tokyoID, actual[1].ID())
			})
		})

		t.Run("有効な都道府県ID一覧の場合、都道府県エンティティ一覧が取得できる", func(t *testing.T) {
			t.Parallel()

			prefectureID1, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)
			prefectureID2, err := uuid.Parse("d647fc85-ff46-4530-88cb-198f4a68a9d7")
			require.NoError(t, err)

			expectedIDs := []uuid.UUID{
				prefectureID1,
				prefectureID2,
			}
			expectedNames := []string{
				"東京都",
				"大阪府",
			}
			expectedCodes := []int{
				8,
				27,
			}

			txm.WithinTx(func(ctx context.Context) {
				expected := make(prefecture.Prefectures, len(expectedIDs))
				ids := make([]uuid.UUID, len(expectedIDs))
				for i := range expectedIDs {
					e, err := prefecture.New(
						expectedIDs[i],
						expectedNames[i],
						expectedCodes[i],
					)
					require.NoError(t, err)
					expected[i] = e

					ids[i] = expectedIDs[i]
				}

				actual, err := repo.FindByIDs(ctx, ids)
				require.NoError(t, err)
				assert.Equal(t, expected, actual)
			})
		})

		t.Run("ID一覧が空の場合、空の一覧を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByIDs(ctx, nil)
				require.NoError(t, err)
				assert.NotNil(t, actual)
				assert.Empty(t, actual)
			})
		})

		t.Run("重複したIDと存在しないIDが混ざると、存在する都道府県を1件ずつ表示順で返す", func(t *testing.T) {
			t.Parallel()

			tokyoID, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)
			osakaID, err := uuid.Parse("d647fc85-ff46-4530-88cb-198f4a68a9d7")
			require.NoError(t, err)
			unknownID, err := uuid.New()
			require.NoError(t, err)

			txm.WithinTx(func(ctx context.Context) {
				actual, err := repo.FindByIDs(ctx, []uuid.UUID{osakaID, unknownID, tokyoID, osakaID})
				require.NoError(t, err)
				require.Len(t, actual, 2)
				assert.Equal(t, tokyoID, actual[0].ID())
				assert.Equal(t, osakaID, actual[1].ID())
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化される", func(t *testing.T) {
			t.Parallel()

			id, err := uuid.Parse("101caa1e-84e7-4ceb-9108-50d40b6be1a3")
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			actual, err := repo.FindByIDs(ctx, []uuid.UUID{id})
			assert.Nil(t, actual)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("取得行のドメイン化に失敗した場合、データ不整合としてErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				invalidID, err := uuid.Parse("00000000-0000-0000-0000-0000000000ff")
				require.NoError(t, err)

				// code=99 は都道府県コードの有効範囲(1..47)外のため、ドメイン化に失敗する。
				q := query.Use(driver.Gorm(ctx, testDB))
				require.NoError(t, q.Prefecture.WithContext(driver.WithQueryName(ctx, "prefecture.test_insert_invalid")).
					Omit(q.Prefecture.CreatedAt, q.Prefecture.UpdatedAt).
					Create(&model.Prefecture{ID: invalidID, Name: "テスト無効県", Code: 99, SortKey: 98}))

				actual, err := repo.FindByIDs(ctx, []uuid.UUID{invalidID})
				assert.Nil(t, actual)
				require.ErrorIs(t, err, apperror.ErrInternal)
				require.NotErrorIs(t, err, prefecture.ErrInvalidCode)
			})
		})
	})
}

func Test_rowsToPrefectures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の並びのままエンティティの一覧に変換する", func(t *testing.T) {
			t.Parallel()

			osakaID, err := uuid.New()
			require.NoError(t, err)
			tokyoID, err := uuid.New()
			require.NoError(t, err)
			osaka, err := prefecture.New(osakaID, "大阪府", 27)
			require.NoError(t, err)
			tokyo, err := prefecture.New(tokyoID, "東京都", 13)
			require.NoError(t, err)

			actual, err := rowsToPrefectures([]*model.Prefecture{
				{ID: osakaID, Name: "大阪府", Code: 27},
				{ID: tokyoID, Name: "東京都", Code: 13},
			})

			require.NoError(t, err)
			assert.Equal(t, prefecture.Prefectures{osaka, tokyo}, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再構築できない行が混ざると、一覧を返さずErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			validID, err := uuid.New()
			require.NoError(t, err)
			invalidID, err := uuid.New()
			require.NoError(t, err)

			actual, err := rowsToPrefectures([]*model.Prefecture{
				{ID: validID, Name: "東京都", Code: 13},
				{ID: invalidID, Name: "範囲外", Code: 99},
			})

			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.Nil(t, actual)
		})
	})
}

func Test_rowToPrefecture(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("有効な行からエンティティを再構築する", func(t *testing.T) {
			t.Parallel()

			id, err := uuid.New()
			require.NoError(t, err)

			entity, err := rowToPrefecture(&model.Prefecture{ID: id, Name: "東京都", Code: 13})
			require.NoError(t, err)
			require.NotNil(t, entity)
			assert.Equal(t, id, entity.ID())
			assert.Equal(t, "東京都", entity.Name())
			assert.Equal(t, 13, entity.Code())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("再構築時の検証失敗はErrInternalへ正規化され元の分類は露出しない", func(t *testing.T) {
			t.Parallel()

			id, err := uuid.New()
			require.NoError(t, err)

			// code=0 は JIS 範囲(1〜47)外のため domain 構築が失敗する。
			entity, err := rowToPrefecture(&model.Prefecture{ID: id, Name: "東京都"})
			require.Error(t, err)
			require.Nil(t, entity)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}
