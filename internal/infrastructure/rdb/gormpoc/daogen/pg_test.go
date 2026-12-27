package daogen

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"strings"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/dbguard"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

const (
	committedPGDir = "../gen/pg"
	pgImport       = genImport + "pg/"
	pgSchemaFile   = "../../txpoc/testdata/pg/schema.sql"
)

type fieldOption interface {
	Operator() func(gen.Field) gen.Field
}

func pgDDL(t *testing.T) string {
	t.Helper()
	b, err := pkgfs.OS{}.ReadFile(pgSchemaFile)
	require.NoError(t, err)
	return string(b)
}

// fixedRandom は、1 回分の乱数と、それから決まる一時のスキーマの名前を返します。
func fixedRandom(t *testing.T) (io.Reader, string) {
	t.Helper()
	b := make([]byte, 8)
	_, err := rand.Read(b)
	require.NoError(t, err)
	schema, err := txpoc.NewSchemaName(bytes.NewReader(b))
	require.NoError(t, err)
	return bytes.NewReader(b), schema
}

func openTest(t *testing.T, schema string) *gorm.DB {
	t.Helper()
	db, err := open(testDBConfig(t), schema)
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(db) })
	return db
}

func createSchema(t *testing.T, schema string) {
	t.Helper()
	admin := openTest(t, publicSchema)
	require.NoError(t, admin.Exec(`CREATE SCHEMA "`+schema+`"`).Error)
	t.Cleanup(func() {
		db, err := open(testDBConfig(t), publicSchema)
		require.NoError(t, err)
		defer closeDB(db)
		require.NoError(t, db.Exec(`DROP SCHEMA "`+schema+`" CASCADE`).Error)
	})
}

func requireNoSchema(t *testing.T, schema string) {
	t.Helper()
	var count int64
	require.NoError(t, openTest(t, publicSchema).
		Raw("SELECT count(*) FROM pg_namespace WHERE nspname = ?", schema).Scan(&count).Error)
	assert.Zero(t, count)
}

func TestRunPG(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DDL の表から model と query を上書きし、一時のスキーマを残さない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t)
			random, schema := fixedRandom(t)

			require.NoError(t, RunPG(random, dbCfg.DBName(), dbCfg, dir, pgDDL(t)))

			requireRegenerated(t, committedPGDir, pgImport, dir)
			requireNoSchema(t, schema)
		})

		t.Run("DDL から列を落とすと、その列の無い DAO になる", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t)
			ddl := pgDDL(t)
			dropped := strings.Replace(ddl, "    lock_version integer DEFAULT 1 NOT NULL,\n", "", 1)
			require.NotEqual(t, ddl, dropped)

			require.NoError(t, RunPG(rand.Reader, dbCfg.DBName(), dbCfg, dir, dropped))

			got := outputs(t, dir)
			assert.NotContains(t, got["query/products.gen.go"], "LockVersion")
			assert.Contains(t, got["query/products.gen.go"], "Quantity")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スキーマの名前を作れなければ生成先に触れない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t)
			require.ErrorIs(t, RunPG(strings.NewReader(""), dbCfg.DBName(), dbCfg, dir, pgDDL(t)), io.EOF)
			requireUntouched(t, dir)
		})

		t.Run("接続した DB の名前が違えば、スキーマを作らず生成先に触れない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			random, schema := fixedRandom(t)
			require.ErrorIs(t, RunPG(random, "other", testDBConfig(t), dir, pgDDL(t)), dbguard.ErrTargetMismatch)
			requireUntouched(t, dir)
			requireNoSchema(t, schema)
		})

		t.Run("許可していないホストなら生成先に触れない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Host = "db.example.test" })
			require.ErrorIs(t, RunPG(rand.Reader, dbCfg.DBName(), dbCfg, dir, pgDDL(t)), dbguard.ErrTargetHost)
			requireUntouched(t, dir)
		})

		t.Run("同じ名前のスキーマがあれば、それを消さずに失敗する", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t)
			random, schema := fixedRandom(t)
			createSchema(t, schema)

			err := RunPG(random, dbCfg.DBName(), dbCfg, dir, pgDDL(t))

			require.ErrorContains(t, err, "failed to create schema")
			requireUntouched(t, dir)
		})

		t.Run("DDL が失敗したら、生成先に触れず一時のスキーマも残さない", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			dbCfg := testDBConfig(t)
			random, schema := fixedRandom(t)

			err := RunPG(random, dbCfg.DBName(), dbCfg, dir, "CREATE TABLE broken (id no_such_type);")

			require.ErrorContains(t, err, "failed to apply ddl")
			requireUntouched(t, dir)
			requireNoSchema(t, schema)
		})
	})
}

func Test_generatePG(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ名前の型がほかのスキーマにあっても、列を重ねずに生成する", func(t *testing.T) {
			t.Parallel()
			_, other := fixedRandom(t)
			createSchema(t, other)
			require.NoError(t, openTest(t, other).Exec("CREATE TYPE sample_kind AS ENUM ('other')").Error)
			_, schema := fixedRandom(t)
			createSchema(t, schema)
			db := openTest(t, schema)
			require.NoError(t, db.Exec(pgDDL(t)).Error)
			dir := newOutputModule(t)

			require.NoError(t, generatePG(db, dir))

			requireRegenerated(t, committedPGDir, pgImport, dir)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の表が無ければ、既存の生成物に触れずに panic する", func(t *testing.T) {
			t.Parallel()
			_, schema := fixedRandom(t)
			createSchema(t, schema)
			db := openTest(t, schema)
			dir := newOutputModule(t)

			assert.Panics(t, func() { _ = generatePG(db, dir) })

			requireUntouched(t, dir)
		})
	})
}

func Test_generatedColumns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB が値を計算する列だけを返し、採番の列と既定値のある列は含めない", func(t *testing.T) {
			t.Parallel()
			_, schema := fixedRandom(t)
			createSchema(t, schema)
			db := openTest(t, schema)
			require.NoError(t, db.Exec(pgDDL(t)).Error)
			got, err := generatedColumns(db)
			require.NoError(t, err)
			assert.Equal(t, map[string][]string{"users": {"search_text"}, "type_samples": {"source_upper"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB から読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, schema := fixedRandom(t)
			_, err := generatedColumns(openTest(t, schema).WithContext(ctx))
			require.ErrorIs(t, err, context.Canceled)
		})
	})
}

func Test_pgDataTypes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値を落とさない Go の型に対応付ける", func(t *testing.T) {
			t.Parallel()
			got := map[string]string{}
			for name, goType := range pgDataTypes() {
				got[name] = goType(nil)
			}
			assert.Equal(t, map[string]string{
				"uuid": "uuid.UUID", "numeric": "decimal.Decimal", "int2": "int16", "bytea": "[]byte",
				"uuid[]": "[]*uuid.UUID", "text[]": "[]*string", "smallint[]": "[]*int16",
			}, got)
		})
	})
}

func Test_uniqueColumns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の列は残し、同じ列の 2 つ目を捨てる", func(t *testing.T) {
			t.Parallel()
			filter, ok := uniqueColumns().(fieldOption)
			require.True(t, ok)
			id, kind := newField("id", "string"), newField("kind", "string")
			keep := filter.Operator()
			assert.Same(t, id, keep(id))
			assert.Same(t, kind, keep(kind))
			assert.Nil(t, keep(newField("kind", "string")))
		})
	})
}

// newLike は、名前を書けない vendor の internal の型の値を、その型を受け取る関数から作ります。
func newLike[T any](func(*T) *T) *T { return new(T) }

func newField(column, goType string) gen.Field {
	f := newLike(pgField)
	f.ColumnName, f.Type = column, goType
	f.GORMTag = field.GormTag{field.TagKeyGormColumn: {column}, field.TagKeyGormDefault: {"now()"}}
	return f
}

func Test_pgField(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUID と NUMERIC の列を、値の型まで決まった型にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "ValuerNumber[uuid.UUID]", pgField(newField("id", "uuid.UUID")).CustomGenType)
			assert.Equal(t, "ValuerNumber[decimal.Decimal]", pgField(newField("amount", "*decimal.Decimal")).CustomGenType)
		})

		t.Run("ほかの型の列は、生成器の決める型のままにする", func(t *testing.T) {
			t.Parallel()
			got := pgField(newField("name", "*string"))
			assert.Empty(t, got.CustomGenType)
			assert.Equal(t, "*string", got.Type)
		})

		t.Run("論理削除の列を、条件を自動で足さない時刻の型にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "*time.Time", pgField(newField("deleted_at", "gorm.DeletedAt")).Type)
		})

		t.Run("既定値のタグを外す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, field.GormTag{"column": {"n"}}, pgField(newField("n", "int32")).GORMTag)
		})

		t.Run("作成と更新の時刻を、アプリの時計で埋めさせない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, field.GormTag{"column": {"created_at"}, "autoCreateTime": {"false"}},
				pgField(newField("created_at", "time.Time")).GORMTag)
			assert.Equal(t, field.GormTag{
				"column": {"updated_at"}, "autoCreateTime": {"false"}, "autoUpdateTime": {"false"},
			}, pgField(newField("updated_at", "time.Time")).GORMTag)
		})
	})
}

func Test_readOnly(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書込みから外すタグを足し、ほかのタグは残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, field.GormTag{"column": {"c"}, "->": nil}, readOnly(field.GormTag{"column": {"c"}}))
		})
	})
}
