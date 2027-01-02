package workflowdecl

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-boilerplate/scripts/lib/reporoot"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	checkAlways = `{"name":"always","workflow":"always.yaml","always":"a < b & c"}`
	checkSonar  = `{"name":"Sonar","workflow":"sonarqube.yaml","paths":["**.go"]}`
	checkSQL    = `{"name":"sql-lint","workflow":"sql-lint.yaml","paths":["database/**"]}`
)

var egress = strings.Join([]string{
	"[class.base]",
	`hosts = ["a"]`,
	"",
	`[job."sonarqube.yaml:preflight"]`,
	"classes = []",
	"",
	`[job."sonarqube.yaml:sonarqube"]`,
	`classes = ["mise"]`,
	"extra = [",
	`  "sonarcloud.io",`,
	"]",
	`sudo = "needs docker"`,
	"",
	`[ip."127.0.0.100"]`,
	`reason = "loopback"`,
	"",
	`[job."sql-lint.yaml:sql-lint"]`,
	`classes = ["mise"]`,
	"",
}, "\n")

func write(t *testing.T, root, rel, content string) string {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))

	return name
}

func read(t *testing.T, name string) string {
	t.Helper()

	content, err := os.ReadFile(name) //nolint:gosec // テスト内で組み立てたパス
	require.NoError(t, err)

	return string(content)
}

func Test_Drop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方の正本から宣言を落とし、変わったファイルを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			egressName := write(t, root, egressFile, "[job.\"sonarqube.yaml:sonarqube\"]\nclasses = []\n")
			checksName := write(t, root, checksFile, `{"checks":[`+checkSonar+`]}`)

			changed, err := Drop(root, []string{"scripts", ".github/workflows/sonarqube.yaml"}, false)
			require.NoError(t, err)
			assert.Equal(t, []string{egressFile, checksFile}, changed)
			assert.Empty(t, read(t, egressName))
			assert.Equal(t, strings.Join([]string{`{`, `  "checks": []`, `}`, ``}, "\n"), read(t, checksName))
		})

		t.Run("ドライランでは書き込まず、同じファイルを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			egressName := write(t, root, egressFile, egress)
			checks := `{"checks":[` + checkSonar + `]}`
			checksName := write(t, root, checksFile, checks)

			changed, err := Drop(root, []string{".github/workflows/sonarqube.yaml"}, true)
			require.NoError(t, err)
			assert.Equal(t, []string{egressFile, checksFile}, changed)
			assert.Equal(t, egress, read(t, egressName))
			assert.Equal(t, checks, read(t, checksName))
		})

		t.Run("落とす宣言が無ければ何も返さない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, egressFile, egress)
			write(t, root, checksFile, `{"checks":[`+checkSonar+`]}`)

			changed, err := Drop(root, []string{"docs/sonarqube.yaml", ".github/workflows/absent.yaml"}, false)
			require.NoError(t, err)
			assert.Empty(t, changed)
		})

		t.Run("このリポジトリに、正本が両方ある", func(t *testing.T) {
			t.Parallel()

			dir, err := os.Getwd()
			require.NoError(t, err)
			root, err := reporoot.From(dir)
			require.NoError(t, err)

			assert.FileExists(t, filepath.Join(root, egressFile))
			assert.FileExists(t, filepath.Join(root, checksFile))
		})

		t.Run("正本が無ければ何もしない", func(t *testing.T) {
			t.Parallel()

			changed, err := Drop(t.TempDir(), []string{".github/workflows/sonarqube.yaml"}, false)
			require.NoError(t, err)
			assert.Empty(t, changed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("egress の正本を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, egressFile), 0o750))

			_, err := Drop(root, []string{".github/workflows/sonarqube.yaml"}, false)
			require.ErrorContains(t, err, egressFile+" を読めません")
		})

		t.Run("検査の正本が壊れていれば、書き換えずに失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			name := write(t, root, checksFile, "{")
			declared := write(t, root, egressFile, egress)

			_, err := Drop(root, []string{".github/workflows/sonarqube.yaml"}, false)
			require.ErrorContains(t, err, checksFile+" を書き換えられません")
			assert.Equal(t, "{", read(t, name))
			assert.Equal(t, egress, read(t, declared))
		})
	})
}

func Test_update(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変わる正本だけを書き換えて返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			egressName := write(t, root, egressFile, egress)
			checks := `{"checks":[` + checkAlways + `]}`
			checksName := write(t, root, checksFile, checks)

			changed, err := update(root, []string{"sonarqube.yaml"}, false)
			require.NoError(t, err)
			assert.Equal(t, []string{egressFile}, changed)
			assert.NotContains(t, read(t, egressName), "sonarqube.yaml")
			assert.Equal(t, checks, read(t, checksName))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の正本を読み解けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, checksFile, "{")

			_, err := update(root, []string{"sonarqube.yaml"}, true)
			require.ErrorContains(t, err, unreadableChecks)
		})
	})
}

func Test_workflowNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workflow の置き場所に在るものだけを、ファイル名で返す", func(t *testing.T) {
			t.Parallel()

			got := workflowNames([]string{".github/workflows/a.yaml", "docs/b.yaml", ".github/workflows/sub/c.yaml", "scripts"})
			assert.Equal(t, []string{"a.yaml"}, got)
		})
	})
}

func Test_removeJobs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の workflow の全ジョブの節を落とし、ほかの節は残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, strings.Join([]string{
				"[class.base]",
				`hosts = ["a"]`,
				"",
				`[ip."127.0.0.100"]`,
				`reason = "loopback"`,
				"",
				`[job."sql-lint.yaml:sql-lint"]`,
				`classes = ["mise"]`,
				"",
			}, "\n"), removeJobs(egress, []string{"sonarqube.yaml"}))
		})

		t.Run("複数の workflow の節を落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, strings.Join([]string{
				"[class.base]",
				`hosts = ["a"]`,
				"",
				`[ip."127.0.0.100"]`,
				`reason = "loopback"`,
				"",
			}, "\n"), removeJobs(egress, []string{"sonarqube.yaml", "sql-lint.yaml"}))
		})

		t.Run("節の後ろに続く撤去の印は残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, strings.Join([]string{
				"# marker:begin",
				`[job."sample.yaml:sample"]`,
				"classes = []",
				"# marker:end",
				"",
			}, "\n"), removeJobs(strings.Join([]string{
				`[job."sonarqube.yaml:sonarqube"]`,
				"classes = []",
				"",
				"# marker:begin",
				`[job."sample.yaml:sample"]`,
				"classes = []",
				"# marker:end",
				"",
			}, "\n"), []string{"sonarqube.yaml"}))
		})

		t.Run("節の途中に在る行頭のコメントは、続く値と一緒に落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, strings.Join([]string{
				"# next",
				`[job."sql-lint.yaml:sql-lint"]`,
				"classes = []",
				"",
			}, "\n"), removeJobs(strings.Join([]string{
				`[job."sonarqube.yaml:sonarqube"]`,
				"classes = []",
				"# reason",
				"",
				"extra = [",
				`  "sonarcloud.io",`,
				"]",
				"",
				"# next",
				`[job."sql-lint.yaml:sql-lint"]`,
				"classes = []",
				"",
			}, "\n"), []string{"sonarqube.yaml"}))
		})

		t.Run("ファイルの末尾に在る撤去の印は残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, strings.Join([]string{
				"# marker:end",
				"",
			}, "\n"), removeJobs(strings.Join([]string{
				`[job."sonarqube.yaml:sonarqube"]`,
				"classes = []",
				"# marker:end",
				"",
			}, "\n"), []string{"sonarqube.yaml"}))
		})

		t.Run("名前が途中まで一致するだけの workflow と、宣言の無い workflow では変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, egress, removeJobs(egress, []string{"lint.yaml", "absent.yaml"}))
		})
	})
}

func Test_removeChecks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象の検査だけを落とし、ほかの検査とキーの並びを保って整形する", func(t *testing.T) {
			t.Parallel()

			content := `{"z":1,"checks":[` + checkAlways + "," + checkSonar + "," + checkSQL + `],"a":"<&>"}`

			got, err := removeChecks(content, []string{"sonarqube.yaml", "sql-lint.yaml"})
			require.NoError(t, err)
			assert.Equal(t, strings.Join([]string{
				`{`,
				`  "z": 1,`,
				`  "checks": [`,
				`    {`,
				`      "name": "always",`,
				`      "workflow": "always.yaml",`,
				`      "always": "a < b & c"`,
				`    }`,
				`  ],`,
				`  "a": "<&>"`,
				`}`,
				"",
			}, "\n"), got)
		})

		t.Run("該当が無ければ、整形も含めて本文を変えない", func(t *testing.T) {
			t.Parallel()

			content := `{ "checks":[` + checkAlways + `] }`

			got, err := removeChecks(content, []string{"ways.yaml"})
			require.NoError(t, err)
			assert.Equal(t, content, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := removeChecks("{", nil)
			require.Error(t, err)
		})

		t.Run("checks が配列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := removeChecks(`{"checks":{}}`, nil)
			require.ErrorContains(t, err, "checks が配列ではありません")
		})

		t.Run("checks が null なら、空とみなさずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := removeChecks(`{"checks":null}`, nil)
			require.ErrorIs(t, err, errNoChecks)
		})

		t.Run("検査がオブジェクトでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := removeChecks(`{"checks":["a"]}`, nil)
			require.ErrorContains(t, err, "検査の宣言を読めません")
		})
	})
}

func Test_checksRange(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最上位の checks の値だけを指す", func(t *testing.T) {
			t.Parallel()

			content := `{"nested":{"checks":[1]}, "checks" : [2, 3] , "z":0}`

			at, err := checksRange(content)
			require.NoError(t, err)
			assert.Equal(t, "[2, 3]", content[at.start:at.end])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空", func(t *testing.T) {
			t.Parallel()

			_, err := checksRange(``)
			require.ErrorIs(t, err, io.EOF)
		})

		t.Run("オブジェクトでない", func(t *testing.T) {
			t.Parallel()

			_, err := checksRange(`[]`)
			require.ErrorIs(t, err, errNotObject)
		})

		t.Run("キーが文字列でない", func(t *testing.T) {
			t.Parallel()

			_, err := checksRange(`{1:2}`)
			require.Error(t, err)
		})

		t.Run("値が壊れている", func(t *testing.T) {
			t.Parallel()

			_, err := checksRange(`{"checks":[}`)
			require.Error(t, err)
		})

		t.Run("閉じていない", func(t *testing.T) {
			t.Parallel()

			_, err := checksRange(`{"checks":[]`)
			require.Error(t, err)
		})

		t.Run("後ろに余分な値が在る", func(t *testing.T) {
			t.Parallel()

			_, err := checksRange(`{"checks":[]} {}`)
			require.ErrorIs(t, err, errTrailing)
		})

		t.Run("checks が無い", func(t *testing.T) {
			t.Parallel()

			_, err := checksRange(`{"z":1}`)
			require.ErrorIs(t, err, errNoChecks)
		})
	})
}
