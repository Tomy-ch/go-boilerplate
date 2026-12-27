package txpoc

import (
	"context"
	"database/sql"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type gormTestKey struct{}

type failingPlugin struct{ err error }

func (failingPlugin) Name() string { return "failing" }

func (p failingPlugin) Initialize(*gorm.DB) error { return p.err }

func TestGormConfig(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GORM に tx と savepoint を開かせず、エラーの変換と文のキャッシュもさせない", func(t *testing.T) {
			t.Parallel()
			cfg := GormConfig()
			assert.True(t, cfg.SkipDefaultTransaction)
			assert.True(t, cfg.DisableNestedTransaction)
			assert.False(t, cfg.TranslateError)
			assert.False(t, cfg.PrepareStmt)
		})

		t.Run("呼び出しごとに別の値を返す", func(t *testing.T) {
			t.Parallel()
			first, second := GormConfig(), GormConfig()
			assert.NotSame(t, first, second)
		})
	})
}

func TestOpenGorm(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した接続だけを使う", func(t *testing.T) {
			t.Parallel()
			tx := &sql.Tx{}
			db, err := OpenGorm(tx, GormConfig())
			require.NoError(t, err)
			assert.Same(t, tx, db.ConnPool)
			assert.Same(t, tx, db.Statement.ConnPool)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期化に失敗したら原因を含むエラーを返す", func(t *testing.T) {
			t.Parallel()
			errPlugin := xerrors.New("plugin")
			cfg := GormConfig()
			cfg.Plugins = map[string]gorm.Plugin{"failing": failingPlugin{err: errPlugin}}
			db, err := OpenGorm(&sql.Tx{}, cfg)
			require.ErrorIs(t, err, errPlugin)
			assert.Nil(t, db)
		})
	})
}

func TestGormFromContext(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Manager が載せた gorm.DB を、渡した ctx 付きで取り出す", func(t *testing.T) {
			t.Parallel()
			tx := &sql.Tx{}
			opened, err := OpenGorm(tx, GormConfig())
			require.NoError(t, err)
			ctx := context.WithValue(context.WithValue(context.Background(), gormKey{}, opened), gormTestKey{}, "v")

			got, ok := GormFromContext(ctx)

			require.True(t, ok)
			assert.Same(t, tx, got.Statement.ConnPool)
			assert.Equal(t, "v", got.Statement.Context.Value(gormTestKey{}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gorm.DB が無ければ false", func(t *testing.T) {
			t.Parallel()
			got, ok := GormFromContext(context.Background())
			assert.False(t, ok)
			assert.Nil(t, got)
		})
	})
}
