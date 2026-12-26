package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const spec = "openapi: 3.1.0\ninfo:\n  title: go-boilerplate\n  version: 1.0.0\npaths: {}"

func readSpec(content string) func() (string, error) {
	return func() (string, error) { return content, nil }
}

func Test_planStamp(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版が違えば、書き換えた後の内容を返す", func(t *testing.T) {
			t.Parallel()

			got, err := planStamp("release/v2.3.0", readSpec(spec))
			require.NoError(t, err)
			assert.Equal(t, stampPlan{
				kind: stampWrite, from: "1.0.0", to: "2.3.0",
				content: strings.Replace(spec, "version: 1.0.0", "version: 2.3.0", 1),
			}, got)
		})

		t.Run("版が同じなら書き換えない", func(t *testing.T) {
			t.Parallel()

			got, err := planStamp("release/v1.0.0", readSpec(spec))
			require.NoError(t, err)
			assert.Equal(t, stampPlan{kind: stampUnchanged, from: "1.0.0", to: "1.0.0"}, got)
		})

		t.Run("対象外の ref では spec を読まない", func(t *testing.T) {
			t.Parallel()

			got, err := planStamp("feature/x", func() (string, error) {
				t.Error("spec を読んだ")

				return "", nil
			})
			require.NoError(t, err)
			assert.Equal(t, stampPlan{kind: stampSkip}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("version 行が無ければ、対象外ではなく欠落として返す", func(t *testing.T) {
			t.Parallel()

			got, err := planStamp("release/v2.3.0", readSpec("openapi: 3.1.0\npaths: {}"))
			require.NoError(t, err)
			assert.Equal(t, stampPlan{kind: stampMissing}, got)
		})

		t.Run("spec を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			errRead := xerrors.New("read failed")
			_, err := planStamp("release/v2.3.0", func() (string, error) { return "", errRead })
			require.ErrorIs(t, err, errRead)
		})
	})
}

func Test_deriveVersion(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リリースの枝の名前から版を取り出す", func(t *testing.T) {
			t.Parallel()

			got, ok := deriveVersion("release/v2.2.0")
			assert.True(t, ok)
			assert.Equal(t, "2.2.0", got)
		})

		t.Run("各桁のゼロを受け付ける", func(t *testing.T) {
			t.Parallel()

			got, ok := deriveVersion("release/v0.0.0")
			assert.True(t, ok)
			assert.Equal(t, "0.0.0", got)
		})

		t.Run("2 桁以上の版も取り出す", func(t *testing.T) {
			t.Parallel()

			got, ok := deriveVersion("release/v10.12.34")
			assert.True(t, ok)
			assert.Equal(t, "10.12.34", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リリースの枝以外は対象にしない", func(t *testing.T) {
			t.Parallel()

			_, ok := deriveVersion("feature/1234-something")
			assert.False(t, ok)
		})

		t.Run("空の ref は対象にしない", func(t *testing.T) {
			t.Parallel()

			_, ok := deriveVersion("")
			assert.False(t, ok)
		})

		t.Run("桁の足りない版は対象にしない", func(t *testing.T) {
			t.Parallel()

			_, ok := deriveVersion("release/v2.2")
			assert.False(t, ok)
		})

		t.Run("プレリリースの識別子が付いた版は対象にしない", func(t *testing.T) {
			t.Parallel()

			_, ok := deriveVersion("release/v2.2.0-rc1")
			assert.False(t, ok)
		})

		t.Run("先頭がゼロの桁は対象にしない", func(t *testing.T) {
			t.Parallel()

			_, major := deriveVersion("release/v01.2.3")
			assert.False(t, major)

			_, minor := deriveVersion("release/v1.02.3")
			assert.False(t, minor)

			_, patch := deriveVersion("release/v1.2.03")
			assert.False(t, patch)
		})

		t.Run("前後に余分な文字がある ref は対象にしない", func(t *testing.T) {
			t.Parallel()

			_, ok := deriveVersion("x/release/v2.2.0")
			assert.False(t, ok)
		})
	})
}

func Test_readVersion(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("info 直下の version を読む", func(t *testing.T) {
			t.Parallel()

			got, ok := readVersion(spec)
			assert.True(t, ok)
			assert.Equal(t, "1.0.0", got)
		})

		t.Run("行末の CR を版に含めない", func(t *testing.T) {
			t.Parallel()

			got, ok := readVersion("info:\r\n  version: 1.0.0\r\n")
			assert.True(t, ok)
			assert.Equal(t, "1.0.0", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("version 行が無ければ見つからないと返す", func(t *testing.T) {
			t.Parallel()

			_, ok := readVersion("openapi: 3.1.0\ninfo:\n  title: x\n")
			assert.False(t, ok)
		})

		t.Run("深さの違う version 行を拾わない", func(t *testing.T) {
			t.Parallel()

			_, ok := readVersion("components:\n  schemas:\n    X:\n      version: 9.9.9\n")
			assert.False(t, ok)
		})
	})
}

func Test_replaceVersion(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初の version 行だけを差し替える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				"a\n  version: 2.2.0\nb\n  version: 9\n",
				replaceVersion("a\n  version: 1.0.0\nb\n  version: 9\n", "2.2.0"))
		})

		t.Run("行末の CR を残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "  version: 2.2.0\r\nb\r\n", replaceVersion("  version: 1.0.0\r\nb\r\n", "2.2.0"))
		})

		t.Run("置換の記号を含む値も、そのまま書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "  version: $0${1}", replaceVersion("  version: 1.0.0", "$0${1}"))
		})

		t.Run("version 行が無ければ何も変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "openapi: 3.1.0", replaceVersion("openapi: 3.1.0", "2.2.0"))
		})
	})
}
