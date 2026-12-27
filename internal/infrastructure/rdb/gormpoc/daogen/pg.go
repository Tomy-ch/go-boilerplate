package daogen

import (
	"io"
	"path/filepath"
	"strings"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

const (
	uuidType    = "uuid.UUID"
	decimalType = "decimal.Decimal"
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
	generated, err := generatedColumns(db)
	if err != nil {
		return err
	}
	cfg := gen.Config{
		OutPath:          filepath.Join(outDir, queryPackage),
		OutFile:          "query.gen.go",
		ModelPkgPath:     modelPackage,
		FieldNullable:    true,
		FieldWithTypeTag: true,
		UseAny:           true,
	}
	cfg.WithImportPkgPath("go-boilerplate/pkg/decimal", "go-boilerplate/pkg/uuid")
	cfg.WithDataTypeMap(pgDataTypes())

	g := gen.NewGenerator(cfg)
	g.UseDB(db)
	tables := []string{
		"outbox", "realtime_stream_sequences", "idempotency_keys", "products", "product_images",
		"users", "carts", "cart_items", "purchases", "purchase_details",
		"product_statuses", "product_categories", "purchase_statuses", "coupons", "type_samples", "copy_samples",
	}
	models := make([]any, 0, len(tables))
	for _, table := range tables {
		opts := []gen.ModelOpt{uniqueColumns(), gen.FieldModify(pgField)}
		for _, column := range generated[table] {
			opts = append(opts, gen.FieldGORMTag(column, readOnly))
		}
		models = append(models, g.GenerateModel(table, opts...))
	}
	g.ApplyBasic(models...)
	g.Execute()
	return nil
}

// generatedColumns は、値を DB が計算する列を、表ごとに返します。
func generatedColumns(db *gorm.DB) (map[string][]string, error) {
	var rows []struct{ TableName, ColumnName string }
	if err := db.Raw(`SELECT table_name, column_name FROM information_schema.columns
WHERE table_schema = current_schema() AND is_generated = 'ALWAYS' ORDER BY 1, 2`).Scan(&rows).Error; err != nil {
		return nil, xerrors.Wrap(err, "failed to read generated columns")
	}
	columns := map[string][]string{}
	for _, row := range rows {
		columns[row.TableName] = append(columns[row.TableName], row.ColumnName)
	}
	return columns, nil
}

func pgDataTypes() map[string]func(gorm.ColumnType) string {
	types := map[string]string{
		"uuid":       uuidType,
		"numeric":    decimalType,
		"int2":       "int16",
		"bytea":      "[]byte",
		"uuid[]":     "[]*" + uuidType,
		"text[]":     "[]*string",
		"smallint[]": "[]*int16",
	}
	mapped := make(map[string]func(gorm.ColumnType) string, len(types))
	for db, goType := range types {
		mapped[db] = func(gorm.ColumnType) string { return goType }
	}
	return mapped
}

// uniqueColumns は、同じ名前の列の 2 つ目以降を捨てます。GORM は列の型を名前だけで pg_type と突き合わせるので、
// 同名の型を持つスキーマがほかにあると、その数だけ同じ列を返します。
func uniqueColumns() gen.ModelOpt {
	seen := map[string]bool{}
	return gen.FieldFilter(func(f gen.Field) gen.Field {
		if seen[f.ColumnName] {
			return nil
		}
		seen[f.ColumnName] = true
		return f
	})
}

func pgField(f gen.Field) gen.Field {
	switch goType := strings.TrimPrefix(f.Type, "*"); goType {
	case uuidType, decimalType:
		f.CustomGenType = "ValuerNumber[" + goType + "]"
	case "gorm.DeletedAt":
		f.Type = "*time.Time"
	}
	f.GORMTag.Remove(field.TagKeyGormDefault)
	switch f.ColumnName {
	case "created_at":
		f.GORMTag.Set("autoCreateTime", "false")
	case "updated_at":
		f.GORMTag.Set("autoCreateTime", "false")
		f.GORMTag.Set("autoUpdateTime", "false")
	}
	return f
}

func readOnly(tag field.GormTag) field.GormTag {
	return tag.Set("->")
}
