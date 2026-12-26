package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"path/filepath"
	"strings"
	"testing"

	mock_exec "go-boilerplate/pkg/exec/mock"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_homes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Codexの置き場は、指定が無ければホームの下とする", func(t *testing.T) {
			t.Parallel()

			home, codexHome, err := homes(func() (string, error) { return "/home", nil }, "")

			require.NoError(t, err)
			assert.Equal(t, "/home", home)
			assert.Equal(t, "/home/.codex", codexHome)
		})

		t.Run("指定された置き場を絶対パスにする", func(t *testing.T) {
			t.Parallel()

			want, err := filepath.Abs("codex")
			require.NoError(t, err)

			_, codexHome, err := homes(func() (string, error) { return "/home", nil }, "codex")

			require.NoError(t, err)
			assert.Equal(t, want, codexHome)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ホームが分からなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, _, err := homes(func() (string, error) { return "", errAnswer }, "/codex")

			require.ErrorIs(t, err, errAnswer)
		})
	})
}

func Test_environment_git(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの直下でgitを実行し、標準出力を返す", func(t *testing.T) {
			t.Parallel()

			runner := mock_exec.NewMockRunner(gomock.NewController(t))
			runner.EXPECT().Output(t.Context(), "/clone", nil, "git", []string{"status", "-s"}).Return([]byte("M a\n"), nil)

			out, err := environment{root: "/clone", launch: launching(runner)}.git(t.Context())("status", "-s")

			require.NoError(t, err)
			assert.Equal(t, "M a\n", out)
		})

		t.Run("起動元の環境変数が別のリポジトリや設定を指していても、自分のリポジトリを読む", func(t *testing.T) {
			t.Parallel()

			own, other := repositoryOf(t, "own"), repositoryOf(t, "other")
			env := environment{root: own, launch: launch, environ: append(gitEnvironment(),
				"GIT_DIR="+filepath.Join(other, ".git"), "GIT_CONFIG="+filepath.Join(other, ".git", "config"),
			)}

			remote, err := env.git(t.Context())("config", "--local", "--get-all", "remote.origin.url")

			require.NoError(t, err)
			assert.Equal(t, "https://github.com/example/own\n", remote)

			commonDir, err := env.git(t.Context())("rev-parse", "--path-format=absolute", "--git-common-dir")

			require.NoError(t, err)
			assert.Equal(t, filepath.Join(own, ".git")+"\n", commonDir)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gitの失敗をそのまま返す", func(t *testing.T) {
			t.Parallel()

			cause := xerrors.New("exit status 128")

			_, err := environment{launch: launching(runnerAnswering(t, "", cause))}.git(t.Context())("status")

			require.ErrorIs(t, err, cause)
		})
	})
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("reportは報告を出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, run(t.Context(), []string{"report"}, newEnvironment(t), &out))
			assert.Contains(t, out.String(), "セッション記録は渡されていません")
		})

		t.Run("sendは送る予定を出す", func(t *testing.T) {
			t.Parallel()

			env, _ := sendEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, run(t.Context(), []string{"send", "--dry-run"}, env, &out))
			assert.Contains(t, out.String(), "送出予定 1 件")
		})

		t.Run("weeklyは集計を出す", func(t *testing.T) {
			t.Parallel()

			env, _ := weeklyEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, run(t.Context(), []string{"weekly"}, env, &out))
			assert.Contains(t, out.String(), "Feedback Issue 1 件")
		})

		t.Run("reportに渡した期間と置き場と形式が、報告に効く", func(t *testing.T) {
			t.Parallel()

			env := newEnvironment(t)
			put(t, env.root, "logs/inside.jsonl", usedSkill)
			put(t, env.root, "logs/before.jsonl", strings.ReplaceAll(usedSkill, testDay, "2026-09-03"))
			put(t, env.root, "logs/after.jsonl", strings.ReplaceAll(usedSkill, testDay, "2026-09-05"))

			args := []string{"report", "--from", testDay, "--to", testDay, "--transcripts", filepath.Join(env.root, "logs"), "--json"}

			var (
				out bytes.Buffer
				got struct {
					Inputs  map[string]map[string]any `json:"inputs"`
					Summary struct {
						SkillCalls map[string]int `json:"skillCalls"`
					} `json:"summary"`
					UncalledSkills []string `json:"uncalledSkills"`
				}
			)

			require.NoError(t, run(t.Context(), args, env, &out))
			require.NoError(t, json.Unmarshal(out.Bytes(), &got))

			assert.Equal(t, "complete", got.Inputs["claude"]["status"])
			assert.Equal(t, map[string]int{"used": 1}, got.Summary.SkillCalls)
			assert.Equal(t, []string{"unused"}, got.UncalledSkills)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下位コマンドが無ければ使い方の誤りとする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(t.Context(), nil, environment{}, &bytes.Buffer{}), errUsage)
		})

		t.Run("知らない下位コマンドは使い方の誤りとする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(t.Context(), []string{"unknown"}, environment{}, &bytes.Buffer{}), errUsage)
		})

		t.Run("引数の誤りを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(t.Context(), []string{"report", "--unknown"}, environment{}, &bytes.Buffer{}), errUsage)
			require.ErrorIs(t, run(t.Context(), []string{"send", "--unknown"}, environment{}, &bytes.Buffer{}), errUsage)
			require.ErrorIs(t, run(t.Context(), []string{"weekly", "--unknown"}, environment{}, &bytes.Buffer{}), errUsage)
		})
	})
}

func Test_parseReportOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された値をそれぞれの欄に入れる", func(t *testing.T) {
			t.Parallel()

			opts, err := parseReportOptions([]string{"--from", "a", "--to", "b", "--transcripts", "c", "--codex", "d", "--json"})

			require.NoError(t, err)
			assert.Equal(t, reportOptions{from: new("a"), to: new("b"), transcripts: new("c"), codex: new("d"), json: true}, opts)
		})

		t.Run("渡されなかった値はnilにする", func(t *testing.T) {
			t.Parallel()

			opts, err := parseReportOptions(nil)

			require.NoError(t, err)
			assert.Equal(t, reportOptions{}, opts)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の無い引数は使い方の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := parseReportOptions([]string{"--from"})

			require.ErrorIs(t, err, errUsage)
		})

		t.Run("値の代わりに次の引数が続けば、使い方の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := parseReportOptions([]string{"--transcripts", "--json"})

			require.ErrorIs(t, err, errUsage)
		})

		t.Run("余分な引数は、その値を示して使い方の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := parseReportOptions([]string{"--json", "extra"})

			require.ErrorIs(t, err, errUsage)
			require.ErrorContains(t, err, "extra")
		})
	})
}

func Test_optionalString(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡されたときだけ値を入れ、空文字も渡されたものとする", func(t *testing.T) {
			t.Parallel()

			var given, omitted *string

			flags := flag.NewFlagSet("test", flag.ContinueOnError)
			optionalString(flags, "given", &given)
			optionalString(flags, "omitted", &omitted)

			require.NoError(t, flags.Parse([]string{"--given", ""}))
			assert.Equal(t, new(""), given)
			assert.Nil(t, omitted)
		})
	})
}

func Test_parseFlags(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言した引数を読む", func(t *testing.T) {
			t.Parallel()

			flags := flag.NewFlagSet("test", flag.ContinueOnError)
			value := flags.Bool("json", false, "")

			require.NoError(t, parseFlags(flags, []string{"--json"}))
			assert.True(t, *value)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない引数は使い方の誤りとする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, parseFlags(flag.NewFlagSet("test", flag.ContinueOnError), []string{"--x"}), errUsage)
		})

		t.Run("余分な引数は使い方の誤りとする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, parseFlags(flag.NewFlagSet("test", flag.ContinueOnError), []string{"x"}), errUsage)
		})
	})
}

// repositoryOf は、origin が example/name を指す、一時のリポジトリの場所を返します。
func repositoryOf(t *testing.T, name string) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	for _, args := range [][]string{
		{"init", "--quiet", "--template=", dir},
		{"-C", dir, "remote", "add", "origin", "https://github.com/example/" + name},
	} {
		cmd := external(t.Context(), "git", args...)
		cmd.Env = gitEnvironment()
		require.NoError(t, cmd.Run())
	}

	return dir
}
