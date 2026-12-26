package dbguard_test

import (
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTarget_Resolve(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 つの値が一致すればその DB 名を返す", func(t *testing.T) {
			t.Parallel()
			got, err := dbguard.Target{DBTest: "wt1_test", DBNameTest: "wt1_test"}.Resolve()
			require.NoError(t, err)
			assert.Equal(t, "wt1_test", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		cases := map[string]struct {
			target dbguard.Target
			want   error
		}{
			"DB_TEST が空":              {dbguard.Target{DBNameTest: "wt1_test"}, dbguard.ErrTargetUnset},
			"DB_NAME_TEST が空":         {dbguard.Target{DBTest: "wt1_test"}, dbguard.ErrTargetUnset},
			"DB_NAME_TEST が別のスロットの名前": {dbguard.Target{DBTest: "wt1_test", DBNameTest: "wt9_test"}, dbguard.ErrTargetMismatch},
		}
		for name, tc := range cases {
			t.Run(name+"なら止める", func(t *testing.T) {
				t.Parallel()
				got, err := tc.target.Resolve()
				require.ErrorIs(t, err, tc.want)
				assert.Empty(t, got)
			})
		}
	})
}

func TestVerifyConnected(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接続先が照合済みの名前と一致すれば通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, dbguard.VerifyConnected("wt1_test", "wt1_test"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("current_database だけが違えば止める", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, dbguard.VerifyConnected("wt1_test", "local"), dbguard.ErrTargetMismatch)
		})

		t.Run("照合済みの名前が空なら止める", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, dbguard.VerifyConnected("", "wt1_test"), dbguard.ErrTargetUnset)
		})
	})
}

func TestVerifyHost(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("compose の DB を許す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, dbguard.VerifyHost("database"))
		})

		t.Run("CI のサービスコンテナを許す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, dbguard.VerifyHost("localhost"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("それ以外のホストは拒む", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, dbguard.VerifyHost("db.example.test"), dbguard.ErrTargetHost)
		})
	})
}
