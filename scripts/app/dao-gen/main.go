// Dao-gen は、migration を流した DB から、アプリが使う GORM Gen の model と DAO を逆生成します。
package main

import (
	"fmt"
	"io"
	"os"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/daogen"
	"go-boilerplate/pkg/xerrors"
)

const outDir = "internal/infrastructure/rdb/dao/gen"

// 原因には設定の値が入り得るため、含めません。
var errConfig = xerrors.New("failed to load database config")

func main() {
	os.Exit(run(os.Stderr, config.SetUpConfig, daogen.Run))
}

func run(
	stderr io.Writer, load func() (*config.Config, error), generate func(*config.DatabaseConfig, string) error,
) int {
	cfg, err := load()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, errConfig)
		return 1
	}
	if err := generate(config.NewDatabaseConfig(cfg), outDir); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
