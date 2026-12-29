package sqlaudit

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fixtureCommit = "1111111111111111111111111111111111111111"
	fixtureTree   = "2222222222222222222222222222222222222222"
	fixtureBase   = "3333333333333333333333333333333333333333"
	fixtureHead   = "4444444444444444444444444444444444444444"
)

func sourceEnv() map[string]string {
	return map[string]string{
		"SQLAUDIT_COMMIT": fixtureCommit, "SQLAUDIT_TREE": fixtureTree, "SQLAUDIT_PARENTS": fixtureBase + " " + fixtureHead + " ",
		"GITHUB_SHA": fixtureCommit, "GITHUB_RUN_ID": "10", "GITHUB_RUN_ATTEMPT": "2",
	}
}

func wantSource() Source {
	return Source{
		Commit: fixtureCommit, Tree: fixtureTree, Parents: []string{fixtureBase, fixtureHead}, RunID: "10", RunAttempt: "2",
	}
}

func readSource(changes map[string]string) (Source, error) {
	env := sourceEnv()
	maps.Copy(env, changes)
	return sourceOf(func(name string) string { return env[name] })
}

func Test_sourceOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("commit と木、親、run を読む", func(t *testing.T) {
			t.Parallel()
			got, err := readSource(nil)
			require.NoError(t, err)
			assert.Equal(t, wantSource(), got)
		})

		t.Run("GitHub Actions の外では、run の無いまま読む", func(t *testing.T) {
			t.Parallel()
			got, err := readSource(map[string]string{"GITHUB_SHA": "", "GITHUB_RUN_ID": "", "GITHUB_RUN_ATTEMPT": ""})
			require.NoError(t, err)
			assert.Equal(t, Source{Commit: fixtureCommit, Tree: fixtureTree, Parents: []string{fixtureBase, fixtureHead}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for name, changes := range map[string]map[string]string{
			"commit が空":                {"SQLAUDIT_COMMIT": "", "GITHUB_SHA": ""},
			"commit が短い形":              {"SQLAUDIT_COMMIT": "1111111", "GITHUB_SHA": ""},
			"木が空":                      {"SQLAUDIT_TREE": ""},
			"親に commit でない値が混じる":       {"SQLAUDIT_PARENTS": fixtureBase + " HEAD"},
			"checkout した物が run の対象と違う": {"GITHUB_SHA": fixtureHead},
		} {
			t.Run(name+"なら失敗する", func(t *testing.T) {
				t.Parallel()
				_, err := readSource(changes)
				require.ErrorIs(t, err, ErrInvalidSource)
			})
		}
	})
}

func Test_verifySource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての記録が同じ commit なら、食い違いは無い", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, verifySource(wantSource(), allRecords()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の commit の記録と、commit の無い記録を、1 件ずつ食い違いにする", func(t *testing.T) {
			t.Parallel()
			records := allRecords()
			records[0].Commit, records[2].Commit = fixtureHead, ""
			assert.Equal(t, []Violation{{Reason: ReasonCommit}, {Reason: ReasonCommit}}, verifySource(wantSource(), records))
		})
	})
}
