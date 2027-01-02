package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_copiedFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全部の段の COPY の元を、重複なしの名前順で返す", func(t *testing.T) {
			t.Parallel()

			got, err := copiedFiles("FROM a AS one\nCOPY b.txt a.txt ./\nFROM c\nCOPY b.txt dir/c.txt ./\nCOPY --from=one /out/ /bin/\n")

			require.NoError(t, err)
			assert.Equal(t, []string{"a.txt", "b.txt", "dir/c.txt"}, got)
		})

		t.Run("コメントの中の命令を読まない", func(t *testing.T) {
			t.Parallel()

			got, err := copiedFiles("FROM a\n# COPY z.txt ./\nRUN one \\\n  # ADD y.txt ./\n  && two\nCOPY a.txt ./\n")

			require.NoError(t, err)
			assert.Equal(t, []string{"a.txt"}, got)
		})

		t.Run("認証の secret の mount は取り込みと数えない", func(t *testing.T) {
			t.Parallel()

			got, err := copiedFiles("FROM a\nCOPY a.txt ./\nRUN --mount=type=secret,id=github_token \\\n  build\n")

			require.NoError(t, err)
			assert.Equal(t, []string{"a.txt"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("COPY が無ければ、入力なしとせず失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := copiedFiles("FROM a\nRUN b\n")

			require.ErrorIs(t, err, errNoInput)
		})

		t.Run("ADD は失敗する", func(t *testing.T) {
			t.Parallel()

			requireUnsupported(t, "FROM a\nCOPY a.txt ./\nadd b.txt ./\n")
		})

		t.Run("ONBUILD は失敗する", func(t *testing.T) {
			t.Parallel()

			requireUnsupported(t, "FROM a\nCOPY a.txt ./\nONBUILD COPY b.txt ./\n")
		})

		t.Run("作業ツリーを読む mount は失敗する", func(t *testing.T) {
			t.Parallel()

			requireUnsupported(t, "FROM a\nCOPY a.txt ./\nRUN --mount=type=bind,source=b,target=/b build\n")
		})

		t.Run("読み取れない COPY は失敗する", func(t *testing.T) {
			t.Parallel()

			requireUnsupported(t, "FROM a\nCOPY a.txt ./\nCOPY *.txt ./\n")
		})

		t.Run("後で宣言される段からの COPY は失敗する", func(t *testing.T) {
			t.Parallel()

			requireUnsupported(t, "FROM a\nCOPY a.txt ./\nCOPY --from=later /b /b\nFROM c AS later\n")
		})

		t.Run("知らない命令は失敗する", func(t *testing.T) {
			t.Parallel()

			requireUnsupported(t, "FROM a\nCOPY a.txt ./\nCO b.txt ./\n")
		})

		t.Run("命令に分けられなければ失敗する", func(t *testing.T) {
			t.Parallel()

			requireUnsupported(t, "# syntax=docker/dockerfile:1\nFROM a\nCOPY a.txt ./\n")
		})
	})
}

func Test_parse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("継続する行を 1 つの命令にまとめる", func(t *testing.T) {
			t.Parallel()

			got, err := parse("from a\n\nRUN one \\\n    # 途中のコメント\n    two\nCMD []\n")

			require.NoError(t, err)
			assert.Equal(t, []instruction{
				{name: "FROM", args: []string{"a"}},
				{name: "RUN", args: []string{"one", "two"}, continued: true},
				{name: "CMD", args: []string{"[]"}},
			}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行の継続の文字を変える指定は失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parse("# escape=`\nFROM a\n")

			require.ErrorIs(t, err, errUnsupported)
		})

		t.Run("大文字の構文の指定も失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parse("#SYNTAX = docker/dockerfile:1\nFROM a\n")

			require.ErrorIs(t, err, errUnsupported)
		})

		t.Run("語の途中で行を継げば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parse("FROM a\nCO\\\nPY a.txt ./\n")

			require.ErrorIs(t, err, errUnsupported)
		})

		t.Run("行の継続のまま終われば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parse("FROM a\nCOPY a.txt \\\n")

			require.ErrorIs(t, err, errUnsupported)
		})
	})
}

func Test_stageName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("段の名前を小文字で返す", func(t *testing.T) {
			t.Parallel()

			got, ok := stageName([]string{"--platform=x", "a", "as", "Builder"})

			assert.True(t, ok)
			assert.Equal(t, "builder", got)
		})

		t.Run("名前の無い段は、無いと返す", func(t *testing.T) {
			t.Parallel()

			_, ok := stageName([]string{"a"})

			assert.False(t, ok)
		})
	})
}

func Test_copySources(t *testing.T) {
	t.Parallel()

	stages := map[string]bool{"builder": true}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行き先を除いたパスを返す", func(t *testing.T) {
			t.Parallel()

			got, err := copySources(instruction{name: "COPY", args: []string{"a.txt", "dir/b-c.yaml", "./"}}, stages)

			require.NoError(t, err)
			assert.Equal(t, []string{"a.txt", "dir/b-c.yaml"}, got)
		})

		t.Run("宣言した段からの COPY は、取り込むものが無い", func(t *testing.T) {
			t.Parallel()

			got, err := copySources(instruction{name: "COPY", args: []string{"--from=Builder", "/out/", "/bin/"}}, stages)

			require.NoError(t, err)
			assert.Empty(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("外のイメージからの COPY は失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "--from=alpine:3", "/a", "/b")
		})

		t.Run("ほかの指定が付いた COPY は失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "--chmod=755", "a.txt", "./")
		})

		t.Run("glob は失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "python/*.txt", "./")
		})

		t.Run("変数は失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "$FILE", "./")
		})

		t.Run("作業ツリーの全体は失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, ".", "./")
		})

		t.Run("外を指すパスは失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "a/../../b", "./")
		})

		t.Run("別の書き方になるパスは失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "a//b", "./")
			requireBadCopy(t, "a/./b", "./")
		})

		t.Run("末尾に区切りが付くディレクトリは失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "dir/", "./")
		})

		t.Run("JSON の形は失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, `["a.txt",`, `"./"]`)
		})

		t.Run("heredoc は失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "<<EOF", "/a")
		})

		t.Run("行き先が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			requireBadCopy(t, "a.txt")
		})

		t.Run("2 行にわたれば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := copySources(instruction{name: "COPY", args: []string{"a.txt", "./"}, continued: true}, stages)

			require.ErrorIs(t, err, errUnsupported)
		})
	})
}

func Test_readsNoContext(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("mount の無い命令と、認証の secret の mount は、読まないとする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, readsNoContext([]string{"apk", "add"}))
			assert.True(t, readsNoContext([]string{"--mount=type=secret,id=github_token", "b"}))
		})

		t.Run("ほかの mount は、読むとする", func(t *testing.T) {
			t.Parallel()

			assert.False(t, readsNoContext([]string{"--mount=type=cache,target=/a", "b"}))
			assert.False(t, readsNoContext([]string{"--mount=target=/a", "b"}))
			assert.False(t, readsNoContext([]string{"--mount=type=secret,id=github_token,type=bind,target=/a", "b"}))
			assert.False(t, readsNoContext([]string{"--mount=type=secret,id=tool_config", "b"}))
			assert.False(t, readsNoContext([]string{"--mount", "type=bind,target=/a", "b"}))
		})

		t.Run("heredoc は、行に分けて読めないので、読むとする", func(t *testing.T) {
			t.Parallel()

			assert.False(t, readsNoContext([]string{"cat<<EOF"}))
		})
	})
}

func Test_unsupported(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("命令の全体を示す", func(t *testing.T) {
			t.Parallel()

			err := unsupported(instruction{name: "ADD", args: []string{"a", "b"}})

			require.ErrorIs(t, err, errUnsupported)
			require.ErrorContains(t, err, "ADD a b")
		})
	})
}

func requireUnsupported(t *testing.T, dockerfile string) {
	t.Helper()

	_, err := copiedFiles(dockerfile)
	require.ErrorIs(t, err, errUnsupported)
}

func requireBadCopy(t *testing.T, args ...string) {
	t.Helper()

	_, err := copySources(instruction{name: "COPY", args: args}, map[string]bool{"builder": true})
	require.ErrorIs(t, err, errUnsupported)
}
