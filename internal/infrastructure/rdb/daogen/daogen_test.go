package daogen

import (
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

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

func testDBConfig(t *testing.T, edits ...func(*config.Loader)) *config.DatabaseConfig {
	t.Helper()
	return config.NewDatabaseConfig(config.MockConfigForTest(t, append([]func(*config.Loader){
		func(in *config.Loader) { in.Database.Host = "localhost" },
	}, edits...)...))
}

// newSchema は、ddl を流した一時のスキーマだけを見る接続を返し、終わるときにスキーマを消します。
func newSchema(t *testing.T, ddl string) *gorm.DB {
	t.Helper()
	dbCfg := testDBConfig(t)
	schema := "daogen_" + rand.Text()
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
func newDatabase(t *testing.T, ddl string) *config.DatabaseConfig {
	t.Helper()
	name := "daogen_" + strings.ToLower(rand.Text())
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
			dir := newOutputModule(t)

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
			require.ErrorIs(t, Run(dbCfg, newOutputModule(t)), ErrOpen)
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

		t.Run("基盤の表とそれ以外を分け、無くなった表の生成物だけを消す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, systemDDL+"CREATE TABLE added (id uuid PRIMARY KEY)")
			dir := newOutputModule(t)
			writeFile(t, dir, filepath.Join(systemDir, staleFile))
			writeFile(t, dir, filepath.Join(appDir, staleFile))
			writeFile(t, dir, filepath.Join(appDir, handWrittenFile))

			require.NoError(t, generate(db, dir))

			system, app := outputs(t, filepath.Join(dir, systemDir)), outputs(t, filepath.Join(dir, appDir))
			assert.Len(t, system, 7)
			assert.NotContains(t, system, staleFile)
			assert.Len(t, app, 4)
			assert.Contains(t, app, "model/added.gen.go")
			assert.Contains(t, app, handWrittenFile)
			assert.NotContains(t, app["query/query.gen.go"], "SchemaMigration")
		})

		t.Run("基盤の表しか無ければ、それ以外の生成物を残さない", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, systemDDL)
			dir := newOutputModule(t)
			writeFile(t, dir, filepath.Join(appDir, staleFile))

			require.NoError(t, generate(db, dir))

			assert.Len(t, outputs(t, filepath.Join(dir, systemDir)), 7)
			assert.Empty(t, outputs(t, filepath.Join(dir, appDir)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("基盤の表が足りなければ、生成先に触れない", func(t *testing.T) {
			t.Parallel()
			requireUntouched(t, newSchema(t, "CREATE TABLE added (id bigint)"), ErrMissingTable)
		})

		t.Run("知らない型の列があれば、生成先に触れない", func(t *testing.T) {
			t.Parallel()
			requireUntouched(t, newSchema(t, systemDDL+"CREATE TABLE added (at time)"), ErrUnknownType)
		})

		t.Run("同じ名前になる表があれば、生成先に触れない", func(t *testing.T) {
			t.Parallel()
			requireUntouched(t, newSchema(t, systemDDL+"CREATE TABLE item (id bigint); CREATE TABLE items (id bigint)"), ErrNameConflict)
		})

		t.Run("途中で書けなくなったら、書き終えた分も元に戻す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, systemDDL+"CREATE TABLE added (id bigint)")
			dir := newOutputModule(t)
			writeFile(t, dir, filepath.Join(systemDir, staleFile))
			writeFile(t, dir, filepath.Join(appDir, staleFile))
			writeFile(t, dir, filepath.Join(systemDir, queryPackage))

			require.ErrorIs(t, generate(db, dir), ErrGenerate)

			for _, group := range []string{systemDir, appDir} {
				assert.Equal(t, map[string]string{staleFile: "package model\n"}, outputs(t, filepath.Join(dir, group)))
			}
		})
	})
}

func requireUntouched(t *testing.T, db *gorm.DB, want error) {
	t.Helper()
	dir := newOutputModule(t)
	writeFile(t, dir, filepath.Join(appDir, staleFile))

	require.ErrorIs(t, generate(db, dir), want)

	assert.Equal(t, map[string]string{staleFile: "package model\n"}, outputs(t, filepath.Join(dir, appDir)))
	assert.Empty(t, outputs(t, filepath.Join(dir, systemDir)))
}

func Test_replace(t *testing.T) {
	t.Parallel()

	errWrite := xerrors.New("write failed")
	groupsOf := func(t *testing.T) (string, map[string][]string) {
		t.Helper()
		dir := newOutputModule(t)
		return dir, map[string][]string{dir: {"a"}}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古い生成物を消してから書き、書いたものを残す", func(t *testing.T) {
			t.Parallel()
			dir, groups := groupsOf(t)
			require.NoError(t, replace(groups, func(dir string, _ []string) error {
				assert.NotContains(t, outputs(t, dir), staleFile)
				writeFile(t, dir, "model/new.gen.go")
				return nil
			}))
			got := outputs(t, dir)
			assert.Contains(t, got, "model/new.gen.go")
			assert.NotContains(t, got, staleFile)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書くのに失敗したら、書きかけを消して元に戻す", func(t *testing.T) {
			t.Parallel()
			dir, groups := groupsOf(t)
			before := outputs(t, dir)
			require.ErrorIs(t, replace(groups, func(dir string, _ []string) error {
				writeFile(t, dir, "model/new.gen.go")
				return errWrite
			}), errWrite)
			assert.Equal(t, before, outputs(t, dir))
		})

		t.Run("今の生成物を読めなければ、書かずに失敗する", func(t *testing.T) {
			t.Parallel()
			dir, groups := groupsOf(t)
			writeFile(t, dir, "model/blocked.gen.go/inside")
			before := outputs(t, filepath.Join(dir))
			require.ErrorContains(t, replace(groups, nil), "failed to read a generated file")
			assert.Equal(t, before, outputs(t, dir))
		})
	})
}

func Test_rewrite(t *testing.T) {
	t.Parallel()

	errWrite := xerrors.New("write failed")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表があれば、生成物を消してから書く", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			var got []string
			require.NoError(t, rewrite(dir, []string{"a"}, func(_ string, tables []string) error {
				assert.NotContains(t, outputs(t, dir), staleFile)
				got = tables
				return nil
			}))
			assert.Equal(t, []string{"a"}, got)
		})

		t.Run("表が無ければ、生成物を消すだけにする", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			require.NoError(t, rewrite(dir, nil, nil))
			assert.NotContains(t, outputs(t, dir), staleFile)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消せなければ、書かずに失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, rewrite("[", []string{"a"}, nil), "failed to list generated files")
		})

		t.Run("書くのに失敗したら、そのエラーを返す", func(t *testing.T) {
			t.Parallel()
			err := rewrite(newOutputModule(t), []string{"a"}, func(string, []string) error { return errWrite })
			require.ErrorIs(t, err, errWrite)
		})

		t.Run("書く途中の panic を、理由の付いたエラーにする", func(t *testing.T) {
			t.Parallel()
			err := rewrite(newOutputModule(t), []string{"a"}, func(string, []string) error { panic("disk full") })
			require.ErrorIs(t, err, ErrGenerate)
			assert.Contains(t, err.Error(), "disk full")
		})
	})
}

func Test_readGenerated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物の内容だけを読む", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			got, err := readGenerated(map[string][]string{dir: nil})
			require.NoError(t, err)
			assert.Equal(t, map[string][]byte{filepath.Join(dir, staleFile): []byte("package model\n")}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("探せない名前のディレクトリなら失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := readGenerated(map[string][]string{"[": nil})
			require.ErrorContains(t, err, "failed to list generated files")
		})
	})
}

func Test_restore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した内容だけの生成物にする", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			old := filepath.Join(dir, "model", "old.gen.go")
			require.NoError(t, restore(map[string][]string{dir: nil}, map[string][]byte{old: []byte("old")}))
			assert.Equal(t, map[string]string{"model/old.gen.go": "old", handWrittenFile: "package model\n"}, outputs(t, dir))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消せなければ失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, restore(map[string][]string{"[": nil}, nil), "failed to list generated files")
		})

		t.Run("書けなければ失敗する", func(t *testing.T) {
			t.Parallel()
			missing := filepath.Join(t.TempDir(), "none", "a.gen.go")
			require.ErrorContains(t, restore(nil, map[string][]byte{missing: nil}), "failed to restore a generated file")
		})
	})
}

func Test_checkNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が重ならなければ成功する", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, checkNames(newSchema(t, ""), []string{"items", "users"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("単数形にすると同じ型になる表を、両方挙げる", func(t *testing.T) {
			t.Parallel()
			err := checkNames(newSchema(t, ""), []string{"item", "items"})
			require.ErrorIs(t, err, ErrNameConflict)
			assert.Contains(t, err.Error(), "item, items")
		})

		t.Run("集約のファイルと重なる表は使えない", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkNames(newSchema(t, ""), []string{"query"}), ErrNameConflict)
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

		t.Run("組み込みの型と同じ名前の、別の型を通さない", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")
			require.NoError(t, db.Exec(`DO $$ BEGIN
EXECUTE format('CREATE DOMAIN %I.uuid AS text', current_schema());
EXECUTE format('CREATE TABLE a (id %I.uuid)', current_schema()); END $$`).Error)
			require.ErrorIs(t, checkTypes(db, []string{"a"}), ErrUnknownType)
		})

		t.Run("DB から読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()
			db := newSchema(t, "")
			closeDB(db)
			require.ErrorContains(t, checkTypes(db, []string{"a"}), "failed to read column types")
		})
	})
}

func Test_generatedFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("model と query の生成物だけを挙げる", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			writeFile(t, dir, "query/a.gen.go")
			writeFile(t, dir, "other/a.gen.go")
			got, err := generatedFiles(dir)
			require.NoError(t, err)
			assert.Equal(t, []string{filepath.Join(dir, staleFile), filepath.Join(dir, "query", "a.gen.go")}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("探せない名前のディレクトリなら失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := generatedFiles("[")
			require.ErrorContains(t, err, "failed to list generated files")
		})
	})
}

func Test_removeGenerated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成物だけを消し、手で書いたファイルは残す", func(t *testing.T) {
			t.Parallel()
			dir := newOutputModule(t)
			require.NoError(t, removeGenerated(dir))
			got := outputs(t, dir)
			assert.Len(t, got, 1)
			assert.Contains(t, got, handWrittenFile)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("探せない名前のディレクトリなら失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorContains(t, removeGenerated("["), "failed to list generated files")
		})
	})
}
