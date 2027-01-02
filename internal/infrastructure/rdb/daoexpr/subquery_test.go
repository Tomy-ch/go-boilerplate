package daoexpr

import (
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr/internal/sample"
	"go-boilerplate/internal/infrastructure/rdb/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_subquery_Build(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の番号を続きにする", func(t *testing.T) {
			t.Parallel()

			sql, vars, err := sample.Text(
				sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: sample.Read(t.Context(), testDB, sample.Named("b"))}),
			)
			require.NoError(t, err)
			assert.Regexp(t, `= \$1 .+ = \$2$`, sql)
			assert.Equal(t, []any{"a", "b"}, vars)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した問い合わせが、既に文になっていればエラーになる", func(t *testing.T) {
			t.Parallel()

			_, _, err := sample.Text(
				sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: sample.Built(sample.Read(t.Context(), testDB, sample.Named("a")))}),
			)
			require.ErrorIs(t, err, errSubquery)
		})

		t.Run("渡した問い合わせを文にするときのエラーを伝える", func(t *testing.T) {
			t.Parallel()

			rows := sample.Read(t.Context(), testDB, sample.FailsOnBuild())
			_, _, err := sample.Text(sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: rows}))
			require.ErrorIs(t, err, sample.ErrClause)
		})

		t.Run("エラーになった文は、DBに送らない", func(t *testing.T) {
			t.Parallel()

			var queries []testkit.ObservedQuery
			observed := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) })
			rows := sample.Read(t.Context(), observed, sample.FailsOnBuild())
			_, err := sample.IDs(sample.Read(t.Context(), observed, sample.Named("a"), union{rows: rows}))
			require.ErrorIs(t, err, sample.ErrClause)
			assert.Empty(t, queries)
		})

		t.Run("渡した問い合わせが前から持つエラーを伝える", func(t *testing.T) {
			t.Parallel()

			rows := sample.Read(t.Context(), testDB, sample.Named("a"), sample.FailsOnAdd())
			_, _, err := sample.Text(sample.Read(t.Context(), testDB, sample.Named("a"), union{rows: rows}))
			require.ErrorIs(t, err, sample.ErrClause)
		})
	})
}
