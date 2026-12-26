package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_loadQueue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の CI が始まった順に並べる", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.answer = func(call string) ([]byte, bool, error) {
				switch {
				case strings.Contains(call, "pr list"):
					return []byte(`[{"number":9,"headRefOid":"none"},{"number":8,"baseRefName":"main","headRefOid":"late"},` +
						`{"number":7,"baseRefName":"main","headRefOid":"` + head + `"}]`), true, nil
				case strings.Contains(call, "head_sha=none"):
					return page(0), true, nil
				case strings.Contains(call, "head_sha=late"):
					run := checkRun(5, "a", "queued")
					run.Title = "pr=8 base=main action=opened"

					return page(1, run), true, nil
				}

				return nil, false, nil
			}

			got, err := loadQueue(t.Context(), gh.github())

			require.NoError(t, err)
			require.Len(t, got.rows, 3)
			assert.Equal(t, []int{7, 8, 9}, []int{got.rows[0].pr.Number, got.rows[1].pr.Number, got.rows[2].pr.Number})
			assert.Equal(t, 8, got.waiting)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pull request の一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr list", "", errGh)

			_, err := loadQueue(t.Context(), gh.github())

			require.ErrorIs(t, err, errGh)
		})

		t.Run("1 本でも実行を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			_, err := loadQueue(t.Context(), gh.github())

			require.ErrorIs(t, err, errGh)
		})

		t.Run("順番待ちの件数を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("status=queued", "", errGh)

			_, err := loadQueue(t.Context(), gh.github())

			require.ErrorIs(t, err, errGh)
		})
	})
}

func Test_newRow(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最新の実行を数え、最も早い実行の時刻を始まりとする", func(t *testing.T) {
			t.Parallel()

			old, rerun := checkRun(1, "a", conclusionCancelled), checkRun(3, "a", conclusionSuccess)

			got := newRow(pullRequest{Number: 7}, []workflowRun{rerun, old, checkRun(2, "b", "queued")})

			assert.Equal(t, row{pr: pullRequest{Number: 7}, counts: counts{waiting: 1, succeeded: 1}, started: old.CreatedAt}, got)
		})
	})
}

func Test_counts_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("動いている実行", func(t *testing.T) {
			t.Parallel()

			var got counts

			got.add(checkRun(1, "a", statusInProgress))

			assert.Equal(t, counts{running: 1}, got)
		})

		t.Run("順番を待つ実行", func(t *testing.T) {
			t.Parallel()

			var got counts

			got.add(checkRun(1, "a", "queued"))

			assert.Equal(t, counts{waiting: 1}, got)
		})

		t.Run("成功", func(t *testing.T) {
			t.Parallel()

			var got counts

			got.add(checkRun(1, "a", conclusionSuccess))

			assert.Equal(t, counts{succeeded: 1}, got)
		})

		t.Run("取り消し", func(t *testing.T) {
			t.Parallel()

			var got counts

			got.add(checkRun(1, "a", conclusionCancelled))

			assert.Equal(t, counts{stopped: 1}, got)
		})

		t.Run("時間切れは、失敗に数える", func(t *testing.T) {
			t.Parallel()

			var got counts

			got.add(checkRun(1, "a", "timed_out"))

			assert.Equal(t, counts{failed: 1}, got)
		})

		t.Run("飛ばされた実行は、CI Gate と同じく失敗に数える", func(t *testing.T) {
			t.Parallel()

			var got counts

			got.add(checkRun(1, "a", "skipped"))

			assert.Equal(t, counts{failed: 1}, got)
		})
	})
}

func Test_counts_active(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("動いていれば当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, counts{running: 1}.active())
		})

		t.Run("待っていれば当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, counts{waiting: 1}.active())
		})

		t.Run("終わっていれば当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, counts{succeeded: 1, failed: 1, stopped: 1}.active())
		})
	})
}

func Test_counts_state(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 本でも動いていれば走行", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "走行", counts{running: 1, waiting: 1, succeeded: 1, failed: 1, stopped: 1}.state())
		})

		t.Run("動いていなければ待ち", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "待ち", counts{waiting: 1, succeeded: 1, failed: 1, stopped: 1}.state())
		})

		t.Run("失敗が在れば赤", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "赤", counts{succeeded: 1, failed: 1, stopped: 1}.state())
		})

		t.Run("取り消しが在れば停止", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "停止", counts{succeeded: 1, stopped: 1}.state())
		})

		t.Run("成功だけなら緑", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "緑", counts{succeeded: 1}.state())
		})

		t.Run("実行が無ければ無し", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "無し", counts{}.state())
		})
	})
}

func Test_row_compare(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("早く始まったほうが先", func(t *testing.T) {
			t.Parallel()

			assert.Negative(t, row{started: started}.compare(row{started: started.Add(time.Second)}))
		})

		t.Run("始まっていないものは後", func(t *testing.T) {
			t.Parallel()

			assert.Positive(t, row{}.compare(row{started: started}))
		})

		t.Run("始まっているものは、始まっていないものより先", func(t *testing.T) {
			t.Parallel()

			assert.Negative(t, row{started: started}.compare(row{}))
		})

		t.Run("同じ時刻なら番号の順", func(t *testing.T) {
			t.Parallel()

			assert.Negative(t, row{pr: pullRequest{Number: 1}}.compare(row{pr: pullRequest{Number: 2}}))
		})
	})
}

func Test_queue_write(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 行に 1 本を出し、最後に本数を出す", func(t *testing.T) {
			t.Parallel()

			q := queue{waiting: 3, rows: []row{
				{
					pr:     pullRequest{Number: 7, Head: head, Merge: "BLOCKED", Title: "題"},
					counts: counts{running: 1, waiting: 2, succeeded: 3, failed: 4, stopped: 5},
				},
				{pr: pullRequest{Number: 8, Head: "short", Merge: "DIRTY", Title: "別"}},
			}}
			var out bytes.Buffer

			require.NoError(t, q.write(&out, 0))

			assert.Equal(t, "PR\t先頭\t状態\t走行\t待ち\t成功\t失敗\t停止\tmerge\t題\n"+
				"#7\t012345678\t走行\t1\t2\t3\t4\t5\tBLOCKED\t題\n"+
				"#8\tshort\t無し\t0\t0\t0\t0\t0\tDIRTY\t別\n"+
				"走行か待ちの PR: 1 本 / リポジトリ全体の順番待ち: 3 件\n", out.String())
		})

		t.Run("枠を超えていれば、空きを負の数で出す", func(t *testing.T) {
			t.Parallel()

			busy := row{counts: counts{waiting: 1}}
			var out bytes.Buffer

			require.NoError(t, queue{rows: []row{busy, busy, busy, busy}}.write(&out, 1))

			assert.Contains(t, out.String(), "/ 枠: 3 本 / 空き: -1 本\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けなければ、その失敗を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, queue{}.write(brokenWriter{}, 0), errGh)
		})
	})
}

func Test_slots(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2 は 3 に上げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 3, slots(2))
		})

		t.Run("3 はそのまま", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 3, slots(3))
		})

		t.Run("4 はそのまま", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 4, slots(4))
		})

		t.Run("5 はそのまま", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 5, slots(5))
		})

		t.Run("6 は 5 に下げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, 5, slots(6))
		})
	})
}
