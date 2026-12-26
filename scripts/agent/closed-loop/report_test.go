package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"go-boilerplate/pkg/exec"
	mock_exec "go-boilerplate/pkg/exec/mock"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/window"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	testDay     = "2026-09-04"
	usedSkill   = `{"timestamp":"2026-09-04T01:00:00Z","type":"assistant","message":{"content":[{"type":"tool_use","name":"Skill","input":{"skill":"used"}}]}}`
	humanPrompt = `{"timestamp":"2026-09-04T01:00:00Z","type":"user","message":{"content":"公開しない合成記録"}}`
)

var errBrokenWriter = xerrors.New("書けない出力")

type brokenWriter struct{}

// newEnvironment は、スキルを 2 つ宣言し、打刻の置き場がまだ無い、一時のリポジトリです。
func newEnvironment(t *testing.T) environment {
	t.Helper()

	root := t.TempDir()
	put(t, root, ".claude/skills/used/SKILL.md", "")
	put(t, root, ".claude/skills/unused/SKILL.md", "")
	put(t, root, ".claude/skills/README.md", "")

	return environment{
		root:   root,
		now:    time.Date(2026, time.September, 5, 0, 0, 0, 0, time.UTC),
		launch: launching(runnerAnswering(t, filepath.Join(root, ".git")+"\n", nil)),
	}
}

// runnerAnswering は、どのコマンドにも同じ答えを返します。
func runnerAnswering(t *testing.T, out string, err error) *mock_exec.MockRunner {
	t.Helper()

	runner := mock_exec.NewMockRunner(gomock.NewController(t))
	runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([]byte(out), err).AnyTimes()

	return runner
}

// launchingClean は、git に渡す環境変数から GIT_ が除かれていることを確かめて、runner を返します。
func launchingClean(t *testing.T, env environment) environment {
	t.Helper()

	next := env.launch
	env.environ = []string{"PATH=/bin", "GIT_DIR=/other"}
	env.launch = func(environ []string, lock *os.File) exec.Runner {
		runner := mock_exec.NewMockRunner(gomock.NewController(t))
		runner.EXPECT().Output(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
			func(ctx context.Context, dir string, extra []string, name string, args []string) ([]byte, error) {
				if name == "git" {
					assert.Equal(t, []string{"PATH=/bin"}, environ)
				}

				return next(environ, lock).Output(ctx, dir, extra, name, args)
			},
		)

		return runner
	}

	return env
}

// launching は、どの環境変数とロックでも runner を返します。
func launching(runner exec.Runner) launcher {
	return func([]string, *os.File) exec.Runner { return runner }
}

func put(t *testing.T, root, name, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(root, 0o750))

	dir, err := os.OpenRoot(root)
	require.NoError(t, err)

	defer func() { assert.NoError(t, dir.Close()) }()

	require.NoError(t, dir.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, dir.WriteFile(name, []byte(content), 0o600))
}

func reported(t *testing.T, env environment, opts reportOptions) string {
	t.Helper()

	var out bytes.Buffer

	opts.from, opts.to = new(testDay), new(testDay)
	require.NoError(t, runReport(t.Context(), opts, env, &out))
	assert.NotContains(t, out.String(), env.root)
	assert.NotContains(t, out.String(), "公開しない合成記録")

	return out.String()
}

func Test_runReport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて読めた記録から、呼ばれたスキルと呼ばれなかったスキルを出す", func(t *testing.T) {
			t.Parallel()

			env := newEnvironment(t)
			put(t, env.root, "logs/skill.jsonl", usedSkill)

			got := reported(t, env, reportOptions{transcripts: new(filepath.Join(env.root, "logs"))})

			assert.Contains(t, got, "claude: 取得完了（読取 1 件")
			assert.Contains(t, got, "    used: 1\n")
			assert.Contains(t, got, "  この期間に呼ばれなかったスキル 1 / 2\n    unused\n")
		})

		t.Run("一部を読めなければ、観測した分だけを出して未使用は決めない", func(t *testing.T) {
			t.Parallel()

			env := newEnvironment(t)
			put(t, env.root, "logs/prompt.jsonl", humanPrompt)
			require.NoError(t, os.Symlink("prompt.jsonl", filepath.Join(env.root, "logs/link.jsonl")))

			got := reported(t, env, reportOptions{transcripts: new(filepath.Join(env.root, "logs"))})

			assert.Contains(t, got, "スキル呼出（観測分） 0 件")
			assert.Contains(t, got, "未使用スキル: 判定できず")
		})

		t.Run("jsonの指定で、打刻された窓も含めて構造のまま出す", func(t *testing.T) {
			t.Parallel()

			env := newEnvironment(t)
			put(t, env.root, ".git/gbp-closed-loop/marks/w1/openedAt", "100\n")

			var got struct {
				Inputs         map[string]map[string]any `json:"inputs"`
				UncalledSkills []string                  `json:"uncalledSkills"`
				Windows        []map[string]any          `json:"windows"`
			}
			require.NoError(t, json.Unmarshal([]byte(reported(t, env, reportOptions{json: true})), &got))

			assert.Equal(t, "not-provided", got.Inputs["claude"]["status"])
			assert.Nil(t, got.UncalledSkills)
			require.Len(t, got.Windows, 1)
			assert.Equal(t, "w1", got.Windows[0]["id"])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間の誤りを、何も出さずに返す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.ErrorContains(t, runReport(t.Context(), reportOptions{from: new("bad")}, newEnvironment(t), &out), "YYYY-MM-DD")
			assert.Empty(t, out.String())
		})

		t.Run("スキルの一覧を読めなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			env := newEnvironment(t)
			env.root = t.TempDir()
			put(t, env.root, ".claude/skills", "")

			require.ErrorIs(t, runReport(t.Context(), reportOptions{}, env, &bytes.Buffer{}), syscall.ENOTDIR)
		})

		t.Run("gitの共通ディレクトリが分からなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			env := newEnvironment(t)
			cause := xerrors.New("exit status 128")
			env.launch = launching(runnerAnswering(t, "", cause))

			require.ErrorIs(t, runReport(t.Context(), reportOptions{}, env, &bytes.Buffer{}), cause)
		})

		t.Run("打刻の置き場を読めなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			env := newEnvironment(t)
			put(t, env.root, ".git/gbp-closed-loop/marks", "")

			err := runReport(t.Context(), reportOptions{}, env, &bytes.Buffer{})

			require.ErrorIs(t, err, syscall.ENOTDIR)
			require.ErrorContains(t, err, "打刻の置き場")
		})

		t.Run("出力に書けなければエラーを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, runReport(t.Context(), reportOptions{}, newEnvironment(t), brokenWriter{}), errBrokenWriter)
		})
	})
}

func (brokenWriter) Write([]byte) (int, error) { return 0, errBrokenWriter }

func Test_declaredSkills(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ディレクトリの名前だけを名前順に返す", func(t *testing.T) {
			t.Parallel()

			got, err := declaredSkills(newEnvironment(t).root)

			require.NoError(t, err)
			assert.Equal(t, []string{"unused", "used"}, got)
		})

		t.Run("置き場が無ければ0件とする", func(t *testing.T) {
			t.Parallel()

			got, err := declaredSkills(t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場がディレクトリでなければエラーを返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			put(t, root, ".claude/skills", "")

			_, err := declaredSkills(root)

			require.ErrorIs(t, err, syscall.ENOTDIR)
		})
	})
}

func Test_writeJSON(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測できない指標は欄ごと省き、決められない値はnullで出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			sessions := report.Sessions{
				Summary: report.Summary{ByClient: map[event.Client]int{}, Branches: []string{}, SkillCalls: event.SkillCalls{}},
				Inputs:  report.Inputs{Claude: report.Coverage{Status: report.Complete}, Codex: report.Coverage{Status: report.NotProvided}},
			}

			require.NoError(t, writeJSON(&out, sessions, []window.Window{{ID: "w<1>", Marks: map[string][]int64{"openedAt": {100}}}}))
			assert.Equal(t, strings.TrimPrefix(`
{
  "summary": {
    "period": {
      "from": 0,
      "to": 0
    },
    "sessions": 0,
    "byClient": {},
    "toolCalls": 0,
    "interrupts": 0,
    "compactions": 0,
    "skillCalls": {},
    "branches": []
  },
  "inputs": {
    "claude": {
      "status": "complete",
      "filesRead": 0,
      "filesIncomplete": 0,
      "directoriesUnreadable": 0
    },
    "codex": {
      "status": "not-provided",
      "filesRead": 0,
      "filesIncomplete": 0,
      "directoriesUnreadable": 0
    }
  },
  "uncalledSkills": null,
  "windows": [
    {
      "id": "w<1>",
      "phases": [],
      "totalDurationSec": null,
      "anomalies": [
        {
          "kind": "unclosed",
          "detail": "closedAt が無く、まだ開いているか閉じ損ねている"
        }
      ]
    }
  ]
}
`, "\n"), out.String())
		})

		t.Run("窓が無ければ空の配列にする", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, writeJSON(&out, report.Sessions{UncalledSkills: []string{}}, nil))
			assert.Contains(t, out.String(), `"uncalledSkills": [],`)
			assert.Contains(t, out.String(), `"windows": []`)
			assert.NotContains(t, out.String(), `"skillCalls"`)
		})
	})
}

func Test_sessionsText(t *testing.T) {
	t.Parallel()

	inputs := func(claude, codex report.Status) report.Inputs {
		return report.Inputs{Claude: report.Coverage{Status: claude}, Codex: report.Coverage{Status: codex}}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場の指定が無ければ、その旨を出す", func(t *testing.T) {
			t.Parallel()

			got := sessionsText(report.Sessions{Inputs: inputs(report.NotProvided, report.NotProvided)}, 2)

			assert.Equal(t, `期間 1970-01-01 〜 1970-01-01 (JST)
claude: 指定なし（読取 0 件、欠測ファイル 0 件、読取不能ディレクトリ 0 件）
codex: 指定なし（読取 0 件、欠測ファイル 0 件、読取不能ディレクトリ 0 件）
セッション記録は渡されていません（--transcripts / --codex で指定する）
  未使用スキル: 判定できず
`, got)
		})

		t.Run("期間の両端を、JSTの日付で出す", func(t *testing.T) {
			t.Parallel()

			period, err := report.Resolve(new("2026-09-04"), new("2026-09-10"), time.Unix(0, 0))
			require.NoError(t, err)

			got := sessionsText(report.Sessions{
				Summary: report.Summary{Period: period}, Inputs: inputs(report.NotProvided, report.NotProvided),
			}, 2)

			assert.Contains(t, got, "期間 2026-09-04 〜 2026-09-10 (JST)\n")
		})

		t.Run("すべて読めて活動が無ければ、0件とする", func(t *testing.T) {
			t.Parallel()

			got := sessionsText(report.Sessions{Inputs: inputs(report.NotProvided, report.Complete)}, 2)

			assert.Contains(t, got, "\n対象期間に観測されたセッションは 0 件です\n")
		})

		t.Run("Claudeの記録に欠けがあって活動が無ければ、0件とは言わない", func(t *testing.T) {
			t.Parallel()

			got := sessionsText(report.Sessions{Inputs: inputs(report.Failed, report.NotProvided)}, 2)

			assert.Contains(t, got, "\n対象期間の活動を確認できません（入力に欠測あり）\n")
		})

		t.Run("Codexの記録に欠けがあって活動が無ければ、0件とは言わない", func(t *testing.T) {
			t.Parallel()

			got := sessionsText(report.Sessions{Inputs: inputs(report.Complete, report.Partial)}, 2)

			assert.Contains(t, got, "\n対象期間の活動を確認できません（入力に欠測あり）\n")
		})

		t.Run("活動と、呼ばれなかったスキルを出す", func(t *testing.T) {
			t.Parallel()

			got := sessionsText(report.Sessions{
				Summary:        report.Summary{Sessions: 1, SkillCalls: event.SkillCalls{}},
				Inputs:         inputs(report.Complete, report.NotProvided),
				UncalledSkills: []string{"a", "b"},
			}, 3)

			assert.Contains(t, got, "\nセッション 1 件 ")
			assert.Contains(t, got, "  スキル呼出 0 件 / 0 種\n  この期間に呼ばれなかったスキル 2 / 3\n    a b\n    ※ 呼出ゼロだけでは")
		})

		t.Run("すべて呼ばれていれば、未使用のスキルには触れない", func(t *testing.T) {
			t.Parallel()

			got := sessionsText(report.Sessions{
				Summary: report.Summary{Sessions: 1}, Inputs: inputs(report.Complete, report.NotProvided), UncalledSkills: []string{},
			}, 3)

			assert.NotContains(t, got, "未使用スキル")
			assert.NotContains(t, got, "呼ばれなかったスキル")
		})
	})
}

func Test_coverageText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一部の欠測を、内訳と一緒に出す", func(t *testing.T) {
			t.Parallel()

			got := coverageText("claude", report.Coverage{Status: report.Partial, FilesRead: 3, FilesIncomplete: 2, DirectoriesUnreadable: 1})

			assert.Equal(t, "claude: 一部欠測（読取 3 件、欠測ファイル 2 件、読取不能ディレクトリ 1 件）\n", got)
		})

		t.Run("取得の完了を出す", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, coverageText("codex", report.Coverage{Status: report.Complete}), "codex: 取得完了（")
		})

		t.Run("取得の失敗を出す", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, coverageText("codex", report.Coverage{Status: report.Failed}), "codex: 取得失敗（")
		})
	})
}

func Test_activityText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("観測した件数と失敗率を出す", func(t *testing.T) {
			t.Parallel()

			got := activityText(report.Summary{
				Sessions: 3, ByClient: map[event.Client]int{event.Codex: 1, event.Claude: 2}, Prompts: new(4), ToolCalls: 10,
				Interrupts: 1, Compactions: 2, ToolFailures: new(3), ToolFailureRate: new(0.3), SkillCalls: event.SkillCalls{},
			}, true)

			assert.Equal(t, `
セッション 3 件 {"claude":2,"codex":1}
  人の発話 4 / ツール呼出 10 / 中断 1 / compact 2
  ツール失敗 3 (30.0%)
  スキル呼出 0 件 / 0 種
`, got)
		})

		t.Run("観測できない指標は、0でなくその旨を出す", func(t *testing.T) {
			t.Parallel()

			got := activityText(report.Summary{Sessions: 1, ByClient: map[event.Client]int{event.Codex: 1}}, false)

			assert.Equal(t, `
セッション 1 件 {"codex":1}
  人の発話 観測できず / ツール呼出 0 / 中断 0 / compact 0
  ツール失敗: 観測できず
  スキル呼出: 観測できず
`, got)
		})
	})
}

func Test_percent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("割合が無ければ0とする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "0.0", percent(nil))
		})

		t.Run("ちょうど中間の値は切り上げる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "6.3", percent(new(0.0625)))
		})

		t.Run("中間に届かない値は切り捨てる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "33.3", percent(new(1.0/3)))
		})
	})
}

func Test_skillCallsText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("回数の多い順に8つまで出し、同じ回数は観測した順にする", func(t *testing.T) {
			t.Parallel()

			calls := event.SkillCalls{
				{Name: "z", Count: 1},
				{Name: "a", Count: 1},
				{Name: "top", Count: 5},
				{Name: "b", Count: 1},
				{Name: "c", Count: 1},
				{Name: "d", Count: 1},
				{Name: "e", Count: 1},
				{Name: "f", Count: 1},
				{Name: "ninth", Count: 1},
			}

			assert.Equal(t, `  スキル呼出 13 件 / 9 種
    top: 5
    z: 1
    a: 1
    b: 1
    c: 1
    d: 1
    e: 1
    f: 1
`, skillCallsText(calls, true))
		})

		t.Run("観測が揃っていなければ、観測した分だと示す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "  スキル呼出（観測分） 0 件 / 0 種\n", skillCallsText(event.SkillCalls{}, false))
		})

		t.Run("観測できなければ、その旨を出す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "  スキル呼出: 観測できず\n", skillCallsText(nil, true))
		})
	})
}

func Test_windowsText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区間と、繰り返した打刻と、異常を窓ごとに出す", func(t *testing.T) {
			t.Parallel()

			got := windowsText([]window.Window{
				{ID: "w1", Marks: map[string][]int64{"openedAt": {100}, "commitAt": {150, 160}, "closedAt": {400}}},
				{ID: "w2", Marks: map[string][]int64{"openedAt": {100}}},
			})

			assert.Equal(t, `
窓 2 件
  w1  合計 300s
    openedAt → commitAt: 50s
    commitAt → closedAt: 250s
    commitAt は 2 回打刻されている
  w2
    ⚠ unclosed: closedAt が無く、まだ開いているか閉じ損ねている
`, got)
		})

		t.Run("窓が無ければ何も出さない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, windowsText(nil))
		})
	})
}
