package generator

import (
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

const (
	uuidType    = "uuid.UUID"
	decimalType = "decimal.Decimal"
)

// Write は、tables の model と DAO を outDir の下に書きます。同じ名前のファイルは上書きし、ほかは残します。
// tables の表が無いか、ファイルを書けなければ panic します。
func Write(db *gorm.DB, outDir string, tables []string) error {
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
	g.UseDB(WithStableColumns(db))
	models := make([]any, 0, len(tables))
	var items gen.ModelOpt // sample-api:line
	for _, table := range slices.Sorted(slices.Values(tables)) {
		opts := []gen.ModelOpt{gen.FieldModify(pgField)}
		for _, column := range generated[table] {
			opts = append(opts, gen.FieldGORMTag(column, readOnly))
		}
		// sample-api:begin
		if table == "carts" && items != nil {
			opts = append(opts, items)
		}
		// sample-api:end
		meta := g.GenerateModel(table, opts...)
		// sample-api:begin
		if table == "cart_items" {
			items = gen.FieldRelate(field.HasMany, "Items", meta, &field.RelateConfig{
				RelateSlicePointer: true,
				GORMTag:            field.GormTag{}.Set("foreignKey", "CartID").Set("->"),
			})
		}
		// sample-api:end
		models = append(models, meta)
	}
	g.ApplyBasic(models...)
	g.Execute()
	return nil
}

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

func pgField(f gen.Field) gen.Field {
	switch goType := strings.TrimPrefix(f.Type, "*"); goType {
	case uuidType, decimalType:
		f.CustomGenType = "ValuerNumber[" + goType + "]"
	case "gorm.DeletedAt":
		f.Type = "*time.Time"
	}
	f.GORMTag.Remove(field.TagKeyGormDefault)
	f.GORMTag.Remove(field.TagKeyGormComment)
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
