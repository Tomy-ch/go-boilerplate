package generator

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"

	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

const (
	uuidType    = "uuid.UUID"
	decimalType = "decimal.Decimal"
)

var reservedAssociationNames = [...]string{
	"ALL", "Alias", "As", "Columns", "GetFieldByName", "Table", "TableName", "WithContext",
}

var reservedQueryNames = [...]string{
	"Available", "Begin", "QueryCtx", "ReadDB", "ReplaceDB", "Transaction", "UnderlyingDB", "WithContext", "WriteDB",
}

type relation struct {
	owner, name, foreign, reference string
	kind                            field.RelationshipType
}

// Write は、tables の model と DAO を outDir の下に書きます。同じ名前のファイルは上書きし、ほかは残します。
// 表から生成する DAO 名が Query の予約名と重なる場合は、ファイルを書かずに ErrNameConflict を返します。
// tables の表が無いか、ファイルを書けなければ panic します。
func Write(db *gorm.DB, outDir string, tables []string) error {
	orderedTables := slices.Sorted(slices.Values(tables))
	if err := checkQueryNames(db.NamingStrategy, orderedTables); err != nil {
		return err
	}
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
	relations, err := foreignKeys(db)
	if err != nil {
		return err
	}
	fields := make(map[string]*[]gen.Field, len(tables))
	relationFields := make(map[string]func(relation) gen.Field, len(tables))
	namesByOwner := make(map[string]map[string]int, len(tables))
	for _, table := range orderedTables {
		opts := []gen.ModelOpt{gen.FieldModify(pgField)}
		for _, column := range generated[table] {
			opts = append(opts, gen.FieldGORMTag(column, readOnly))
		}
		meta := g.GenerateModel(table, opts...)
		models = append(models, meta)
		fields[table] = &meta.Fields
		names := make(map[string]int, len(meta.Fields)+len(reservedAssociationNames))
		for _, f := range meta.Fields {
			names[f.Name]++
		}
		for _, name := range reservedAssociationNames {
			names[name]++
		}
		namesByOwner[table] = names
		relationFields[table] = func(r relation) gen.Field {
			tag := field.GormTag{}.Set("foreignKey", r.foreign).Set("references", r.reference).Set("->")
			if r.kind == field.BelongsTo {
				tag.Set("belongsTo")
			}
			return gen.FieldRelate(r.kind, r.name, meta, &field.RelateConfig{
				RelatePointer:      r.kind != field.HasMany,
				RelateSlicePointer: r.kind == field.HasMany,
				JSONTag:            "-",
				GORMTag:            tag,
			})(nil)
		}
	}
	disambiguateRelationNames(relations, namesByOwner)

	pending := make(map[string][]gen.Field)
	for _, table := range orderedTables {
		for _, r := range relations[table] {
			if fields[r.owner] != nil {
				pending[r.owner] = append(pending[r.owner], relationFields[table](r))
			}
		}
	}
	for table, extra := range pending {
		*fields[table] = append(*fields[table], extra...)
	}
	g.ApplyBasic(models...)
	g.Execute()
	return nil
}

func checkQueryNames(namer schema.Namer, tables []string) error {
	for _, table := range tables {
		name := namer.SchemaName(table)
		if slices.Contains(reservedQueryNames[:], name) {
			return xerrors.Wrap(ErrNameConflict, fmt.Sprintf("table %q generates %s, a name reserved by the query package", table, name))
		}
	}
	return nil
}

func foreignKeys(db *gorm.DB) (map[string][]relation, error) {
	var rows []struct {
		Child, Parent, ForeignColumns, ReferenceColumns string
		IsUnique                                        bool
	}
	if err := db.Raw(`SELECT child.relname AS child, parent.relname AS parent,
    string_agg(src.attname, ',' ORDER BY k.ord) AS foreign_columns,
    string_agg(dst.attname, ',' ORDER BY k.ord) AS reference_columns,
    EXISTS (
        SELECT 1 FROM pg_index i
        WHERE i.indrelid = fk.conrelid AND i.indisunique AND i.indisvalid
          AND i.indpred IS NULL AND i.indexprs IS NULL
          AND i.indkey[0:i.indnkeyatts-1] <@ fk.conkey
    ) AS is_unique
FROM pg_constraint fk
JOIN pg_class child ON child.oid = fk.conrelid
JOIN pg_class parent ON parent.oid = fk.confrelid
JOIN pg_namespace ns ON ns.oid = child.relnamespace
CROSS JOIN LATERAL unnest(fk.conkey, fk.confkey) WITH ORDINALITY AS k(src, dst, ord)
JOIN pg_attribute src ON src.attrelid = child.oid AND src.attnum = k.src
JOIN pg_attribute dst ON dst.attrelid = parent.oid AND dst.attnum = k.dst
WHERE fk.contype = 'f' AND ns.nspname = current_schema()
  AND parent.relnamespace = child.relnamespace
GROUP BY child.relname, parent.relname, fk.conname, fk.conrelid, fk.conkey
ORDER BY child.relname, parent.relname, foreign_columns, reference_columns, fk.conname`).Scan(&rows).Error; err != nil {
		return nil, xerrors.Wrap(err, "failed to read foreign keys")
	}
	names := schema.NamingStrategy{SingularTable: true}
	columns := func(raw string) string {
		parts := strings.Split(raw, ",")
		for i, col := range parts {
			parts[i] = names.SchemaName(col)
		}
		return strings.Join(parts, ",")
	}
	byTarget := map[string][]relation{}
	for _, row := range rows {
		fk, ref := columns(row.ForeignColumns), columns(row.ReferenceColumns)
		parent := db.NamingStrategy.SchemaName(row.Parent)
		name := strings.TrimSuffix(fk, "ID")
		if name == "" || name == fk || strings.Contains(name, ",") {
			name = parent
		}
		byTarget[row.Parent] = append(byTarget[row.Parent], relation{row.Child, name, fk, ref, field.BelongsTo})
		inverse, kind := names.SchemaName(row.Child), field.HasMany
		if row.IsUnique {
			inverse, kind = db.NamingStrategy.SchemaName(row.Child), field.HasOne
		}
		if suffix := strings.TrimPrefix(inverse, parent); suffix != "" {
			inverse = suffix
		}
		byTarget[row.Child] = append(byTarget[row.Child], relation{row.Parent, inverse, fk, ref, kind})
	}
	return byTarget, nil
}

func disambiguateRelationNames(byTarget map[string][]relation, namesByOwner map[string]map[string]int) {
	type queryType struct {
		owner, name string
		kind        field.RelationshipType
	}
	queryTypes := func(r relation, name string) [2]queryType {
		return [2]queryType{{r.owner, name, r.kind}, {r.owner, name + "Tx", r.kind}}
	}
	typeNames := map[queryType]int{}
	for target := range namesByOwner {
		for _, r := range byTarget[target] {
			names := namesByOwner[r.owner]
			if names == nil {
				continue
			}
			names[r.name]++
			keys := queryTypes(r, r.name)
			typeNames[keys[0]]++
			typeNames[keys[1]]++
		}
	}

	for _, target := range slices.Sorted(maps.Keys(namesByOwner)) {
		relations := byTarget[target]
		for i, r := range relations {
			names := namesByOwner[r.owner]
			original := queryTypes(r, r.name)
			if names[r.name] <= 1 && typeNames[original[0]] <= 1 && typeNames[original[1]] <= 1 {
				continue
			}
			base := r.name + "By" + strings.ReplaceAll(r.foreign, ",", "And")
			name := base
			keys := queryTypes(r, name)
			for suffix := 2; names[name] != 0 || typeNames[keys[0]] != 0 || typeNames[keys[1]] != 0; suffix++ {
				name = base + strconv.Itoa(suffix)
				keys = queryTypes(r, name)
			}
			relations[i].name = name
			names[name] = 1
			typeNames[keys[0]], typeNames[keys[1]] = 1, 1
		}
	}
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
