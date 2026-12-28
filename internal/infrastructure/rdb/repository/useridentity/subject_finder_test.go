package useridentity

import (
	"context"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewSubjectFinder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("subjectFinder のインスタンスが生成される", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)
			tf := observability.NewNoopTracerFactory(t)
			expected := &subjectFinder{
				db:     testDB,
				tracer: tf.Infra(),
			}
			assert.Equal(t, expected, NewSubjectFinder(testDB, tf))
		})
	})
}

func Test_subjectFinder_FindSubjectsByUserID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)

	finder := &subjectFinder{tracer: lt, db: testDB}
	reg := &registrar{tracer: lt, db: testDB}

	parse := func(t *testing.T, id string) uuid.UUID {
		t.Helper()
		parsed, err := uuid.Parse(id)
		require.NoError(t, err)
		return parsed
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての issuer の subject を重複なしで返し、他の利用者の分は返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				john := parse(t, johnUserID)
				require.NoError(t, reg.Register(ctx, john, "https://finder-test.example.com/a", "user-finder-shared"))
				require.NoError(t, reg.Register(ctx, john, "https://finder-test.example.com/b", "user-finder-shared"))

				got, err := finder.FindSubjectsByUserID(ctx, john)

				require.NoError(t, err)
				assert.Equal(t, []string{johnUserID, "user-finder-shared", "user-john-doe"}, got)
			})
		})

		t.Run("大文字と小文字だけが違う subject は、別のものとして両方返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				john := parse(t, johnUserID)
				require.NoError(t, reg.Register(ctx, john, "https://finder-test.example.com/upper", "User-Finder-Case"))
				require.NoError(t, reg.Register(ctx, john, "https://finder-test.example.com/lower", "user-finder-case"))

				got, err := finder.FindSubjectsByUserID(ctx, john)

				require.NoError(t, err)
				assert.Subset(t, got, []string{"User-Finder-Case", "user-finder-case"})
			})
		})

		t.Run("退会した後も subject を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := driver.New(ctx, testDB).Exec(ctx, `UPDATE users SET deleted_at = now() WHERE id = $1`, johnUserID)
				require.NoError(t, err)

				got, err := finder.FindSubjectsByUserID(ctx, parse(t, johnUserID))

				require.NoError(t, err)
				assert.Contains(t, got, "user-john-doe")
			})
		})

		t.Run("結び付きが無い利用者には空を返す", func(t *testing.T) {
			t.Parallel()

			unknown, err := uuid.New()
			require.NoError(t, err)

			got, err := finder.FindSubjectsByUserID(context.Background(), unknown)

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストでは ErrCanceled へ正規化される", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := finder.FindSubjectsByUserID(ctx, parse(t, johnUserID))
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}
