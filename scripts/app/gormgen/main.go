// Gormgen は、PoC が使う表の GORM Gen の model と DAO を DB から逆生成します。
package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/daogen"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	"go-boilerplate/pkg/envutil"
	"go-boilerplate/pkg/xerrors"
)

const (
	outDir   = "internal/infrastructure/rdb/gormpoc/gen"
	pgOutDir = "pg"
	pgSchema = "internal/infrastructure/rdb/txpoc/testdata/pg/schema.sql"
	pgDDLEnv = "GORMPOC_PG_DDL"
	pgOutEnv = "GORMPOC_PG_OUT"
)

// 原因には設定の値が入り得るため、含めません。
var errConfig = xerrors.New("failed to load database config")

type (
	generator   func(name string, dbCfg *config.DatabaseConfig, outDir string) error
	pgGenerator func(random io.Reader, name string, dbCfg *config.DatabaseConfig, outDir, ddl string) error
)

func main() {
	os.Exit(run(os.Getenv, os.Stderr, selectGenerator(os.Getenv, daogen.Run, daogen.RunPG, os.ReadFile)))
}

func run(getenv func(string) string, stderr io.Writer, generate generator) int {
	if err := generateFromEnv(getenv, generate); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// selectGenerator は、pgOutEnv があれば、pgDDLEnv のファイルの表だけをそこへ生成し、commit する場所には触れません。
func selectGenerator(
	getenv func(string) string, core generator, pg pgGenerator, readFile func(string) ([]byte, error),
) generator {
	out := getenv(pgOutEnv)
	if out == "" {
		return withPG(core, pg, readFile)
	}
	return func(name string, dbCfg *config.DatabaseConfig, _ string) error {
		ddl, err := readFile(getenv(pgDDLEnv))
		if err != nil {
			return xerrors.Wrap(err, "failed to read ddl")
		}
		return pg(rand.Reader, name, dbCfg, out, string(ddl))
	}
}

// withPG は、core の後に、PostgreSQL 固有機能の PoC の表を outDir の下の pg へ生成します。
func withPG(core generator, pg pgGenerator, readFile func(string) ([]byte, error)) generator {
	return func(name string, dbCfg *config.DatabaseConfig, outDir string) error {
		ddl, err := readFile(pgSchema)
		if err != nil {
			return xerrors.Wrap(err, "failed to read ddl")
		}
		if err := core(name, dbCfg, outDir); err != nil {
			return err
		}
		return pg(rand.Reader, name, dbCfg, filepath.Join(outDir, pgOutDir), string(ddl))
	}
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
