package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/exec"
	mock_exec "go-boilerplate/pkg/exec/mock"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/reading"
	"go-boilerplate/scripts/agent/closed-loop/send"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// sending は、送出が触れる外側の代わりです。
type sending struct {
	// failed は、失敗させる呼び出しです。
	failed string
	// cause は、failed の呼び出しが返すエラーです。
	cause error
	// calls は、コマンドの名前と最初の引数です。locked は、そのうちロックを渡されたものです。
	calls, locked []string
	// body は、作られた Issue の本文で、prompt は claude への問いです。
	body, prompt string
}

// busyWriter は、書かれると send.ErrBusy を返します。deliver が使用中を示して戻ったことを、エラーで見分けるために使います。
type busyWriter struct{}

func Test_parseSendOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定では要約を付けて送る", func(t *testing.T) {
			t.Parallel()

			opts, err := parseSendOptions(nil)

			require.NoError(t, err)
			assert.Equal(t, sendOptions{}, opts)
		})

		t.Run("渡された値をそれぞれの欄に入れる", func(t *testing.T) {
			t.Parallel()

			opts, err := parseSendOptions([]string{"--transcripts", "/logs", "--dry-run", "--no-summary"})

			require.NoError(t, err)
			assert.Equal(t, sendOptions{transcripts: "/logs", dryRun: true, noSummary: true}, opts)

			opts, err = parseSendOptions([]string{"--retry-unconfirmed", "w1", "--transcripts", "/logs"})

			require.NoError(t, err)
			assert.Equal(t, sendOptions{transcripts: "/logs", retry: "w1"}, opts)
		})

		t.Run("要約だけを見る窓とセッションを読む", func(t *testing.T) {
			t.Parallel()

			opts, err := parseSendOptions([]string{"--preview-summary", "window-1", "session-1"})

			require.NoError(t, err)
			assert.Equal(t, sendOptions{previewWindow: "window-1", previewSession: "session-1"}, opts)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要約だけを見る指定の、過不足とほかの引数との併用を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, sendOptionsError("--preview-summary", "window"), errUsage)
			require.ErrorIs(t, sendOptionsError("--preview-summary", "window", "session", "--dry-run"), errUsage)
			require.ErrorIs(t, sendOptionsError("--dry-run", "--preview-summary", "window", "session"), errUsage)
			require.ErrorIs(t, sendOptionsError("--preview-summary", "../window", "session"), errUsage)
			require.ErrorIs(t, sendOptionsError("--preview-summary", "window", "../session"), errUsage)
			require.ErrorIs(t, sendOptionsError("--preview-summary", "window", "--dry-run"), errUsage)
		})

		t.Run("送り直す窓の、欠落、不正なID、送る予定との併用を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, sendOptionsError("--retry-unconfirmed"), errUsage)
			require.ErrorIs(t, sendOptionsError("--retry-unconfirmed", ""), errUsage)
			require.ErrorIs(t, sendOptionsError("--retry-unconfirmed", "../window"), errUsage)
			require.ErrorIs(t, sendOptionsError("--retry-unconfirmed", "w1", "--dry-run"), errUsage)
		})

		t.Run("記録の置き場の欠落と、知らない引数を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, sendOptionsError("--transcripts"), errUsage)
			require.ErrorIs(t, sendOptionsError("--transcripts", ""), errUsage)
			require.ErrorIs(t, sendOptionsError("--transcripts", "--dry-run"), errUsage)
			require.ErrorIs(t, sendOptionsError("--unknown"), errUsage)
			require.ErrorIs(t, sendOptionsError("extra"), errUsage)
		})
	})
}

func Test_runSend(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要約を付けて起票し、会話の原文を載せない", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, runSend(t.Context(), sendOptions{transcripts: projectsOf(env)}, env, &out))
			assert.Equal(t, "送出 1 件\n", out.String())
			assert.Equal(t, 1, s.count("gh issue"))
			assert.Contains(t, s.body, "\ntool_calls: 1\n")
			assert.Contains(t, s.body, "\n  known: 1\n")
			assert.Contains(t, s.body, "\n## Outcome\n要約できました\n")
			assert.NotContains(t, s.body, "合成の原文")
			assert.Contains(t, s.prompt, "合成の原文")
		})

		t.Run("要約だけを見る指定なら、起票せずに要約を出す", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, runSend(t.Context(), sendOptions{previewWindow: "w1", previewSession: "s1"}, env, &out))
			assert.Contains(t, out.String(), "## Outcome\n\n要約できました\n\n")
			assert.Contains(t, out.String(), "分類候補 skill\n")
			assert.Zero(t, s.count("gh issue"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送出に失敗すれば、確かめる所を示して失敗する", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)
			s.failed = "gh api"

			err := runSend(t.Context(), sendOptions{}, env, &bytes.Buffer{})

			require.ErrorIs(t, err, errAnswer)
			require.ErrorContains(t, err, stopped)
		})

		t.Run("どこで失敗しても、発話、要約の文、子プロセスの出力を、出力にもエラーにも載せない", func(t *testing.T) {
			t.Parallel()

			_, cause := feed(t.Context(), t.TempDir(), "合成の原文", "sh", "-c", "cat; echo 子の出力; echo 子の誤り >&2; exit 1")
			require.Error(t, cause)

			for _, failed := range []string{"", "git ls-tree", "git config", "gh repo", "gh api", "gh label", "gh pr", "gh issue", "claude"} {
				env, s := sendEnvironment(t)
				s.failed, s.cause = failed, cause

				var out bytes.Buffer

				env.errOut = &out

				err := runSend(t.Context(), sendOptions{transcripts: projectsOf(env)}, env, &out)
				require.Condition(t, func() bool { return failed == "" || slices.Contains(s.calls, failed) }, failed)

				shown := fmt.Sprintf("%s%v", out.String(), err)

				for _, hidden := range []string{"合成の原文", "要約できました", "子の出力", "子の誤り"} {
					assert.NotContains(t, shown, hidden, failed)
				}
			}
		})

		t.Run("要約だけを見る指定で失敗しても、送出の失敗とは示さない", func(t *testing.T) {
			t.Parallel()

			env, _ := sendEnvironment(t)

			err := runSend(t.Context(), sendOptions{previewWindow: "w1", previewSession: "s2"}, env, &bytes.Buffer{})

			require.ErrorContains(t, err, "指定した窓とセッションが一致しません")
			assert.NotContains(t, err.Error(), stopped)
		})
	})
}

func Test_deliver(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gitに、起動元のGIT_の環境変数を渡さない", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			require.NoError(t, deliver(t.Context(), sendOptions{}, launchingClean(t, env), &bytes.Buffer{}))
			assert.Contains(t, s.calls, "git rev-parse")
			assert.Contains(t, s.calls, "git config")
		})

		t.Run("送る予定なら、状態を書かず、GitHubにもモデルにも触れない", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, deliver(t.Context(), sendOptions{dryRun: true, transcripts: projectsOf(env)}, env, &out))
			assert.Contains(t, out.String(), "送出予定 1 件\n")
			assert.False(t, slices.ContainsFunc(s.calls, func(call string) bool { return strings.HasPrefix(call, "gh ") || call == "claude" }))
			assert.NoFileExists(t, recordsOf(env).Lock)
			assert.NoFileExists(t, recordsOf(env).Index)
		})

		t.Run("ロックを渡すのは、Issueを作るghだけにする", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			require.NoError(t, deliver(t.Context(), sendOptions{transcripts: projectsOf(env)}, env, &bytes.Buffer{}))
			assert.Equal(t, []string{"gh issue"}, s.locked)
		})

		t.Run("要約しない指定なら、モデルを呼ばない", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			require.NoError(t, deliver(t.Context(), sendOptions{noSummary: true, transcripts: projectsOf(env)}, env, &bytes.Buffer{}))
			assert.Empty(t, s.body)
			assert.Zero(t, s.count("claude"))
		})

		t.Run("送り直すときも、要約しない指定ならモデルを呼ばない", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)
			s.failed = "gh issue"
			put(t, recordsOf(env).Marks, "w1/feedbackNote",
				"kind: skill\n## Suggested Improvement\n保存手順を追加する\n## Evidence\n復元チェックが失敗しました")

			require.NoError(t, deliver(t.Context(), sendOptions{noSummary: true, transcripts: projectsOf(env)}, env, &bytes.Buffer{}))

			s.failed, s.body = "", ""

			retry := sendOptions{retry: "w1", noSummary: true, transcripts: projectsOf(env)}

			env.errOut = busyWriter{}

			require.NoError(t, retryWhileBusy(t, func() error { return deliver(t.Context(), retry, env, &bytes.Buffer{}) }))
			assert.Contains(t, s.body, "保存手順を追加する")
			assert.Zero(t, s.count("claude"))
		})

		t.Run("別の送出が動いていれば、そう示して、何もせずに終える", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			var errOut bytes.Buffer

			env.errOut = &errOut

			lock, err := send.Lock(recordsOf(env))
			require.NoError(t, err)

			defer func() { _ = lock.Close() }()

			require.NoError(t, deliver(t.Context(), sendOptions{}, env, &bytes.Buffer{}))
			assert.Equal(t, send.ErrBusy.Error()+"。\n", errOut.String())
			assert.Zero(t, s.count("gh issue"))
			assert.NoFileExists(t, recordsOf(env).Index)
		})

		t.Run("終わったらロックを放す", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)
			require.NoError(t, deliver(t.Context(), sendOptions{transcripts: projectsOf(env)}, env, &bytes.Buffer{}))
			require.Equal(t, 1, s.count("gh issue"))

			var lock *os.File

			require.NoError(t, retryWhileBusy(t, func() error {
				var err error

				lock, err = send.Lock(recordsOf(env))

				return err
			}))
			require.NoError(t, lock.Close())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送り直す窓が、結果の分からない窓でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			require.ErrorContains(t, deliver(t.Context(), sendOptions{retry: "w1"}, env, &bytes.Buffer{}), "再試行できる未確定の窓")
			assert.Zero(t, s.count("gh issue"))
		})

		t.Run("gitの共通ディレクトリが分からなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)
			s.failed = "git rev-parse"
			require.ErrorIs(t, deliver(t.Context(), sendOptions{}, env, &bytes.Buffer{}), errAnswer)
		})

		t.Run("ロックを取れなければ、GitHubに触れずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)
			require.NoError(t, os.MkdirAll(recordsOf(env).Lock, 0o700))

			require.Error(t, deliver(t.Context(), sendOptions{}, env, &bytes.Buffer{}))
			assert.Zero(t, s.count("gh repo"))
		})
	})
}

func Test_preview(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gitに、起動元のGIT_の環境変数を渡さない", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			opts := sendOptions{previewWindow: "w1", previewSession: "s1"}
			require.NoError(t, preview(t.Context(), opts, launchingClean(t, env), &bytes.Buffer{}))
			assert.Contains(t, s.calls, "git rev-parse")
		})

		t.Run("要約を出し、GitHubに触れず、状態も書かない", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, preview(t.Context(), sendOptions{previewWindow: "w1", previewSession: "s1"}, env, &out))
			assert.Contains(t, out.String(), "要約できました")
			assert.Equal(t, []string{"git rev-parse", "git -C", "git --git-dir", "claude"}, s.calls)
			assert.NoFileExists(t, recordsOf(env).Lock)
			assert.NoFileExists(t, recordsOf(env).Index)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("gitの共通ディレクトリか打刻を読めなければ、確かめる所を示して失敗する", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)
			s.failed = "git rev-parse"
			require.ErrorContains(
				t,
				preview(t.Context(), sendOptions{previewWindow: "w1", previewSession: "s1"}, env, &bytes.Buffer{}),
				notSummarized,
			)

			env, _ = sendEnvironment(t)
			env.root = t.TempDir()
			put(t, env.root, ".git/gbp-closed-loop/marks", "")

			env.launch = func([]string, *os.File) exec.Runner { return runnerAnswering(t, filepath.Join(env.root, ".git"), nil) }
			require.ErrorContains(
				t,
				preview(t.Context(), sendOptions{previewWindow: "w1", previewSession: "s1"}, env, &bytes.Buffer{}),
				notSummarized,
			)
		})

		t.Run("要約できなければ、理由を示して失敗する", func(t *testing.T) {
			t.Parallel()

			env, s := sendEnvironment(t)
			s.failed = "claude"

			err := preview(t.Context(), sendOptions{previewWindow: "w1", previewSession: "s1"}, env, &bytes.Buffer{})
			require.ErrorContains(t, err, string(issue.SummaryFailed))
		})

		t.Run("出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, _ := sendEnvironment(t)

			err := preview(t.Context(), sendOptions{previewWindow: "w1", previewSession: "s1"}, env, brokenWriter{})
			require.ErrorIs(t, err, errBrokenWriter)
		})
	})
}

func Test_summaryText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("節を決めた順に並べ、分類を最後に置く", func(t *testing.T) {
			t.Parallel()

			got := summaryText(reading.Summary{
				Sections: map[string]string{issue.Improvement: "直す", "Outcome": "できた"}, Kinds: []issue.Kind{issue.KindCI, issue.KindSkill},
			})
			assert.Equal(t, "## Outcome\n\nできた\n\n## Suggested Improvement\n\n直す\n\n分類候補 ci, skill\n", got)
		})

		t.Run("分類が無ければ、その行を出さない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "## Outcome\n\nできた\n\n", summaryText(reading.Summary{Sections: map[string]string{"Outcome": "できた"}}))
		})
	})
}

func Test_environment_command(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの直下で実行し、標準出力を返す", func(t *testing.T) {
			t.Parallel()

			runner := mock_exec.NewMockRunner(gomock.NewController(t))
			runner.EXPECT().Output(t.Context(), "/clone", nil, "gh", []string{"repo", "view"}).Return([]byte("a\n"), nil)

			out, err := environment{root: "/clone"}.command(t.Context(), runner, "gh")("repo", "view")

			require.NoError(t, err)
			assert.Equal(t, "a\n", out)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗をそのまま返す", func(t *testing.T) {
			t.Parallel()

			_, err := environment{}.command(t.Context(), runnerAnswering(t, "", errAnswer), "gh")("repo")
			require.ErrorIs(t, err, errAnswer)
		})
	})
}

func Test_environment_source(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場を渡し、GIT_で始まる環境変数を除いてgitを実行する", func(t *testing.T) {
			t.Parallel()

			var environ []string

			env := environment{
				root:      "/clone",
				codexHome: "/codex",
				environ:   []string{"PATH=/bin", "GIT_DIR=/other"},
				launch: func(e []string, lock *os.File) exec.Runner {
					environ = e

					assert.Nil(t, lock)

					return runnerAnswering(t, "ok", nil)
				},
			}

			got := env.source(t.Context(), "/clone/.git", "/projects")

			assert.Equal(t, "/projects", got.ClaudeProjects)
			assert.Equal(t, "/codex", got.CodexHome)
			assert.Equal(t, "/clone/.git", got.CommonDir)
			assert.Equal(t, []string{"PATH=/bin"}, environ)

			out, err := got.Git("status")

			require.NoError(t, err)
			assert.Equal(t, "ok", out)
		})
	})
}

func Test_environment_model(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの外で、道具も設定も渡さず、時間を区切って問う", func(t *testing.T) {
			t.Parallel()

			env := environment{root: "/clone", feed: func(ctx context.Context, dir, input, name string, args ...string) (string, error) {
				deadline, limited := ctx.Deadline()

				assert.True(t, limited)
				assert.WithinDuration(t, time.Now().Add(summaryTimeout), deadline, time.Minute)
				assert.Equal(t, os.TempDir(), dir)
				assert.Equal(t, "材料", input)
				assert.Equal(t, "claude", name)
				assert.Equal(t, []string{
					"-p", "--model", "sonnet", "--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence",
				}, args)

				return "答え", nil
			}}

			got, err := env.model(t.Context())("材料")

			require.NoError(t, err)
			assert.Equal(t, "答え", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗をそのまま返す", func(t *testing.T) {
			t.Parallel()

			env := environment{feed: func(context.Context, string, string, string, ...string) (string, error) { return "", errAnswer }}

			_, err := env.model(t.Context())("材料")
			require.ErrorIs(t, err, errAnswer)
		})
	})
}

func (busyWriter) Write([]byte) (int, error) { return 0, send.ErrBusy }

func (s *sending) count(call string) int {
	count := 0

	for _, c := range s.calls {
		if c == call {
			count++
		}
	}

	return count
}

func sendOptionsError(args ...string) error {
	_, err := parseSendOptions(args)

	return err
}

// retryWhileBusy は、並行するテストのせいで使用中に見えるロックを待ちます。子プロセスは、exec するまで親の記述子の複製を
// 持つので、放したロックもその間は残ります。
func retryWhileBusy(t *testing.T, attempt func() error) error {
	t.Helper()

	var err error

	eventually(t, func() bool {
		err = attempt()

		return !xerrors.Is(err, send.ErrBusy)
	}, "放したはずのロックが使用中のまま")

	return err
}

func projectsOf(env environment) string { return filepath.Join(env.home, ".claude", "projects") }

func recordsOf(env environment) window.Records {
	return window.RecordsIn(filepath.Join(env.root, ".git"))
}

// sendEnvironment は、Claude のセッション s1 の閉じた窓 w1 と、その記録があるリポジトリです。
func sendEnvironment(t *testing.T) (environment, *sending) {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	home := t.TempDir()
	commonDir := filepath.Join(root, ".git")

	for name, content := range map[string]string{
		window.Opened: "100", "commitAt": "150", window.Closed: "200", "claudeSessionId": "s1", "branchObservations": "refs/heads/feature/a\t-\n",
	} {
		put(t, commonDir, filepath.Join("gbp-closed-loop", "marks", "w1", name), content)
	}

	said := map[string]any{"type": "user", "message": map[string]any{"content": "違う、合成の原文です"}}
	used := map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{
		{"type": "tool_use", "name": "Skill", "input": map[string]string{"skill": "known"}},
	}}}

	var log strings.Builder

	for _, line := range []map[string]any{said, used} {
		line["cwd"], line["sessionId"], line["timestamp"] = root, "s1", "1970-01-01T00:02:20Z"
		require.NoError(t, json.NewEncoder(&log).Encode(line))
	}

	put(t, home, ".claude/projects/checkout/s1.jsonl", log.String())

	const url = "https://github.com/team/app"

	s := &sending{cause: errAnswer}
	answers := map[string]string{
		"git rev-parse": commonDir + "\n",
		"git config":    url + ".git\n",
		"git ls-tree":   ".claude/skills/known/SKILL.md\x00",
		"git -C":        root + "\n" + commonDir + "\n" + commonDir + "\n",
		"git --git-dir": "worktree " + root + "\n",
		"gh repo":       `{"url":"` + url + `"}`,
		"gh api":        "[[]]",
		"gh label":      "[]",
		"gh pr":         "[]",
		"gh issue":      url + "/issues/321\n",
		"claude":        "## Outcome\n要約できました\n## Suggested Improvement\n保存手順を追加する\n## Evidence\n復元時の確認が失敗しました\n\nkinds: skill",
	}
	answer := func(call string) (string, error) {
		s.calls = append(s.calls, call)

		if call == s.failed {
			return "", s.cause
		}

		return answers[call], nil
	}

	return environment{
		root: root, home: home, now: time.Unix(1000, 0), errOut: &bytes.Buffer{},
		launch: func(_ []string, lock *os.File) exec.Runner {
			runner := mock_exec.NewMockRunner(gomock.NewController(t))
			runner.EXPECT().Output(gomock.Any(), root, nil, gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
				func(_ context.Context, _ string, _ []string, name string, args []string) ([]byte, error) {
					call := name + " " + args[0]
					if lock != nil {
						s.locked = append(s.locked, call)
					}

					if call == "gh issue" {
						s.body = args[slices.Index(args, "--body")+1]
					}

					out, err := answer(call)

					return []byte(out), err
				},
			)

			return runner
		},
		feed: func(_ context.Context, _, input, name string, _ ...string) (string, error) {
			s.prompt = input

			return answer(name)
		},
	}, s
}
