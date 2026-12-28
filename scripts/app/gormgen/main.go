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
	outDir        = "internal/infrastructure/rdb/gormpoc/gen"
	pgOutDir      = "pg"
	pgSchema      = "internal/infrastructure/rdb/txpoc/testdata/pg/schema.sql"
	pgDropColumn  = "internal/infrastructure/rdb/txpoc/testdata/pg/drop_column.sql"
	droppedOutEnv = "GORMPOC_PG_DROPPED_OUT"
	readDDLFailed = "failed to read ddl"
)

// 原因には設定の値が入り得るため、含めません。
var errConfig = xerrors.New("failed to load database config")

var errDroppedOut = xerrors.New("the output for the dropped column must be an empty directory outside the committed DAO")

type (
	generator   func(name string, dbCfg config.DatabaseConfig, outDir string) error
	pgGenerator func(random io.Reader, name string, dbCfg config.DatabaseConfig, outDir, ddl string) error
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

// selectGenerator は、droppedOutEnv があれば、列を 1 つ落とした表の DAO だけをそこへ生成し、commit する場所には触れません。
// 流す DDL を外から選ばせないのは、スキーマの名前を付けた文が、一時のスキーマの外も書き換えられるためです。
func selectGenerator(
	getenv func(string) string, core generator, pg pgGenerator, readFile func(string) ([]byte, error),
) generator {
	out := getenv(droppedOutEnv)
	if out == "" {
		return withPG(core, pg, readFile)
	}
	return func(name string, dbCfg config.DatabaseConfig, committed string) error {
		if !isSeparate(committed, out) {
			return errDroppedOut
		}
		ddl, err := readFile(pgSchema)
		if err != nil {
			return xerrors.Wrap(err, readDDLFailed)
		}
		drop, err := readFile(pgDropColumn)
		if err != nil {
			return xerrors.Wrap(err, readDDLFailed)
		}
		return pg(rand.Reader, name, dbCfg, out, string(ddl)+string(drop))
	}
}

// isSeparate は、path が、dir の外にある空のディレクトリかを返します。
// 記号リンクや大文字と小文字の違いで名前が変わっても見分けられるよう、path から根まで、同じディレクトリかを比べます。
// 空であることも求めるのは、中にあるリンクを通して dir へ書くのを防ぐためです。
func isSeparate(dir, path string) bool {
	committed, errDir := os.Stat(dir)
	at, errOut := realPath(path)
	entries, errRead := os.ReadDir(at)
	if errDir != nil || errOut != nil || errRead != nil || len(entries) > 0 {
		return false
	}
	for {
		info, err := os.Stat(at)
		if err != nil || os.SameFile(info, committed) {
			return false
		}
		if at == filepath.Dir(at) {
			return true
		}
		at = filepath.Dir(at)
	}
}

func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", xerrors.Wrap(err, "failed to resolve path")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", xerrors.Wrap(err, "failed to resolve path")
	}
	return resolved, nil
}

// withPG は、core の後に、PostgreSQL 固有機能の PoC の表を outDir の下の pg へ生成します。
func withPG(core generator, pg pgGenerator, readFile func(string) ([]byte, error)) generator {
	return func(name string, dbCfg config.DatabaseConfig, outDir string) error {
		ddl, err := readFile(pgSchema)
		if err != nil {
			return xerrors.Wrap(err, readDDLFailed)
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

func loadConfig(name string) (config.DatabaseConfig, error) {
	restore, err := envutil.Override("DB_NAME", name)
	if err != nil {
		return config.DatabaseConfig{}, errConfig
	}
	defer restore()
	cfg, err := config.SetUpConfig()
	if err != nil {
		return config.DatabaseConfig{}, errConfig
	}
	return config.NewDatabaseConfig(cfg), nil
}
