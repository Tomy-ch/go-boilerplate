package architest

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

var (
	createTableRe = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:public\.)?"?(\w+)"?`)
	tableAccessRe = regexp.MustCompile(`(?i)\b(?:FROM|USING|JOIN|INTO|UPDATE|COPY)\b`)
	sqlNoiseRe    = regexp.MustCompile(`(?s)--[^\n]*|/\*.*?\*/|'(?:[^']|'')*'|\$\$.*?\$\$`)
	sqlTokenRe    = regexp.MustCompile(`"[^"]*"|\w+|[^\s\w]`)
	systemColumns = map[string]bool{
		"xmin": true, "xmax": true, "cmin": true, "cmax": true, "ctid": true, "tableoid": true,
	}
)

func collectMigrationTables(sql string) []string {
	matches := createTableRe.FindAllStringSubmatch(sqlNoiseRe.ReplaceAllString(sql, " "), -1)
	tables := make([]string, 0, len(matches))
	for _, m := range matches {
		tables = append(tables, strings.ToLower(m[1]))
	}
	return tables
}

func collectRawSQL(content []byte, file string, tables map[string]bool) []string {
	lines := strings.Split(string(content), "\n")
	var found []string
	for _, tok := range scanGoTokens(content) {
		if !isStringLiteral(tok) {
			continue
		}
		text, err := strconv.Unquote(tok.text)
		if err != nil {
			continue
		}
		if table := accessedTable(text, tables); table != "" {
			found = append(found, describe(file, tok.line-1, lines[tok.line-1], table+" への生の SQL"))
		}
	}
	return found
}

func accessedTable(text string, tables map[string]bool) string {
	if !tableAccessRe.MatchString(text) {
		return ""
	}
	for statement := range strings.SplitSeq(sqlNoiseRe.ReplaceAllString(text, " "), ";") {
		tokens := sqlTokenRe.FindAllString(statement, -1)
		if startsWith(tokens, "ALTER") || selectsSystemColumn(tokens) {
			continue
		}
		for i := range tokens {
			for _, table := range tablesAfter(tokens[i:]) {
				if tables[table] {
					return table
				}
			}
		}
	}
	return ""
}

func selectsSystemColumn(tokens []string) bool {
	if !startsWith(tokens, "SELECT") {
		return false
	}
	reads := false
	for i, token := range tokens[1:] {
		if strings.EqualFold(token, "INTO") {
			return false
		}
		reads = reads || systemColumns[identifier(token)] && !strings.EqualFold(tokens[i], "AS")
	}
	return reads
}

func startsWith(tokens []string, keyword string) bool {
	return len(tokens) > 0 && strings.EqualFold(tokens[0], keyword)
}

func tablesAfter(tokens []string) []string {
	switch strings.ToUpper(tokens[0]) {
	case "JOIN", "INTO", "UPDATE", "COPY":
		table, _ := tableName(tokens[1:])
		return []string{table}
	case "FROM", "USING":
		return tableList(tokens[1:])
	}
	return nil
}

func tableList(rest []string) []string {
	var tables []string
	for {
		table, next := tableName(rest)
		tables = append(tables, table)
		if len(next) > 0 && strings.EqualFold(next[0], "AS") {
			next = next[1:]
		}
		if len(next) > 1 && next[0] != "," && next[1] == "," {
			next = next[1:]
		}
		if len(next) == 0 || next[0] != "," {
			return tables
		}
		rest = next[1:]
	}
}

func tableName(tokens []string) (string, []string) {
	if len(tokens) > 0 && strings.EqualFold(tokens[0], "ONLY") {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 {
		return "", nil
	}
	name, rest := identifier(tokens[0]), tokens[1:]
	if len(rest) > 1 && rest[0] == "." {
		if name != "public" {
			return "", rest[2:]
		}
		return identifier(rest[1]), rest[2:]
	}
	return name, rest
}

func identifier(token string) string {
	if strings.HasPrefix(token, `"`) {
		return strings.Trim(token, `"`)
	}
	return strings.ToLower(token)
}

func Test_collectMigrationTables(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("CREATE TABLE の表の名前を小文字で返す", func(t *testing.T) {
			t.Parallel()

			got := collectMigrationTables("CREATE TABLE IF NOT EXISTS fixture_samples (id UUID);\n" +
				"create table Fixture_Labels (id UUID);\nCREATE TABLE public.\"notes\" (id UUID);")

			assert.Equal(t, []string{"fixture_samples", "fixture_labels", "notes"}, got)
		})

		t.Run("コメントと文字列の中の CREATE TABLE は拾わない", func(t *testing.T) {
			t.Parallel()

			got := collectMigrationTables("-- CREATE TABLE a (id UUID)\n/* CREATE TABLE b (id UUID) */\n" +
				"COMMENT ON TABLE fixture_samples IS 'CREATE TABLE c';")

			assert.Empty(t, got)
		})
	})
}

func Test_collectRawSQL(t *testing.T) {
	t.Parallel()

	tables := map[string]bool{"fixture_samples": true, "fixture_labels": true}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出し・補助関数・定数・つないだ文字列のどれに置いた文も、行番号とともに挙げる", func(t *testing.T) {
			t.Parallel()

			got := collectRawSQL(goSource(
				`const find = "SELECT id FROM fixture_labels"`,
				"func f() {",
				`	db.Exec(ctx, "DELETE FROM fixture_samples")`,
				"	waitFor(`",
				"SELECT id",
				"FROM fixture_samples`)",
				`	db.Exec(ctx, "INSERT INTO fixture_samples (id) "+`,
				`		"VALUES ($1)")`,
				"}",
			), "a_test.go", tables)

			assert.Equal(t, []string{
				`a_test.go:1: fixture_labels への生の SQL: const find = "SELECT id FROM fixture_labels"`,
				`a_test.go:3: fixture_samples への生の SQL: db.Exec(ctx, "DELETE FROM fixture_samples")`,
				"a_test.go:4: fixture_samples への生の SQL: waitFor(`",
				`a_test.go:7: fixture_samples への生の SQL: db.Exec(ctx, "INSERT INTO fixture_samples (id) "+`,
			}, got)
		})
	})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメントの中の SQL は挙げない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, collectRawSQL(goSource(`// "DELETE FROM fixture_samples"`, `/* "DELETE FROM fixture_samples" */`), "a_test.go", tables))
		})
	})
}

func Test_accessedTable(t *testing.T) {
	t.Parallel()

	tables := map[string]bool{"fixture_samples": true, "fixture_labels": true}

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SELECTが触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id FROM fixture_samples", tables))
		})

		t.Run("INSERTが触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("INSERT INTO fixture_samples (id) VALUES ($1)", tables))
		})

		t.Run("UPDATEが触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("UPDATE fixture_samples SET name = $1", tables))
		})

		t.Run("DELETEが触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("DELETE FROM fixture_samples", tables))
		})

		t.Run("大文字で書いた文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("select id from FIXTURE_SAMPLES", tables))
		})

		t.Run("スキーマの付いた表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id FROM public.fixture_samples", tables))
		})

		t.Run("引用符の付いた表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable(`SELECT id FROM public."fixture_samples"`, tables))
		})

		t.Run("ONLY の付いた表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id FROM ONLY fixture_samples", tables))
		})

		t.Run("行ロックが触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id FROM fixture_samples WHERE id = $1 FOR UPDATE NOWAIT", tables))
		})

		t.Run("サブクエリの中が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT EXISTS (SELECT 1 FROM fixture_samples)", tables))
		})

		t.Run("CTE の中の更新が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("WITH gone AS (DELETE FROM fixture_samples RETURNING id) SELECT 1", tables))
		})

		t.Run("EXPLAIN の対象が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("EXPLAIN ANALYZE UPDATE fixture_samples SET name = $1", tables))
		})

		t.Run("2 つ目の文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SET LOCAL lock_timeout = '1s'; DELETE FROM fixture_samples", tables))
		})

		t.Run("表を作る文の読み取り元が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("CREATE TABLE copied AS SELECT id FROM fixture_samples", tables))
		})

		t.Run("試験が作った表へ書く文の読み取り元が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("INSERT INTO copied SELECT id FROM fixture_samples", tables))
		})

		t.Run("システムの表と結合した表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT 1 FROM pg_class AS c JOIN fixture_samples AS s ON true", tables))
		})

		t.Run("カンマで結合した 2 つ目の表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT 1 FROM pg_class c, fixture_samples s", tables))
		})

		t.Run("カンマで結合した AS 付きの表の次の表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT 1 FROM pg_class AS c, pg_locks, fixture_samples", tables))
		})

		t.Run("COPY の対象が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("COPY fixture_samples FROM STDIN", tables))
		})

		t.Run("表の名前との間に行コメントを挟む文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id FROM -- 対象\nfixture_samples", tables))
		})

		t.Run("表の名前との間にブロックコメントを挟む文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id FROM /* 対象 */ fixture_samples", tables))
		})

		t.Run("DB の時刻を条件に含む文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("UPDATE fixture_samples SET updated_at = NOW()", tables))
		})

		t.Run("USING から始まる文字列が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("USING fixture_samples WHERE copied.id = fixture_samples.id", tables))
		})

		t.Run("文の途中から始まる文字列が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable(" FROM fixture_samples WHERE id = $1", tables))
		})

		t.Run("システムの列を条件に含む更新が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("UPDATE fixture_samples SET name = $1 WHERE xmin = $2", tables))
		})

		t.Run("システムの列を返す CTE の中の削除が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable(
				"WITH gone AS (DELETE FROM fixture_samples RETURNING ctid) SELECT ctid FROM gone", tables,
			))
		})

		t.Run("システムの列を読む文の次の文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT xmin FROM fixture_labels; DELETE FROM fixture_samples", tables))
		})

		t.Run("システムの列の名前を文字列だけに含む文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id FROM fixture_samples WHERE name = 'xmin'", tables))
		})

		t.Run("名前の一部がシステムの列と同じ列を読む文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT xmin_copy FROM fixture_samples", tables))
		})

		t.Run("システムの列の名前を出力の別名だけに使う文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT id AS xmin FROM fixture_samples", tables))
		})

		t.Run("システムの列を読んで表を作る文が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("SELECT xmin INTO TEMP TABLE copied FROM fixture_samples", tables))
		})

		t.Run("試験が作った表を消す文の USING の表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("DELETE FROM copied USING fixture_samples WHERE copied.id = fixture_samples.id", tables))
		})

		t.Run("USING の 2 つ目の表が触れる表を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "fixture_samples", accessedTable("DELETE FROM copied USING pg_class AS c, fixture_samples", tables))
		})
	})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の文字列では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("", tables))
		})

		t.Run("表の名前が続かない FROM では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT id FROM ", tables))
		})

		t.Run("表を作る文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("CREATE TABLE copied (id UUID REFERENCES fixture_samples (id))", tables))
		})

		t.Run("一時の表を作る文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("CREATE TEMP TABLE fixture_samples (LIKE public.fixture_samples INCLUDING ALL)", tables))
		})

		t.Run("列の型を変える文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("ALTER TABLE copied ALTER COLUMN fixture_samples TYPE text USING fixture_samples::text", tables))
		})

		t.Run("トリガーを作る文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(
				t,
				accessedTable("CREATE TRIGGER skip BEFORE INSERT OR UPDATE ON fixture_samples FOR EACH ROW EXECUTE FUNCTION skip()", tables),
			)
		})

		t.Run("関数の本体では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("CREATE FUNCTION f() RETURNS void LANGUAGE sql AS $$DELETE FROM fixture_samples$$", tables))
		})

		t.Run("SETでは何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SET LOCAL lock_timeout = '1s'", tables))
		})

		t.Run("TRUNCATEでは何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("TRUNCATE fixture_samples CASCADE", tables))
		})

		t.Run("LOCK TABLEでは何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("LOCK TABLE fixture_samples IN SHARE MODE", tables))
		})

		t.Run("SAVEPOINTでは何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SAVEPOINT before_insert", tables))
		})

		t.Run("DB の時刻だけを読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT NOW()", tables))
		})

		t.Run("システムの表を読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT 1 FROM pg_locks WHERE relation = 'fixture_samples'::regclass", tables))
		})

		t.Run("行を書いたトランザクションを読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT s.xmin::text FROM fixture_samples AS s", tables))
		})

		t.Run("行を消したトランザクションを読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT xmax FROM fixture_samples", tables))
		})

		t.Run("行を入れた文の番号を読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("select count(DISTINCT CMIN::text) from fixture_samples", tables))
		})

		t.Run("行を消した文の番号を読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT cmax FROM fixture_samples", tables))
		})

		t.Run("行の位置を読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT ctid FROM fixture_samples", tables))
		})

		t.Run("行の在る表を読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT tableoid::regclass FROM fixture_samples", tables))
		})

		t.Run("結合の列を並べる USINGでは何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT 1 FROM copied JOIN pg_class USING (fixture_samples)", tables))
		})

		t.Run("システムの列に別名を付けて読む文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT xmin AS version FROM fixture_samples", tables))
		})

		t.Run("システムの列を条件に含むサブクエリの文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT (SELECT count(*) FROM fixture_samples WHERE xmin = pg_current_xact_id()::xid)", tables))
		})

		t.Run("試験が作った表へ書く文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("INSERT INTO copied (id) VALUES ($1)", tables))
		})

		t.Run("ほかのスキーマの同じ名前の表では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT id FROM information_schema.fixture_samples", tables))
		})

		t.Run("文字列の中の文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT 'it''s from fixture_samples'", tables))
		})

		t.Run("名前の一部が同じ表では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("SELECT id FROM fixture_samples_archive", tables))
		})

		t.Run("表の名前だけの文字列では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("fixture_samples", tables))
		})

		t.Run("表の名前と同じ語を含む説明の文では何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, accessedTable("fixture_samples から消えた行を返さない", tables))
		})
	})
}
