// Package daogen は、migration を流した DB の表から、GORM Gen の model と DAO を生成します。
package daogen

import (
	"fmt"
	"maps"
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

var (
	// ErrOpen の原因には接続文字列が入り得るため、含めません。
	ErrOpen         = xerrors.New("failed to open database")
	ErrMissingTable = xerrors.New("a system table is missing; apply the migrations first")
	ErrUnknownType  = xerrors.New("a column has a type the generator does not map")
	ErrGenerate     = xerrors.New("failed to generate")
	ErrNameConflict = xerrors.New("tables would be generated under the same name")
)

// Run は、dbCfg の DB の既定のスキーマの表を読み、outDir の下の system と app の生成物を作り直します。
// 表が無くなった生成物は残しません。失敗したときは、outDir の生成物を呼ぶ前の内容に戻します。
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
	byName, err := split(tables)
	if err != nil {
		return err
	}
	if err := checkTypes(db, tables); err != nil {
		return err
	}
	groups := map[string][]string{}
	for name, tables := range byName {
		if err := checkNames(db, tables); err != nil {
			return err
		}
		groups[filepath.Join(outDir, name)] = tables
	}
	return replace(groups, func(dir string, tables []string) error { return Write(db, dir, tables) })
}

// replace は、groups のディレクトリごとに、生成物を消してから write を呼びます。
// 途中で失敗したら、すべてのディレクトリの生成物を元に戻します。
func replace(groups map[string][]string, write func(dir string, tables []string) error) error {
	before, err := readGenerated(groups)
	if err != nil {
		return err
	}
	for _, dir := range slices.Sorted(maps.Keys(groups)) {
		if err := rewrite(dir, groups[dir], write); err != nil {
			return xerrors.Join(err, restore(groups, before))
		}
	}
	return nil
}

func rewrite(dir string, tables []string, write func(dir string, tables []string) error) error {
	if err := removeGenerated(dir); err != nil {
		return err
	}
	if len(tables) == 0 {
		return nil
	}
	var err error
	func() {
		// GORM Gen は、ファイルを書けないと panic する。
		defer func() {
			if cause := recover(); cause != nil {
				err = xerrors.Wrap(ErrGenerate, fmt.Sprint(cause))
			}
		}()
		err = write(dir, tables)
	}()
	return err
}

func readGenerated(groups map[string][]string) (map[string][]byte, error) {
	files := map[string][]byte{}
	for dir := range groups {
		paths, err := generatedFiles(dir)
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			content, err := os.ReadFile(path) //nolint:gosec // 出力先で見つけた生成物だけを読む
			if err != nil {
				return nil, xerrors.Wrap(err, "failed to read a generated file")
			}
			files[path] = content
		}
	}
	return files, nil
}

func restore(groups map[string][]string, files map[string][]byte) error {
	for dir := range groups {
		if err := removeGenerated(dir); err != nil {
			return err
		}
	}
	for path, content := range files {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return xerrors.Wrap(err, "failed to restore a generated file")
		}
	}
	return nil
}

// checkNames は、生成する型かファイルの名前が重なる表があれば失敗します。GORM Gen は、重なると片方を黙って捨てます。
func checkNames(db *gorm.DB, tables []string) error {
	// 集約のファイルの名前。
	seen := map[string]string{"Query": "query.gen.go"}
	for _, table := range tables {
		name := db.NamingStrategy.SchemaName(table)
		if other, ok := seen[name]; ok {
			return xerrors.Wrap(ErrNameConflict, other+", "+table)
		}
		seen[name] = table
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
	if err := db.Raw(`SELECT table_name || '.' || column_name || ' ' || udt_name FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name IN ? AND (udt_schema <> 'pg_catalog' OR udt_name NOT IN ?) ORDER BY 1`,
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
	paths, err := generatedFiles(dir)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil {
			return xerrors.Wrap(err, "failed to remove a generated file")
		}
	}
	return nil
}

func generatedFiles(dir string) ([]string, error) {
	var files []string
	for _, pkg := range []string{modelPackage, queryPackage} {
		paths, err := filepath.Glob(filepath.Join(dir, pkg, "*.gen.go"))
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to list generated files")
		}
		files = append(files, paths...)
	}
	return files, nil
}
