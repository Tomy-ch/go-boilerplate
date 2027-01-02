package validate

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_Repository(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("owner と repo の組を通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Repository("example-org/example-api"))
		})

		t.Run("リポジトリ名のドットとアンダースコアを通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Repository("org/example_api.v2"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("owner を欠いた値を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Repository("example-api"), ErrRepository)
		})

		t.Run("余分が続く値を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Repository("github.com/org/repo"), ErrRepository)
			require.ErrorIs(t, Repository("org/repo/sub"), ErrRepository)
			require.ErrorIs(t, Repository("org/repo (fork)"), ErrRepository)
			require.ErrorIs(t, Repository("org/repo\n"), ErrRepository)
		})

		t.Run("URL を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Repository("https://example.com/org/repo"), ErrRepository)
		})

		t.Run("owner の先頭のハイフンを拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Repository("-org/repo"), ErrRepository)
		})

		t.Run("空を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Repository(""), ErrRepository)
		})
	})
}

func Test_Year(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("4 桁の西暦を通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, Year("2026"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("桁の違う年を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Year("226"), ErrYear)
			require.ErrorIs(t, Year("20261"), ErrYear)
		})

		t.Run("数字以外を含む年を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Year("20x6"), ErrYear)
			require.ErrorIs(t, Year("２０２６"), ErrYear)
		})

		t.Run("前後に文字の付いた年を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Year(" 2026"), ErrYear)
			require.ErrorIs(t, Year("2026年"), ErrYear)
			require.ErrorIs(t, Year("2026\n"), ErrYear)
		})
	})
}

func Test_CodeOwners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("利用者、team、メールアドレスを通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, CodeOwners([]string{"@octocat", "@example-org/security", "owner@example.com"}))
		})

		t.Run("途中に # を含むメールアドレスを通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, CodeOwners([]string{"foo#bar@example.com"}))
		})

		t.Run("1 文字の利用者名を通す", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, CodeOwners([]string{"@a"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の指定を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, CodeOwners(nil), ErrNoOwners)
		})

		t.Run("@ の無い名前を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, CodeOwners([]string{"octocat"}), ErrOwner)
		})

		t.Run("空白を含む値を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, CodeOwners([]string{"@example org"}), ErrOwner)
			require.ErrorIs(t, CodeOwners([]string{"owner@example　.com"}), ErrOwner)
		})

		t.Run("ドメインにドットの無いメールアドレスを拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, CodeOwners([]string{"owner@localhost"}), ErrOwner)
		})

		t.Run("コメントの始まりと読まれる、# で始まるメールアドレスを拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, CodeOwners([]string{"#foo@example.com"}), ErrOwner)
		})

		t.Run("末尾がハイフンの名前を拒む", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, CodeOwners([]string{"@octocat-"}), ErrOwner)
		})

		t.Run("1 つでも不正なら拒み、その値を示す", func(t *testing.T) {
			t.Parallel()

			err := CodeOwners([]string{"@octocat", "bad owner"})
			require.ErrorIs(t, err, ErrOwner)
			require.ErrorContains(t, err, "bad owner")
		})
	})
}
