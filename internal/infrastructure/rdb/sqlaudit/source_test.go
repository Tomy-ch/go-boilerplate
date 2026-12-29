package sqlaudit

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fixtureCommit = "1111111111111111111111111111111111abcdef"
	fixtureTree   = "2222222222222222222222222222222222222222"
	fixtureBase   = "3333333333333333333333333333333333333333"
	fixtureHead   = "4444444444444444444444444444444444444444"
)

func sourceEnv() map[string]string {
	return map[string]string{
		"SQLAUDIT_COMMIT": fixtureCommit, "SQLAUDIT_TREE": fixtureTree, "SQLAUDIT_PARENTS": fixtureBase + "\n" + fixtureHead,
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

		t.Run("親が 1 つの commit は、その 1 つを読む", func(t *testing.T) {
			t.Parallel()
			got, err := readSource(map[string]string{"SQLAUDIT_PARENTS": fixtureBase})
			require.NoError(t, err)
			assert.Equal(t, []string{fixtureBase}, got.Parents)
		})

		t.Run("最初の commit は、親の無いまま読む", func(t *testing.T) {
			t.Parallel()
			got, err := readSource(map[string]string{"SQLAUDIT_PARENTS": ""})
			require.NoError(t, err)
			assert.Empty(t, got.Parents)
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

		t.Run("commit が空なら ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"SQLAUDIT_COMMIT": "", "GITHUB_SHA": ""})
			require.ErrorIs(t, err, ErrInvalidSource)
		})

		t.Run("commit が短い形なら ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"SQLAUDIT_COMMIT": "1111111", "GITHUB_SHA": ""})
			require.ErrorIs(t, err, ErrInvalidSource)
		})

		t.Run("commit が 40 文字でも、16 進数でなければ ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"SQLAUDIT_COMMIT": "g" + fixtureCommit[1:], "GITHUB_SHA": ""})
			require.ErrorIs(t, err, ErrInvalidSource)
		})

		t.Run("木が空なら ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"SQLAUDIT_TREE": ""})
			require.ErrorIs(t, err, ErrInvalidSource)
		})

		t.Run("親に commit でない値が混じれば ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"SQLAUDIT_PARENTS": fixtureBase + " HEAD"})
			require.ErrorIs(t, err, ErrInvalidSource)
		})

		t.Run("run の番号が数字でなければ ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"GITHUB_RUN_ID": "1 a"})
			require.ErrorIs(t, err, ErrInvalidSource)
		})

		t.Run("run の回数が数字でなければ ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"GITHUB_RUN_ATTEMPT": "1 a"})
			require.ErrorIs(t, err, ErrInvalidSource)
		})

		t.Run("checkout した物が run の対象と違えば ErrInvalidSource を返す", func(t *testing.T) {
			t.Parallel()
			_, err := readSource(map[string]string{"GITHUB_SHA": fixtureHead})
			require.ErrorIs(t, err, ErrInvalidSource)
		})
	})
}

func Test_verifySource(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての記録が同じ commit なら、食い違いは無い", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, verifySource(loadFixture(t), wantSource(), allRecords()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の commit の記録と、commit の無い記録を、区間を示して 1 件ずつ食い違いにする", func(t *testing.T) {
			t.Parallel()
			records := allRecords()
			records[0].Commit, records[len(records)-1].Commit = fixtureHead, ""
			assert.Equal(t, []Violation{
				{Reason: ReasonCommit, CaseID: "T1", SubCaseID: "main"},
				{Reason: ReasonCommit, CaseID: "T4", SubCaseID: "main"},
			}, verifySource(loadFixture(t), wantSource(), records))
		})

		versionsOfLast := func(versions map[string]string) []Violation {
			records := allRecords()
			records[len(records)-1].Versions = versions
			return verifySource(loadFixture(t), wantSource(), records)
		}
		mismatched := []Violation{{Reason: ReasonVersions, CaseID: "T4", SubCaseID: "main"}}

		t.Run("最後の 1 件だけが違う版でも、区間を示して食い違いにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, mismatched, versionsOfLast(map[string]string{"go": "1.1"}))
		})

		t.Run("版の無い記録は、区間を示して食い違いにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, mismatched, versionsOfLast(nil))
		})

		t.Run("決めていない物の版がある記録は、区間を示して食い違いにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, mismatched, versionsOfLast(map[string]string{"go": "1.0", "other": "1"}))
		})

		t.Run("期待値に無い区間の ID は、食い違いに載せない", func(t *testing.T) {
			t.Parallel()
			stray := txRecord()
			stray.CaseID, stray.Commit = "observed", fixtureHead
			assert.Equal(t, []Violation{{Reason: ReasonCommit}}, verifySource(loadFixture(t), wantSource(), []Record{stray}))
		})
	})
}
