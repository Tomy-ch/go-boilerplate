package main

import (
	"bytes"
	"io"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_controller_hold(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("CI Gate をすべて止めきってから、残りを止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), gateRun(2, statusInProgress), gateRun(3, "queued"), checkRun(4, "b", conclusionSuccess),
				checkRun(5, "c", statusInProgress))
			gh.onPost = func(id int64) {
				if id == 1 || id == 5 {
					assert.Empty(t, unfinishedGates(gh.runs))
				}
			}
			var out bytes.Buffer

			require.NoError(t, controller{github: gh.github()}.hold(t.Context(), prNumber, &out))

			require.Len(t, gh.posted, 4)
			assert.ElementsMatch(t, []string{"cancel 2", "cancel 3"}, gh.posted[:2])
			assert.ElementsMatch(t, []string{"cancel 1", "cancel 5"}, gh.posted[2:])
			assert.Contains(t, out.String(), "4 本止めました")
		})

		t.Run("古い回の、終わっていない実行も止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", statusInProgress), checkRun(2, "a", "queued"))

			require.NoError(t, controller{github: gh.github()}.hold(t.Context(), prNumber, io.Discard))

			assert.ElementsMatch(t, []string{"cancel 1", "cancel 2"}, gh.posted)
		})

		t.Run("止める前に終わった実行は、止めた数に入れない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), checkRun(2, "b", "queued"))
			gh.refuse[1] = true
			gh.onPost = func(int64) { gh.runs[0].Status, gh.runs[0].Conclusion = statusCompleted, conclusionSuccess }
			var out bytes.Buffer

			require.NoError(t, controller{github: gh.github()}.hold(t.Context(), prNumber, &out))

			assert.Contains(t, out.String(), "1 本止めました")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていれば、何も止めない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.pr.State = "CLOSED"

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errNotOpen)
			assert.Empty(t, gh.posted)
		})

		t.Run("実行を読めなければ、何も止めない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errGh)
			assert.Empty(t, gh.posted)
		})

		t.Run("終わっていない実行が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess))

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errNothing)
		})

		t.Run("CI Gate が止まりきらなければ、検査に触らない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), gateRun(2, statusInProgress))
			gh.ignore[2] = true

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errTimedOut)
			assert.Equal(t, []string{"cancel 2"}, gh.posted)
		})

		t.Run("CI Gate を止める間に先頭が変われば、検査に触らない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), gateRun(2, statusInProgress))
			gh.onPost = func(int64) {
				gh.effects = append(gh.effects, func() { gh.answer = answering("pr view", `{"number":7,"state":"OPEN","headRefOid":"new"}`, nil) })
			}

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errMoved)
			assert.Equal(t, []string{"cancel 2"}, gh.posted)
		})

		t.Run("検査が止まりきらなければ、名前を出して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), checkRun(2, "b", "queued"))
			gh.ignore[2] = true

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errTimedOut)
			assert.ErrorContains(t, err, "b:")
		})

		t.Run("検査を止める間に先頭が変われば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.onPost = func(int64) {
				gh.effects = append(gh.effects, func() { gh.answer = answering("pr view", `{"number":7,"state":"OPEN","headRefOid":"new"}`, nil) })
			}

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errMoved)
		})
	})
}

func Test_controller_resume(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("検査の新しい回が見えてから、CI Gate を起こす", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), gateRun(2, conclusionCancelled), checkRun(3, "b", conclusionSuccess),
				checkRun(4, "c", "failure"))
			gh.onPost = func(id int64) {
				if id == 2 {
					assert.Equal(t, 2, gh.runs[0].Attempt)
				}
			}
			var out bytes.Buffer

			require.NoError(t, controller{github: gh.github()}.resume(t.Context(), prNumber, &out))

			assert.Equal(t, []string{"rerun 1", "rerun 2"}, gh.posted)
			assert.Contains(t, out.String(), "2 本起こしました")
		})

		t.Run("CI Gate だけが残っていれば、それを起こす", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess), gateRun(2, conclusionCancelled))

			require.NoError(t, controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard))

			assert.Equal(t, []string{"rerun 2"}, gh.posted)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じていれば、何も起こさない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))
			gh.pr.State = "CLOSED"

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errNotOpen)
			assert.Empty(t, gh.posted)
		})

		t.Run("実行を読めなければ、何も起こさない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errGh)
			assert.Empty(t, gh.posted)
		})

		t.Run("取り消された実行が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "failure"), gateRun(2, "failure"))

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errNothing)
		})

		t.Run("検査を 1 本でも起こせなければ、名前を出し、CI Gate に触らない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), checkRun(3, "b", conclusionCancelled), gateRun(2, conclusionCancelled))
			gh.refuse[3] = true

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errRefused)
			require.ErrorContains(t, err, "b:")
			assert.ElementsMatch(t, []string{"rerun 1", "rerun 3"}, gh.posted)
		})

		t.Run("検査を起こす間に先頭が変われば、CI Gate に触らない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), gateRun(2, conclusionCancelled))
			gh.onPost = func(int64) {
				gh.effects = append(gh.effects, func() { gh.answer = answering("pr view", `{"number":7,"state":"OPEN","headRefOid":"new"}`, nil) })
			}

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, &bytes.Buffer{})

			require.ErrorIs(t, err, errMoved)
			assert.Equal(t, []string{"rerun 1"}, gh.posted)
		})
	})
}

func Test_controller_stop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("当たる実行だけを止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), gateRun(2, "queued"))

			runs, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, unfinishedGates)

			require.NoError(t, err)
			assert.Equal(t, []int64{1}, ids(unfinished(runs)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			_, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, unfinished)

			require.ErrorIs(t, err, errGh)
		})
	})
}

func Test_controller_start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象が無ければ、GitHub を呼ばない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()

			require.NoError(t, controller{github: gh.github()}.start(t.Context(), gh.pr, nil))

			assert.Empty(t, gh.calls)
		})

		t.Run("新しい回が見えるまで待つ", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))

			require.NoError(t, controller{github: gh.github()}.start(t.Context(), gh.pr, slices.Clone(gh.runs)))

			assert.Equal(t, 1, gh.sleeps)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前の回のままなら、時間切れにする", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))
			gh.ignore[1] = true

			err := controller{github: gh.github()}.start(t.Context(), gh.pr, slices.Clone(gh.runs))

			require.ErrorIs(t, err, errTimedOut)
		})
	})
}

func Test_controller_settle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残りが無くなったときの一覧を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess))

			runs, err := controller{github: gh.github()}.settle(t.Context(), gh.pr, nil, unfinished)

			require.NoError(t, err)
			assert.Equal(t, []int64{1}, ids(runs))
			assert.Zero(t, gh.sleeps)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("断られた実行だけが残れば、待たずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))

			_, err := controller{github: gh.github()}.settle(t.Context(), gh.pr, map[int64]bool{1: true}, unfinished)

			require.ErrorIs(t, err, errRefused)
			assert.Zero(t, gh.sleeps)
		})

		t.Run("上限まで読んでも残れば、時間切れにする", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))

			_, err := controller{github: gh.github()}.settle(t.Context(), gh.pr, nil, unfinished)

			require.ErrorIs(t, err, errTimedOut)
			assert.Len(t, gh.calls, pollLimit)
		})

		t.Run("待つ間に取り消されたら、そこで終わる", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.sleepErr = errGh

			_, err := controller{github: gh.github()}.settle(t.Context(), gh.pr, nil, unfinished)

			require.ErrorIs(t, err, errGh)
			assert.Equal(t, 1, gh.sleeps)
		})

		t.Run("読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			_, err := controller{github: gh.github()}.settle(t.Context(), gh.pr, nil, unfinished)

			require.ErrorIs(t, err, errGh)
		})
	})
}

func Test_resumable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消された検査と CI Gate を分ける", func(t *testing.T) {
			t.Parallel()

			checks, gates := resumable([]workflowRun{checkRun(1, "a", conclusionCancelled), gateRun(2, conclusionCancelled)})

			assert.Equal(t, []int64{1}, ids(checks))
			assert.Equal(t, []int64{2}, ids(gates))
		})

		t.Run("成功、失敗、終わっていない検査は選ばない", func(t *testing.T) {
			t.Parallel()

			checks, gates := resumable([]workflowRun{checkRun(1, "a", conclusionSuccess), checkRun(2, "b", "failure"), checkRun(3, "c", "queued")})

			assert.Equal(t, []int64{}, ids(checks))
			assert.Equal(t, []int64{}, ids(gates))
		})

		t.Run("検査を起こすなら、赤で終わった CI Gate も起こす", func(t *testing.T) {
			t.Parallel()

			checks, gates := resumable([]workflowRun{checkRun(1, "a", conclusionCancelled), gateRun(2, "failure")})

			assert.Equal(t, []int64{1}, ids(checks))
			assert.Equal(t, []int64{2}, ids(gates))
		})

		t.Run("検査を起こさないなら、赤で終わった CI Gate は起こさない", func(t *testing.T) {
			t.Parallel()

			checks, gates := resumable([]workflowRun{checkRun(1, "a", "failure"), gateRun(2, "failure")})

			assert.Equal(t, []int64{}, ids(checks))
			assert.Equal(t, []int64{}, ids(gates))
		})

		t.Run("成功した CI Gate は起こさない", func(t *testing.T) {
			t.Parallel()

			checks, gates := resumable([]workflowRun{checkRun(1, "a", conclusionCancelled), gateRun(2, conclusionSuccess)})

			assert.Equal(t, []int64{1}, ids(checks))
			assert.Equal(t, []int64{}, ids(gates))
		})
	})
}

func Test_unfinished(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わっていない実行だけを返し、元の列を変えない", func(t *testing.T) {
			t.Parallel()

			runs := []workflowRun{checkRun(1, "a", conclusionSuccess), checkRun(2, "b", "queued"), checkRun(3, "c", statusInProgress)}

			assert.Equal(t, []int64{2, 3}, ids(unfinished(runs)))
			assert.Equal(t, []int64{1, 2, 3}, ids(runs))
		})
	})
}

func Test_unfinishedGates(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終わっていない CI Gate だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []int64{3}, ids(unfinishedGates([]workflowRun{checkRun(1, "a", "queued"), gateRun(2, "failure"), gateRun(3, "queued")})))
		})
	})
}

func Test_workflowRun_same(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("回が違っても、ID が同じなら当たる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, workflowRun{ID: 1, Attempt: 1}.same(workflowRun{ID: 1, Attempt: 2}))
		})

		t.Run("ID が違えば当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, workflowRun{ID: 1}.same(workflowRun{ID: 2}))
		})
	})
}

func Test_names(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前を並べ替えてつなぐ", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a, b", names([]workflowRun{checkRun(1, "b", "queued"), checkRun(2, "a", "queued")}))
		})
	})
}
