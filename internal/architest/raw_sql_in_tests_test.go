package architest

import (
	"bytes"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var rawSQLSubjects = []string{
	"internal/di/module/txpoc_adapter_test.go",
	"internal/infrastructure/rdb/driver/",
	"internal/infrastructure/rdb/fixed_sql_test.go",
	"internal/infrastructure/rdb/testkit/",
	"internal/infrastructure/rdb/txpoc/",
	"internal/integration/v1_inquiries_me_messages_db_test.go", // sample-api:line
}

// TestRawSQLIsConfinedInTests は、migrations の作る表を、テストが DAO で書ける SQL まで生で読み書きしないことを機械検証する。
// 対象から外れる文と場所は、このパッケージの README に在る。
func TestRawSQLIsConfinedInTests(t *testing.T) {
	t.Parallel()

	root := moduleRoot(t)
	tables := map[string]bool{}
	err := walkFiles(filepath.Join(root, "database", "migrations"), isUpMigration, func(_ string, content []byte) {
		for _, table := range collectMigrationTables(string(content)) {
			tables[table] = true
		}
	})
	require.NoError(t, err)
	require.NotEmpty(t, tables, "migrations の表が 0 件（読み取りを疑う）")

	found := map[string][]string{}
	err = walkFiles(filepath.Join(root, "internal"), isGoFile, func(path string, content []byte) {
		if !isTestSource(path, content) {
			return
		}
		rel := repoRelative(root, path)
		found[rel] = collectRawSQL(content, rel, tables)
	}, "testdata", dependencyTreeDir)
	require.NoError(t, err)

	violations, unused := confineRawSQL(found)
	assert.Empty(t, violations,
		"テストが表を生の SQL で読み書きしている。internal/infrastructure/rdb/dao/gen の DAO で書くこと。")
	assert.Empty(t, unused, "除いた場所に生の SQL が無い。rawSQLSubjects から外すこと。")
}

func confineRawSQL(foundByFile map[string][]string) ([]string, []string) {
	var violations, unused []string
	used := map[string]bool{}
	for file, found := range foundByFile {
		if subject := rawSQLSubject(file); subject != "" {
			if len(found) > 0 {
				used[subject] = true
			}
			continue
		}
		violations = append(violations, found...)
	}
	sort.Strings(violations)
	for _, subject := range rawSQLSubjects {
		if !used[subject] {
			unused = append(unused, subject)
		}
	}
	return violations, unused
}

func isUpMigration(path string) bool { return strings.HasSuffix(path, ".up.sql") }

func isTestSource(path string, content []byte) bool {
	return strings.HasSuffix(path, "_test.go") ||
		bytes.Contains(content, []byte(`"testing"`)) && importsTesting(scanGoTokens(content))
}

func rawSQLSubject(rel string) string {
	for _, subject := range rawSQLSubjects {
		if rel == subject || strings.HasSuffix(subject, "/") && strings.HasPrefix(rel, subject) {
			return subject
		}
	}
	return ""
}

func Test_isUpMigration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("進める側の migration だけを選ぶ", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isUpMigration("000001_create_samples.up.sql"))
			assert.False(t, isUpMigration("000001_create_samples.down.sql"))
		})
	})
}

func Test_isTestSource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("テストファイルと、testing を import する補助のファイルを選ぶ", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isTestSource("a_test.go", goSource("package a")))
			assert.True(t, isTestSource("fixture.go", goSource("package a", `import "testing"`)))
		})

		t.Run("production code は選ばない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isTestSource("a.go", goSource("package a", `import "context"`)))
			assert.False(t, isTestSource("a.go", goSource("package a", `const kind = "testing"`)))
		})
	})
}

func Test_confineRawSQL(t *testing.T) {
	t.Parallel()

	foundInSubjects := func() map[string][]string {
		found := map[string][]string{}
		for _, subject := range rawSQLSubjects {
			file := subject
			if strings.HasSuffix(subject, "/") {
				found[subject+"clean_test.go"] = nil
				file = subject + "a_test.go"
			}
			found[file] = []string{file + ":1"}
		}
		return found
	}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除く場所の外の文を、並べて返す", func(t *testing.T) {
			t.Parallel()

			found := foundInSubjects()
			found["internal/infrastructure/rdb/b_test.go"] = []string{"b:2", "b:1"}
			found["internal/infrastructure/rdb/a_test.go"] = []string{"a:1"}

			violations, unused := confineRawSQL(found)

			assert.Equal(t, []string{"a:1", "b:1", "b:2"}, violations)
			assert.Empty(t, unused)
		})

		t.Run("生の SQL が無くなった場所と、ファイルごと消えた場所を返す", func(t *testing.T) {
			t.Parallel()

			const cleaned = "internal/infrastructure/rdb/fixed_sql_test.go"
			const removed = "internal/infrastructure/rdb/testkit/"
			found := foundInSubjects()
			found[cleaned] = nil
			delete(found, removed+"a_test.go")
			delete(found, removed+"clean_test.go")

			violations, unused := confineRawSQL(found)

			assert.Empty(t, violations)
			assert.Equal(t, []string{cleaned, removed}, unused)
		})
	})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除く場所のどれにも生の SQL が在れば、何も返さない", func(t *testing.T) {
			t.Parallel()

			violations, unused := confineRawSQL(foundInSubjects())

			assert.Empty(t, violations)
			assert.Empty(t, unused)
		})
	})
}

func Test_rawSQLSubject(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除く場所の中のファイルには、その場所を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "internal/infrastructure/rdb/driver/",
				rawSQLSubject("internal/infrastructure/rdb/driver/gorm_dao_test.go"))
			assert.Equal(t, "internal/infrastructure/rdb/fixed_sql_test.go",
				rawSQLSubject("internal/infrastructure/rdb/fixed_sql_test.go"))
		})

		t.Run("名前の前が同じだけの場所と、同じ階層のほかのファイルには返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, rawSQLSubject("internal/infrastructure/rdb/driverx/a_test.go"))
			assert.Empty(t, rawSQLSubject("internal/infrastructure/rdb/other_test.go"))
			assert.Empty(t, rawSQLSubject("internal/infrastructure/rdb/repository/a/fixed_sql_test.go"))
		})
	})
}
