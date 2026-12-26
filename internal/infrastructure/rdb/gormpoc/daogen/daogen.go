// Package daogen は、照合済みの DB からコアテーブルの GORM Gen の model と DAO を生成します。
package daogen

import (
	"os"
	"path/filepath"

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

// 生成を始める前の失敗です。原因には設定の値や接続文字列が入り得るため、含めません。
var (
	ErrConfig = xerrors.New("failed to load database config")
	ErrOpen   = xerrors.New("failed to open target database")
)

const (
	queryPackage = "query"
	modelPackage = "model"
)

// Run は、getenv の GORMPOC_DB_TEST と GORMPOC_DB_NAME_TEST が指す DB から、outDir の model と query を作り直します。
// 接続先の照合が済むまで outDir には触れません。
func Run(getenv func(string) string, outDir string) error {
	target := dbguard.Target{DBTest: getenv("GORMPOC_DB_TEST"), DBNameTest: getenv("GORMPOC_DB_NAME_TEST")}
	name, err := target.Resolve()
	if err != nil {
		return err
	}
	dbCfg, err := loadConfig(name)
	if err != nil {
		return err
	}
	if err := dbguard.VerifyHost(dbCfg.Host()); err != nil {
		return err
	}

	db, err := open(dbCfg)
	if err != nil {
		return err
	}
	defer closeDB(db)

	var current string
	if err := db.Raw("SELECT current_database()").Scan(&current).Error; err != nil {
		return xerrors.Wrap(err, "failed to read current database")
	}
	if err := dbguard.VerifyConnected(name, current); err != nil {
		return err
	}
	return generate(db, outDir)
}

func loadConfig(name string) (*config.DatabaseConfig, error) {
	if err := config.Load(); err != nil {
		return nil, ErrConfig
	}
	restore, err := envutil.Override("DB_NAME", name)
	if err != nil {
		return nil, ErrConfig
	}
	defer restore()
	cfg, err := config.New()
	if err != nil {
		return nil, ErrConfig
	}
	return config.NewDatabaseConfig(cfg), nil
}

func open(dbCfg *config.DatabaseConfig) (*gorm.DB, error) {
	u := driver.DSN(dbCfg)
	q := u.Query()
	q.Set("search_path", "public")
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

func generate(db *gorm.DB, outDir string) error {
	for _, pkg := range []string{modelPackage, queryPackage} {
		if err := os.RemoveAll(filepath.Join(outDir, pkg)); err != nil {
			return xerrors.Wrap(err, "failed to empty output directory")
		}
	}

	g := gen.NewGenerator(gen.Config{
		OutPath:       filepath.Join(outDir, queryPackage),
		ModelPkgPath:  modelPackage,
		FieldNullable: true,
		UseAny:        true,
	})
	g.UseDB(db)
	g.ApplyBasic(g.GenerateModel("idempotency_keys"), g.GenerateModel("outbox"))
	g.Execute()
	return nil
}
