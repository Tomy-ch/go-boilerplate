// Package daogen は、migration を流した DB の表から、GORM Gen の model と DAO を生成します。
package daogen

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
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

// 生成を始める前の確認が返すエラーです。
var (
	// ErrOpen の原因には接続文字列が入り得るため、含めません。
	ErrOpen         = xerrors.New("failed to open database")
	ErrMissingTable = xerrors.New("a system table is missing; apply the migrations first")
	ErrUnknownType  = xerrors.New("a column has a type the generator does not map")
)

// Run は、dbCfg の DB の表を読み、outDir の下の system と app の生成物を作り直します。
// 表と列の型の確認が済むまで、outDir には触れません。表が無くなった生成物は残しません。
func Run(dbCfg *config.DatabaseConfig, outDir string) error {
	db, err := open(dbCfg)
	if err != nil {
		return err
	}
	defer closeDB(db)
	return generate(db, outDir)
}

func open(dbCfg *config.DatabaseConfig) (*gorm.DB, error) {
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
	system, app, err := split(tables)
	if err != nil {
		return err
	}
	if err := checkTypes(db, tables); err != nil {
		return err
	}
	for _, group := range []struct {
		dir    string
		tables []string
	}{{systemDir, system}, {appDir, app}} {
		dir := filepath.Join(outDir, group.dir)
		if err := removeGenerated(dir); err != nil {
			return err
		}
		if len(group.tables) == 0 {
			continue
		}
		if err := Write(db, dir, group.tables); err != nil {
			return err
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

// split は、表を、基盤が使うものとそれ以外に分けます。
// 出力を分けるのは、それ以外の表をすべて消しても、基盤の DAO がそのままビルドできるようにするためです。
func split(tables []string) (system, app []string, err error) {
	want := []string{"idempotency_keys", "outbox", "realtime_stream_sequences"}
	for _, table := range tables {
		if slices.Contains(want, table) {
			system = append(system, table)
		} else {
			app = append(app, table)
		}
	}
	if len(system) != len(want) {
		return nil, nil, ErrMissingTable
	}
	return system, app, nil
}

// checkTypes は、Go の型を確かめていない型の列があれば失敗します。確かめずに生成すると、文字列などになって値が落ちます。
func checkTypes(db *gorm.DB, tables []string) error {
	var unknown []string
	if err := db.Raw(`SELECT table_name || '.' || column_name || ' ' || udt_name FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name IN ? AND udt_name NOT IN ? ORDER BY 1`,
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

func removeGenerated(dir string) error {
	for _, pkg := range []string{modelPackage, queryPackage} {
		paths, err := filepath.Glob(filepath.Join(dir, pkg, "*.gen.go"))
		if err != nil {
			return xerrors.Wrap(err, "failed to list generated files")
		}
		for _, path := range paths {
			if err := os.Remove(path); err != nil {
				return xerrors.Wrap(err, "failed to remove a generated file")
			}
		}
	}
	return nil
}
