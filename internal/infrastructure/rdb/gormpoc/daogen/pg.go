package daogen

import (
	"io"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/daogen"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gorm"
)

// RunPG は、dbCfg の DB に一時のスキーマを作って ddl を流し、その表から outDir の model と query を上書きします。
// 接続先の照合と ddl の適用が済むまで outDir には触れません。一時のスキーマは、終わるときに消します。
func RunPG(random io.Reader, name string, dbCfg *config.DatabaseConfig, outDir, ddl string) (err error) {
	schema, err := txpoc.NewSchemaName(random)
	if err != nil {
		return err
	}
	admin, err := openVerified(name, dbCfg)
	if err != nil {
		return err
	}
	defer closeDB(admin)

	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		return xerrors.Wrap(err, "failed to create schema")
	}
	defer func() {
		if dropErr := admin.Exec(`DROP SCHEMA "` + schema + `" CASCADE`).Error; dropErr != nil && err == nil {
			err = xerrors.Wrap(dropErr, "failed to drop schema")
		}
	}()

	db, err := open(dbCfg, schema)
	if err != nil {
		return err
	}
	defer closeDB(db)
	if err := db.Exec(ddl).Error; err != nil {
		return xerrors.Wrap(err, "failed to apply ddl")
	}
	return generatePG(db, outDir)
}

func generatePG(db *gorm.DB, outDir string) error {
	return daogen.Write(db, outDir, []string{
		"outbox", "realtime_stream_sequences", "idempotency_keys", "products", "product_images",
		"users", "carts", "cart_items", "purchases", "purchase_details",
		"product_statuses", "product_categories", "purchase_statuses", "coupons", "type_samples", "copy_samples",
	})
}
