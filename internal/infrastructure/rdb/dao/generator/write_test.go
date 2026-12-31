package generator

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen"
	"gorm.io/gen/field"
)

func TestWrite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の表の間だけに読み取り専用の関連を双方向に生成する", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, `CREATE TABLE authors (id uuid PRIMARY KEY);
CREATE TABLE author_books (id uuid PRIMARY KEY, author_id uuid REFERENCES authors);
CREATE TABLE profiles (author_id uuid PRIMARY KEY REFERENCES authors);
CREATE TABLE drafts (author_id uuid REFERENCES authors)`)
			dir := newOutputModule(t)
			require.NoError(t, Write(db, dir, []string{"authors", "author_books", "profiles"}))

			got := outputs(t, dir)
			assert.Contains(t, got["model/authors.gen.go"], `[]*AuthorBook`)
			assert.Contains(t, got["model/authors.gen.go"], `gorm:"->;foreignKey:AuthorID;references:ID" json:"-"`)
			assert.NotContains(t, got["model/authors.gen.go"], "Draft")
			assert.Contains(t, got["query/authors.gen.go"], `field.NewRelation("Books", "model.AuthorBook")`)
			assert.Contains(t, got["query/authors.gen.go"], "authorHasOneProfile")
			assert.Contains(t, got["query/author_books.gen.go"], "authorBookBelongsToAuthor")
		})

		t.Run("指定した表だけを生成し、ほかのファイルは残す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "CREATE TABLE a (id uuid PRIMARY KEY, amount numeric); CREATE TABLE b (n int)")
			dir := newOutputModule(t)

			require.NoError(t, Write(db, dir, []string{"a"}))

			got := outputs(t, dir)
			assert.ElementsMatch(t, []string{
				"model/a.gen.go", "query/a.gen.go", "query/query.gen.go", staleFile, handWrittenFile,
			}, slices.Collect(maps.Keys(got)))
		})

		t.Run("前に生成したファイルを、今の表の形で書き直す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "CREATE TABLE a (id uuid PRIMARY KEY)")
			dir := newOutputModule(t)
			require.NoError(t, Write(db, dir, []string{"a"}))
			before := outputs(t, dir)
			require.Contains(t, before, "model/a.gen.go")
			require.Contains(t, before, "query/a.gen.go")
			require.NoError(t, db.Exec("ALTER TABLE a ADD COLUMN added int").Error)

			require.NoError(t, Write(db, dir, []string{"a"}))

			got := outputs(t, dir)
			assert.Contains(t, got["model/a.gen.go"], "column:added")
			assert.Contains(t, got["query/a.gen.go"], `"added"`)
		})

		t.Run("値を落とさない型と、DB の決める値に合うタグにする", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, `CREATE TABLE a (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, key uuid DEFAULT gen_random_uuid() NOT NULL, amount numeric,
	small smallint NOT NULL, raw bytea, body jsonb DEFAULT '{}' NOT NULL, created_at timestamptz DEFAULT now() NOT NULL,
	name varchar(255) NOT NULL, twice int GENERATED ALWAYS AS (1 + 1) STORED
)`)
			dir := newOutputModule(t)

			require.NoError(t, Write(db, dir, []string{"a"}))

			got := outputs(t, dir)
			for _, want := range []string{
				`ID int64 ` + "`" + `gorm:"column:id;type:bigint;primaryKey;autoIncrement:true"`,
				`Key uuid.UUID ` + "`" + `gorm:"column:key;type:uuid;not null"`,
				`Amount *decimal.Decimal ` + "`" + `gorm:"column:amount;type:numeric"`,
				`Small int16 ` + "`" + `gorm:"column:small;type:smallint;not null"`,
				`Raw *[]byte ` + "`" + `gorm:"column:raw;type:bytea"`,
				`Body string ` + "`" + `gorm:"column:body;type:jsonb;not null"`,
				`CreatedAt time.Time ` + "`" + `gorm:"column:created_at;type:timestamp with time zone;not null;autoCreateTime:false"`,
				`Name string ` + "`" + `gorm:"column:name;type:character varying(255);not null"`,
				`Twice *int32 ` + "`" + `gorm:"column:twice;type:integer;->"`,
			} {
				assert.Contains(t, strings.Join(strings.Fields(got["model/a.gen.go"]), " "), want)
			}
			query := strings.Join(strings.Fields(got["query/a.gen.go"]), " ")
			assert.Contains(t, query, "Key field.ValuerNumber[uuid.UUID]")
			assert.Contains(t, query, "Amount field.ValuerNumber[decimal.Decimal]")
		})

		t.Run("列が定義と違う順で返っても、定義した順に並べる", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, stableColumnsDDL)
			db.Dialector = shuffledDialector{Dialector: db.Dialector}
			dir := newOutputModule(t)

			require.NoError(t, Write(db, dir, []string{"a"}))

			got := outputs(t, dir)
			assert.Regexp(t, `(?s)B \s*\*int32.*C \s*uuid\.UUID.*A \s*\*string.*D \s*\*time\.Time`, got["model/a.gen.go"])
			assert.Regexp(t, `(?s)B \s*field\.Int32.*C \s*field\.ValuerNumber.*A \s*field\.String.*D \s*field\.Time`, got["query/a.gen.go"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無ければ、生成先に触れずに panic する", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")
			dir := newOutputModule(t)
			before := outputs(t, dir)

			assert.Panics(t, func() { _ = Write(db, dir, []string{"a"}) })

			assert.Equal(t, before, outputs(t, dir))
		})

		t.Run("DB から読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")
			closeDB(db)
			require.ErrorContains(t, Write(db, newOutputModule(t), nil), "failed to read generated columns")
		})
	})
}

func Test_foreignKeys(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外部キーだけで全行が一意になる場合だけ単数にする", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, `CREATE TABLE authors (id uuid PRIMARY KEY);
CREATE TABLE books (author_id uuid REFERENCES authors, seq int, UNIQUE(author_id, seq));
CREATE UNIQUE INDEX first_book ON books(author_id) WHERE seq = 1;
CREATE TABLE profiles (author_id uuid REFERENCES authors, bio text);
CREATE UNIQUE INDEX profile_owner ON profiles(author_id) INCLUDE (bio)`)
			got, err := foreignKeys(db)
			require.NoError(t, err)
			assert.Equal(t, []relation{{"authors", "Books", "AuthorID", "ID", field.HasMany}}, got["books"])
			assert.Equal(t, []relation{{"authors", "Profile", "AuthorID", "ID", field.HasOne}}, got["profiles"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB が読み取りを取り消した場合は原因を返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := foreignKeys(newSchema(t, "").WithContext(ctx))
			require.ErrorIs(t, err, context.Canceled)
		})
	})
}

func Test_generatedColumns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB が値を計算する列だけを返し、採番の列と既定値のある列は含めない", func(t *testing.T) {
			t.Parallel()
			db := newSchema(
				t,
				`CREATE TABLE a (id bigint GENERATED ALWAYS AS IDENTITY, n int DEFAULT 1, twice int GENERATED ALWAYS AS (1 + 1) STORED);
CREATE TABLE b (n int)`,
			)
			got, err := generatedColumns(db)
			require.NoError(t, err)
			assert.Equal(t, map[string][]string{"a": {"twice"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB から読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := generatedColumns(newSchema(t, "").WithContext(ctx))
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

// newLike は、名前を書けない vendor の internal の型の値を、その型を受け取る関数から作ります。
func newLike[T any](func(*T) *T) *T { return new(T) }

func newField(column, goType string) gen.Field {
	f := newLike(pgField)
	f.ColumnName, f.Type = column, goType
	f.GORMTag = field.GormTag{field.TagKeyGormColumn: {column}, field.TagKeyGormDefault: {"now()"}, field.TagKeyGormComment: {"a;b"}}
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

		t.Run("既定値とコメントのタグを外す", func(t *testing.T) {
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
