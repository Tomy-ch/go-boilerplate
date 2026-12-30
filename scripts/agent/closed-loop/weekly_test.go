package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	mock_exec "go-boilerplate/pkg/exec/mock"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/weekly"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var errAnswer = xerrors.New("exit status 1")

// answers は、呼び出しの種類ごとの答えです。
type answers struct {
	out      map[string]string
	failures map[string]bool
	calls    []string
}

type writerFunc func(p []byte) (int, error)

func Test_parseWeeklyOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された値をそれぞれの欄に入れる", func(t *testing.T) {
			t.Parallel()

			opts, err := parseWeeklyOptions([]string{"--from", "a", "--to", "b", "--json", "--consolidate", "--consolidation-status"})

			require.NoError(t, err)
			assert.Equal(t, weeklyOptions{from: new("a"), to: new("b"), json: true, consolidate: true, consolidationStatus: true}, opts)
		})

		t.Run("渡されなかった日付はnilにする", func(t *testing.T) {
			t.Parallel()

			opts, err := parseWeeklyOptions(nil)

			require.NoError(t, err)
			assert.Equal(t, weeklyOptions{}, opts)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない引数は使い方の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := parseWeeklyOptions([]string{"--unknown"})

			require.ErrorIs(t, err, errUsage)
		})

		t.Run("日付を忘れて、書き込みを抑える引数が続けば、使い方の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := parseWeeklyOptions([]string{"--consolidate", "--from", "--json"})
			require.ErrorIs(t, err, errUsage)

			_, err = parseWeeklyOptions([]string{"--consolidate", "--to", "--consolidation-status"})
			require.ErrorIs(t, err, errUsage)
		})
	})
}

func Test_runWeekly(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定では集計だけを出し、書き込まず、claudeも呼ばない", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, runWeekly(t.Context(), weeklyOptions{}, env, &out))
			assert.Contains(t, out.String(), "Feedback Issue 1 件\n")
			assert.Equal(t, []string{"origin", "repo", "feedback", "integrations", "worker-sink"}, answers.calls)
		})

		t.Run("gitに、起動元のGIT_の環境変数を渡さない", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)

			require.NoError(t, runWeekly(t.Context(), weeklyOptions{consolidationStatus: true}, launchingClean(t, env), &bytes.Buffer{}))
			assert.Equal(t, []string{"origin", "repo", "common-dir"}, answers.calls)
		})

		t.Run("--jsonを併せると、統合せずに集計を出す", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, runWeekly(t.Context(), weeklyOptions{json: true, consolidate: true}, env, &out))
			assert.True(t, json.Valid(out.Bytes()))
			assert.NotContains(t, answers.calls, "create")
		})

		t.Run("統合すると、claudeの分けた関心ごとに元Issueを閉じ、進み具合を出す", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			env.feed = func(context.Context, string, string, string, ...string) (string, error) {
				return "## 手順\nsources: 1\nkinds: skill\n本文\n", nil
			}

			var out bytes.Buffer

			require.NoError(t, runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, &out))
			assert.Equal(t, []string{
				"origin", "repo", "common-dir", "feedback", "integrations", "integrations", "create", "view", "comment", "close",
			}, answers.calls)
			assert.Equal(t, "\n  統合先 1: 作成済み #900 手順 (元 Issue #1)\n  元 Issue #1: クローズ済み\n", out.String())
		})

		t.Run("ロックを外してから、残す番号、進み具合の順に出す", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = withUnclassified(answers.out["feedback"])
			env.feed = func(context.Context, string, string, string, ...string) (string, error) {
				return "## 手順\nsources: 1\nkinds: skill\n本文\n", nil
			}

			var out bytes.Buffer

			checked := writerFunc(func(p []byte) (int, error) {
				records := window.RecordsIn(answers.out["common-dir"]).Dir
				assert.NoFileExists(t, filepath.Join(records, "consolidation.lock"))
				assert.FileExists(t, filepath.Join(records, "consolidation-v1.json"))

				return out.Write(p)
			})

			require.NoError(t, runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, checked))
			assert.True(t, strings.HasPrefix(out.String(), "統合: 分類が無いので開いたまま残す 1 件 #2\n\n  統合先 1: 作成済み"))
		})

		t.Run("進み具合の表示は、統合の指定が併記されても何も書き込まない", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, runWeekly(t.Context(), weeklyOptions{consolidate: true, json: true, consolidationStatus: true}, env, &out))
			assert.Equal(t, "統合: 保存済みの計画がありません\n", out.String())
			assert.Equal(t, []string{"origin", "repo", "common-dir"}, answers.calls)
			assert.NoDirExists(t, filepath.Join(env.root, ".git"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("答えに公開できない文があれば、統合の計画も書き込みも残さず、理由と次にすることを示して失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			env.feed = func(context.Context, string, string, string, ...string) (string, error) {
				return "## 手順\nsources: 1\nkinds: skill\nDB_PASS=hunter2secret\n", nil
			}

			var out bytes.Buffer

			err := runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, &out)

			require.ErrorContains(t, err, "関心 1 (元 Issue #1) 説明: 秘密に見える")
			require.ErrorContains(t, err, "元 Issue の節を直してください")
			assert.NotContains(t, err.Error()+out.String(), "hunter2secret")
			assert.Equal(t, []string{"origin", "repo", "common-dir", "feedback", "integrations"}, answers.calls)
			assert.NoFileExists(t, filepath.Join(env.root, ".git", "gbp-closed-loop", "consolidation-v1.json"))
		})

		t.Run("リポジトリを確かめられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.failures["repo"] = true

			var out bytes.Buffer

			err := runWeekly(t.Context(), weeklyOptions{}, env, &out)

			require.ErrorContains(t, err, "origin を gh で確認できません")
			assert.Empty(t, out.String())
		})

		t.Run("記録の置き場が分からなければ、統合に進まない", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.failures["common-dir"] = true

			var out bytes.Buffer

			err := runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, &out)

			require.ErrorIs(t, err, errAnswer)
			assert.Empty(t, out.String())
		})

		t.Run("統合の材料を読み切れなければ、claudeにも書き込みにも進まない", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.failures["feedback"] = true

			var out bytes.Buffer

			err := runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, &out)

			require.ErrorIs(t, err, errAnswer)
			assert.Empty(t, out.String())
		})

		t.Run("保存した計画を読めなければ、計画が無いと示さずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["repo"] = `{"url":"https://github.com/example/feedback"}`
			put(t, env.root, ".git/gbp-closed-loop/consolidation-v1.json", "{")

			var out bytes.Buffer

			err := runWeekly(t.Context(), weeklyOptions{consolidationStatus: true}, env, &out)

			require.ErrorContains(t, err, "統合計画の形式が不正です")
			assert.Empty(t, out.String())
		})

		t.Run("人の確認が要る所で止まったら、理由を1行ずつ標準エラーに出して失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.failures["create"] = true
			env.feed = func(context.Context, string, string, string, ...string) (string, error) {
				return "## 手順\nsources: 1\nkinds: skill\n本文\n", nil
			}

			var out, errOut bytes.Buffer

			env.errOut = &errOut

			require.ErrorIs(t, runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, &out), errBlocked)
			assert.True(t, strings.HasPrefix(errOut.String(), "統合先 1 を確認できません: "))
			assert.Equal(t, 1, strings.Count(errOut.String(), "\n"))
			assert.Contains(t, out.String(), "作成結果未確定")
		})

		t.Run("進み具合を出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, _ := weeklyEnvironment(t)

			require.ErrorIs(t, runWeekly(t.Context(), weeklyOptions{consolidationStatus: true}, env, brokenWriter{}), errBrokenWriter)
		})

		t.Run("統合に失敗しても、開いたまま残す番号は示す", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = withUnclassified(answers.out["feedback"])
			env.feed = func(context.Context, string, string, string, ...string) (string, error) { return "", errAnswer }

			var out bytes.Buffer

			require.ErrorIs(t, runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, &out), errAnswer)
			assert.Contains(t, out.String(), "統合: 分類が無いので開いたまま残す 1 件 #2")
		})

		t.Run("中断したら、出力の読み手を待たずに終わる", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = withUnclassified(answers.out["feedback"])
			ctx, cancel := context.WithCancel(t.Context())
			env.feed = func(context.Context, string, string, string, ...string) (string, error) {
				cancel()

				return "", errAnswer
			}

			var out bytes.Buffer

			require.ErrorIs(t, runWeekly(ctx, weeklyOptions{consolidate: true}, env, &out), errAnswer)
			assert.Empty(t, out.String())
		})

		t.Run("統合するものが無くても、中断していれば書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = strings.Replace(answers.out["feedback"], "feedback/skill", "other", 1)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			var out bytes.Buffer

			require.ErrorIs(t, runWeekly(ctx, weeklyOptions{consolidate: true}, env, &out), context.Canceled)
			assert.Empty(t, out.String())
		})

		t.Run("残す番号を出力できなければ、統合を終えてから失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = withUnclassified(answers.out["feedback"])
			env.feed = func(context.Context, string, string, string, ...string) (string, error) {
				return "## 手順\nsources: 1\nkinds: skill\n本文\n", nil
			}

			require.ErrorIs(t, runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, brokenWriter{}), errBrokenWriter)
			assert.Equal(t, "close", answers.calls[len(answers.calls)-1])
		})

		t.Run("統合の結果を出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = "[[]]"

			require.ErrorIs(t, runWeekly(t.Context(), weeklyOptions{consolidate: true}, env, brokenWriter{}), errBrokenWriter)
		})
	})
}

func Test_summarize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSONでは、記号を変えずに集計をそのまま出す", func(t *testing.T) {
			t.Parallel()

			env, _ := weeklyEnvironment(t)

			var out bytes.Buffer

			require.NoError(t, summarize(t.Context(), weeklyOptions{json: true}, env, connect(t, env), &out))

			var got weekly.Report
			require.NoError(t, json.Unmarshal(out.Bytes(), &got))
			assert.Equal(t, 1, got.Issues)
			assert.Equal(t, []int{1}, got.Clusters[0].Issues)
			assert.NotContains(t, out.String(), "手順を直す")
		})

		t.Run("PRの時刻を読めなければ、理由を標準エラーに出し、ほかの集計は出す", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = strings.Replace(answers.out["feedback"], "client: claude", `client: claude\npr: 11`, 1)
			answers.failures["pulls"] = true

			var out, errOut bytes.Buffer

			env.errOut = &errOut

			require.NoError(t, summarize(t.Context(), weeklyOptions{}, env, connect(t, env), &out))
			assert.Contains(t, out.String(), "PR の時刻を読めなかった")
			assert.Contains(t, errOut.String(), "closed-loop: PR の時刻を読めません: ")
		})

		t.Run("PRの時刻を読めなければ、JSONでは待ちをnullにする", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = strings.Replace(answers.out["feedback"], "client: claude", `client: claude\npr: 11`, 1)
			answers.failures["pulls"] = true

			var out bytes.Buffer

			require.NoError(t, summarize(t.Context(), weeklyOptions{json: true}, env, connect(t, env), &out))

			var got map[string]any
			require.NoError(t, json.Unmarshal(out.Bytes(), &got))
			assert.EqualValues(t, 1, got["issues"])
			assert.Equal(t, true, got["pullRequestsUnreadable"])
			assert.Contains(t, got, "waitDominated")
			assert.Nil(t, got["waitDominated"])
		})

		t.Run("3ページ目の201件目まで集計する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = threePages(answers.out["feedback"])

			var out bytes.Buffer

			require.NoError(t, summarize(t.Context(), weeklyOptions{}, env, connect(t, env), &out))
			assert.Contains(t, out.String(), "Feedback Issue 201 件\n")
		})

		t.Run("専用Issueの観測を終了日の週に集計する", func(t *testing.T) {
			t.Parallel()
			env, answers := weeklyEnvironment(t)
			observation := issue.Observation{
				WindowID: "w1", Client: "claude", Kind: "cluster-worker", ToolCalls: new(3),
				ClosedAt: new(time.Date(2026, time.September, 2, 0, 0, 0, 0, time.UTC).Unix()),
			}
			comment := map[string]string{"body": issue.WorkerCommentPrefix + observation.Block(), "author_association": "OWNER"}
			raw, err := json.Marshal([][]map[string]string{{comment}, {comment}})
			require.NoError(t, err)
			answers.out["worker-sink"] = `[[{"number":41,"body":"<!-- closed-loop-worker-sink:v1 -->\n集計"}]]`
			answers.out["worker-comments"] = string(raw)

			var out bytes.Buffer
			require.NoError(t, summarize(t.Context(), weeklyOptions{}, env, connect(t, env), &out))
			assert.Contains(t, out.String(), "Feedback Issue 1 件\n")
			assert.Contains(t, out.String(), "worker の観測 1 件（ツール計測あり 1 件） ツール呼び出し 3 件")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測の一覧を読み切れなければ、集計を出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.failures["feedback"] = true

			var out bytes.Buffer

			err := summarize(t.Context(), weeklyOptions{}, env, connect(t, env), &out)

			require.Error(t, err)
			require.ErrorContains(t, err, "gh api")
			assert.Empty(t, out.String())
		})

		t.Run("観測の一覧のJSONが壊れていれば、集計を出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = `[[{"number":1,`

			var out bytes.Buffer

			err := summarize(t.Context(), weeklyOptions{}, env, connect(t, env), &out)

			require.Error(t, err)
			require.ErrorContains(t, err, "unexpected")
			assert.Empty(t, out.String())
		})

		t.Run("統合の一覧を読み切れなければ、集計を出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.failures["integrations"] = true

			var out bytes.Buffer

			err := summarize(t.Context(), weeklyOptions{}, env, connect(t, env), &out)

			require.Error(t, err)
			require.ErrorContains(t, err, "gh api")
			assert.Empty(t, out.String())
		})

		t.Run("閉じた理由の無いIssueがあれば、集計を出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = strings.Replace(answers.out["feedback"], `"state":"open"`, `"state":"closed"`, 1)

			var out bytes.Buffer

			err := summarize(t.Context(), weeklyOptions{}, env, connect(t, env), &out)

			require.Error(t, err)
			require.ErrorContains(t, err, "#1")
			assert.Empty(t, out.String())
		})

		t.Run("終わっていない日を含む期間は、GitHubを読まずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			github := connect(t, env)
			answers.calls = nil

			require.Error(t, summarize(t.Context(), weeklyOptions{to: new("2999-01-01")}, env, github, &bytes.Buffer{}))
			assert.Empty(t, answers.calls)
		})

		t.Run("集計を出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, _ := weeklyEnvironment(t)

			require.ErrorIs(t, summarize(t.Context(), weeklyOptions{}, env, connect(t, env), brokenWriter{}), errBrokenWriter)
		})
	})
}

func Test_askConcerns(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("道具を使わせず、リポジトリの外で、標準入力から材料を渡す", func(t *testing.T) {
			t.Parallel()

			env, _ := weeklyEnvironment(t)

			var dir, input string

			var command []string

			env.feed = func(ctx context.Context, d, in, name string, args ...string) (string, error) {
				dir, input, command = d, in, append([]string{name}, args...)
				deadline, ok := ctx.Deadline()
				assert.True(t, ok)
				assert.LessOrEqual(t, time.Until(deadline), summaryTimeout)

				return "## 手順\nsources: 1\nkinds: skill\n本文\n", nil
			}

			got, err := askConcerns(t.Context(), env, connect(t, env), &bytes.Buffer{})

			require.NoError(t, err)
			assert.Equal(t, []weekly.Concern{{Title: "手順", Body: "本文", Sources: []int{1}, Kinds: []issue.Kind{issue.KindSkill}}}, got)
			assert.Equal(t, os.TempDir(), dir)
			assert.Contains(t, input, "手順を直す")
			assert.NotContains(t, strings.Join(command, " "), "手順を直す")
			assert.Equal(t, []string{
				"claude", "-p", "--model", "sonnet", "--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence",
			}, command)
		})

		t.Run("分類の無い観測は材料にせず、開いたまま残すと示す", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = strings.Replace(answers.out["feedback"], "feedback/skill", "other", 1)

			var out bytes.Buffer

			got, err := askConcerns(t.Context(), env, connect(t, env), &out)

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.Equal(t, "統合: 分類が無いので開いたまま残す 1 件 #1\n", out.String())
		})

		t.Run("3ページ目の201件目だけが開いていれば、それだけを材料にする", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = threePages(answers.out["feedback"])

			var input string

			env.feed = func(_ context.Context, _, in, _ string, _ ...string) (string, error) {
				input = in

				return "## 手順\nsources: 201\nkinds: skill\n本文\n", nil
			}

			got, err := askConcerns(t.Context(), env, connect(t, env), &bytes.Buffer{})

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, 1, strings.Count(input, "## Feedback #"))
			assert.Contains(t, input, "## Feedback #201\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("claudeが失敗したら、関心が無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			env, _ := weeklyEnvironment(t)
			env.feed = func(context.Context, string, string, string, ...string) (string, error) { return "", errAnswer }

			_, err := askConcerns(t.Context(), env, connect(t, env), &bytes.Buffer{})

			require.ErrorIs(t, err, errAnswer)
		})

		t.Run("claudeの答えに関心が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, _ := weeklyEnvironment(t)
			env.feed = func(context.Context, string, string, string, ...string) (string, error) { return "", nil }

			_, err := askConcerns(t.Context(), env, connect(t, env), &bytes.Buffer{})

			require.Error(t, err)
		})

		t.Run("観測を読み切れなければ、claudeを呼ばずに失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.failures["feedback"] = true

			_, err := askConcerns(t.Context(), env, connect(t, env), &bytes.Buffer{})

			require.ErrorIs(t, err, errAnswer)
		})

		t.Run("残すものを示せなければ失敗する", func(t *testing.T) {
			t.Parallel()

			env, answers := weeklyEnvironment(t)
			answers.out["feedback"] = strings.Replace(answers.out["feedback"], "feedback/skill", "other", 1)

			_, err := askConcerns(t.Context(), env, connect(t, env), brokenWriter{})

			require.ErrorIs(t, err, errBrokenWriter)
		})
	})
}

func Test_writeLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行ごとに改行を付けて出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, writeLines(&out, []string{"a", "b"}))
			assert.Equal(t, "a\nb\n", out.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("出力できなければ失敗する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, writeLines(brokenWriter{}, nil), errBrokenWriter)
		})
	})
}

// weeklyEnvironment は、直近の週に作られた、分類と改善案のある Issue #1 だけを持つ合成の GitHub につながります。
func weeklyEnvironment(t *testing.T) (environment, *answers) {
	t.Helper()

	env := environment{
		root: t.TempDir(), now: time.Date(2026, time.September, 8, 0, 0, 0, 0, time.UTC), errOut: &bytes.Buffer{},
		feed: func(context.Context, string, string, string, ...string) (string, error) {
			t.Error("claude を呼んだ")

			return "", errAnswer
		},
	}

	a := &answers{failures: map[string]bool{}, out: map[string]string{
		"origin":       "git@github.com:example/feedback.git",
		"repo":         `{"url":"https://github.com/example/feedback"}`,
		"common-dir":   filepath.Join(env.root, ".git"),
		"integrations": "[[]]",
		"worker-sink":  "[[]]",
		"create":       "https://github.com/example/feedback/issues/900",
		"view":         `{"state":"OPEN","comments":[]}`,
		"feedback": `[[{"number":1,"title":"t","state":"open","state_reason":null,"closed_at":null,` +
			`"created_at":"2026-09-02T00:00:00Z","labels":[{"name":"feedback/skill"}],` +
			"\"body\":\"```yaml closed-loop\\nwindow_id: w1\\nclient: claude\\n```\\n## Suggested Improvement\\n手順を直す\"}]]",
	}}

	answer := func(_ context.Context, _ string, _ []string, name string, args []string) ([]byte, error) {
		call := callKind(name, args)
		a.calls = append(a.calls, call)

		if a.failures[call] {
			return nil, errAnswer
		}

		return []byte(a.out[call]), nil
	}

	gh, git := mock_exec.NewMockRunner(gomock.NewController(t)), mock_exec.NewMockRunner(gomock.NewController(t))
	gh.EXPECT().Output(gomock.Any(), env.root, nil, "gh", gomock.Any()).AnyTimes().DoAndReturn(answer)
	git.EXPECT().Output(gomock.Any(), env.root, nil, "git", gomock.Any()).AnyTimes().DoAndReturn(answer)

	env.runner, env.launch = gh, launching(git)

	return env, a
}

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// withUnclassified は、1 件だけの一覧 single に、分類の無い #2 を足します。
func withUnclassified(single string) string {
	item := strings.TrimSuffix(strings.TrimPrefix(single, "[["), "]]")
	other := strings.Replace(strings.Replace(item, `"number":1,`, `"number":2,`, 1), "feedback/skill", "other", 1)

	return "[[" + item + "," + other + "]]"
}

// threePages は、1 件だけの一覧を、閉じた 200 件の後に開いた #201 が続く 3 ページにします。
func threePages(single string) string {
	open := strings.TrimSuffix(strings.TrimPrefix(single, "[["), "]]")
	closed := strings.Replace(open, `"state":"open","state_reason":null,"closed_at":null`,
		`"state":"closed","state_reason":"completed","closed_at":"2026-09-03T00:00:00Z"`, 1)

	rows := make([]string, 0, 200)
	for number := range cap(rows) {
		rows = append(rows, strings.Replace(closed, `"number":1,`, `"number":`+strconv.Itoa(number+1)+`,`, 1))
	}

	return "[[" + strings.Join(rows[:100], ",") + "],[" + strings.Join(rows[100:], ",") + "],[" +
		strings.Replace(open, `"number":1,`, `"number":201,`, 1) + "]]"
}

func callKind(name string, args []string) string {
	contains := func(part string) bool {
		return slices.ContainsFunc(args, func(arg string) bool { return strings.Contains(arg, part) })
	}

	switch {
	case name == "git" && args[0] == "config":
		return "origin"
	case name == "git":
		return "common-dir"
	case args[0] == "issue":
		return args[1]
	case args[0] == "repo":
		return "repo"
	case contains("/pulls?"):
		return "pulls"
	case contains("labels=feedback-integration"):
		return "integrations"
	case contains("labels=" + issue.WorkerSinkLabel):
		return "worker-sink"
	case contains("/comments?"):
		return "worker-comments"
	default:
		return "feedback"
	}
}

func connect(t *testing.T, env environment) weekly.GitHub {
	t.Helper()

	github, err := weekly.Connect(t.Context(), env.git(t.Context()), env.runner, env.root)
	require.NoError(t, err)

	return github
}
