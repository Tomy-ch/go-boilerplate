package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/config"
)

func Test_serveRun(t *testing.T) {
	t.Run("異常系", func(t *testing.T) {
		t.Run("設定が壊れていると、DI を組み立てる前に読み込みのエラーを返す", func(t *testing.T) {
			breakConfig(t)
			require.ErrorIs(t, serveRun(nil, nil), config.ErrFailedToParseConfig)
		})
	})
}
