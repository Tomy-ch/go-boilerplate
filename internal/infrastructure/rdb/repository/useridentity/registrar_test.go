package useridentity

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewRegistrar(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("registrar のインスタンスが生成される", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)
			tf := observability.NewNoopTracerFactory(t)
			expected := &registrar{
				db:     testDB,
				tracer: tf.Infra(),
			}
			actual := NewRegistrar(testDB, tf)
			assert.Equal(t, expected, actual)
		})
	})
}

func Test_registrar_Register(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	// user_identities は (issuer, subject) に加えて (user_id, issuer) にも一意制約を持つ。
	// seed 済みの利用者は既に本番相当の issuer で 1 行持つため、テストごとに issuer を分ける。
	reg := &registrar{
		tracer: lt,
		db:     testDB,
	}
	res := &resolver{
		tracer: lt,
		db:     testDB,
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結び付けた issuer と subject が resolver から解決できるようになる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				issuer := "https://registrar-test.example.com/roundtrip"
				subject := "user-registrar-roundtrip"

				userID, err := uuid.Parse(johnUserID)
				require.NoError(t, err)

				require.NoError(t, reg.Register(ctx, userID, issuer, subject))

				authn, err := authbd.New(subject, issuer, nil, nil)
				require.NoError(t, err)

				resolved, err := res.Resolve(ctx, authn)
				require.NoError(t, err)
				require.True(t, resolved.HasUserID())
				got, err := resolved.UserID()
				require.NoError(t, err)
				assert.Equal(t, johnUserID, got.String())
			})
		})

		t.Run("結び付けの行に専用のIDが付き、作成と更新の日時はDBの既定値になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				userID, err := uuid.Parse(johnUserID)
				require.NoError(t, err)

				require.NoError(t, reg.Register(ctx, userID, "https://registrar-test.example.com/columns", "user-registrar-columns"))

				var (
					id, linkedUserID       uuid.UUID
					issuer, subject        string
					createdNow, updatedNow bool
				)
				require.NoError(t, driver.New(ctx, testDB).QueryRow(ctx,
					"SELECT id, user_id, issuer, subject, created_at = NOW(), updated_at = NOW() FROM user_identities WHERE subject = $1",
					"user-registrar-columns",
				).Scan(&id, &linkedUserID, &issuer, &subject, &createdNow, &updatedNow))
				assert.False(t, id.IsNil())
				assert.NotEqual(t, userID, id)
				assert.Equal(t, userID, linkedUserID)
				assert.Equal(t, "https://registrar-test.example.com/columns", issuer)
				assert.Equal(t, "user-registrar-columns", subject)
				assert.True(t, createdNow)
				assert.True(t, updatedNow)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じissuerとsubjectの組を二度結び付けるとErrConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				issuer := "https://registrar-test.example.com/duplicate"
				subject := "user-registrar-duplicate"

				userID, err := uuid.Parse(johnUserID)
				require.NoError(t, err)

				require.NoError(t, reg.Register(ctx, userID, issuer, subject))
				// 二重登録を止めるのはこの一意制約。登録ユースケースはこの Conflict に乗っている。
				err = reg.Register(ctx, userID, issuer, subject)
				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})

		t.Run("同じ利用者とissuerに別のsubjectを結び付けるとErrConflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				issuer := "https://registrar-test.example.com/second-subject"
				userID, err := uuid.Parse(johnUserID)
				require.NoError(t, err)
				require.NoError(t, reg.Register(ctx, userID, issuer, "user-registrar-subject-1"))

				err = reg.Register(ctx, userID, issuer, "user-registrar-subject-2")

				require.ErrorIs(t, err, apperror.ErrConflict)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, "user_identities_user_id_issuer_unique", pgErr.ConstraintName)
			})
		})

		t.Run("結び付けに失敗したとき、同じトランザクションで先に登録した利用者も呼び出し元が戻せる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				issuer := "https://registrar-test.example.com/rollback"
				subject := "user-registrar-rollback"
				johnID, err := uuid.Parse(johnUserID)
				require.NoError(t, err)
				require.NoError(t, reg.Register(ctx, johnID, issuer, subject))
				newUserID, err := uuid.New()
				require.NoError(t, err)

				_, err = drv.Exec(ctx, "SAVEPOINT before_registration")
				require.NoError(t, err)
				tag, err := drv.Exec(ctx,
					"INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, postal_code) "+
						"SELECT $1, '花子', '登録', 'registrar.rollback@example.com', '000-0000', id, '市区町村', '1-1', '000-0000' "+
						"FROM prefectures LIMIT 1",
					newUserID)
				require.NoError(t, err)
				require.Equal(t, int64(1), tag.RowsAffected())
				err = reg.Register(ctx, newUserID, issuer, subject)
				require.ErrorIs(t, err, apperror.ErrConflict)
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				assert.Equal(t, "user_identities_issuer_subject_unique", pgErr.ConstraintName)
				_, err = drv.Exec(ctx, "ROLLBACK TO SAVEPOINT before_registration")
				require.NoError(t, err)

				var users int64
				require.NoError(t, drv.QueryRow(ctx, "SELECT COUNT(*) FROM users WHERE id = $1", newUserID).Scan(&users))
				assert.Zero(t, users)
			})
		})

		t.Run("在籍しない利用者への結び付けはErrInvalidArgumentを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				unknown, err := uuid.New()
				require.NoError(t, err)

				err = reg.Register(ctx, unknown, "https://registrar-test.example.com/orphan", "user-registrar-orphan")
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})
	})
}
