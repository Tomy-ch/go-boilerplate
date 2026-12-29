package generator

import (
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	staleFile       = "model/stale.gen.go"
	handWrittenFile = "model/hand.go"

	systemDDL = `CREATE TABLE idempotency_keys (id uuid PRIMARY KEY);
CREATE TABLE outbox (id bigint PRIMARY KEY);
CREATE TABLE realtime_stream_sequences (stream_id text PRIMARY KEY);
CREATE TABLE schema_migrations (version bigint);
`
)

func testDBConfig(t *testing.T, edits ...func(*config.Loader)) config.DatabaseConfig {
	t.Helper()
	return config.NewDatabaseConfig(config.MockConfigForTest(t, append([]func(*config.Loader){
		func(in *config.Loader) { in.Database.Host = "localhost" },
	}, edits...)...))
}

// newSchema は、ddl を流した一時のスキーマだけを見る接続を返し、終わるときにスキーマを消します。
func newSchema(t *testing.T, ddl string) *gorm.DB {
	t.Helper()
	dbCfg := testDBConfig(t)
	schema := "dao_generator_" + rand.Text()
	admin, err := open(dbCfg)
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(admin) })
	require.NoError(t, admin.Exec(`CREATE SCHEMA "`+schema+`"`).Error)
	t.Cleanup(func() { require.NoError(t, admin.Exec(`DROP SCHEMA "`+schema+`" CASCADE`).Error) })

	u := driver.DSN(dbCfg)
	q := u.Query()
	q.Set("search_path", `"`+schema+`"`)
	u.RawQuery = q.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(db) })
	if ddl != "" {
		require.NoError(t, db.Exec(ddl).Error)
	}
	return db
}

// newDatabase は、ddl を流した一時の DB の設定を返し、終わるときに DB を消します。
func newDatabase(t *testing.T, ddl string) config.DatabaseConfig {
	t.Helper()
	name := "dao_generator_" + strings.ToLower(rand.Text())
	admin, err := open(testDBConfig(t))
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(admin) })
	require.NoError(t, admin.Exec(`CREATE DATABASE "`+name+`" TEMPLATE template0`).Error)
	t.Cleanup(func() { require.NoError(t, admin.Exec(`DROP DATABASE "`+name+`"`).Error) })

	dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Name = name })
	db, err := open(dbCfg)
	require.NoError(t, err)
	defer closeDB(db)
	require.NoError(t, db.Exec(ddl).Error)
	return dbCfg
}

func writeFile(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, pkgfs.OS{}.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, pkgfs.OS{}.WriteFile(path, []byte("package model\n"), 0o600))
}

// newOutputModule は、生成物が import するモジュールの根になる空のディレクトリに、古い生成物と手書きのファイルを置いて返します。
func newOutputModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/dao\n\ngo 1.27\n"), 0o600))
	writeFile(t, dir, staleFile)
	writeFile(t, dir, handWrittenFile)
	return dir
}

func outputs(t *testing.T, dir string) map[string]string {
	t.Helper()
	paths, err := pkgfs.OS{}.Glob(filepath.Join(dir, "*", "*.go"))
	require.NoError(t, err)
	got := make(map[string]string, len(paths))
	for _, path := range paths {
		b, err := pkgfs.OS{}.ReadFile(path)
		require.NoError(t, err)
		name, err := filepath.Rel(dir, path)
		require.NoError(t, err)
		got[name] = string(b)
	}
	return got
}

func TestRun(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定の DB の既定のスキーマから、DAO を作る", func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(newOutputModule(t), "gen")

			require.NoError(t, Run(newDatabase(t, systemDDL), dir))

			got := outputs(t, filepath.Join(dir, systemDir))
			for _, name := range []string{"idempotency_keys", "outbox", "realtime_stream_sequences"} {
				assert.Contains(t, got, "model/"+name+".gen.go")
				assert.Contains(t, got, "query/"+name+".gen.go")
			}
			assert.Len(t, got, 7)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB に接続できなければ ErrOpen を返す", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t, func(in *config.Loader) { in.Database.Name = "no_such_db" })
			require.ErrorIs(t, Run(dbCfg, filepath.Join(newOutputModule(t), "gen")), ErrOpen)
		})
	})
}

func Test_open(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定した DB に接続する", func(t *testing.T) {
			t.Parallel()
			dbCfg := testDBConfig(t)
			db, err := open(dbCfg)
			require.NoError(t, err)
			t.Cleanup(func() { closeDB(db) })
			var name string
			require.NoError(t, db.Raw("SELECT current_database()").Scan(&name).Error)
			assert.Equal(t, dbCfg.DBName(), name)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗の原因に、接続文字列を含めない", func(t *testing.T) {
			t.Parallel()
			_, err := open(testDBConfig(t, func(in *config.Loader) { in.Database.Name = "no_such_db" }))
			require.ErrorIs(t, err, ErrOpen)
			assert.Equal(t, ErrOpen.Error(), err.Error())
		})
	})
}

func Test_closeDB(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じた後は、使えない", func(t *testing.T) {
			t.Parallel()
			db, err := open(testDBConfig(t))
			require.NoError(t, err)
			closeDB(db)
			require.Error(t, db.Exec("SELECT 1").Error)
		})
	})
}

func Test_generate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基盤の表とそれ以外を分ける", func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(newOutputModule(t), "gen")

			require.NoError(t, generate(newSchema(t, systemDDL+"CREATE TABLE added (id uuid PRIMARY KEY)"), dir))

			assert.Len(t, outputs(t, filepath.Join(dir, systemDir)), 7)
			app := outputs(t, filepath.Join(dir, appDir))
			assert.Len(t, app, 3)
			assert.Contains(t, app, "model/added.gen.go")
			assert.NotContains(t, app["query/query.gen.go"], "SchemaMigration")
		})

		t.Run("基盤の表しか無ければ、それ以外の出力を作らない", func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(newOutputModule(t), "gen")

			require.NoError(t, generate(newSchema(t, systemDDL), dir))

			assert.Len(t, outputs(t, filepath.Join(dir, systemDir)), 7)
			assert.Empty(t, outputs(t, filepath.Join(dir, appDir)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基盤の表が足りない", generateFails("CREATE TABLE added (id bigint)", ErrMissingTable))
		t.Run("知らない型の列がある", generateFails(systemDDL+"CREATE TABLE added (at time)", ErrUnknownType))
		t.Run("単数形にすると同じ名前になる表がある",
			generateFails(systemDDL+"CREATE TABLE item (id bigint); CREATE TABLE items (id bigint)", ErrNameConflict))
		t.Run("全体をまとめるファイルと同じ名前の表がある",
			generateFails(systemDDL+"CREATE TABLE query (id bigint)", ErrNameConflict))
	})
}

func generateFails(ddl string, want error) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, generate(newSchema(t, ddl), filepath.Join(newOutputModule(t), "gen")), want)
	}
}

func Test_checkFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の数の model と、それより 1 つ多い query があれば成功する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, name := range []string{"model/a.gen.go", "query/a.gen.go", "query/query.gen.go"} {
				writeFile(t, dir, name)
			}
			require.NoError(t, checkFiles(dir, 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("足りなければ、場所と数を挙げて失敗する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, name := range []string{"model/a.gen.go", "model/b.gen.go", "query/a.gen.go", "query/query.gen.go"} {
				writeFile(t, dir, name)
			}
			err := checkFiles(dir, 2)
			require.ErrorIs(t, err, ErrNameConflict)
			assert.Contains(t, err.Error(), filepath.Join(dir, "query")+": 2 files, want 3")
		})

		t.Run("探せない名前のディレクトリなら失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, checkFiles("[", 1), "failed to list generated files")
		})
	})
}

func Test_readTables(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表だけを名前の順に返し、migration の道具の表とビューは含めない", func(t *testing.T) {
			t.Parallel()
			got, err := readTables(newSchema(t, "CREATE TABLE b (n int); CREATE TABLE a (n int); "+
				"CREATE TABLE schema_migrations (version bigint); CREATE VIEW v AS SELECT 1 AS n"))
			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB から読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")
			closeDB(db)
			_, err := readTables(db)
			require.ErrorContains(t, err, "failed to read tables")
		})
	})
}

func Test_split(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基盤の 3 表と、それ以外のすべてに分ける", func(t *testing.T) {
			t.Parallel()
			got, err := split([]string{"added", "idempotency_keys", "outbox", "realtime_stream_sequences", "users"})
			require.NoError(t, err)
			assert.Equal(t, map[string][]string{
				systemDir: {"idempotency_keys", "outbox", "realtime_stream_sequences"},
				appDir:    {"added", "users"},
			}, got)
		})

		t.Run("それ以外の表が無くても、その出力先を残す", func(t *testing.T) {
			t.Parallel()
			got, err := split([]string{"idempotency_keys", "outbox", "realtime_stream_sequences"})
			require.NoError(t, err)
			assert.Contains(t, got, appDir)
			assert.Empty(t, got[appDir])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基盤の表が 1 つでも無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := split([]string{"idempotency_keys", "outbox", "users"})
			require.ErrorIs(t, err, ErrMissingTable)
		})
	})
}

func Test_checkTypes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応を確かめた型だけなら成功し、対象でない表は見ない", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "CREATE TABLE a (id uuid, amount numeric, at timestamptz, body jsonb); CREATE TABLE b (at time)")
			require.NoError(t, checkTypes(db, []string{"a"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない型の列を、すべて挙げる", func(t *testing.T) {
			t.Parallel()
			err := checkTypes(newSchema(t, "CREATE TABLE a (id uuid, at time, tags text[])"), []string{"a"})
			require.ErrorIs(t, err, ErrUnknownType)
			assert.Contains(t, err.Error(), "a.at time, a.tags _text")
		})

		t.Run("組み込みの型と同じ名前のドメイン", rejectsType("CREATE DOMAIN %I.uuid AS text"))
		t.Run("組み込みの型と同じ名前の列挙型", rejectsType("CREATE TYPE %I.uuid AS ENUM (''a'')"))

		t.Run("DB から読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")
			closeDB(db)
			require.ErrorContains(t, checkTypes(db, []string{"a"}), "failed to read column types")
		})
	})
}

func rejectsType(createType string) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		db := newSchema(t, "")
		require.NoError(t, db.Exec("DO $$ BEGIN\nEXECUTE format('"+createType+"', current_schema());\n"+
			"EXECUTE format('CREATE TABLE a (id %I.uuid)', current_schema()); END $$").Error)
		err := checkTypes(db, []string{"a"})
		require.ErrorIs(t, err, ErrUnknownType)
		assert.Contains(t, err.Error(), "a.id uuid")
	}
}
