package main

import (
	"bytes"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
)

func Test_run(t *testing.T) {
	t.Parallel()

	errFailed := xerrors.New("password=leaked")
	loaded := func() (*config.Config, error) { return config.MockConfigForTest(t), nil }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定の DB から DAO の場所へ生成し、0 を返す", func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			var name, out string

			code := run(&stderr, loaded, func(dbCfg *config.DatabaseConfig, outDir string) error {
				name, out = dbCfg.DBName(), outDir
				return nil
			})

			assert.Equal(t, 0, code)
			assert.Equal(t, config.NewDatabaseConfig(config.MockConfigForTest(t)).DBName(), name)
			assert.Equal(t, "internal/infrastructure/rdb/dao/gen", out)
			assert.Empty(t, stderr.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定を読めなければ、原因を出さずに 1 を返し、生成しない", func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			called := false

			code := run(&stderr, func() (*config.Config, error) { return nil, errFailed },
				func(*config.DatabaseConfig, string) error { called = true; return nil })

			assert.Equal(t, 1, code)
			assert.False(t, called)
			assert.Equal(t, errConfig.Error()+"\n", stderr.String())
		})

		t.Run("生成に失敗したら、理由を書いて 1 を返す", func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			errGenerate := xerrors.New("generate failed")

			code := run(&stderr, loaded, func(*config.DatabaseConfig, string) error { return errGenerate })

			assert.Equal(t, 1, code)
			assert.Equal(t, "generate failed\n", stderr.String())
		})
	})
}
