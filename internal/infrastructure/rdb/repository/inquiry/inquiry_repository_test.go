package inquiry

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"
)

// takeSeedUser は、問い合わせにもメッセージにも出てこない利用者を、ID 順で index 番目に選びます。
// 選んだ人が問い合わせに出てくると、次からは数えません。2 人以上を使うときは、書き込む前に選びます。
func takeSeedUser(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, index int) uuid.UUID {
	t.Helper()
	q := query.Use(driver.Gorm(ctx, testDB))
	inquiries, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.test_find_inquiries")).Find()
	require.NoError(t, err)
	messages, err := q.InquiryMessage.WithContext(driver.WithQueryName(ctx, "inquiry.test_find_messages")).Find()
	require.NoError(t, err)
	users, err := q.User.WithContext(driver.WithQueryName(ctx, "inquiry.test_find_users")).Order(q.User.ID).Find()
	require.NoError(t, err)

	appeared := map[uuid.UUID]bool{}
	for _, i := range inquiries {
		appeared[i.UserID] = true
	}
	for _, m := range messages {
		appeared[m.AuthorSubjectID] = true
	}
	users = slices.DeleteFunc(users, func(u *model.User) bool { return appeared[u.ID] })
	require.Greater(t, len(users), index, "seed 済みの利用者が %d 人未満です", index+1)
	return users[index].ID
}

func mustNewUUID(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	return id
}

// createInquiry は、指定した利用者の問い合わせを 1 件登録し、その集約を返します。
func createInquiry(ctx context.Context, t *testing.T, repo *repository, testDB driver.DatabaseDriver, userIndex int) *domaininquiry.Inquiry {
	t.Helper()
	i, err := domaininquiry.New(mustNewUUID(t), domaininquiry.Attributes{UserID: takeSeedUser(ctx, t, testDB, userIndex)})
	require.NoError(t, err)
	created, cerr := repo.CreateIfAbsent(ctx, i)
	require.NoError(t, cerr)
	require.Equal(t, i.ID(), created.ID(), "利用者は、既に問い合わせを持っています")
	return created
}

// takeInquiryRow は、問い合わせの行を、日時を UTC にそろえて返します。
func takeInquiryRow(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) model.Inquiry {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	row, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.test_take_row")).Where(q.Inquiry.ID.Eq(id)).Take()
	require.NoError(t, err)
	row.CreatedAt, row.UpdatedAt = row.CreatedAt.UTC(), row.UpdatedAt.UTC()
	return *row
}

// setPastTimes は、書き込みを見分けられるように、問い合わせの作成日時と更新日時を過去の別々の時刻へ動かします。
func setPastTimes(ctx context.Context, t *testing.T, db driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, db))
	_, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.test_set_past_times")).
		Where(q.Inquiry.ID.Eq(id)).
		UpdateSimple(
			q.Inquiry.CreatedAt.Value(time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)),
			q.Inquiry.UpdatedAt.Value(time.Date(2021, time.February, 3, 4, 5, 6, 0, time.UTC)),
		)
	require.NoError(t, err)
}

// updateUpdatedAt は、更新日時だけを差し替えて永続化します。
// 更新日時を進める入口はドメインでは AppendMessage だけなので、時刻を直接指定したい検証では
// 再構築した集約を Update へ渡します。
func updateUpdatedAt(
	ctx context.Context,
	t *testing.T,
	repo *repository,
	i *domaininquiry.Inquiry,
	now time.Time,
) {
	t.Helper()
	updated, err := domaininquiry.Reconstruct(i.ID(), domaininquiry.Attributes{UserID: i.UserID(), UpdatedAt: now})
	require.NoError(t, err)
	require.NoError(t, repo.Update(ctx, updated))
}

// setReadOnly は、tx を読み取り専用にします。以後、行をロックする SQL は失敗します。
func setReadOnly(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver) {
	t.Helper()
	require.NoError(t, testkit.SetLocal(ctx, testDB, testkit.LocalSetting{Name: "transaction_read_only", Value: "on"}))
}

func canceledContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func expiredContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	t.Cleanup(cancel)
	return ctx
}

// createTiedInquiries は、問い合わせをこの 5 件だけにし、その ID を一覧の並びで返します。
// 中の 3 件は更新日時が同じです。
func createTiedInquiries(ctx context.Context, t *testing.T, repo *repository, testDB driver.DatabaseDriver) []uuid.UUID {
	t.Helper()
	clearInquiries(ctx, t, testDB)
	tiedAt := time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]uuid.UUID, 0, 5)
	for _, at := range []time.Time{tiedAt.Add(time.Microsecond), tiedAt, tiedAt, tiedAt, tiedAt.Add(-time.Microsecond)} {
		i := createInquiry(ctx, t, repo, testDB, 0)
		updateUpdatedAt(ctx, t, repo, i, at)
		ids = append(ids, i.ID())
	}
	slices.SortFunc(ids[1:4], func(a, b uuid.UUID) int { return strings.Compare(b.String(), a.String()) })
	return ids
}

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &repository{tracer: tf.Infra(), db: testDB}

	assert.Equal(t, expected, New(testDB, tf))
}

func Test_repository_CreateIfAbsent(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせを登録し利用者から引ける", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 0)

				got, err := repo.FindActiveByUserID(ctx, i.UserID())
				require.NoError(t, err)
				assert.Equal(t, i.ID(), got.ID())
				assert.Equal(t, i.UserID(), got.UserID())
			})
		})

		t.Run("IDと利用者を書き、作成日時と更新日時はDBの既定値が入り、登録した行をそのまま返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				id, userID := mustNewUUID(t), takeSeedUser(ctx, t, testDB, 1)
				candidate, err := domaininquiry.New(id, domaininquiry.Attributes{UserID: userID})
				require.NoError(t, err)

				created, err := repo.CreateIfAbsent(ctx, candidate)

				require.NoError(t, err)
				now, err := testkit.TransactionTime(ctx, testDB)
				require.NoError(t, err)
				assert.Equal(t, model.Inquiry{ID: id, UserID: userID, CreatedAt: now.UTC(), UpdatedAt: now.UTC()},
					takeInquiryRow(ctx, t, testDB, id))
				// NULL を許す列が増えても構造体の比較は通るので、列の一覧も固定する。
				columns, err := testkit.ColumnNames(ctx, testDB, model.TableNameInquiry)
				require.NoError(t, err)
				assert.ElementsMatch(t, []string{"id", "user_id", "created_at", "updated_at"}, columns)
				assert.Equal(t, id, created.ID())
				assert.Equal(t, userID, created.UserID())
				assert.True(t, now.Equal(created.CreatedAt()))
				assert.True(t, now.Equal(created.UpdatedAt()))
			})
		})

		t.Run("競合しても同じトランザクションを続けられる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first := createInquiry(ctx, t, repo, testDB, 3)
				candidate, err := domaininquiry.New(
					mustNewUUID(t), domaininquiry.Attributes{UserID: first.UserID()},
				)
				require.NoError(t, err)

				_, cerr := repo.CreateIfAbsent(ctx, candidate)
				require.NoError(t, cerr)

				got, ferr := repo.FindActiveByUserID(ctx, first.UserID())
				require.NoError(t, ferr)
				assert.Equal(t, first.ID(), got.ID())
			})
		})

		t.Run("同じ利用者の問い合わせが既にあれば、行を変えずに既存のものを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first := createInquiry(ctx, t, repo, testDB, 2)
				candidate, err := domaininquiry.New(
					mustNewUUID(t), domaininquiry.Attributes{UserID: first.UserID()},
				)
				require.NoError(t, err)

				setPastTimes(ctx, t, testDB, first.ID())
				want, ferr := repo.FindByID(ctx, first.ID())
				require.NoError(t, ferr)
				before := takeInquiryRow(ctx, t, testDB, first.ID())

				got, cerr := repo.CreateIfAbsent(ctx, candidate)

				require.NoError(t, cerr)
				assert.Equal(t, before, takeInquiryRow(ctx, t, testDB, first.ID()))
				q := query.Use(driver.Gorm(ctx, testDB))
				rows, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.test_find_by_user")).
					Where(q.Inquiry.UserID.Eq(first.UserID())).Find()
				require.NoError(t, err)
				assert.Len(t, rows, 1)
				assert.Equal(t, first.ID(), got.ID())
				assert.Equal(t, want, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の利用者の問い合わせのIDと重なるとErrConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				existing := createInquiry(ctx, t, repo, testDB, 3)
				candidate, err := domaininquiry.New(existing.ID(), domaininquiry.Attributes{UserID: takeSeedUser(ctx, t, testDB, 3)})
				require.NoError(t, err)

				_, cerr := repo.CreateIfAbsent(ctx, candidate)

				require.ErrorIs(t, cerr, apperror.ErrConflict)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, cerr, &pgErr)
				assert.Equal(t, "inquiries_id_primary", pgErr.ConstraintName)
			})
		})

		t.Run("存在しない利用者はErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				candidate, err := domaininquiry.New(mustNewUUID(t), domaininquiry.Attributes{UserID: mustNewUUID(t)})
				require.NoError(t, err)

				_, cerr := repo.CreateIfAbsent(ctx, candidate)
				require.ErrorIs(t, cerr, apperror.ErrInvalidArgument)
			})
		})
	})
}

func Test_repository_FindByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDから問い合わせを再構築して返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first, second := createInquiry(ctx, t, repo, testDB, 3), createInquiry(ctx, t, repo, testDB, 4)
				setReadOnly(ctx, t, testDB)

				got, err := repo.FindByID(ctx, first.ID())
				require.NoError(t, err)
				assert.Equal(t, first, got)
				got, err = repo.FindByID(ctx, second.ID())
				require.NoError(t, err)
				assert.Equal(t, second, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないIDはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				createInquiry(ctx, t, repo, testDB, 0)

				_, err := repo.FindByID(ctx, mustNewUUID(t))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("取り消し済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.FindByID(canceledContext(t), mustNewUUID(t))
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

		t.Run("IDから問い合わせをロックし再構築して返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 5)
				updateUpdatedAt(ctx, t, repo, i, i.CreatedAt().Add(time.Hour))
				want, err := repo.FindByID(ctx, i.ID())
				require.NoError(t, err)

				got, err := repo.LockByID(ctx, i.ID())

				require.NoError(t, err)
				assert.Equal(t, want, got)
				assert.True(t, i.CreatedAt().Equal(got.CreatedAt()))
				assert.True(t, i.CreatedAt().Add(time.Hour).Equal(got.UpdatedAt()))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("存在しないIDはNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				createInquiry(ctx, t, repo, testDB, 0)

				_, err := repo.LockByID(ctx, mustNewUUID(t))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("取り消し済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.LockByID(canceledContext(t), mustNewUUID(t))
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_FindActiveByUserID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの利用者の問い合わせがあっても、その利用者の問い合わせだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first, second := createInquiry(ctx, t, repo, testDB, 4), createInquiry(ctx, t, repo, testDB, 5)
				setReadOnly(ctx, t, testDB)

				for _, want := range []*domaininquiry.Inquiry{first, second} {
					got, err := repo.FindActiveByUserID(ctx, want.UserID())
					require.NoError(t, err)
					assert.Equal(t, want, got)
				}
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせを持たない利用者はNotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				createInquiry(ctx, t, repo, testDB, 0)

				_, err := repo.FindActiveByUserID(ctx, mustNewUUID(t))
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})

		t.Run("取り消し済みのコンテキストではErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.FindActiveByUserID(canceledContext(t), mustNewUUID(t))
			require.ErrorIs(t, err, apperror.ErrCanceled)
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

		t.Run("更新日時だけを指定した時刻へ進める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				i := createInquiry(ctx, t, repo, testDB, 5)
				setPastTimes(ctx, t, testDB, i.ID())

				// 利用者は書かない列なので、行と違う利用者を渡して確かめる。
				updated, err := domaininquiry.Reconstruct(i.ID(), domaininquiry.Attributes{
					UserID:    takeSeedUser(ctx, t, testDB, 5),
					UpdatedAt: time.Date(2022, time.March, 4, 5, 6, 7, 123456000, time.UTC),
				})
				require.NoError(t, err)

				require.NoError(t, repo.Update(ctx, updated))

				assert.Equal(t, model.Inquiry{
					ID:        i.ID(),
					UserID:    i.UserID(),
					CreatedAt: time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC),
					UpdatedAt: time.Date(2022, time.March, 4, 5, 6, 7, 123456000, time.UTC),
				}, takeInquiryRow(ctx, t, testDB, i.ID()))
			})
		})

		t.Run("ほかの問い合わせの行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				target, other := createInquiry(ctx, t, repo, testDB, 0), createInquiry(ctx, t, repo, testDB, 1)
				before := takeInquiryRow(ctx, t, testDB, other.ID())

				updateUpdatedAt(ctx, t, repo, target, target.UpdatedAt().Add(time.Hour))

				assert.Equal(t, before, takeInquiryRow(ctx, t, testDB, other.ID()))
			})
		})

		t.Run("存在しないIDでもエラーにしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				absent, rerr := domaininquiry.Reconstruct(mustNewUUID(t), domaininquiry.Attributes{
					UserID: takeSeedUser(ctx, t, testDB, 0), UpdatedAt: time.Now().UTC(),
				})
				require.NoError(t, rerr)
				require.NoError(t, repo.Update(ctx, absent))

				_, err := repo.FindByID(ctx, absent.ID())
				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消し済みならErrCanceled、期限切れならErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()
			i, err := domaininquiry.New(mustNewUUID(t), domaininquiry.Attributes{UserID: mustNewUUID(t)})
			require.NoError(t, err)

			require.ErrorIs(t, repo.Update(canceledContext(t), i), apperror.ErrCanceled)
			require.ErrorIs(t, repo.Update(expiredContext(t), i), apperror.ErrUnavailable)
		})
	})
}

func Test_repository_ListForOperator(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("更新日時の新しい順に、上限件数までの先頭ページを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := createTiedInquiries(ctx, t, repo, testDB)
				setReadOnly(ctx, t, testDB)

				got, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: 3})
				require.NoError(t, err)
				assert.Equal(t, want[:3], inquiryIDs(got))
			})
		})

		t.Run("cursorを渡すとその位置より後ろだけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := createTiedInquiries(ctx, t, repo, testDB)
				at, err := repo.FindByID(ctx, want[1])
				require.NoError(t, err)

				got, err := repo.ListForOperator(ctx, domaininquiry.ListParams{
					Cursor: &domaininquiry.Cursor{UpdatedAt: at.UpdatedAt(), ID: at.ID()}, Limit: 100,
				})
				require.NoError(t, err)
				assert.Equal(t, want[2:], inquiryIDs(got))
			})
		})

		t.Run("更新日時が同じ問い合わせも、IDの降順で漏れも重なりもなくページをたどれる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := createTiedInquiries(ctx, t, repo, testDB)

				got := make([]uuid.UUID, 0, len(want))
				var cursor *domaininquiry.Cursor
				for len(got) < len(want) {
					page, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Cursor: cursor, Limit: 1})
					require.NoError(t, err)
					require.Len(t, page, 1)
					got = append(got, page[0].ID())
					cursor = &domaininquiry.Cursor{UpdatedAt: page[0].UpdatedAt(), ID: page[0].ID()}
				}

				assert.Equal(t, want, got)
			})
		})

		t.Run("上限件数が0なら何も返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				createInquiry(ctx, t, repo, testDB, 0)

				got, err := repo.ListForOperator(ctx, domaininquiry.ListParams{})
				require.NoError(t, err)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("int32へ収まらない上限件数はエラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: math.MaxInt32 + 1})
				require.ErrorIs(t, err, safecast.ErrOverflow)
			})
		})

		t.Run("負の上限件数はErrInternalを返し、同じトランザクションを続けられる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: -1})
				require.ErrorIs(t, err, apperror.ErrInternal)

				_, err = repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: 1})
				require.NoError(t, err)
			})
		})

		t.Run("更新日時が作成日時より前の行があれば、読めた行も返さずErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				clearInquiries(ctx, t, testDB)
				createInquiry(ctx, t, repo, testDB, 0)
				broken := createInquiry(ctx, t, repo, testDB, 1)
				updateUpdatedAt(ctx, t, repo, broken, broken.CreatedAt().Add(-time.Hour))

				got, err := repo.ListForOperator(ctx, domaininquiry.ListParams{Limit: 100})
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Nil(t, got)
			})
		})

		t.Run("取り消し済みならErrCanceled、期限切れならErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			_, err := repo.ListForOperator(canceledContext(t), domaininquiry.ListParams{Limit: 1})
			require.ErrorIs(t, err, apperror.ErrCanceled)
			_, err = repo.ListForOperator(expiredContext(t), domaininquiry.ListParams{Limit: 1})
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

func Test_rowToInquiry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の各列を集約へ写す", func(t *testing.T) {
			t.Parallel()
			id, userID := mustNewUUID(t), mustNewUUID(t)
			createdAt := time.Date(2026, time.September, 1, 10, 0, 0, 0, time.UTC)
			updatedAt := createdAt.Add(time.Hour)

			got, err := rowToInquiry(&model.Inquiry{
				ID: id, UserID: userID, CreatedAt: createdAt, UpdatedAt: updatedAt,
			})

			require.NoError(t, err)
			assert.Equal(t, id, got.ID())
			assert.Equal(t, userID, got.UserID())
			assert.Equal(t, createdAt, got.CreatedAt())
			assert.Equal(t, updatedAt, got.UpdatedAt())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// 表には更新日時と作成日時の前後関係を強制する制約が無いため、この分岐は
		// 破損した行から現実に到達する（構造的に到達不能な防御ではない）。
		t.Run("更新日時が作成日時より前の行はErrInternalへ正規化し元の分類は露出しない", func(t *testing.T) {
			t.Parallel()
			createdAt := time.Date(2026, time.September, 1, 10, 0, 0, 0, time.UTC)

			_, err := rowToInquiry(&model.Inquiry{
				ID:        mustNewUUID(t),
				UserID:    mustNewUUID(t),
				CreatedAt: createdAt,
				UpdatedAt: createdAt.Add(-time.Nanosecond),
			})

			require.ErrorIs(t, err, apperror.ErrInternal)
			require.NotErrorIs(t, err, domaininquiry.ErrInvalidTime)
		})

		t.Run("利用者が未設定の行はErrInternalへ正規化し元の分類は露出しない", func(t *testing.T) {
			t.Parallel()

			_, err := rowToInquiry(&model.Inquiry{ID: mustNewUUID(t)})

			require.ErrorIs(t, err, apperror.ErrInternal)
			require.NotErrorIs(t, err, domaininquiry.ErrInvalidUserID)
		})
	})
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0とint32の最大値は通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(t.Context(), 0))
			require.NoError(t, checkLimit(t.Context(), math.MaxInt32))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("int32へ収まらない値はエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(t.Context(), math.MaxInt32+1), safecast.ErrOverflow)
		})

		t.Run("負数はErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(t.Context(), -1), apperror.ErrInternal)
		})

		t.Run("負数でも、取り消し済みならErrCanceled、期限切れならErrUnavailableを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(canceledContext(t), -1), apperror.ErrCanceled)
			require.ErrorIs(t, checkLimit(expiredContext(t), -1), apperror.ErrUnavailable)
		})
	})
}

func Test_afterCursor(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	repo := &repository{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	txm := testkit.NewTestTransactionRunner(t)
	matched := func(ctx context.Context, t *testing.T, ids []uuid.UUID, cursor *domaininquiry.Cursor) []uuid.UUID {
		t.Helper()
		q := query.Use(driver.Gorm(ctx, testDB))
		rows, err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.test_after_cursor")).
			Where(q.Inquiry.ID.In(ids...)).
			Where(afterCursor(q, cursor)...).
			Find()
		require.NoError(t, err)
		got := make([]uuid.UUID, 0, len(rows))
		for _, row := range rows {
			got = append(got, row.ID)
		}
		return got
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cursorが無ければ絞り込まない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ids := createTiedInquiries(ctx, t, repo, testDB)

				assert.ElementsMatch(t, ids, matched(ctx, t, ids, nil))
			})
		})

		t.Run("更新日時が同じ行はIDが小さいものだけを残し、より新しい行とcursorの行は残さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ids := createTiedInquiries(ctx, t, repo, testDB)
				at, err := repo.FindByID(ctx, ids[2])
				require.NoError(t, err)

				got := matched(ctx, t, ids, &domaininquiry.Cursor{UpdatedAt: at.UpdatedAt(), ID: at.ID()})

				assert.ElementsMatch(t, ids[3:], got)
			})
		})
	})
}
