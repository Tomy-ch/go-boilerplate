// Package daogen は、照合済みの DB からコアテーブルの GORM Gen の model と DAO を生成します。
package daogen

import (
	"path/filepath"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/daogen"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/driver/postgres"
	"gorm.io/gen"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	queryPackage = "query"
	modelPackage = "model"

	publicSchema = "public"
)

// ErrOpen は、対象の DB に接続できなかったことを示します。原因には接続文字列が入り得るため、含めません。
var ErrOpen = xerrors.New("failed to open target database")

// Run は、dbCfg の DB に接続し、その名前が name と一致するときだけ、outDir の model と query を上書きします。
// 接続先の照合と対象テーブルの読み取りが済むまで outDir には触れません。テーブルが無ければ panic します。
func Run(name string, dbCfg *config.DatabaseConfig, outDir string) error {
	db, err := openVerified(name, dbCfg)
	if err != nil {
		return err
	}
	defer closeDB(db)
	generate(db, outDir)
	return nil
}

func openVerified(name string, dbCfg *config.DatabaseConfig) (*gorm.DB, error) {
	if err := dbguard.VerifyHost(dbCfg.Host()); err != nil {
		return nil, err
	}
	db, err := open(dbCfg, publicSchema)
	if err != nil {
		return nil, err
	}
	if err := verifyConnected(db, name); err != nil {
		closeDB(db)
		return nil, err
	}
	return db, nil
}

func verifyConnected(db *gorm.DB, name string) error {
	var current string
	if err := db.Raw("SELECT current_database()").Scan(&current).Error; err != nil {
		return xerrors.Wrap(err, "failed to read current database")
	}
	return dbguard.VerifyConnected(name, current)
}

func open(dbCfg *config.DatabaseConfig, schema string) (*gorm.DB, error) {
	u := driver.DSN(dbCfg)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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

func generate(db *gorm.DB, outDir string) {
	g := gen.NewGenerator(gen.Config{
		OutPath:       filepath.Join(outDir, queryPackage),
		OutFile:       "query.gen.go",
		ModelPkgPath:  modelPackage,
		FieldNullable: true,
		UseAny:        true,
	})
	g.UseDB(daogen.WithStableColumns(db))
	g.ApplyBasic(g.GenerateModel("idempotency_keys"), g.GenerateModel("outbox"))
	g.Execute()
}
