package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go-boilerplate/scripts/setup/lib/cliargs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	leftover = upstreamName + "\n"
	module   = "example-module"
	api      = module + "-api"
	client   = module + "-client"
	app      = "example-app"
	owner    = "example-org"
	repo     = "example-repo"

	bothClaims = `{"claims":{"aud":["` + api + `","` + client + `"],"azp":"` + client + `"}}`
)

func expected() identity {
	return identity{module: module, repository: "Example-Org/" + repo, app: app}
}

func environment(name string) string {
	want := expected()

	return map[string]string{"MODULE": want.module, "REPOSITORY": want.repository, "APP_NAME": want.app}[name]
}

func sonar(key, organization, name string) string {
	return "sonar.projectKey=" + key + "\nsonar.organization=" + organization + "\nsonar.projectName=" + name + "\n"
}

func mockProvider(mappings string) string {
	return `{"tokenCallbacks":[{"requestMappings":[` + mappings + `]}]}`
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	name := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

// newLocalizedTree は、置き換えが終わって値が揃ったリポジトリを作る。
func newLocalizedTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	deployed := "APP_NAME=" + app + "\n"

	write(t, root, "env/.env", deployed+"AUTH_AUDIENCE="+api+"\n")
	write(t, root, "env/.env.dast", deployed+"AUTH_AUDIENCE="+api+"\n")
	write(t, root, "env/.env.ci", deployed)
	write(t, root, mockConfig, mockProvider(bothClaims))
	write(t, root, runtimeCheck, "curl --data 'client_id="+client+"' \\\n")
	write(t, root, dastWorkflow, "  -d 'client_id="+client+"' \\\n")
	write(t, root, sonarWorkflow, "name: SonarQube\n")
	write(t, root, sonarProperties, sonar("Example-Org_"+repo, owner, repo))

	return root
}

// track は、root の全ファイルを git に載せる。
func track(t *testing.T, root string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "bash", "-c", "git init --quiet && git add --all --force")
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}

	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
}

func newChecker(t *testing.T, dir string) *checker {
	t.Helper()

	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, root.Close()) })

	return &checker{root: root, want: expected()}
}

// passesWithout は、揃った木から rels を消しても通ることを確かめる。
func passesWithout(t *testing.T, rels ...string) {
	t.Helper()

	root := newLocalizedTree(t)
	for _, rel := range rels {
		require.NoError(t, os.Remove(filepath.Join(root, filepath.FromSlash(rel))))
	}

	track(t, root)

	failures, err := check(t.Context(), root, expected())
	require.NoError(t, err)
	assert.Empty(t, failures)
}

// rejects は、揃った木の rel だけを content に変えると、reported を示す 1 件だけを挙げることを確かめる。
func rejects(t *testing.T, rel, content, reported string) {
	t.Helper()

	root := newLocalizedTree(t)
	write(t, root, rel, content)
	track(t, root)

	failures, err := check(t.Context(), root, expected())
	require.NoError(t, err)
	require.Len(t, failures, 1)
	assert.Contains(t, failures[0], reported)
}

func Test_newTool(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("揃っていれば OK とだけ出す", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			track(t, root)

			var stdout bytes.Buffer

			require.NoError(t, newTool(environment)(root, nil, &stdout, io.Discard))
			assert.Equal(t, "localized values: OK\n", stdout.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("違いを 1 行ずつ出して失敗する", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			write(t, root, "env/.env.ci", "APP_NAME=other\n")
			write(t, root, "tool.mk", leftover)
			track(t, root)

			var stdout bytes.Buffer

			require.ErrorIs(t, newTool(environment)(root, nil, &stdout, io.Discard), errMismatch)
			assert.Equal(t, "FAIL: "+upstreamName+" is left in: tool.mk\n"+
				"FAIL: env/.env.ci APP_NAME: want 'example-app', got 'other'\n", stdout.String())
		})

		t.Run("環境変数が足りなければ拒む", func(t *testing.T) {
			t.Parallel()

			err := newTool(func(string) string { return "" })(t.TempDir(), nil, io.Discard, io.Discard)
			require.ErrorIs(t, err, errNoEnv)
		})

		t.Run("引数を拒む", func(t *testing.T) {
			t.Parallel()

			err := newTool(environment)(t.TempDir(), []string{"extra"}, io.Discard, io.Discard)
			require.ErrorIs(t, err, cliargs.ErrCount)
		})

		t.Run("git のリポジトリでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.Error(t, newTool(environment)(t.TempDir(), nil, io.Discard, io.Discard))
		})
	})
}

func Test_check(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値が揃っていれば通す", func(t *testing.T) {
			t.Parallel()

			passesWithout(t)
		})

		t.Run("SonarQube が撤去済みでも通す", func(t *testing.T) {
			t.Parallel()

			passesWithout(t, sonarWorkflow, sonarProperties)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古い名前が残ったファイルを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "tool.mk", leftover, "tool.mk")
		})

		t.Run("発行者の設定が空なら拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, `{"tokenCallbacks":[]}`, mockConfig)
		})

		t.Run("アプリ名の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "env/.env.ci", "APP_NAME=example-module\n", "env/.env.ci APP_NAME")
		})

		t.Run("DAST の client_id の欠落を示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, dastWorkflow, "\n", dastWorkflow+" client_id")
		})

		t.Run("解析の送り先の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, sonarProperties, sonar("Example-Org_"+module, owner, repo), "sonar.projectKey")
		})
	})
}

func Test_checker_checkLeftovers(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追跡していても、作業ツリーに無いファイルとリンクは飛ばす", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "docs/guide.md", leftover)
			require.NoError(t, os.Symlink("docs/guide.md", filepath.Join(root, "link.md")))

			c := newChecker(t, root)
			c.checkLeftovers([]string{"gone.md", "link.md", "docs/guide.md"})
			assert.Empty(t, c.failures)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("古い名前が残ったファイルをすべて挙げる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a.mk", leftover)
			write(t, root, "b.mk", module+"\n")
			write(t, root, "scripts/setup/lib/tool.go", leftover)

			c := newChecker(t, root)
			c.checkLeftovers([]string{"a.mk", "b.mk", "scripts/setup/lib/tool.go"})
			assert.Equal(t, []string{
				upstreamName + " is left in: a.mk", upstreamName + " is left in: scripts/setup/lib/tool.go",
			}, c.failures)
		})
	})
}

func Test_checker_checkEnv(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("env の audience の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "env/.env", "APP_NAME=example-app\nAUTH_AUDIENCE=other-api\n", "env/.env AUTH_AUDIENCE")
		})

		t.Run("DAST の env の audience の欠落を示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, "env/.env.dast", "APP_NAME=example-app\n", "env/.env.dast AUTH_AUDIENCE")
		})

		t.Run("追跡している env が 1 つも無ければ拒む", func(t *testing.T) {
			t.Parallel()

			c := newChecker(t, newLocalizedTree(t))
			c.checkEnv(nil)
			assert.Equal(t, []string{"env/.env* が 1 つもありません"}, c.failures)
		})
	})
}

func Test_checker_checkMockProvider(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("発行者の aud の不足を示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, mockProvider(`{"claims":{"aud":["`+client+`"],"azp":"`+client+`"}}`), "mock provider aud")
		})

		t.Run("発行者の aud が並びでなければ拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, mockProvider(`{"claims":{"aud":"`+api+`","azp":"`+client+`"}}`), "mock provider aud")
		})

		t.Run("発行者の aud の要素が並びなら拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, mockProvider(`{"claims":{"aud":[["`+api+`"],"`+client+`"],"azp":"`+client+`"}}`), "mock provider aud")
		})

		t.Run("発行者の azp の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, mockProvider(`{"claims":{"aud":["`+api+`","`+client+`"],"azp":"`+api+`"}}`), "mock provider azp")
		})

		t.Run("2 つ目の対応だけ azp が無い設定を拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, mockProvider(bothClaims+`,{"claims":{"aud":["`+api+`","`+client+`"]}}`), "mock provider azp")
		})

		t.Run("形の違う設定を拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, mockConfig, `{}`, "tokenCallbacks")
		})

		t.Run("設定が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, mockConfig)))

			c := newChecker(t, root)
			c.checkMockProvider()
			require.Len(t, c.failures, 1)
			assert.Contains(t, c.failures[0], mockConfig+" を読めません")
		})
	})
}

func Test_checker_checkClientIDs(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ローカルの確認の client_id の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, runtimeCheck, "curl --data \"client_id=other-client\"\n", runtimeCheck+" client_id")
		})

		t.Run("client_id の後ろの余分な文字を拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, dastWorkflow, "-d 'client_id="+client+"%20'\n", dastWorkflow+" client_id")
		})
	})
}

func Test_checker_checkSonar(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解析の組織の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, sonarProperties, sonar("Example-Org_"+repo, "other", repo), "sonar.organization")
		})

		t.Run("解析の表示名の違いを示して拒む", func(t *testing.T) {
			t.Parallel()

			rejects(t, sonarProperties, sonar("Example-Org_"+repo, owner, module), "sonar.projectName")
		})

		t.Run("解析の設定だけが無ければ拒む", func(t *testing.T) {
			t.Parallel()

			root := newLocalizedTree(t)
			require.NoError(t, os.Remove(filepath.Join(root, sonarProperties)))

			c := newChecker(t, root)
			c.checkSonar()
			require.NotEmpty(t, c.failures)
			assert.Contains(t, c.failures[0], sonarProperties+" を読めません")
		})
	})
}

func Test_checker_expect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値が合えば何も挙げない", func(t *testing.T) {
			t.Parallel()

			c := newChecker(t, newLocalizedTree(t))
			c.expect("env/.env", "APP_NAME", app, values("APP_NAME="))
			assert.Empty(t, c.failures)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期待した値と、在った値を示す", func(t *testing.T) {
			t.Parallel()

			c := newChecker(t, newLocalizedTree(t))
			c.expect("env/.env", "APP_NAME", "other", values("APP_NAME="))
			assert.Equal(t, []string{"env/.env APP_NAME: want 'other', got 'example-app'"}, c.failures)
		})
	})
}

func Test_checker_read(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文を返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "a.txt", "本文\n")

			content, ok := newChecker(t, root).read("a.txt")
			assert.True(t, ok)
			assert.Equal(t, "本文\n", content)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めなければ、名前を挙げる", func(t *testing.T) {
			t.Parallel()

			c := newChecker(t, t.TempDir())

			_, ok := c.read("gone.txt")
			assert.False(t, ok)
			require.Len(t, c.failures, 1)
			assert.Contains(t, c.failures[0], "gone.txt を読めません")
		})
	})
}

func Test_keepsUpstreamName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置換しないと決めた場所は残してよい", func(t *testing.T) {
			t.Parallel()

			assert.True(t, keepsUpstreamName("docs/guide.md"))
			assert.True(t, keepsUpstreamName("scripts/setup/README.md"))
			assert.True(t, keepsUpstreamName("scripts/setup/tool.ts"))
			assert.True(t, keepsUpstreamName("internal/api.gen.go"))
			assert.True(t, keepsUpstreamName("internal/query.sql.go"))
			assert.True(t, keepsUpstreamName("internal/clock_mock.go"))
			assert.True(t, keepsUpstreamName("internal/mock/mock_clock.go"))
			assert.True(t, keepsUpstreamName("openapi/openapi.gen.yaml"))
			assert.True(t, keepsUpstreamName(".codex/scripts/gh-pr-merge.sh"))
			assert.True(t, keepsUpstreamName(".codex/rules/github.rules"))
		})

		t.Run("ほかのファイルには残せない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, keepsUpstreamName("internal/api.go"))
			assert.False(t, keepsUpstreamName("internal/docs/guide.md"))
			assert.False(t, keepsUpstreamName("openapi.gen.yaml"))
			assert.False(t, keepsUpstreamName("mock_clock.txt"))
			assert.False(t, keepsUpstreamName("scripts/setup/lib/tool.go"))
			assert.False(t, keepsUpstreamName("scripts/setup/lib/tool.gen.go"))
		})
	})
}

func Test_values(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行頭が合う行の続きだけをつなぐ", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "1\n2", values("A=")("A=1\nB=9\n A=9\nA=2\n"))
		})

		t.Run("末尾の空の値は落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "1", values("A=")("A=1\nA=\n"))
		})

		t.Run("無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, values("A=")("B=1\n"))
		})
	})
}

func Test_clientIDs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符か空白の手前までを、行ごとに返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a\nb\nc", clientIDs("client_id=a'\nclient_id=b\" \nx\nclient_id=c d\n"))
		})

		t.Run("1 行に 2 つ在れば、後ろを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "b", clientIDs("client_id=a client_id=b\n"))
		})
	})
}

func Test_mockClaims(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての対応の claims を返す", func(t *testing.T) {
			t.Parallel()

			claims, err := mockClaims(mockProvider(`{"claims":{"azp":"a"}},{"claims":{"azp":"b"}}`))
			require.NoError(t, err)
			assert.Equal(t, []map[string]any{{"azp": "a"}, {"azp": "b"}}, claims)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON でなければ拒む", func(t *testing.T) {
			t.Parallel()

			_, err := mockClaims("{")
			require.Error(t, err)
		})

		t.Run("claims の無い対応を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := mockClaims(mockProvider(`{}`))
			require.ErrorIs(t, err, errShape)
		})

		t.Run("requestMappings の無い発行者を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := mockClaims(`{"tokenCallbacks":[{}]}`)
			require.ErrorIs(t, err, errShape)
		})

		t.Run("大文字と小文字だけが違うキーを拒む", func(t *testing.T) {
			t.Parallel()

			_, err := mockClaims(`{"TokenCallbacks":[]}`)
			require.ErrorIs(t, err, errShape)
		})
	})
}

func Test_objects(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オブジェクトの並びを返す", func(t *testing.T) {
			t.Parallel()

			found, err := objects(map[string]any{"a": []any{map[string]any{"b": "c"}}}, "a")
			require.NoError(t, err)
			assert.Equal(t, []map[string]any{{"b": "c"}}, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("並びでなければ、キーを示して拒む", func(t *testing.T) {
			t.Parallel()

			_, err := objects(map[string]any{"a": "b"}, "a")
			require.ErrorIs(t, err, errShape)
			require.ErrorContains(t, err, "a")
		})

		t.Run("オブジェクトでない要素を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := objects(map[string]any{"a": []any{"b"}}, "a")
			require.ErrorIs(t, err, errShape)
		})
	})
}
