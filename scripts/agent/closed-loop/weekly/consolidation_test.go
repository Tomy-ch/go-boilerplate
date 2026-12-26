package weekly

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	// beforeDelivery は GitHub に届く前の失敗、afterDelivery は届いた後に応答だけを失う失敗です。
	beforeDelivery = "before"
	afterDelivery  = "after"
)

// savedContext は、計画に stage が保存されると、saved を呼んで終わるコンテキストです。
type savedContext struct {
	context.Context //nolint:containedctx // Err だけを差し替えて、渡されたコンテキストに重ねる

	cancel context.CancelFunc
	saved  func()
	file   string
	stage  stage
}

type hubIssue struct {
	comments []string
	closed   bool
}

// hub は、書き込みを覚えている合成の GitHub です。faults は、calls に残る呼び出しの名前で失敗を指定します。
type hub struct {
	issues       map[int]*hubIssue
	integrations []row
	faults       map[string]string
	before       func(call string)
	calls        []string
}

func TestNewConsolidator(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された置き場を使う", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, testPlan(t, about("A", 1)).save(dir))

			got, err := NewConsolidator(dir, GitHub{url: testURL}).Status()

			require.NoError(t, err)
			assert.Equal(t, "統合計画 "+filepath.Join(dir, planFile), got[0])
		})
	})
}

func TestConsolidator_Status(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計画が無くても、何も書かずにその旨を返す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			c.directory = filepath.Join(c.directory, "none")

			got, err := c.Status()

			require.NoError(t, err)
			assert.Equal(t, []string{"統合: 保存済みの計画がありません"}, got)
			assert.NoDirExists(t, c.directory)
			assert.Empty(t, h.calls)
		})

		t.Run("残っているロックを、持ち主の番号と一緒に示す", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			lock := filepath.Join(c.directory, lockFile)
			require.NoError(t, os.WriteFile(lock, []byte("123\n"), 0o600))

			got, err := c.Status()

			require.NoError(t, err)
			assert.Equal(t, "統合ロック "+lock+" (PID 123)", got[len(got)-1])
		})

		t.Run("ロックを示した後も、ロックはそのまま残り、次の統合は始まらない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			lock := filepath.Join(c.directory, lockFile)
			require.NoError(t, os.WriteFile(lock, []byte("123\n"), 0o600))

			_, err := c.Status()
			require.NoError(t, err)

			owner, err := os.ReadFile(lock) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Equal(t, "123\n", string(owner))

			_, err = c.Run(t.Context(), neverAsked(t))
			require.ErrorIs(t, err, errLocked)
			assert.Empty(t, h.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックの持ち主が書かれていなければ、不明とする", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			require.NoError(t, os.WriteFile(filepath.Join(c.directory, lockFile), nil, 0o600))

			got, err := c.Status()

			require.NoError(t, err)
			assert.Contains(t, got[len(got)-1], "(PID 不明)")
		})

		t.Run("計画を読めなければ、計画が無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			require.NoError(t, os.WriteFile(filepath.Join(c.directory, planFile), []byte("{"), 0o600))

			_, err := c.Status()

			require.ErrorIs(t, err, errPlanShape)
		})

		t.Run("ロックを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			require.NoError(t, os.Mkdir(filepath.Join(c.directory, lockFile), 0o750))

			_, err := c.Status()

			require.ErrorContains(t, err, "統合ロックを読めません")
		})
	})
}

func TestConsolidator_Run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場を作り、すべての統合先を参照するコメントの後で元Issueを閉じ、ロックを外す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			c.directory = filepath.Join(c.directory, "new")

			got, err := c.Run(t.Context(), returning(about("A", 1), about("B", 1)))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"list", "create A", "create B", "view 1", "comment 1", "close 1"}, h.calls)
			assert.True(t, h.issues[1].closed)
			require.Len(t, h.issues[1].comments, 1)
			assert.Contains(t, h.issues[1].comments[0], "#900 #901")
			assert.Equal(t, "  元 Issue #1: クローズ済み", got.Status[2])
			assert.NoFileExists(t, filepath.Join(c.directory, lockFile))
		})

		t.Run("動いている間は、自分の番号を書いたロックを置く", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)

			_, err := c.Run(t.Context(), func() ([]Concern, error) {
				owner, err := os.ReadFile(filepath.Join(c.directory, lockFile))
				require.NoError(t, err)
				assert.Equal(t, strconv.Itoa(os.Getpid())+"\n", string(owner))

				return nil, nil
			})

			require.NoError(t, err)
		})

		t.Run("作成の応答を失ったら、残りの統合先が揃うまで閉じず、再開した時に作り直さない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			h.faults["create A"] = afterDelivery

			got, err := c.Run(t.Context(), returning(about("A", 1), about("B", 1)))

			require.NoError(t, err)
			assert.Len(t, got.Blocked, 1)
			assert.Equal(t, []string{"list", "create A", "create B"}, h.calls)

			h.calls = nil
			got, err = c.Run(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"list", "view 1", "comment 1", "close 1"}, h.calls)
			assert.Len(t, h.integrations, 2)
		})

		t.Run("コメントの応答を失ったら閉じずに止まり、再開した時に、届いていれば投稿し直さない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			h.faults["comment 1"] = afterDelivery

			got, err := c.Run(t.Context(), returning(about("A", 1)))

			require.NoError(t, err)
			assert.Len(t, got.Blocked, 1)
			assert.Equal(t, stageCommenting, savedPlan(t, c).Sources[0].Stage)
			assert.False(t, h.issues[1].closed)

			h.calls = nil
			got, err = c.Run(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"view 1", "close 1"}, h.calls)
			assert.Len(t, h.issues[1].comments, 1)
		})

		t.Run("閉じる応答を失っても、再開した時に、閉じていれば閉じ直さない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			h.faults["close 1"] = afterDelivery

			got, err := c.Run(t.Context(), returning(about("A", 1)))

			require.NoError(t, err)
			assert.Len(t, got.Blocked, 1)
			assert.Equal(t, stageClosing, savedPlan(t, c).Sources[0].Stage)

			h.calls = nil
			got, err = c.Run(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"view 1"}, h.calls)
			assert.Equal(t, stageClosed, savedPlan(t, c).Sources[0].Stage)
		})

		t.Run("コメントと閉じる操作が届かなければ、再開しても確かめられないまま止まる", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1, 2)
			h.faults["comment 1"], h.faults["close 2"] = beforeDelivery, beforeDelivery

			_, err := c.Run(t.Context(), returning(about("A", 1, 2)))
			require.NoError(t, err)

			h.calls = nil
			got, err := c.Run(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Len(t, got.Blocked, 2)
			assert.Equal(t, []string{"view 1", "view 2"}, h.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ロックが残っていれば、GitHubにも関心にも触れず、ロックも消さない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			lock := filepath.Join(c.directory, lockFile)
			require.NoError(t, os.WriteFile(lock, []byte("123\n"), 0o600))

			_, err := c.Run(t.Context(), neverAsked(t))

			require.ErrorIs(t, err, errLocked)
			assert.Empty(t, h.calls)
			assert.FileExists(t, lock)
		})

		t.Run("置き場を作れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			file := filepath.Join(c.directory, "file")
			require.NoError(t, os.WriteFile(file, nil, 0o600))
			c.directory = filepath.Join(file, "sub")

			_, err := c.Run(t.Context(), neverAsked(t))

			require.ErrorContains(t, err, "置き場を作れません")
		})

		t.Run("失敗してもロックを外す", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)

			_, err := c.Run(t.Context(), func() ([]Concern, error) { return nil, errGH })

			require.ErrorIs(t, err, errGH)
			assert.NoFileExists(t, filepath.Join(c.directory, lockFile))
		})

		t.Run("最後の書き込みの間も、同じ置き場の2つ目の統合を始めない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)

			var second error

			h.before = func(call string) {
				if call == "close 1" {
					_, second = c.Run(t.Context(), neverAsked(t))
				}
			}

			_, err := c.Run(t.Context(), returning(about("A", 1)))

			require.NoError(t, err)
			require.ErrorIs(t, second, errLocked)
			assert.Equal(t, []string{"list", "create A", "view 1", "comment 1", "close 1"}, h.calls)
			assert.NoFileExists(t, filepath.Join(c.directory, lockFile))
		})

		t.Run("作成を送る前に中断したら、再開した時に送れる段階を残す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)

			_, err := c.Run(untilSaved(t, c, stageCreating), returning(about("A", 1)))

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, []string{"list"}, h.calls)
			assert.NoFileExists(t, filepath.Join(c.directory, lockFile))

			h.calls = nil
			got, err := c.Run(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"create A", "view 1", "comment 1", "close 1"}, h.calls)
		})

		t.Run("参照コメントを送る前に中断したら、再開した時に送れる段階を残す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)

			_, err := c.Run(untilSaved(t, c, stageCommenting), returning(about("A", 1)))

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, []string{"list", "create A", "view 1"}, h.calls)
			assert.NoFileExists(t, filepath.Join(c.directory, lockFile))

			h.calls = nil
			got, err := c.Run(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"view 1", "comment 1", "close 1"}, h.calls)
		})

		t.Run("閉じる操作を送る前に中断したら、再開した時に送れる段階を残す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)

			_, err := c.Run(untilSaved(t, c, stageClosing), returning(about("A", 1)))

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, []string{"list", "create A", "view 1", "comment 1"}, h.calls)
			assert.NoFileExists(t, filepath.Join(c.directory, lockFile))

			h.calls = nil
			got, err := c.Run(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"view 1", "close 1"}, h.calls)
		})

		t.Run("作成の途中で中断したら、残りの統合先を未着手のまま残し、ロックを外す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			ctx, cancel := context.WithCancel(t.Context())
			h.faults["create A"] = beforeDelivery
			h.before = func(string) {
				if slices.Contains(h.calls, "create A") {
					cancel()
				}
			}

			_, err := c.Run(ctx, returning(about("A", 1), about("B", 1)))

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, []string{"list", "create A"}, h.calls)
			assert.Equal(t, stageCreating, savedPlan(t, c).Destinations[0].Progress.Stage)
			assert.Equal(t, stagePending, savedPlan(t, c).Destinations[1].Progress.Stage)
			assert.NoFileExists(t, filepath.Join(c.directory, lockFile))
		})
	})
}

func TestConsolidator_advance(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保存した計画があれば、関心を求めずに続きを進める", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			require.NoError(t, testPlan(t, about("A", 1)).save(c.directory))

			got, err := c.advance(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"create A", "view 1", "comment 1", "close 1"}, h.calls)
		})

		t.Run("保存した計画の、まだ作っていない文を公開できる形に直し、作る前に計画へ残す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			require.NoError(t, testPlan(t, about("@someone", 1)).save(c.directory))

			var saved []string

			h.before = func(call string) {
				if strings.HasPrefix(call, "create") {
					saved = append(saved, savedPlan(t, c).Destinations[0].Concern.Title, savedPlan(t, c).Destinations[0].Concern.Body)
				}
			}

			got, err := c.advance(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, []string{"＠someone", "＠someone の説明"}, saved)
			assert.Equal(t, []string{"create ＠someone", "view 1", "comment 1", "close 1"}, h.calls)
		})

		t.Run("作成を送った後の統合先は、保存したままの文で照合する", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := testPlan(t, about("@someone", 1))
			d := p.Destinations[0]
			d.Progress = progress{Stage: stageCreating}
			require.NoError(t, p.save(c.directory))
			h.integrate(900, "@someone", d.body())

			got, err := c.advance(t.Context(), neverAsked(t))

			require.NoError(t, err)
			assert.Empty(t, got.Blocked)
			assert.Equal(t, progress{Stage: stageCreated, Issue: 900}, savedPlan(t, c).Destinations[0].Progress)
		})

		t.Run("前の計画が終わっていれば、新しい計画を始める", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1, 2)
			require.NoError(t, finished(testPlan(t, about("A", 1))).save(c.directory))

			_, err := c.advance(t.Context(), returning(about("B", 2)))

			require.NoError(t, err)
			assert.Equal(t, []string{"list", "create B", "view 2", "comment 2", "close 2"}, h.calls)
		})

		t.Run("関心が無ければ、計画を作らずにその旨を返す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)

			got, err := c.advance(t.Context(), returning())

			require.NoError(t, err)
			assert.Equal(t, Outcome{Status: []string{"統合: 新しい統合先がありません"}}, got)
			assert.Empty(t, h.calls)
			assert.NoFileExists(t, filepath.Join(c.directory, planFile))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計画を読めなければ、何も書き込まない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := testPlan(t, about("A", 1))
			p.Repository = "https://github.com/example/other"
			require.NoError(t, p.save(c.directory))

			_, err := c.advance(t.Context(), neverAsked(t))

			require.ErrorIs(t, err, errPlanRepository)
			assert.Empty(t, h.calls)
		})

		t.Run("保存した計画に公開できない文が1つでもあれば、ほかの統合先も進めず、計画も変えない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1, 2)
			refused := about("B", 2)
			refused.Body = "DB_PASS=hunter2secret"
			require.NoError(t, testPlan(t, about("@someone", 1), refused).save(c.directory))
			before, err := os.ReadFile(filepath.Join(c.directory, planFile))
			require.NoError(t, err)

			_, err = c.advance(t.Context(), neverAsked(t))

			require.ErrorIs(t, err, errUnpublishable)
			require.ErrorContains(t, err, "統合先 2 (元 Issue #2) 説明: 秘密に見える")
			assert.NotContains(t, err.Error(), "hunter2secret")
			assert.Empty(t, h.calls)
			after, err := os.ReadFile(filepath.Join(c.directory, planFile))
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after))
		})

		t.Run("形式に合わない関心からは、何も書き込まない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)

			_, err := c.advance(t.Context(), returning(about("", 1)))

			require.ErrorIs(t, err, errPlanShape)
			assert.Empty(t, h.calls)
		})

		t.Run("同じ元Issueを参照する統合先が既にあれば、計画を作らずに人へ渡す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			h.integrate(800, "旧", integrationBody(about("旧", 1)))

			got, err := c.advance(t.Context(), returning(about("A", 1)))

			require.NoError(t, err)
			assert.Equal(t, []string{"元 Issue を参照する統合先が既にあります: #800"}, got.Blocked)
			assert.Equal(t, []string{"list"}, h.calls)
			assert.NoFileExists(t, filepath.Join(c.directory, planFile))
		})

		t.Run("既にある統合先を読み切れなければ、何も書き込まない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			h.faults["list"] = beforeDelivery

			_, err := c.advance(t.Context(), returning(about("A", 1)))

			require.ErrorIs(t, err, errGH)
			assert.Equal(t, []string{"list"}, h.calls)
		})

		t.Run("計画を保存できなければ、統合先を作らない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			h.before = func(string) { breakPlan(t, c.directory) }

			_, err := c.advance(t.Context(), returning(about("A", 1)))

			require.ErrorIs(t, err, errPlanWrite)
			assert.Equal(t, []string{"list"}, h.calls)
		})

		t.Run("作成の後に保存できなければ、後の統合先も元Issueも進めない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			require.NoError(t, testPlan(t, about("A", 1), about("B", 1)).save(c.directory))
			h.before = func(string) { breakPlan(t, c.directory) }

			_, err := c.advance(t.Context(), neverAsked(t))

			require.ErrorIs(t, err, errPlanWrite)
			assert.Equal(t, []string{"create A"}, h.calls)
		})

		t.Run("参照コメントの後に保存できなければ、閉じない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			require.NoError(t, testPlan(t, about("A", 1)).save(c.directory))
			h.before = func(call string) {
				if call == "comment 1" {
					breakPlan(t, c.directory)
				}
			}

			_, err := c.advance(t.Context(), neverAsked(t))

			require.ErrorIs(t, err, errPlanWrite)
			assert.Equal(t, []string{"create A", "view 1", "comment 1"}, h.calls)
			assert.False(t, h.issues[1].closed)
		})
	})
}

func TestConsolidator_renew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しい計画を作り、保存する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)

			p, outcome, err := c.renew(t.Context(), returning(about("A", 1, 2)))

			require.NoError(t, err)
			assert.Equal(t, Outcome{}, outcome)
			assert.Equal(t, savedPlan(t, c), p)
			require.Len(t, p.Destinations, 1)
			assert.Equal(t, "A", p.Destinations[0].Concern.Title)
			assert.Equal(t, []int{1, 2}, p.referenced())
		})

		t.Run("統合するものが無ければ、計画を作らずに理由を返す", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)

			p, outcome, err := c.renew(t.Context(), returning())

			require.NoError(t, err)
			assert.Nil(t, p)
			assert.Equal(t, []string{"統合: 新しい統合先がありません"}, outcome.Status)
			assert.NoFileExists(t, filepath.Join(c.directory, planFile))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("関心を読めなければ、計画を作らずに失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)

			p, _, err := c.renew(t.Context(), func() ([]Concern, error) { return nil, errGH })

			require.ErrorIs(t, err, errGH)
			assert.Nil(t, p)
			assert.NoFileExists(t, filepath.Join(c.directory, planFile))
		})
	})
}

func TestConsolidator_previous(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号のどれかを根拠にした統合先だけを返す", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			h.integrate(800, "A", integrationBody(about("A", 1, 2)))
			h.integrate(801, "B", integrationBody(about("B", 3)))

			got, err := c.previous(t.Context(), []int{2, 9})

			require.NoError(t, err)
			assert.Equal(t, []int{800}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			h.faults["list"] = beforeDelivery

			_, err := c.previous(t.Context(), []int{1})

			require.ErrorIs(t, err, errGH)
		})
	})
}

func TestConsolidator_advanceDestinations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成済みを飛ばし、未確定が複数あっても一覧は一度だけ読む", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, about("A", 1), about("B", 1), about("C", 1))
			p.Destinations[0].Progress = progress{Stage: stageCreated, Issue: 900}

			for i, d := range p.Destinations[1:] {
				d.Progress = progress{Stage: stageCreating}
				h.integrate(901+i, d.Concern.Title, d.body())
			}

			blocked, err := c.advanceDestinations(t.Context(), p)

			require.NoError(t, err)
			assert.Empty(t, blocked)
			assert.Equal(t, []string{"list"}, h.calls)
			assert.Equal(t, progress{Stage: stageCreated, Issue: 902}, p.Destinations[2].Progress)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("進めなかった統合先を理由の1行目と一緒に挙げ、残りは進める", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			h.faults["create A"] = beforeDelivery
			p := testPlan(t, about("A", 1), about("B", 1))

			blocked, err := c.advanceDestinations(t.Context(), p)

			require.NoError(t, err)
			require.Len(t, blocked, 1)
			assert.Contains(t, blocked[0], "統合先 1 を確認できません: ")
			assert.NotContains(t, blocked[0], "\n")
			assert.Equal(t, stageCreating, p.Destinations[0].Progress.Stage)
			assert.Equal(t, stageCreated, p.Destinations[1].Progress.Stage)
		})

		t.Run("未確定の統合先を一覧で確かめられなければ、作り直さない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			h.faults["list"] = beforeDelivery
			p := testPlan(t, about("A", 1))
			p.Destinations[0].Progress = progress{Stage: stageCreating}

			blocked, err := c.advanceDestinations(t.Context(), p)

			require.NoError(t, err)
			assert.Len(t, blocked, 1)
			assert.Equal(t, []string{"list"}, h.calls)
		})
	})
}

func TestConsolidator_createDestination(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成中と保存してから、印と分類を付けて作る", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, about("A", 1))
			h.before = func(string) {
				saved, err := loadPlan(c.directory, testURL)
				require.NoError(t, err)
				assert.Equal(t, progress{Stage: stageCreating}, saved.Destinations[0].Progress)
			}

			require.NoError(t, c.createDestination(t.Context(), p, p.Destinations[0]))

			require.Len(t, h.integrations, 1)
			assert.Equal(t, p.Destinations[0].body(), h.integrations[0]["body"])
			assert.Equal(t, []row{{"name": "feedback-integration"}, {"name": "feedback/skill"}}, h.integrations[0]["labels"])
			saved, err := loadPlan(c.directory, testURL)
			require.NoError(t, err)
			assert.Equal(t, progress{Stage: stageCreated, Issue: 900}, saved.Destinations[0].Progress)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類の無い関心からは作らない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, Concern{Title: "A", Sources: []int{1}})

			require.ErrorIs(t, c.createDestination(t.Context(), p, p.Destinations[0]), errNoKind)
			assert.Empty(t, h.calls)
			assert.Equal(t, stagePending, p.Destinations[0].Progress.Stage)
		})

		t.Run("作成中と保存できなければ作らない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			breakPlan(t, c.directory)
			p := testPlan(t, about("A", 1))

			require.ErrorIs(t, c.createDestination(t.Context(), p, p.Destinations[0]), errPlanWrite)
			assert.Empty(t, h.calls)
		})
	})
}

func TestConsolidator_confirmDestination(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印、件名、本文の合う統合先を採る", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, about("A", 1))
			d := p.Destinations[0]
			h.integrate(900, "A", strings.ReplaceAll(d.body(), "\n", "\r\n")+"\n")
			h.integrate(901, "A", integrationBody(d.Concern))

			require.NoError(t, c.confirmDestination(p, d, h.listed(t)))

			assert.Equal(t, progress{Stage: stageCreated, Issue: 900}, d.Progress)
			assert.FileExists(t, filepath.Join(c.directory, planFile))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印の合うものが無ければ決めない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, about("A", 1))
			d := p.Destinations[0]
			d.Progress = progress{Stage: stageCreating}
			h.integrate(900, "A", integrationBody(d.Concern))

			require.ErrorIs(t, c.confirmDestination(p, d, h.listed(t)), errMatches)
			assert.Equal(t, stageCreating, d.Progress.Stage)
		})

		t.Run("印の合うものが2つあれば決めない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, about("A", 1))
			d := p.Destinations[0]
			d.Progress = progress{Stage: stageCreating}
			h.integrate(900, "A", d.body())
			h.integrate(901, "A", d.body())

			require.ErrorIs(t, c.confirmDestination(p, d, h.listed(t)), errMatches)
			assert.Equal(t, stageCreating, d.Progress.Stage)
		})

		t.Run("件名が違えば採らない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, about("A", 1))
			d := p.Destinations[0]
			d.Progress = progress{Stage: stageCreating}
			h.integrate(900, "B", d.body())

			require.ErrorIs(t, c.confirmDestination(p, d, h.listed(t)), errMismatch)
			assert.Equal(t, stageCreating, d.Progress.Stage)
		})

		t.Run("本文が違えば採らない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t)
			p := testPlan(t, about("A", 1))
			d := p.Destinations[0]
			d.Progress = progress{Stage: stageCreating}
			h.integrate(900, "A", d.body()+"\n追記")

			require.ErrorIs(t, c.confirmDestination(p, d, h.listed(t)), errMismatch)
			assert.Equal(t, stageCreating, d.Progress.Stage)
		})
	})
}

func TestConsolidator_advanceSources(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じたものと、統合先が揃わないものを飛ばす", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1, 2, 3)
			p := finished(testPlan(t, about("A", 1, 2), about("B", 3)))
			p.Destinations[1].Progress = progress{Stage: stageCreating}
			p.Sources[1].Stage, p.Sources[2].Stage = stagePending, stagePending

			blocked, err := c.advanceSources(t.Context(), p)

			require.NoError(t, err)
			assert.Empty(t, blocked)
			assert.Equal(t, []string{"view 2", "comment 2", "close 2"}, h.calls)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("進めなかった元Issueを挙げ、残りは進める", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1, 2)
			h.faults["view 1"] = beforeDelivery
			p := finished(testPlan(t, about("A", 1, 2)))
			p.Sources[0].Stage, p.Sources[1].Stage = stagePending, stagePending

			blocked, err := c.advanceSources(t.Context(), p)

			require.NoError(t, err)
			require.Len(t, blocked, 1)
			assert.Contains(t, blocked[0], "元 Issue #1 を確認できません: ")
			assert.True(t, h.issues[2].closed)
		})

		t.Run("計画を保存できなければ、そこで止める", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1, 2)
			breakPlan(t, c.directory)
			p := finished(testPlan(t, about("A", 1, 2)))
			p.Sources[0].Stage, p.Sources[1].Stage = stagePending, stagePending

			_, err := c.advanceSources(t.Context(), p)

			require.ErrorIs(t, err, errPlanWrite)
			assert.Equal(t, []string{"view 1"}, h.calls)
		})

		t.Run("途中で中断したら、残りの元Issueに触れない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1, 2)
			ctx, cancel := context.WithCancel(t.Context())
			h.faults["view 1"] = beforeDelivery
			h.before = func(string) { cancel() }
			p := finished(testPlan(t, about("A", 1, 2)))
			p.Sources[0].Stage, p.Sources[1].Stage = stagePending, stagePending

			_, err := c.advanceSources(ctx, p)

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, []string{"view 1"}, h.calls)
			assert.Equal(t, stagePending, p.Sources[1].Stage)
		})
	})
}

func TestConsolidator_closeSource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コメントの応答を失っていても、届いていれば投稿し直さずに閉じる", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stageCommenting
			h.issues[1].comments = []string{markerLine(source.Marker) + "\n" + rollupComment([]int{900})}

			require.NoError(t, c.closeSource(t.Context(), p, source, []int{900}))
			assert.Equal(t, []string{"view 1", "close 1"}, h.calls)
			assert.Equal(t, stageClosed, source.Stage)
		})

		t.Run("閉じる応答を失っていても、閉じていれば閉じ直さない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stageClosing
			h.issues[1].closed = true
			h.issues[1].comments = []string{markerLine(source.Marker) + "\n" + rollupComment([]int{900})}

			require.NoError(t, c.closeSource(t.Context(), p, source, []int{900}))
			assert.Equal(t, []string{"view 1"}, h.calls)
			assert.Equal(t, stageClosed, source.Stage)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("応答を失ったコメントが見つからなければ、投稿も閉じる操作もしない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stageCommenting

			err := c.closeSource(t.Context(), p, source, []int{900})

			require.ErrorIs(t, err, errCommentLost)
			assert.Equal(t, []string{"view 1"}, h.calls)
		})

		t.Run("閉じる応答を失って開いたままなら、閉じ直さない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stageClosing
			h.issues[1].comments = []string{markerLine(source.Marker) + "\n" + rollupComment([]int{900})}

			err := c.closeSource(t.Context(), p, source, []int{900})

			require.ErrorIs(t, err, errCloseLost)
			assert.Equal(t, []string{"view 1"}, h.calls)
		})

		t.Run("ほかの人が閉じていて参照コメントが無ければ、完了にしない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stagePending
			h.issues[1].closed = true

			err := c.closeSource(t.Context(), p, source, []int{900})

			require.ErrorIs(t, err, errClosedElsewhere)
			assert.Equal(t, []string{"view 1"}, h.calls)
		})

		t.Run("印のあるコメントの内容が違えば進めない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stageCommenting
			h.issues[1].comments = []string{markerLine(source.Marker) + "\n別の内容"}

			err := c.closeSource(t.Context(), p, source, []int{900})

			require.ErrorIs(t, err, errAmbiguous)
			assert.Equal(t, []string{"view 1"}, h.calls)
		})

		t.Run("元Issueを読めなければ、何も書き込まない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stagePending
			h.faults["view 1"] = beforeDelivery

			err := c.closeSource(t.Context(), p, source, []int{900})

			require.ErrorIs(t, err, errGH)
			assert.Equal(t, []string{"view 1"}, h.calls)
		})

		t.Run("コメントを付けられなければ閉じない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stagePending
			h.faults["comment 1"] = beforeDelivery

			err := c.closeSource(t.Context(), p, source, []int{900})

			require.ErrorIs(t, err, errGH)
			assert.Equal(t, []string{"view 1", "comment 1"}, h.calls)
		})

		t.Run("閉じられなければ、閉じたことにしない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stagePending
			h.faults["close 1"] = beforeDelivery

			err := c.closeSource(t.Context(), p, source, []int{900})

			require.ErrorIs(t, err, errGH)
			assert.Equal(t, []string{"view 1", "comment 1", "close 1"}, h.calls)
		})

		t.Run("コメントを確かめた後に保存できなければ閉じない", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			breakPlan(t, c.directory)
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stageCommented
			h.issues[1].comments = []string{markerLine(source.Marker) + "\n" + rollupComment([]int{900})}

			require.ErrorIs(t, c.closeSource(t.Context(), p, source, []int{900}), errPlanWrite)
			assert.Equal(t, []string{"view 1"}, h.calls)
		})

		t.Run("コメントの後に中断したら、閉じる前の状態を保存して止まる", func(t *testing.T) {
			t.Parallel()

			c, h := newConsolidator(t, 1)
			ctx, cancel := context.WithCancel(t.Context())
			h.before = func(call string) {
				if call == "comment 1" {
					cancel()
				}
			}
			p := finished(testPlan(t, about("A", 1)))
			source := p.Sources[0]
			source.Stage = stagePending

			require.ErrorIs(t, c.closeSource(ctx, p, source, []int{900}), context.Canceled)
			assert.Equal(t, []string{"view 1", "comment 1"}, h.calls)
			assert.Equal(t, stageCommented, savedPlan(t, c).Sources[0].Stage)
		})
	})
}

func Test_stopped(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("個々の失敗では止めない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, stopped(t.Context(), errGH))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("計画を保存できなければ止める", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, stopped(t.Context(), xerrors.Wrap(errPlanWrite, "disk")), errPlanWrite)
		})

		t.Run("中断していれば、失敗が無くても止める", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.ErrorIs(t, stopped(ctx, nil), context.Canceled)
		})
	})
}

func TestConsolidator_begin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("送る前に、届いたか分からない段階を保存する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			p := testPlan(t, about("A", 1))

			require.NoError(t, c.begin(t.Context(), p, &p.Sources[0].Stage, stageCommenting))
			assert.Equal(t, stageCommenting, savedPlan(t, c).Sources[0].Stage)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保存の間に中断したら、元の段階に戻して保存し、失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			p := testPlan(t, about("A", 1))
			p.Sources[0].Stage = stageCommented

			err := c.begin(untilSaved(t, c, stageClosing), p, &p.Sources[0].Stage, stageClosing)

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, stageCommented, savedPlan(t, c).Sources[0].Stage)
		})

		t.Run("保存の前に中断していれば、計画に触れずに失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			p := testPlan(t, about("A", 1))

			require.ErrorIs(t, c.begin(ctx, p, &p.Sources[0].Stage, stageCommenting), context.Canceled)
			assert.Equal(t, stagePending, p.Sources[0].Stage)
			assert.NoFileExists(t, filepath.Join(c.directory, planFile))
		})

		t.Run("中断した後に元の段階を保存できなければ、送っていないことを示して失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			ctx := untilSaved(t, c, stageCommenting)
			ctx.saved = func() { breakPlan(t, c.directory) }

			p := testPlan(t, about("A", 1))
			err := c.begin(ctx, p, &p.Sources[0].Stage, stageCommenting)

			require.ErrorIs(t, err, errPlanWrite)
			require.ErrorContains(t, err, "送る前に中断しました")
		})

		t.Run("保存できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			breakPlan(t, c.directory)

			p := testPlan(t, about("A", 1))

			require.ErrorIs(t, c.begin(t.Context(), p, &p.Sources[0].Stage, stageCommenting), errPlanWrite)
		})
	})
}

func TestConsolidator_move(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("進み具合を変えて保存する", func(t *testing.T) {
			t.Parallel()

			c, _ := newConsolidator(t)
			p := finished(testPlan(t, about("A", 1)))

			require.NoError(t, c.move(p, p.Sources[0], stageCommented))

			saved, err := loadPlan(c.directory, testURL)
			require.NoError(t, err)
			assert.Equal(t, stageCommented, saved.Sources[0].Stage)
		})
	})
}

func Test_planDestination_body(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("印を1行目に置く", func(t *testing.T) {
			t.Parallel()

			d := planDestination{Marker: "m", Concern: about("A", 1)}

			assert.Equal(t, markerLine("m")+"\n"+integrationBody(about("A", 1)), d.body())
		})
	})
}

func Test_findComment(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかのコメントに混ざっていても見つける", func(t *testing.T) {
			t.Parallel()

			found, err := findComment([]string{"人のコメント", markerLine("m") + "\r\n本文\r\n"}, "m", markerLine("m")+"\n本文")

			require.NoError(t, err)
			assert.True(t, found)
		})

		t.Run("印のあるコメントが無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			found, err := findComment([]string{"人のコメント", markerLine("x")}, "m", "本文")

			require.NoError(t, err)
			assert.False(t, found)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ印のコメントが2つあれば失敗する", func(t *testing.T) {
			t.Parallel()

			body := markerLine("m") + "\n本文"

			_, err := findComment([]string{body, body}, "m", body)

			require.ErrorIs(t, err, errAmbiguous)
		})
	})
}

func Test_hasMarker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("改行の形によらず、1行目の印を見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasMarker(markerLine("m")+"\r\n本文", "m"))
			assert.True(t, hasMarker(markerLine("m"), "m"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1行目に無い印は数えない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasMarker("> 引用\n"+markerLine("m"), "m"))
		})
	})
}

func Test_sameBody(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("改行の形と末尾の空白の違いを無視する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, sameBody("a\r\nb\r\n", "a\nb"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の中の違いは無視しない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, sameBody("a \nb", "a\nb"))
		})
	})
}

func Test_firstLine(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の改行までを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a", firstLine("a\nb"))
			assert.Equal(t, "a", firstLine("a"))
		})
	})
}

// newConsolidator は、numbers の開いた Issue がある合成の GitHub につながった Consolidator です。
func newConsolidator(t *testing.T, numbers ...int) (Consolidator, *hub) {
	t.Helper()

	h := &hub{issues: map[int]*hubIssue{}, faults: map[string]string{}, before: func(string) {}}
	for _, number := range numbers {
		h.issues[number] = &hubIssue{}
	}

	github, runner := newGitHub(t)
	runner.EXPECT().Output(gomock.Any(), "/clone", nil, "gh", gomock.Any()).AnyTimes().DoAndReturn(
		func(_ context.Context, _ string, _ []string, _ string, args []string) ([]byte, error) {
			call := callName(args)
			h.calls = append(h.calls, call)
			h.before(call)

			if h.faults[call] == beforeDelivery {
				return nil, errGH
			}

			out := h.deliver(t, args)
			if h.faults[call] == afterDelivery {
				return nil, errGH
			}

			return []byte(out), nil
		},
	)

	return NewConsolidator(t.TempDir(), github), h
}

// callName は、呼び出しを一覧なら「list」、作成なら「create 件名」、ほかは「操作 番号」の形にします。
func callName(args []string) string {
	switch {
	case args[0] == "api":
		return "list"
	case args[1] == "create":
		return "create " + valueOf(args, "--title")
	default:
		return args[1] + " " + args[4]
	}
}

func valueOf(args []string, name string) string {
	return args[slices.Index(args, name)+1]
}

func (h *hub) deliver(t *testing.T, args []string) string {
	t.Helper()

	if args[0] == "api" {
		return pagesJSON(t, append([]row{}, h.integrations...))
	}

	if args[1] == "create" {
		number := 900 + len(h.integrations)

		var labels []string

		for i, arg := range args {
			if arg == "--label" {
				labels = append(labels, args[i+1])
			}
		}

		h.integrate(number, valueOf(args, "--title"), valueOf(args, "--body"), labels...)

		return testURL + "/issues/" + strconv.Itoa(number) + "\n"
	}

	number, err := strconv.Atoi(args[4])
	require.NoError(t, err)

	item := h.issues[number]

	switch args[1] {
	case "view":
		state := "OPEN"
		if item.closed {
			state = "CLOSED"
		}

		comments := []row{}
		for _, comment := range item.comments {
			comments = append(comments, row{"body": comment})
		}

		out, err := json.Marshal(row{"state": state, "comments": comments})
		require.NoError(t, err)

		return string(out)
	case "comment":
		item.comments = append(item.comments, valueOf(args, "--body"))
	case "close":
		item.closed = true
	}

	return ""
}

func (h *hub) integrate(number int, title, body string, labels ...string) {
	item := newRow(number, labels...)
	item["title"], item["body"] = title, body
	h.integrations = append(h.integrations, item)
}

func (h *hub) listed(t *testing.T) []Issue {
	t.Helper()

	issues := make([]Issue, 0, len(h.integrations))
	for _, item := range h.integrations {
		issues = append(issues, issueOf(t, item))
	}

	return issues
}

func untilSaved(t *testing.T, c Consolidator, s stage) savedContext {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	return savedContext{Context: ctx, cancel: cancel, saved: func() {}, file: filepath.Join(c.directory, planFile), stage: s}
}

func (c savedContext) Err() error {
	saved, err := os.ReadFile(c.file)
	if err == nil && strings.Contains(string(saved), strconv.Quote(string(c.stage))) {
		c.saved()
		c.cancel()
	}

	return c.Context.Err()
}

func savedPlan(t *testing.T, c Consolidator) *plan {
	t.Helper()

	p, err := loadPlan(c.directory, testURL)
	require.NoError(t, err)
	require.NotNil(t, p)

	return p
}

func returning(concerns ...Concern) func() ([]Concern, error) {
	return func() ([]Concern, error) { return concerns, nil }
}

func neverAsked(t *testing.T) func() ([]Concern, error) {
	t.Helper()

	return func() ([]Concern, error) {
		t.Error("保存した計画があるか、進めない状態なのに、関心を求めた")

		return nil, nil
	}
}

// breakPlan は、計画を保存できないようにします。
func breakPlan(t *testing.T, directory string) {
	t.Helper()

	file := filepath.Join(directory, planFile)
	if info, err := os.Stat(file); err == nil && !info.IsDir() {
		require.NoError(t, os.Remove(file))
	}

	require.NoError(t, os.MkdirAll(filepath.Join(file, "sub"), 0o750))
}
