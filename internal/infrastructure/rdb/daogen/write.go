package daogen

import (
	"path/filepath"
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

// Write は、tables の model と DAO を outDir の下に書きます。同じ名前のファイルは上書きし、ほかは残します。tables の表が無ければ panic します。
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
	g.UseDB(db)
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
