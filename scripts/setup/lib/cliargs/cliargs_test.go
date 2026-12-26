package cliargs

import (
	"bytes"
	"flag"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_New(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("--dry-run を付けなければ偽、付ければ真になる", func(t *testing.T) {
			t.Parallel()

			flags, dryRun := New("tool", io.Discard)
			assert.False(t, *dryRun)

			require.NoError(t, flags.Parse([]string{"--dry-run"}))
			assert.True(t, *dryRun)
		})

		t.Run("誤りと使い方を output へ書く", func(t *testing.T) {
			t.Parallel()

			var output bytes.Buffer

			flags, _ := New("tool", &output)
			require.Error(t, flags.Parse([]string{"--unknown"}))
			assert.Contains(t, output.String(), "unknown")
			assert.Contains(t, output.String(), "-dry-run")
		})
	})
}

func Test_Parse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置引数の後ろに置いたフラグも読む", func(t *testing.T) {
			t.Parallel()

			flags, dryRun := New("tool", io.Discard)

			values, err := Parse(flags, []string{"old", "new", "--dry-run"}, 2)
			require.NoError(t, err)
			assert.Equal(t, []string{"old", "new"}, values)
			assert.True(t, *dryRun)
		})

		t.Run("位置引数の間と前に置いたフラグも読む", func(t *testing.T) {
			t.Parallel()

			flags, dryRun := New("tool", io.Discard)
			name := flags.String("name", "", "")

			values, err := Parse(flags, []string{"--name", "x y", "old", "--dry-run", "new"}, 2)
			require.NoError(t, err)
			assert.Equal(t, []string{"old", "new"}, values)
			assert.Equal(t, "x y", *name)
			assert.True(t, *dryRun)
		})

		t.Run("引数が無くてもよい道具では、何も返さない", func(t *testing.T) {
			t.Parallel()

			flags, dryRun := New("tool", io.Discard)

			values, err := Parse(flags, nil, 0)
			require.NoError(t, err)
			assert.Empty(t, values)
			assert.False(t, *dryRun)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らないフラグを拒む", func(t *testing.T) {
			t.Parallel()

			flags, _ := New("tool", io.Discard)

			_, err := Parse(flags, []string{"--dryrun"}, 0)
			require.ErrorContains(t, err, "dryrun")
		})

		t.Run("余分な引数を拒む", func(t *testing.T) {
			t.Parallel()

			flags, _ := New("tool", io.Discard)

			_, err := Parse(flags, []string{"dry-run"}, 0)
			require.ErrorIs(t, err, ErrCount)
		})

		t.Run("足りない引数を拒む", func(t *testing.T) {
			t.Parallel()

			flags, _ := New("tool", io.Discard)

			_, err := Parse(flags, []string{"old", "--dry-run"}, 2)
			require.ErrorIs(t, err, ErrCount)
		})

		t.Run("使い方を求められたことを見分けられる", func(t *testing.T) {
			t.Parallel()

			flags, _ := New("tool", io.Discard)

			_, err := Parse(flags, []string{"--help"}, 0)
			require.ErrorIs(t, err, flag.ErrHelp)
		})
	})
}
