// Package main は、コアテーブルの model と DAO を DB から逆生成します。
package main

import (
	"fmt"
	"os"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	"go-boilerplate/pkg/envutil"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/driver/postgres"
	"gorm.io/gen"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	queryPath    = "internal/infrastructure/rdb/gormpoc/gen/query"
	modelPackage = "model"
)

var tables = []string{"idempotency_keys", "outbox"}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	target := dbguard.Target{
		DBTest:     os.Getenv("GORMPOC_DB_TEST"),
		DBNameTest: os.Getenv("GORMPOC_DB_NAME_TEST"),
	}
	name, err := target.Resolve()
	if err != nil {
		return err
	}

	db, err := open(name)
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return xerrors.Wrap(err, "failed to get sql.DB")
	}
	defer func() { _ = sqlDB.Close() }()

	var current string
	if err := db.Raw("SELECT current_database()").Scan(&current).Error; err != nil {
		return xerrors.Wrap(err, "failed to read current database")
	}
	if err := dbguard.VerifyConnected(name, current); err != nil {
		return err
	}

	generate(db)
	return nil
}

func open(name string) (*gorm.DB, error) {
	if err := config.Load(); err != nil {
		return nil, xerrors.Wrap(err, "failed to load config")
	}
	restore, err := envutil.Override("DB_NAME", name)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to override DB_NAME")
	}
	defer restore()
	cfg, err := config.New()
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to build config")
	}

	dsn := driver.DSNString(config.NewDatabaseConfig(cfg))
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, xerrors.New("failed to open target database")
	}
	return db, nil
}

func generate(db *gorm.DB) {
	g := gen.NewGenerator(gen.Config{
		OutPath:       queryPath,
		ModelPkgPath:  modelPackage,
		FieldNullable: true,
		UseAny:        true,
	})
	g.UseDB(db)

	models := make([]any, 0, len(tables))
	for _, table := range tables {
		models = append(models, g.GenerateModel(table))
	}
	g.ApplyBasic(models...)
	g.Execute()
}
