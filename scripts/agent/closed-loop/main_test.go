package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("reportは報告を出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, run([]string{"report", "--from", testDay, "--to", testDay}, newEnvironment(t), &out))
			assert.Contains(t, out.String(), "セッション記録は渡されていません")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("下位コマンドが無ければ使い方の誤りとする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(nil, environment{}, &bytes.Buffer{}), errUsage)
		})

		t.Run("知らない下位コマンドは使い方の誤りとする", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run([]string{"unknown"}, environment{}, &bytes.Buffer{}), errUsage)
		})

		t.Run("引数の誤りを返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run([]string{"report", "--unknown"}, environment{}, &bytes.Buffer{}), errUsage)
		})
	})
}

func Test_parseReportOptions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡された値をそれぞれの欄に入れる", func(t *testing.T) {
			t.Parallel()

			opts, err := parseReportOptions([]string{"--from", "a", "--to", "b", "--transcripts", "c", "--codex", "d", "--json"})

			require.NoError(t, err)
			assert.Equal(t, reportOptions{from: new("a"), to: new("b"), transcripts: new("c"), codex: new("d"), json: true}, opts)
		})

		t.Run("渡されなかった値はnilにする", func(t *testing.T) {
			t.Parallel()

			opts, err := parseReportOptions(nil)

			require.NoError(t, err)
			assert.Equal(t, reportOptions{}, opts)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の無い引数は使い方の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := parseReportOptions([]string{"--from"})

			require.ErrorIs(t, err, errUsage)
		})

		t.Run("余分な引数は、その値を示して使い方の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := parseReportOptions([]string{"--json", "extra"})

			require.ErrorIs(t, err, errUsage)
			require.ErrorContains(t, err, "extra")
		})
	})
}
