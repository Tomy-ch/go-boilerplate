package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeFile は dir の下に name を作り、その絶対パスを返します。
func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))

	return file
}

// readEvents は、agent が file を Read して result を受け取った 2 件の記録を作ります。
func readEvents(t *testing.T, id, agent, file, result string, isError bool) []string {
	t.Helper()
	parent := "null"
	if agent != "" {
		parent = fmt.Sprintf("%q", agent)
	}
	path, err := json.Marshal(file)
	require.NoError(t, err)
	content, err := json.Marshal(result)
	require.NoError(t, err)

	return []string{
		fmt.Sprintf(`{"type":"assistant","parent_tool_use_id":%s,"message":{"content":[`+
			`{"type":"tool_use","id":%q,"name":"Read","input":{"file_path":%s}}]}}`, parent, id, path),
		fmt.Sprintf(`{"type":"user","parent_tool_use_id":%s,"message":{"content":[`+
			`{"type":"tool_result","tool_use_id":%q,"is_error":%t,"content":%s}]}}`, parent, id, isError, content),
	}
}

func writeTrace(t *testing.T, dir string, events ...string) string {
	t.Helper()

	return writeFile(t, dir, "trace.json", "["+strings.Join(events, ",")+"]")
}

//nolint:paralleltest // 標準ロガーという共有状態を差し替えるため並列化できない
func Test_run(t *testing.T) {
	const cost = `{"type":"result","subtype":"success","total_cost_usd":1.234}`

	previous := log.Writer()
	t.Cleanup(func() { log.SetOutput(previous) })

	t.Run("正常系", func(t *testing.T) {
		t.Run("全文書が最後まで読まれていれば成功し、費用を残す", func(t *testing.T) {
			dir := t.TempDir()
			var output strings.Builder
			log.SetOutput(&output)
			doc := writeFile(t, dir, "docs/a.md", "一\n二\n")
			targets := writeFile(t, dir, "targets.txt", "docs/a.md\n")
			trace := writeTrace(t, dir, append(readEvents(t, "r1", "agent-1", doc, "1\t一\n2\t二", false), cost)...)
			summary := filepath.Join(dir, "summary.md")

			err := run([]string{"-trace", trace, "-targets", targets, "-root", dir}, summary)

			require.NoError(t, err)
			body, err := os.ReadFile(summary) //nolint:gosec // テストが作ったパス
			require.NoError(t, err)
			assert.Contains(t, string(body), "1.23 USD")
			assert.Contains(t, string(body), "1 / 1")
			assert.Contains(t, output.String(), "1 / 1")
		})

		t.Run("対象が 0 件なら、読むべき文書が無いものとして成功する", func(t *testing.T) {
			dir := t.TempDir()
			log.SetOutput(&strings.Builder{})
			targets := writeFile(t, dir, "targets.txt", "")
			summary := filepath.Join(dir, "summary.md")

			err := run([]string{"-trace", writeTrace(t, dir, cost), "-targets", targets, "-root", dir}, summary)

			require.NoError(t, err)
			body, err := os.ReadFile(summary) //nolint:gosec // テストが作ったパス
			require.NoError(t, err)
			assert.Contains(t, string(body), "0 / 0")
		})

		t.Run("対象が 0 件で、除外したファイルと画像だけが読まれていれば成功する", func(t *testing.T) {
			dir := t.TempDir()
			log.SetOutput(&strings.Builder{})
			spec := writeFile(t, dir, "skill/spec.md", "一\n")
			image := writeFile(t, dir, "a.png", "")
			targets := writeFile(t, dir, "targets.txt", "")
			events := append(
				readEvents(t, "r1", "agent-1", spec, "1\t一", false),
				readEvents(t, "r2", "agent-1", image, "", false)...,
			)
			trace := writeTrace(t, dir, append(events, cost)...)

			require.NoError(t, run([]string{"-trace", trace, "-targets", targets, "-root", dir, "-exclude", "skill,out"}, ""))
		})

		t.Run("使い方の表示は失敗にしない", func(t *testing.T) {
			require.NoError(t, run([]string{"-h"}, ""))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("途中までしか読まれていない文書があれば、費用とその行を残して失敗する", func(t *testing.T) {
			dir := t.TempDir()
			var output strings.Builder
			log.SetOutput(&output)
			doc := writeFile(t, dir, "docs/a.md", "公開しない本文\n二\n三\n")
			targets := writeFile(t, dir, "targets.txt", "docs/a.md\n")
			trace := writeTrace(t, dir, append(readEvents(t, "r1", "agent-1", doc, "1\t公開しない本文", false), cost)...)
			summary := filepath.Join(dir, "summary.md")

			err := run([]string{"-trace", trace, "-targets", targets, "-root", dir}, summary)

			require.ErrorIs(t, err, errUnread)
			assert.NotContains(t, err.Error(), "公開しない本文")
			body, err := os.ReadFile(summary) //nolint:gosec // テストが作ったパス
			require.NoError(t, err)
			assert.Contains(t, string(body), "1.23 USD")
			assert.Contains(t, string(body), "`docs/a.md` (2-3)")
			assert.NotContains(t, string(body)+output.String(), "公開しない本文")
		})

		t.Run("記録が無ければ、確認できないことを残して失敗する", func(t *testing.T) {
			dir := t.TempDir()
			log.SetOutput(&strings.Builder{})
			targets := writeFile(t, dir, "targets.txt", "docs/a.md\n")
			summary := filepath.Join(dir, "summary.md")

			err := run([]string{"-trace", filepath.Join(dir, "none.json"), "-targets", targets, "-root", dir}, summary)

			require.ErrorIs(t, err, errTraceUnreadable)
			body, err := os.ReadFile(summary) //nolint:gosec // テストが作ったパス
			require.NoError(t, err)
			assert.Contains(t, string(body), "確認できません")
		})

		t.Run("対象の一覧が無ければ、費用を残して失敗する", func(t *testing.T) {
			dir := t.TempDir()
			log.SetOutput(&strings.Builder{})
			summary := filepath.Join(dir, "summary.md")

			err := run([]string{"-trace", writeTrace(t, dir, cost), "-targets", filepath.Join(dir, "none.txt"), "-root", dir}, summary)

			require.ErrorIs(t, err, os.ErrNotExist)
			body, err := os.ReadFile(summary) //nolint:gosec // テストが作ったパス
			require.NoError(t, err)
			assert.Contains(t, string(body), "1.23 USD")
			assert.Contains(t, string(body), "確認できません")
		})

		t.Run("Read が 1 件も記録されていなければ、費用を残して失敗する", func(t *testing.T) {
			dir := t.TempDir()
			log.SetOutput(&strings.Builder{})
			writeFile(t, dir, "docs/a.md", "一\n二\n")
			targets := writeFile(t, dir, "targets.txt", "docs/a.md\n")
			summary := filepath.Join(dir, "summary.md")

			err := run([]string{"-trace", writeTrace(t, dir, cost), "-targets", targets, "-root", dir}, summary)

			require.ErrorIs(t, err, errUnread)
			body, err := os.ReadFile(summary) //nolint:gosec // テストが作ったパス
			require.NoError(t, err)
			assert.Contains(t, string(body), "1.23 USD")
			assert.Contains(t, string(body), "`docs/a.md` (1-2)")
		})

		t.Run("対象が 0 件なのに文書が読まれていれば、一覧の誤りとして失敗する", func(t *testing.T) {
			dir := t.TempDir()
			log.SetOutput(&strings.Builder{})
			doc := writeFile(t, dir, "docs/a.md", "一\n")
			targets := writeFile(t, dir, "targets.txt", "")
			trace := writeTrace(t, dir, append(readEvents(t, "r1", "agent-1", doc, "1\t一", false), cost)...)

			err := run([]string{"-trace", trace, "-targets", targets, "-root", dir, "-exclude", "skill"}, "")

			require.ErrorIs(t, err, errEmptyTargets)
		})

		t.Run("報告を書けなければ失敗する", func(t *testing.T) {
			dir := t.TempDir()
			log.SetOutput(&strings.Builder{})
			targets := writeFile(t, dir, "targets.txt", "")

			err := run([]string{"-trace", writeTrace(t, dir, cost), "-targets", targets, "-root", dir}, dir)

			require.ErrorIs(t, err, syscall.EISDIR)
		})

		t.Run("未知の引数は失敗する", func(t *testing.T) {
			require.ErrorContains(t, run([]string{"-unknown"}, ""), "failed to parse flags")
		})
	})
}

func Test_loadTargets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空行を除いて 1 行を 1 文書として読む", func(t *testing.T) {
			t.Parallel()
			got, err := loadTargets(writeFile(t, t.TempDir(), "targets.txt", "a.md\n\ndocs/空白 入り.md\n"))

			require.NoError(t, err)
			assert.Equal(t, []string{"a.md", "docs/空白 入り.md"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := loadTargets(filepath.Join(t.TempDir(), "none.txt"))

			require.ErrorIs(t, err, os.ErrNotExist)
		})
	})
}

func Test_loadTrace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数回に分けた Read を、同じサブエージェントの読み取りとして合わせる", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			doc := writeFile(t, dir, "a.md", "一\n二\n")
			events := append(
				readEvents(t, "r1", "agent-1", doc, "1\t一", false),
				readEvents(t, "r2", "agent-1", doc, "2\t二", false)...,
			)

			got, err := loadTrace(writeTrace(t, dir, events...), dir)

			require.NoError(t, err)
			assert.Equal(t, map[string]map[string]reading{
				resolve(dir, doc): {"agent-1": {1: "一", 2: "二"}},
			}, got.readings)
			assert.Nil(t, got.costUSD)
		})

		t.Run("失敗した Read と、呼び出し元のエージェントの Read は数えない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			doc := writeFile(t, dir, "a.md", "一\n")
			events := append(
				readEvents(t, "r1", "agent-1", doc, "1\t一", true),
				readEvents(t, "r2", "", doc, "1\t一", false)...,
			)

			got, err := loadTrace(writeTrace(t, dir, events...), dir)

			require.NoError(t, err)
			assert.Empty(t, got.readings)
		})

		t.Run("相対パスの Read は、root を起点とする文書として数える", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			doc := writeFile(t, dir, "a.md", "一\n")
			want, err := filepath.EvalSymlinks(doc)
			require.NoError(t, err)

			got, err := loadTrace(writeTrace(t, dir, readEvents(t, "r1", "agent-1", "a.md", "1\t一", false)...), dir)

			require.NoError(t, err)
			assert.Equal(t, map[string]map[string]reading{want: {"agent-1": {1: "一"}}}, got.readings)
		})

		t.Run("費用は最後に記録された値を採り、後続の費用の無い記録では消えない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			trace := writeTrace(t, dir,
				`{"type":"result","total_cost_usd":1}`,
				`{"type":"result","total_cost_usd":2}`,
				`{"type":"system"}`,
			)

			got, err := loadTrace(trace, dir)

			require.NoError(t, err)
			require.NotNil(t, got.costUSD)
			assert.InDelta(t, 2, *got.costUSD, 1e-9)
		})

		t.Run("Read 以外のツールの結果は数えない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			trace := writeTrace(t, dir,
				`{"type":"assistant","parent_tool_use_id":"agent-1","message":{"content":[{"type":"tool_use","id":"b1","name":"Bash","input":{}}]}}`,
				`{"type":"user","parent_tool_use_id":"agent-1","message":{"content":[{"type":"tool_result","tool_use_id":"b1","content":"1\t一"}]}}`,
			)

			got, err := loadTrace(trace, dir)

			require.NoError(t, err)
			assert.Empty(t, got.readings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON として壊れている記録は、中身を出さずに失敗する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			_, err := loadTrace(writeFile(t, dir, "trace.json", `[秘`), dir)

			require.ErrorIs(t, err, errTraceUnreadable)
			assert.NotContains(t, err.Error(), "秘")
		})

		t.Run("1 件も記録が無い", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			_, err := loadTrace(writeFile(t, dir, "trace.json", `[]`), dir)

			require.ErrorIs(t, err, errTraceUnreadable)
		})

		t.Run("ファイルが無い", func(t *testing.T) {
			t.Parallel()
			_, err := loadTrace(filepath.Join(t.TempDir(), "none.json"), ".")

			require.ErrorIs(t, err, errTraceUnreadable)
		})
	})
}

func Test_trace_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("桁揃えの空白と本文中のタブを保って取り込み、番号の無い行は捨てる", func(t *testing.T) {
			t.Parallel()
			recorded := trace{readings: map[string]map[string]reading{}}

			recorded.add("/a.md", "agent-1", "     9\t九\n    10\t十\tタブ\n注記")

			assert.Equal(t, map[string]map[string]reading{"/a.md": {"agent-1": {9: "九", 10: "十\tタブ"}}}, recorded.readings)
		})

		t.Run("本文が空の行も、受け取った行として取り込む", func(t *testing.T) {
			t.Parallel()
			recorded := trace{readings: map[string]map[string]reading{}}

			recorded.add("/a.md", "agent-1", "1\t一\n2\t\n3\t三")

			assert.Equal(t, map[string]map[string]reading{"/a.md": {"agent-1": {1: "一", 2: "", 3: "三"}}}, recorded.readings)
		})
	})
}

func Test_blocks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要素の並びを返す", func(t *testing.T) {
			t.Parallel()
			got := blocks(json.RawMessage(`[{"type":"tool_use","id":"r1","name":"Read"}]`))

			require.Len(t, got, 1)
			assert.Equal(t, "r1", got[0].ID)
		})

		t.Run("本文が文字列だけなら空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, blocks(json.RawMessage(`"本文"`)))
		})
	})
}

func Test_text(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列をそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "1\t一", text(json.RawMessage(`"1\t一"`)))
		})

		t.Run("要素の並びは改行でつなぐ", func(t *testing.T) {
			t.Parallel()
			content := `[{"type":"text","text":"1\t一"},{"type":"text","text":"2\t二"}]`

			assert.Equal(t, "1\t一\n2\t二", text(json.RawMessage(content)))
		})

		t.Run("どちらでもなければ空にする", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, text(json.RawMessage(`{"a":1}`)))
		})
	})
}

func Test_resolve(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("相対パス・絶対パス・シンボリックリンクが同じ実体になる", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "AGENTS.md", "一\n")
			require.NoError(t, os.Symlink("AGENTS.md", filepath.Join(dir, "CLAUDE.md")))

			want, err := filepath.EvalSymlinks(file)
			require.NoError(t, err)

			assert.Equal(t, want, resolve(dir, file))
			assert.Equal(t, want, resolve(dir, "AGENTS.md"))
			assert.Equal(t, want, resolve(dir, "CLAUDE.md"))
		})

		t.Run("実在しないパスは整えて返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "/none/a.md", resolve("/none", "docs/../a.md"))
		})
	})
}

func Test_findGaps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全行を受け取っていれば欠けは無い", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "a.md", "一\n二\n三\n")

			got := findGaps(dir, []string{"a.md"}, map[string]map[string]reading{resolve(dir, file): {"agent-1": {1: "一", 2: "二", 3: "三"}}})

			assert.Empty(t, got)
		})

		t.Run("一度も読まれていなければ全行が欠ける", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "a.md", "一\n二\n三\n")

			got := findGaps(dir, []string{"a.md"}, map[string]map[string]reading{resolve(dir, file): nil})

			assert.Equal(t, []gap{{path: "a.md", lines: "1-3"}}, got)
		})

		t.Run("最も多く読んだサブエージェントの欠けを報告する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "a.md", "一\n二\n三\n")
			readings := map[string]reading{"agent-1": {1: "一"}, "agent-2": {1: "一", 2: "二"}}

			got := findGaps(dir, []string{"a.md"}, map[string]map[string]reading{resolve(dir, file): readings})

			assert.Equal(t, []gap{{path: "a.md", lines: "3"}}, got)
		})

		t.Run("サブエージェントをまたいだ断片は足し合わせない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "a.md", "一\n二\n三\n")
			readings := map[string]reading{"agent-1": {1: "一", 2: "二"}, "agent-2": {3: "三"}}

			got := findGaps(dir, []string{"a.md"}, map[string]map[string]reading{resolve(dir, file): readings})

			assert.Equal(t, []gap{{path: "a.md", lines: "3"}}, got)
		})

		t.Run("空の文書は読まれていなくても欠けにならない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "a.md", "")

			got := findGaps(dir, []string{"a.md"}, map[string]map[string]reading{resolve(dir, file): nil})

			assert.Empty(t, got)
		})

		t.Run("改行で終わらない文書の最後の行も照らす", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "a.md", "一\n二")

			got := findGaps(dir, []string{"a.md"}, map[string]map[string]reading{resolve(dir, file): {"agent-1": {1: "一"}}})

			assert.Equal(t, []gap{{path: "a.md", lines: "2"}}, got)
		})

		t.Run("リンク先が読まれていれば、リンクの文書も読まれたとみなす", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := writeFile(t, dir, "AGENTS.md", "一\n")
			require.NoError(t, os.Symlink("AGENTS.md", filepath.Join(dir, "CLAUDE.md")))

			got := findGaps(dir, []string{"CLAUDE.md"}, map[string]map[string]reading{resolve(dir, file): {"agent-1": {1: "一"}}})

			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実物を読めない文書は欠けとして報告し、残りの文書も照らす", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFile(t, dir, "a.md", "一\n")

			got := findGaps(dir, []string{"none.md", "a.md"}, nil)

			assert.Equal(t, []gap{{path: "none.md", lines: "照合できません"}, {path: "a.md", lines: "1"}}, got)
		})
	})
}

func Test_countRead(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数のサブエージェントが読んだファイルも 1 件と数える", func(t *testing.T) {
			t.Parallel()
			readings := map[string]map[string]reading{"/r/a.md": {"agent-1": {1: "一"}, "agent-2": {1: "一"}}}

			assert.Equal(t, 1, countRead("/r", readings, nil))
		})

		t.Run("行の無い結果と、除外したファイルは数えない", func(t *testing.T) {
			t.Parallel()
			readings := map[string]map[string]reading{
				"/r/a.png":      {"agent-1": {}},
				"/r/skill/a.md": {"agent-1": {1: "一"}},
			}

			assert.Zero(t, countRead("/r", readings, []string{"skill"}))
		})
	})
}

func Test_isExcluded(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外したファイル自身と、ディレクトリの配下を除外する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isExcluded("/r", "/r/a.md", []string{"a.md"}))
			assert.True(t, isExcluded("/r", "/r/skill/deep/a.md", []string{"out", "skill"}))
		})

		t.Run("名前の先頭が同じだけの別のファイルは除外しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isExcluded("/r", "/r/skill-notes/a.md", []string{"skill"}))
		})

		t.Run("空の指定は何も除外しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isExcluded("/r", "/r/a.md", []string{""}))
		})
	})
}

func Test_splitLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の本文は行を持たない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, splitLines(""))
		})

		t.Run("末尾の改行は行を増やさない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"一", "二"}, splitLines("一\n二\n"))
		})

		t.Run("末尾の空行は残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"一", ""}, splitLines("一\n\n"))
		})

		t.Run("改行だけなら空の 1 行になる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{""}, splitLines("\n"))
		})
	})
}

func Test_missingLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号も内容も揃っていれば欠けは無い", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, missingLines([]string{"一", "二"}, reading{1: "一", 2: "二"}))
		})

		t.Run("切り詰められた行は欠けになる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{1}, missingLines([]string{"長い一行"}, reading{1: "長い"}))
		})

		t.Run("空の行も受け取っていなければ欠けになる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{2}, missingLines([]string{"一", ""}, reading{1: "一"}))
		})

		t.Run("改行コードの違いは、どちらの側にあっても無視する", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, missingLines([]string{"一\r", "二"}, reading{1: "一", 2: "二\r"}))
		})
	})
}

func Test_ranges(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号が無ければ空にする", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, ranges(nil))
		})

		t.Run("連続する番号だけを範囲にまとめる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "1, 3-5, 9", ranges([]int{1, 3, 4, 5, 9}))
		})
	})
}

func Test_render(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("欠けのある文書をすべて並べる", func(t *testing.T) {
			t.Parallel()
			cost := 18.484

			got := render(5, []gap{{path: "a.md", lines: "1-3"}, {path: "b.md", lines: "7"}}, &cost)

			assert.Contains(t, got, "18.48 USD")
			assert.Contains(t, got, "3 / 5")
			assert.Contains(t, got, "- `a.md` (1-3)\n- `b.md` (7)\n")
		})

		t.Run("費用の記録が無ければ、無いと書く", func(t *testing.T) {
			t.Parallel()
			got := render(1, nil, nil)

			assert.Contains(t, got, "費用: 記録なし")
			assert.NotContains(t, got, "確認できない文書")
		})
	})
}

func Test_renderCost(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("費用を小数第 2 位までの見積もりとして書く", func(t *testing.T) {
			t.Parallel()
			cost := 18.484

			assert.Equal(t, "- 費用: 18.48 USD（ツールによる見積もり）\n", renderCost(&cost))
		})

		t.Run("費用の記録が無ければ、無いと書く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "- 費用: 記録なし\n", renderCost(nil))
		})
	})
}

//nolint:paralleltest // 標準ロガーという共有状態を差し替えるため並列化できない
func Test_publish(t *testing.T) {
	previous := log.Writer()
	t.Cleanup(func() { log.SetOutput(previous) })

	t.Run("正常系", func(t *testing.T) {
		t.Run("宛先があれば、既にある内容の後ろへ追記する", func(t *testing.T) {
			log.SetOutput(&strings.Builder{})
			destination := writeFile(t, t.TempDir(), "summary.md", "前の段\n")

			require.NoError(t, publish(destination, "報告\n"))

			body, err := os.ReadFile(destination) //nolint:gosec // テストが作ったパス
			require.NoError(t, err)
			assert.Equal(t, "前の段\n## graphify document coverage\n\n報告\n\n", string(body))
		})

		t.Run("宛先が無ければログだけに出す", func(t *testing.T) {
			var output strings.Builder
			log.SetOutput(&output)

			require.NoError(t, publish("", "報告"))
			assert.Contains(t, output.String(), "報告")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Run("宛先を開けなければ失敗する", func(t *testing.T) {
			log.SetOutput(&strings.Builder{})

			require.ErrorIs(t, publish(t.TempDir(), "報告"), syscall.EISDIR)
		})
	})
}
