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
			gateLeft := map[int64]bool{}
			gh.onPost = func(id int64) { gateLeft[id] = slices.ContainsFunc(unfinished(gh.runs), workflowRun.isGate) }
			var out bytes.Buffer

			require.NoError(t, controller{github: gh.github()}.hold(t.Context(), prNumber, &out))

			require.Len(t, gh.posted, 4)
			assert.ElementsMatch(t, []string{"cancel 2", "cancel 3"}, gh.posted[:2])
			assert.ElementsMatch(t, []string{"cancel 1", "cancel 5"}, gh.posted[2:])
			assert.Subset(t, gateLeft, map[int64]bool{1: false, 5: false})
			assert.Contains(t, out.String(), "4 本のうち、4 本が取り消しで止まり、0 本は先に終わりました")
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

			assert.Contains(t, out.String(), "2 本のうち、1 本が取り消しで止まり、1 本は先に終わりました")
			assert.Contains(t, out.String(), "もう動いていない実行: a\n")
		})

		t.Run("検査を止める間に始まった CI Gate も止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), gateRun(2, statusInProgress))
			gh.afterPost(1, func() { gh.runs = append(gh.runs, gateRun(3, "queued")) })

			var out bytes.Buffer

			require.NoError(t, controller{github: gh.github()}.hold(t.Context(), prNumber, &out))

			assert.Equal(t, []string{"cancel 2", "cancel 1", "cancel 3"}, gh.posted)
			assert.Contains(t, out.String(), "3 本のうち、3 本が取り消しで止まり")
		})

		t.Run("検査を止める前に始まった CI Gate を、検査より先に止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), gateRun(2, statusInProgress))
			gh.afterPost(2, func() { gh.runs = append(gh.runs, gateRun(3, "queued")) })

			require.NoError(t, controller{github: gh.github()}.hold(t.Context(), prNumber, io.Discard))

			assert.Equal(t, []string{"cancel 2", "cancel 3", "cancel 1"}, gh.posted)
		})

		t.Run("取り消しが効き、後片付けだけが残れば、名前を出して成功する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), checkRun(2, "b", statusInProgress))
			gh.ignore[2] = true
			gh.jobs[2] = []workflowJob{{Conclusion: conclusionCancelled}, {}}
			var out bytes.Buffer

			require.NoError(t, controller{github: gh.github()}.hold(t.Context(), prNumber, &out))

			assert.Contains(t, out.String(), "2 本のうち、1 本が取り消しで止まり、0 本は先に終わりました")
			assert.Contains(t, out.String(), "後片付けが残る実行（起こすのは終わってから）: b\n")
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
			require.ErrorContains(t, err, "b:")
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

		t.Run("止めた実行が一覧から消えれば、名前を出して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.onPost = func(int64) { gh.effects = append(gh.effects, func() { gh.runs = nil }) }
			gh.ignore[1] = true

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "a が一覧から消えました")
		})

		t.Run("書けなければ、その失敗を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))

			require.ErrorIs(t, controller{github: gh.github()}.hold(t.Context(), prNumber, brokenWriter{}), errGh)
		})

		t.Run("CI Gate を止める間に、まだ止めていない検査が一覧から消えれば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), gateRun(2, statusInProgress))
			gh.onPost = func(int64) { gh.effects = append(gh.effects, func() { gh.runs = gh.runs[1:] }) }
			gh.ignore[2] = true

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "a が一覧から消えました")
		})

		t.Run("途中で始まった CI Gate が、止めた後に一覧から消えれば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.ignore[3] = true
			gh.onPost = func(id int64) {
				if id == 1 {
					gh.effects = append(gh.effects, func() { gh.runs = append(gh.runs, gateRun(3, "queued")) })

					return
				}
				gh.effects = append(gh.effects, func() { gh.runs = gh.runs[:1] })
			}

			err := controller{github: gh.github()}.hold(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errRunList)
			assert.Equal(t, []string{"cancel 1", "cancel 3"}, gh.posted)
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

		t.Run("ふつうに動いている実行が在っても、取り消された検査を起こす", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), checkRun(2, "b", statusInProgress))
			gh.jobs[2] = []workflowJob{{Conclusion: conclusionSuccess}, {}}

			require.NoError(t, controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard))

			assert.Equal(t, []string{"rerun 1"}, gh.posted)
		})

		t.Run("CI Gate だけが残っていれば、それを起こす", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess), gateRun(2, conclusionCancelled))

			require.NoError(t, controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard))

			assert.Equal(t, []string{"rerun 2"}, gh.posted)
		})

		t.Run("起こす検査が在れば、赤で終わった CI Gate も、検査の後に起こす", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), gateRun(2, "failure"))

			require.NoError(t, controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard))

			assert.Equal(t, []string{"rerun 1", "rerun 2"}, gh.posted)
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

		t.Run("取り消しの途中の実行が在れば、名前を出し、何も起こさない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), checkRun(3, "b", statusInProgress), gateRun(2, conclusionCancelled))
			gh.jobs[3] = []workflowJob{{Conclusion: conclusionCancelled}, {}}

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errStopping)
			require.ErrorContains(t, err, "b:")
			assert.Empty(t, gh.posted)
		})

		t.Run("取り消しの途中なのが古い実行でも、何も起こさない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", statusInProgress), checkRun(2, "a", conclusionCancelled))
			gh.jobs[1] = []workflowJob{{Conclusion: conclusionCancelled}, {}}

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errStopping)
			assert.Empty(t, gh.posted)
		})

		t.Run("終わっていない実行の job を読めなければ、何も起こさない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), checkRun(3, "b", statusInProgress))
			gh.answer = answering("/jobs?", "", errGh)

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errGh)
			assert.Empty(t, gh.posted)
		})

		t.Run("起こす検査が無ければ、赤で終わった CI Gate を起こさずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "failure"), gateRun(2, "failure"))

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errNothing)
			assert.Empty(t, gh.posted)
		})

		t.Run("CI Gate を起こせなければ、次の手順を示して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), gateRun(2, conclusionCancelled))
			gh.refuse[2] = true

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errGate)
			require.ErrorIs(t, err, errRefused)
			require.ErrorContains(t, err, "run 2 の 1 回目")
			assert.Equal(t, []string{"rerun 1", "rerun 2"}, gh.posted)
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

		t.Run("検査を起こした後に別の検査が取り消されれば、名前を出し、CI Gate に触らない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), gateRun(2, conclusionCancelled))
			gh.beforeSecondView(func() { gh.runs = append(gh.runs, checkRun(3, "b", conclusionCancelled)) })

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errLeft)
			require.ErrorContains(t, err, "b:")
			assert.Equal(t, []string{"rerun 1"}, gh.posted)
		})

		t.Run("CI Gate だけを起こす前に検査が取り消されれば、CI Gate に触らない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess), gateRun(2, conclusionCancelled))
			gh.beforeSecondView(func() { gh.runs = append(gh.runs, checkRun(3, "b", conclusionCancelled)) })

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errLeft)
			require.ErrorContains(t, err, "b:")
			assert.Empty(t, gh.posted)
		})

		t.Run("起こす前に CI Gate が一覧から消えれば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess), gateRun(2, conclusionCancelled))
			gh.beforeSecondView(func() { gh.runs = gh.runs[:1] })

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errRunList)
			assert.Empty(t, gh.posted)
		})

		t.Run("起こす前に CI Gate がもう起きていれば、対象が無いとする", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess), gateRun(2, conclusionCancelled))
			gh.beforeSecondView(func() { gh.apply(2, "rerun") })

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errNothing)
			assert.Empty(t, gh.posted)
		})

		t.Run("CI Gate を起こした後に一覧を読めなければ、起こす前の回を示して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess), gateRun(2, conclusionCancelled))
			gh.onPost = func(int64) { gh.answer = answering("head_sha", "", errGh) }

			err := controller{github: gh.github()}.resume(t.Context(), prNumber, io.Discard)

			require.ErrorIs(t, err, errGate)
			require.ErrorIs(t, err, errGh)
			require.ErrorContains(t, err, "run 2 の 1 回目")
		})
	})
}

func Test_controller_stop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("止めた後に動き出した実行も、残さず止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.afterPost(1, func() { gh.runs = append(gh.runs, checkRun(2, "b", statusInProgress)) })

			done, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, slices.Clone(gh.runs))

			require.NoError(t, err)
			assert.Empty(t, unfinished(done.runs))
			assert.Equal(t, []int64{1, 2}, ids(done.asked))
			assert.Empty(t, done.refused)
			assert.Equal(t, []string{"cancel 1", "cancel 2"}, gh.posted)
		})

		t.Run("止めた実行の新しい回が動き出せば、それも止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), checkRun(2, "b", "queued"))
			gh.ignore[2] = true
			gh.onPost = func(id int64) {
				if id == 2 {
					gh.effects = append(gh.effects, func() {
						gh.effects = append(gh.effects, func() {
							gh.apply(1, "rerun")
							gh.apply(2, "cancel")
						})
					})
				}
			}

			done, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, slices.Clone(gh.runs))

			require.NoError(t, err)
			assert.Empty(t, unfinished(done.runs))
			assert.Equal(t, []int64{1, 2, 1}, ids(done.asked))
			assert.Equal(t, 2, done.asked[2].Attempt)
			require.Len(t, gh.posted, 3)
			assert.Equal(t, "cancel 1", gh.posted[2])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け付けられた取り消しは、もう一度送らない", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), checkRun(2, "b", "queued"))
			gh.ignore[1] = true

			_, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, slices.Clone(gh.runs))

			require.ErrorIs(t, err, errTimedOut)
			assert.ElementsMatch(t, []string{"cancel 1", "cancel 2"}, gh.posted)
		})

		t.Run("断られた実行が動き続ければ、名前を出して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"), checkRun(2, "b", "queued"))
			gh.refuse[2] = true

			_, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, slices.Clone(gh.runs))

			require.ErrorIs(t, err, errRefused)
			require.ErrorContains(t, err, "b:")
		})

		t.Run("待つ間に取り消されたら、そこで終わる", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.sleepErr = errGh

			_, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, slices.Clone(gh.runs))

			require.ErrorIs(t, err, errGh)
			assert.Equal(t, 1, gh.sleeps)
		})

		t.Run("途中で一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))
			gh.answer = answering("head_sha", "", errGh)

			_, err := controller{github: gh.github()}.stop(t.Context(), gh.pr, slices.Clone(gh.runs))

			require.ErrorIs(t, err, errGh)
		})
	})
}

func Test_controller_linger(t *testing.T) {
	t.Parallel()

	a, b := checkRun(1, "a", statusInProgress), checkRun(2, "b", statusInProgress)
	canceled := []workflowJob{{Conclusion: conclusionCancelled}, {}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残りのすべてに取り消された job が在れば、成功する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(a, b)
			gh.jobs[1], gh.jobs[2] = canceled, canceled

			require.NoError(t, controller{github: gh.github()}.linger(t.Context(), []workflowRun{a, b}, stopped{asked: []workflowRun{a, b}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消された job の無い実行が残れば、その名前だけを出して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(a, b)
			gh.jobs[1] = canceled

			err := controller{github: gh.github()}.linger(t.Context(), []workflowRun{a, b}, stopped{asked: []workflowRun{a, b}})

			require.ErrorIs(t, err, errTimedOut)
			require.ErrorContains(t, err, "b:")
			assert.NotContains(t, err.Error(), "a, b")
		})

		t.Run("CI Gate が残れば、取り消された job が在っても失敗する", func(t *testing.T) {
			t.Parallel()

			gate := gateRun(3, statusInProgress)
			gh := newFakeGh(gate)
			gh.jobs[3] = canceled

			err := controller{github: gh.github()}.linger(t.Context(), []workflowRun{gate}, stopped{asked: []workflowRun{gate}})

			require.ErrorIs(t, err, errTimedOut)
		})

		t.Run("取り消しを送っていない実行が残れば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(a, b)
			gh.jobs[1], gh.jobs[2] = canceled, canceled

			err := controller{github: gh.github()}.linger(t.Context(), []workflowRun{a, b}, stopped{asked: []workflowRun{a}})

			require.ErrorIs(t, err, errTimedOut)
		})

		t.Run("取り消しを断られた実行が残れば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(a, b)
			gh.jobs[1], gh.jobs[2] = canceled, canceled

			err := controller{github: gh.github()}.linger(
				t.Context(), []workflowRun{a, b}, stopped{asked: []workflowRun{a, b}, refused: []workflowRun{b}},
			)

			require.ErrorIs(t, err, errTimedOut)
		})

		t.Run("job を読めなければ、時間切れと読めなかった理由を返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(a)
			gh.answer = answering("/jobs?", "", errGh)

			err := controller{github: gh.github()}.linger(t.Context(), []workflowRun{a}, stopped{asked: []workflowRun{a}})

			require.ErrorIs(t, err, errTimedOut)
			require.ErrorIs(t, err, errGh)
		})
	})
}

func Test_controller_start(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しい回が見えるまで待つ", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))
			gh.ignore[1] = true
			gh.onPost = func(int64) {
				gh.effects = append(gh.effects, func() { gh.effects = append(gh.effects, func() { gh.apply(1, "rerun") }) })
			}

			require.NoError(t, controller{github: gh.github()}.start(t.Context(), gh.pr, nil, slices.Clone(gh.runs)))

			assert.Equal(t, 2, gh.sleeps)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前の回のままなら、時間切れにする", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))
			gh.ignore[1] = true

			err := controller{github: gh.github()}.start(t.Context(), gh.pr, nil, slices.Clone(gh.runs))

			require.ErrorIs(t, err, errTimedOut)
		})

		t.Run("断られた実行だけが残れば、待たずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))
			gh.refuse[1] = true

			err := controller{github: gh.github()}.start(t.Context(), gh.pr, nil, slices.Clone(gh.runs))

			require.ErrorIs(t, err, errRefused)
			assert.Zero(t, gh.sleeps)
		})

		t.Run("待つ間に取り消されたら、そこで終わる", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))
			gh.sleepErr = errGh

			require.ErrorIs(t, controller{github: gh.github()}.start(t.Context(), gh.pr, nil, slices.Clone(gh.runs)), errGh)
		})

		t.Run("一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			require.ErrorIs(t, controller{github: gh.github()}.start(t.Context(), gh.pr, nil, nil), errGh)
		})

		t.Run("起こした後に、前に見えたほかの実行が一覧から消えれば失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled), checkRun(2, "b", conclusionSuccess))
			gh.onPost = func(int64) {
				gh.ignore[1] = true
				gh.apply(1, "rerun")
				gh.runs = gh.runs[:1]
			}
			before := slices.Clone(gh.runs)

			err := controller{github: gh.github()}.start(t.Context(), gh.pr, before, before[:1])

			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "b が一覧から消えました")
		})
	})
}

func Test_resumable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消された検査と CI Gate を分ける", func(t *testing.T) {
			t.Parallel()

			next := resumable([]workflowRun{checkRun(1, "a", conclusionCancelled), gateRun(2, conclusionCancelled)}, false)

			assert.Equal(t, []int64{1}, ids(next.checks))
			assert.Equal(t, []int64{2}, ids(next.gates))
		})

		t.Run("起こす検査が在れば、赤の CI Gate も返す", func(t *testing.T) {
			t.Parallel()

			next := resumable([]workflowRun{checkRun(1, "a", conclusionCancelled), gateRun(2, "failure")}, false)

			assert.Equal(t, []int64{1}, ids(next.checks))
			assert.Equal(t, []int64{2}, ids(next.gates))
		})

		t.Run("検査をもう起こしていれば、赤の CI Gate も返す", func(t *testing.T) {
			t.Parallel()

			next := resumable([]workflowRun{checkRun(1, "a", "queued"), gateRun(2, "failure")}, true)

			assert.Equal(t, []int64{}, ids(next.checks))
			assert.Equal(t, []int64{2}, ids(next.gates))
		})

		t.Run("検査を起こさないなら、赤の CI Gate を返さない", func(t *testing.T) {
			t.Parallel()

			next := resumable([]workflowRun{checkRun(1, "a", "failure"), gateRun(2, "failure")}, false)

			assert.Equal(t, []int64{}, ids(next.checks))
			assert.Equal(t, []int64{}, ids(next.gates))
		})

		t.Run("成功した実行と終わっていない実行は返さない", func(t *testing.T) {
			t.Parallel()

			next := resumable(
				[]workflowRun{checkRun(1, "a", conclusionSuccess), checkRun(2, "b", "queued"), gateRun(3, conclusionSuccess), gateRun(4, "queued")},
				true,
			)

			assert.Equal(t, []int64{}, ids(next.checks))
			assert.Equal(t, []int64{}, ids(next.gates))
		})
	})
}

func Test_stopped_ended(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("動いていた実行だけを、回が分かれても 1 つずつ、最後の状態で返す", func(t *testing.T) {
			t.Parallel()

			again := checkRun(1, "a", conclusionCancelled)
			again.Attempt = 2
			done := stopped{
				runs:    []workflowRun{again, checkRun(2, "b", conclusionSuccess), checkRun(3, "c", conclusionCancelled)},
				running: []workflowRun{checkRun(1, "a", "queued"), checkRun(2, "b", "queued"), checkRun(1, "a", "queued")},
			}

			assert.Equal(t, []workflowRun{again, checkRun(2, "b", conclusionSuccess)}, done.ended())
		})
	})
}

func Test_without(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ回の実行を除き、元の列を変えない", func(t *testing.T) {
			t.Parallel()

			runs := []workflowRun{checkRun(1, "a", "queued"), checkRun(2, "b", "queued")}

			assert.Equal(t, []int64{2}, ids(without(runs, []workflowRun{checkRun(1, "z", "failure")})))
			assert.Equal(t, []int64{1, 2}, ids(runs))
		})

		t.Run("回が違えば除かない", func(t *testing.T) {
			t.Parallel()

			again := checkRun(1, "a", "queued")
			again.Attempt = 2

			assert.Equal(t, []int64{1}, ids(without([]workflowRun{again}, []workflowRun{checkRun(1, "a", "queued")})))
		})
	})
}

func Test_controller_runs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("この pull request だけの CI Gate を受け入れる", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(gateRun(1, "queued"))

			got, err := controller{github: gh.github()}.runs(t.Context(), gh.pr, nil)

			require.NoError(t, err)
			assert.Equal(t, []int64{1}, ids(got))
		})

		t.Run("前に見えた実行がすべて在れば、増えた分も返す", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionSuccess), checkRun(2, "b", "queued"))

			got, err := controller{github: gh.github()}.runs(t.Context(), gh.pr, []workflowRun{checkRun(1, "a", "queued")})

			require.NoError(t, err)
			assert.Equal(t, []int64{1, 2}, ids(got))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ほかの pull request の分も兼ねる CI Gate が在れば失敗する", func(t *testing.T) {
			t.Parallel()

			gate := gateRun(1, "queued")
			gate.PullRequests = append(gate.PullRequests, linkedPullRequest{Number: 8})
			gh := newFakeGh(gate)

			_, err := controller{github: gh.github()}.runs(t.Context(), gh.pr, nil)

			require.ErrorIs(t, err, errShared)
		})

		t.Run("一覧を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("head_sha", "", errGh)

			_, err := controller{github: gh.github()}.runs(t.Context(), gh.pr, nil)

			require.ErrorIs(t, err, errGh)
		})

		t.Run("前に見えた実行が無ければ、名前を出して失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))

			_, err := controller{github: gh.github()}.runs(t.Context(), gh.pr, []workflowRun{checkRun(1, "a", "queued"), checkRun(2, "b", "queued")})

			require.ErrorIs(t, err, errRunList)
			require.ErrorContains(t, err, "b が一覧から消えました")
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

func Test_nextToStop(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("CI Gate が終わっていなければ、CI Gate だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]int64{2, 3},
				ids(nextToStop([]workflowRun{checkRun(1, "a", "queued"), gateRun(2, statusInProgress), gateRun(3, "queued")})),
			)
		})

		t.Run("CI Gate が終わっていれば、残りの検査を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]int64{1},
				ids(nextToStop([]workflowRun{checkRun(1, "a", "queued"), gateRun(2, "failure"), checkRun(3, "b", conclusionSuccess)})),
			)
		})

		t.Run("すべて終わっていれば、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, nextToStop([]workflowRun{gateRun(1, conclusionCancelled)}))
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

func Test_attempts(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実行の番号と回をつなぐ", func(t *testing.T) {
			t.Parallel()

			again := gateRun(3, "queued")
			again.Attempt = 2

			assert.Equal(t, "run 2 の 1 回目, run 3 の 2 回目", attempts([]workflowRun{gateRun(2, "queued"), again}))
		})
	})
}
