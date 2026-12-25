package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustFilter(t *testing.T, raws ...string) filter {
	t.Helper()
	f, err := compileFilter(raws)
	require.NoError(t, err)
	return f
}

func Test_compileFilter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書いた順のまま、除外かどうかを区別して読む", func(t *testing.T) {
			t.Parallel()
			f := mustFilter(t, "docs/**", "!docs/a.md")
			require.Len(t, f, 2)
			assert.False(t, f[0].negated)
			assert.True(t, f[1].negated)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外だけの一覧を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := compileFilter([]string{"!docs/**"})
			require.ErrorIs(t, err, errPattern)
		})

		t.Run("解釈できないパターンが混ざった一覧を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := compileFilter([]string{"docs/**", "a[b"})
			require.ErrorIs(t, err, errPattern)
		})
	})
}

func Test_filter_matches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれか 1 つのパターンに当たれば選ぶ", func(t *testing.T) {
			t.Parallel()
			assert.True(t, mustFilter(t, "go.mod", "go.sum").matches("go.sum"))
		})

		t.Run("後ろの除外は前の一致を取り消す", func(t *testing.T) {
			t.Parallel()
			f := mustFilter(t, "docs/**", "!docs/a.md")
			assert.False(t, f.matches("docs/a.md"))
			assert.True(t, f.matches("docs/b.md"))
		})

		t.Run("除外の後ろの一致は選び直す", func(t *testing.T) {
			t.Parallel()
			f := mustFilter(t, "docs/**", "!docs/adr/**", "docs/adr/README.md")
			assert.True(t, f.matches("docs/adr/README.md"))
			assert.False(t, f.matches("docs/adr/0001.md"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どのパターンにも当たらなければ選ばない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, mustFilter(t, "go.mod").matches("go.sum"))
		})
	})
}

func Test_compilePattern(t *testing.T) {
	t.Parallel()

	matches := func(t *testing.T, raw, name string) bool {
		t.Helper()
		p, err := compilePattern(raw)
		require.NoError(t, err)
		return p.re.MatchString(name)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 つの * はディレクトリの区切りを越えない", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, "docs/*", "docs/a.md"))
			assert.False(t, matches(t, "docs/*", "docs/adr/a.md"))
		})

		t.Run("2 つの * はディレクトリの区切りを越える", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, "docs/**", "docs/adr/a.md"))
			assert.True(t, matches(t, "**.go", "internal/a/b.go"))
			assert.True(t, matches(t, "**.go", "main.go"))
		})

		t.Run("区切りの付いた 2 つの * は 0 階層にも当たる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, "**/*.sh", "a.sh"))
			assert.True(t, matches(t, "**/*.sh", "a/b/c.sh"))
			assert.True(t, matches(t, "docs/**/*.md", "docs/a.md"))
			assert.False(t, matches(t, "**/a.sh", "ba.sh"))
		})

		t.Run("? は直前の文字を省ける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, "*.jsx?", "a.js"))
			assert.True(t, matches(t, "*.jsx?", "a.jsx"))
			assert.False(t, matches(t, "*.jsx?", "a.jsxx"))
		})

		t.Run("+ は直前の文字の繰り返しに当たる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, "a+b", "aaab"))
			assert.False(t, matches(t, "a+b", "b"))
		})

		t.Run("角括弧は並べた文字か範囲の 1 文字に当たる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, "v[12]", "v2"))
			assert.True(t, matches(t, "v[0-9]+", "v10"))
			assert.False(t, matches(t, "v[12]", "v3"))
		})

		t.Run("正規表現の記号は文字どおりに当たる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, ".github/a(b)", ".github/a(b)"))
			assert.False(t, matches(t, ".github", "xgithub"))
		})

		t.Run("先頭がドットの名前にも * が当たる", func(t *testing.T) {
			t.Parallel()
			assert.True(t, matches(t, "env/*", "env/.env"))
		})

		t.Run("前後に余りのある名前には当たらない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, matches(t, "go.mod", "a/go.mod"))
			assert.False(t, matches(t, "go.mod", "go.mod.bak"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空のパターンを弾く", func(t *testing.T) {
			t.Parallel()
			_, err := compilePattern("!")
			require.ErrorIs(t, err, errPattern)
		})

		t.Run("逆順の範囲を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := compilePattern("[9-0]")
			require.ErrorIs(t, err, errPattern)
		})

		t.Run("解釈できない記号は元の文字列を添えて弾く", func(t *testing.T) {
			t.Parallel()
			_, err := compilePattern("docs/*?")
			require.ErrorIs(t, err, errPattern)
			assert.Contains(t, err.Error(), "docs/*?")
		})
	})
}

func Test_nextToken(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区切りの直後の **/ は区切りごと 1 つに読む", func(t *testing.T) {
			t.Parallel()
			got, ok := nextToken("a/**/b", 2, true)
			require.True(t, ok)
			assert.Equal(t, token{expr: `(?:.*/)?`, size: 3}, got)
		})

		t.Run("文字に続く **/ は ** だけを読む", func(t *testing.T) {
			t.Parallel()
			got, ok := nextToken("a**/b", 1, true)
			require.True(t, ok)
			assert.Equal(t, token{expr: `.*`, size: 2}, got)
		})

		t.Run("複数バイトの文字を 1 つに読む", func(t *testing.T) {
			t.Parallel()
			got, ok := nextToken("版", 0, false)
			require.True(t, ok)
			assert.Equal(t, token{expr: "版", size: len("版"), repeatable: true}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("繰り返す文字の無い ? と + を弾く", func(t *testing.T) {
			t.Parallel()
			_, ok := nextToken("?", 0, false)
			assert.False(t, ok)
			_, ok = nextToken("+", 0, false)
			assert.False(t, ok)
		})

		t.Run("** の直後の ? と + を弾く", func(t *testing.T) {
			t.Parallel()
			_, err := compilePattern("**?")
			require.ErrorIs(t, err, errPattern)
			_, err = compilePattern("**+")
			require.ErrorIs(t, err, errPattern)
		})

		t.Run("閉じない角括弧と、開きの無い閉じ括弧を弾く", func(t *testing.T) {
			t.Parallel()
			_, ok := nextToken("[ab", 0, false)
			assert.False(t, ok)
			_, ok = nextToken("]", 0, false)
			assert.False(t, ok)
		})

		t.Run("バックスラッシュを弾く", func(t *testing.T) {
			t.Parallel()
			_, ok := nextToken(`\*`, 0, false)
			assert.False(t, ok)
		})
	})
}
