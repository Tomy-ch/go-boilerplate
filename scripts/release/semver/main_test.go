package main

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingWriter は、何も書けない出力先。
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("繰り上げた版を 1 行で書き出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, run([]string{"v1.2.3", "minor"}, &out))
			assert.Equal(t, "v1.3.0\n", out.String())
		})

		t.Run("v の無い入力でも v 付きで書き出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, run([]string{"1.2.3", "patch"}, &out))
			assert.Equal(t, "v1.2.4\n", out.String())
		})

		t.Run("受け付ける最大の桁を、丸めずに繰り上げる", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, run([]string{"1.2.9223372036854775807", "patch"}, &out))
			assert.Equal(t, "v1.2.9223372036854775808\n", out.String())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数の誤りなら、何も書かずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			err := run([]string{"1.2.3"}, &out)

			require.ErrorIs(t, err, errBumpType)
			require.EqualError(t, err, "type must be patch | minor | major")
			assert.Empty(t, out.String())
		})

		t.Run("不正な版なら、何も書かずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			err := run([]string{"latest", "patch"}, &out)

			require.ErrorIs(t, err, errVersionFormat)
			require.EqualError(t, err, "version must be in the format X.Y.Z (optional leading 'v')")
			assert.Empty(t, out.String())
		})

		t.Run("版が無ければ、版の不足を伝えるエラーを返す", func(t *testing.T) {
			t.Parallel()

			err := run(nil, io.Discard)

			require.ErrorIs(t, err, errVersionRequired)
			require.EqualError(t, err, "version is required")
		})

		t.Run("書き出せなければ、そのエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run([]string{"1.2.3", "patch"}, failingWriter{}), io.ErrClosedPipe)
		})
	})
}

func Test_parseArgs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版と単位を取り出す", func(t *testing.T) {
			t.Parallel()

			raw, bump, err := parseArgs([]string{"1.2.3", "minor"})

			require.NoError(t, err)
			assert.Equal(t, "1.2.3", raw)
			assert.Equal(t, "minor", bump)
		})

		t.Run("余分な引数は無視する", func(t *testing.T) {
			t.Parallel()

			raw, bump, err := parseArgs([]string{"1.2.3", "patch", "extra"})

			require.NoError(t, err)
			assert.Equal(t, "1.2.3", raw)
			assert.Equal(t, "patch", bump)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数が無ければ、版の不足として報告する", func(t *testing.T) {
			t.Parallel()

			_, _, err := parseArgs(nil)

			require.ErrorIs(t, err, errVersionRequired)
		})

		t.Run("空文字の版は、不足として扱う", func(t *testing.T) {
			t.Parallel()

			_, _, err := parseArgs([]string{"", "patch"})

			require.ErrorIs(t, err, errVersionRequired)
		})

		t.Run("単位が無ければ、単位の誤りとして報告する", func(t *testing.T) {
			t.Parallel()

			_, _, err := parseArgs([]string{"1.2.3"})

			require.ErrorIs(t, err, errBumpType)
		})

		t.Run("未知の単位は、単位の誤りとして報告する", func(t *testing.T) {
			t.Parallel()

			_, _, err := parseArgs([]string{"1.2.3", "huge"})

			require.ErrorIs(t, err, errBumpType)
		})
	})
}

func Test_isBumpType(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("patch を単位と判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isBumpType("patch"))
		})

		t.Run("minor を単位と判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isBumpType("minor"))
		})

		t.Run("major を単位と判定する", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isBumpType("major"))
		})

		t.Run("未知の単位を弾く", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isBumpType("build"))
		})
	})
}

func Test_parseVersion(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の v を落とす", func(t *testing.T) {
			t.Parallel()

			got, err := parseVersion("v1.2.3")

			require.NoError(t, err)
			assert.Equal(t, version{major: 1, minor: 2, patch: 3}, got)
		})

		t.Run("v の無い表記をそのまま読む", func(t *testing.T) {
			t.Parallel()

			got, err := parseVersion("1.2.3")

			require.NoError(t, err)
			assert.Equal(t, version{major: 1, minor: 2, patch: 3}, got)
		})

		t.Run("各桁のゼロを受け付ける", func(t *testing.T) {
			t.Parallel()

			got, err := parseVersion("v0.0.0")

			require.NoError(t, err)
			assert.Equal(t, version{major: 0, minor: 0, patch: 0}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("桁が足りない表記を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("v1.2")

			require.ErrorIs(t, err, errVersionFormat)
		})

		t.Run("先頭ゼロを拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("v01.2.3")

			require.ErrorIs(t, err, errVersionFormat)
		})

		t.Run("プレリリース識別子付きを拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("v1.2.3-rc.1")

			require.ErrorIs(t, err, errVersionFormat)
		})

		t.Run("空文字を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("")

			require.ErrorIs(t, err, errVersionFormat)
		})

		t.Run("v が 2 つある表記を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("vv1.2.3")

			require.ErrorIs(t, err, errVersionFormat)
		})

		t.Run("末尾に改行がある表記を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("1.2.3\n")

			require.ErrorIs(t, err, errVersionFormat)
		})

		t.Run("繰り上げるとあふれる大きさの桁を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("1.2.18446744073709551615")

			require.ErrorIs(t, err, errVersionFormat)
		})

		t.Run("受け付ける最大より 1 大きい桁を、どの位置でも拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseVersion("9223372036854775808.0.0")
			require.ErrorIs(t, err, errVersionFormat)

			_, err = parseVersion("0.9223372036854775808.0")
			require.ErrorIs(t, err, errVersionFormat)

			_, err = parseVersion("0.0.9223372036854775808")
			require.ErrorIs(t, err, errVersionFormat)
		})
	})
}

func Test_version_next(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("patch は最下位だけを進める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, version{major: 1, minor: 2, patch: 4}, version{major: 1, minor: 2, patch: 3}.next(bumpPatch))
		})

		t.Run("minor は patch を 0 へ戻す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, version{major: 1, minor: 3, patch: 0}, version{major: 1, minor: 2, patch: 3}.next(bumpMinor))
		})

		t.Run("major は minor と patch を 0 へ戻す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, version{major: 2, minor: 0, patch: 0}, version{major: 1, minor: 2, patch: 3}.next(bumpMajor))
		})

		t.Run("patch の 9 の次は 10 になり、minor へ繰り上がらない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, version{major: 1, minor: 9, patch: 10}, version{major: 1, minor: 9, patch: 9}.next(bumpPatch))
		})

		t.Run("minor の 9 の次は 10 になり、major へ繰り上がらない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, version{major: 1, minor: 10, patch: 0}, version{major: 1, minor: 9, patch: 9}.next(bumpMinor))
		})
	})
}

func Test_version_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("v 付きの X.Y.Z で返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "v1.10.0", version{major: 1, minor: 10}.String())
		})
	})
}
