package send

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_parseIndex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("項目を書かれた順に読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseIndex([]byte(`{"entries":[{"windowId":"b","feedbackIssue":3},{"windowId":"a","updatedAt":15}]}`))

			require.NoError(t, err)
			assert.Equal(t, index{Entries: []entry{{WindowID: "b", FeedbackIssue: new(3)}, {WindowID: "a", UpdatedAt: 15}}}, got)
		})

		t.Run("空の一覧を読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseIndex([]byte(`{"entries":[]}`))

			require.NoError(t, err)
			assert.Empty(t, got.Entries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSONでなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseIndex([]byte(`{"entries":[`))
			require.ErrorIs(t, err, errIndex)
		})

		t.Run("一覧が無いか、形が違えば失敗する", func(t *testing.T) {
			t.Parallel()

			for _, content := range []string{"null", "{}", `{"unrelated":[]}`, `{"entries":null}`, `{"entries":"a"}`, `{"entries":["a"]}`} {
				_, err := parseIndex([]byte(content))
				require.ErrorIs(t, err, errIndex, content)
			}
		})

		t.Run("知らない欄があれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseIndex([]byte(`{"entries":[],"extra":1}`))
			require.ErrorIs(t, err, errIndex)
		})

		t.Run("不正な項目が1つでもあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseIndex([]byte(`{"entries":[{"windowId":"a"},{"windowId":" "}]}`))
			require.ErrorIs(t, err, errIndex)
		})

		t.Run("同じ窓が2つあれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseIndex([]byte(`{"entries":[{"windowId":"a"},{"windowId":"a"}]}`))
			require.ErrorIs(t, err, errIndex)
		})

		t.Run("同じIssueが2つの窓に結び付いていれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseIndex([]byte(`{"entries":[{"windowId":"a","feedbackIssue":3},{"windowId":"b","feedbackIssue":3}]}`))
			require.ErrorIs(t, err, errIndex)
		})
	})
}

func Test_parseEntry(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての欄を読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseEntry(itemOf(t, `{"windowId":"w","branch":"b","parentIssue":4,"feedbackIssue":3,"commentPending":true,`+
				`"candidateComment":"retired","updatedAt":15}`))

			require.NoError(t, err)
			assert.Equal(t, entry{
				WindowID:         "w",
				Branch:           "b",
				ParentIssue:      new(4),
				FeedbackIssue:    new(3),
				CommentPending:   true,
				CandidateComment: retired,
				UpdatedAt:        15,
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らない欄とnullを拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, entryError(`{"windowId":"w","unknown":7}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","branch":null}`), errIndex)
		})

		t.Run("型の合わない値を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, entryError(`{"windowId":1}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","feedbackIssue":"3"}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","parentIssue":1.5}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","updatedAt":"1"}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","commentPending":"yes"}`), errIndex)
		})

		t.Run("窓のIDが無いか空白なら拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, entryError(`{}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":" "}`), errIndex)
		})

		t.Run("正でない番号と、負の時刻を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, entryError(`{"windowId":"w","feedbackIssue":0}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","parentIssue":-1}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","updatedAt":-1}`), errIndex)
		})

		t.Run("JSONで正確に表せない大きさの番号と時刻を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, entryError(`{"windowId":"w","feedbackIssue":9007199254740992}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","updatedAt":9007199254740992}`), errIndex)
		})

		t.Run("旧い経路の印が、決めた語でなければ拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, entryError(`{"windowId":"w","candidateComment":""}`), errIndex)
			require.ErrorIs(t, entryError(`{"windowId":"w","candidateComment":"other"}`), errIndex)
		})
	})
}

func Test_validNumber(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1から、JSONで正確に表せる最大の整数までを認める", func(t *testing.T) {
			t.Parallel()

			assert.True(t, validNumber(1))
			assert.True(t, validNumber(9007199254740991))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以下と、上限を超える値を認めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, validNumber(0))
			assert.False(t, validNumber(9007199254740992))
		})
	})
}

func Test_absentOrValid(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("無い番号と、1以上の番号を認める", func(t *testing.T) {
			t.Parallel()

			assert.True(t, absentOrValid(nil))
			assert.True(t, absentOrValid(new(1)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以下を認めない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, absentOrValid(new(0)))
			assert.False(t, absentOrValid(new(-1)))
		})
	})
}

func Test_index_find(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓のIDで引く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, &entry{WindowID: "b", UpdatedAt: 2}, index{Entries: []entry{{WindowID: "a"}, {WindowID: "b", UpdatedAt: 2}}}.find("b"))
		})

		t.Run("無ければnilを返す", func(t *testing.T) {
			t.Parallel()
			assert.Nil(t, index{Entries: []entry{{WindowID: "a"}}}.find("b"))
		})
	})
}

func Test_index_holds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("いずれかの窓に結び付いた番号だけを真とする", func(t *testing.T) {
			t.Parallel()

			store := index{Entries: []entry{{WindowID: "a"}, {WindowID: "b", FeedbackIssue: new(3)}}}

			assert.True(t, store.holds(3))
			assert.False(t, store.holds(4))
		})
	})
}

func Test_index_with(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓のIDの順に足し、元の索引を変えない", func(t *testing.T) {
			t.Parallel()

			store := index{Entries: []entry{{WindowID: "a"}, {WindowID: "c"}}}

			assert.Equal(t, index{Entries: []entry{{WindowID: "a"}, {WindowID: "b"}, {WindowID: "c"}}}, store.with(entry{WindowID: "b"}))
			assert.Equal(t, index{Entries: []entry{{WindowID: "a"}, {WindowID: "c"}}}, store)
		})

		t.Run("同じ窓を置き換え、元の索引を変えない", func(t *testing.T) {
			t.Parallel()

			store := index{Entries: []entry{{WindowID: "a", UpdatedAt: 1}, {WindowID: "b"}}}

			assert.Equal(t, index{Entries: []entry{{WindowID: "a", UpdatedAt: 2}, {WindowID: "b"}}}, store.with(entry{WindowID: "a", UpdatedAt: 2}))
			assert.Equal(t, int64(1), store.Entries[0].UpdatedAt)
		})
	})
}

func Test_index_retire(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保留の窓だけを廃止とし、番号と帰属を残し、元の索引を変えない", func(t *testing.T) {
			t.Parallel()

			store := index{Entries: []entry{{WindowID: "a", CommentPending: true, FeedbackIssue: new(3), Branch: "b"}, {WindowID: "b"}}}

			got, changed := store.retire()

			assert.True(t, changed)
			assert.Equal(t, []entry{{WindowID: "a", CandidateComment: retired, FeedbackIssue: new(3), Branch: "b"}, {WindowID: "b"}}, got.Entries)
			assert.True(t, store.Entries[0].CommentPending)
		})

		t.Run("廃止する窓が無ければ、変わらなかったと示す", func(t *testing.T) {
			t.Parallel()

			_, changed := index{Entries: []entry{{WindowID: "a", CandidateComment: retired}}}.retire()
			assert.False(t, changed)
		})
	})
}

func Test_needsSend(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("索引に無い窓と、番号の無い窓を送る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, needsSend(nil))
			assert.True(t, needsSend(&entry{WindowID: "a"}))
		})

		t.Run("番号のある窓を送らない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, needsSend(&entry{FeedbackIssue: new(3)}))
		})

		t.Run("旧い経路の窓は、番号が無くても送らない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, needsSend(&entry{CandidateComment: retired}))
			assert.False(t, needsSend(&entry{CommentPending: true}))
		})
	})
}

func Test_index_claimed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結び付いた番号だけを集める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, map[int]bool{3: true}, index{Entries: []entry{{WindowID: "a"}, {WindowID: "b", FeedbackIssue: new(3)}}}.claimed())
		})
	})
}

func itemOf(t *testing.T, content string) map[string]json.RawMessage {
	t.Helper()

	var item map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(content), &item))

	return item
}

func entryError(content string) error {
	_, err := parseIndex([]byte(`{"entries":[` + content + `]}`))

	return err
}
