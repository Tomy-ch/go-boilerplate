// Package generator は、migration を流した DB の表から、GORM Gen の model と DAO を生成します。
package generator

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	systemDir = "system"
	appDir    = "app"

	queryPackage = "query"
	modelPackage = "model"
)

// DB と表が、生成できる状態でないときのエラーです。
var (
	// ErrOpen の原因には接続文字列が入り得るため、含めません。
	ErrOpen         = xerrors.New("failed to open database")
	ErrMissingTable = xerrors.New("a system table is missing; apply the migrations first")
	ErrUnknownType  = xerrors.New("a column has a type the generator does not map")
	ErrNameConflict = xerrors.New("tables would be generated under the same name")
)

// Run は、dbCfg の DB の既定のスキーマの表を読み、空の outDir の下の system と app に、model と DAO を書きます。
// 失敗すると、書きかけのファイルが残ることがあります。
func Run(dbCfg config.DatabaseConfig, outDir string) error {
	db, err := open(dbCfg)
	if err != nil {
		return err
	}
	defer closeDB(db)
	return generate(db, outDir)
}

func open(dbCfg config.DatabaseConfig) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.Open(driver.DSN(dbCfg).String()),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, ErrOpen
	}
	return db, nil
}

func closeDB(db *gorm.DB) {
	if sqlDB, err := db.DB(); err == nil {
		_ = sqlDB.Close()
	}
}

func generate(db *gorm.DB, outDir string) error {
	tables, err := readTables(db)
	if err != nil {
		return err
	}
	byName, err := split(tables)
	if err != nil {
		return err
	}
	if err := checkTypes(db, tables); err != nil {
		return err
	}
	for name, tables := range byName {
		if len(tables) == 0 {
			continue
		}
		dir := filepath.Join(outDir, name)
		if err := Write(db, dir, tables); err != nil {
			return err
		}
		if err := checkFiles(dir, len(tables)); err != nil {
			return err
		}
	}
	return nil
}

// checkFiles は、表ごとのファイルがそろっているかを調べます。GORM Gen は、型かファイルの名前が重なる表の片方を、黙って捨てます。
func checkFiles(dir string, tables int) error {
	// query には、全体をまとめるファイルが 1 つ加わる。
	for pkg, want := range map[string]int{modelPackage: tables, queryPackage: tables + 1} {
		files, err := fs.OS{}.Glob(filepath.Join(dir, pkg, "*.gen.go"))
		if err != nil {
			return xerrors.Wrap(err, "failed to list generated files")
		}
		if len(files) != want {
			return xerrors.Wrap(ErrNameConflict, fmt.Sprintf("%s: %d files, want %d", filepath.Join(dir, pkg), len(files), want))
		}
	}
	return nil
}

// readTables は、migration の道具が持つ表を除いた、すべての表の名前を返します。
func readTables(db *gorm.DB) ([]string, error) {
	var tables []string
	if err := db.Raw(`SELECT table_name FROM information_schema.tables
WHERE table_schema = current_schema() AND table_type = 'BASE TABLE' AND table_name <> 'schema_migrations'
ORDER BY 1`).Scan(&tables).Error; err != nil {
		return nil, xerrors.Wrap(err, "failed to read tables")
	}
	return tables, nil
}

// split が基盤の使う表を分けるのは、それ以外の表をすべて消しても、基盤の DAO がそのままビルドできるようにするためです。
func split(tables []string) (map[string][]string, error) {
	want := []string{"idempotency_keys", "outbox", "realtime_stream_sequences"}
	groups := map[string][]string{systemDir: nil, appDir: nil}
	for _, table := range tables {
		dir := appDir
		if slices.Contains(want, table) {
			dir = systemDir
		}
		groups[dir] = append(groups[dir], table)
	}
	if len(groups[systemDir]) != len(want) {
		return nil, ErrMissingTable
	}
	return groups, nil
}

// checkTypes は、Go の型を確かめていない型の列があれば失敗します。確かめずに生成すると、文字列などになって値が落ちます。
func checkTypes(db *gorm.DB, tables []string) error {
	var unknown []string
	if err := db.Raw(`SELECT table_name || '.' || column_name || ' ' || coalesce(domain_name, udt_name) FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name IN ?
	AND (domain_name IS NOT NULL OR udt_schema <> 'pg_catalog' OR udt_name NOT IN ?) ORDER BY 1`,
		tables, []string{
			"bool", "bytea", "int2", "int4", "int8", "jsonb", "numeric", "text", "timestamptz", "uuid", "varchar",
		}).Scan(&unknown).Error; err != nil {
		return xerrors.Wrap(err, "failed to read column types")
	}
	if len(unknown) > 0 {
		return xerrors.Wrap(ErrUnknownType, strings.Join(unknown, ", "))
	}
	return nil
}
