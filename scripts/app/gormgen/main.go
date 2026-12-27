// Gormgen は、コアテーブルの GORM Gen の model と DAO を DB から逆生成します。
package main

import (
	"fmt"
	"io"
	"os"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/daogen"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	"go-boilerplate/pkg/envutil"
	"go-boilerplate/pkg/xerrors"
)

const outDir = "internal/infrastructure/rdb/gormpoc/gen"

// 原因には設定の値が入り得るため、含めません。
var errConfig = xerrors.New("failed to load database config")

type generator func(name string, dbCfg *config.DatabaseConfig, outDir string) error

func main() {
	os.Exit(run(os.Getenv, os.Stderr, daogen.Run))
}

func run(getenv func(string) string, stderr io.Writer, generate generator) int {
	if err := generateFromEnv(getenv, generate); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func generateFromEnv(getenv func(string) string, generate generator) error {
	target := dbguard.Target{DBTest: getenv("GORMPOC_DB_TEST"), DBNameTest: getenv("GORMPOC_DB_NAME_TEST")}
	name, err := target.Resolve()
	if err != nil {
		return err
	}
	dbCfg, err := loadConfig(name)
	if err != nil {
		return err
	}
	return generate(name, dbCfg, outDir)
}

func loadConfig(name string) (*config.DatabaseConfig, error) {
	restore, err := envutil.Override("DB_NAME", name)
	if err != nil {
		return nil, errConfig
	}
	defer restore()
	cfg, err := config.SetUpConfig()
	if err != nil {
		return nil, errConfig
	}
	return config.NewDatabaseConfig(cfg), nil
}
