package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	version = "2026.7.12"
	digest  = "dad54e0b843908324282b8673f9c0ebc3a4da0c49ad2da309a49bfbc918ba180"
	goodKey = "mise-${{ runner.os }}-${{ runner.arch }}-2026.7.12-dad54e0b"
)

func Test_readPin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版 / digest / キャッシュキーを読み取る", func(t *testing.T) {
			t.Parallel()

			got := readPin(strings.Join([]string{
				"        key: mise-Linux-X64-2026.7.12-dad54e0b",
				"      env:",
				"        MISE_VERSION: " + version,
				"        MISE_SHA256: " + digest,
			}, "\n"))

			assert.Equal(t, misePin{version: version, digest: digest, cacheKey: "mise-Linux-X64-2026.7.12-dad54e0b"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み取れない値を空で返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, misePin{}, readPin("name: Setup mise"))
		})

		t.Run("空の値を空で返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, misePin{}, readPin("MISE_VERSION:   \nMISE_SHA256:\nkey: \t"))
		})
	})
}

func Test_readYAMLValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初に現れた値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a", readYAMLValue("  key: a\n  key: b", "key"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前の後ろだけが一致するキーを読まない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, readYAMLValue("restore-key: a", "key"))
		})

		t.Run("最初の値が空なら、後ろの同じキーで補わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, readYAMLValue("key:\nkey: b", "key"))
		})
	})
}

func Test_findViolations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("揃っていれば違反を報告しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findViolations(misePin{version: version, digest: digest, cacheKey: goodKey}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャッシュキーが版を含まなければ落とす", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, digest: digest, cacheKey: "mise-Linux-X64-2026.6.0-dad54e0b"})

			assert.Equal(t, []string{
				"キャッシュキーが版を含んでいません（版 2026.7.12 / キー mise-Linux-X64-2026.6.0-dad54e0b）",
			}, got)
		})

		t.Run("キャッシュキーが digest の先頭を含まなければ落とす", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, digest: digest, cacheKey: "mise-Linux-X64-2026.7.12-00000000"})

			assert.Equal(t, []string{
				"キャッシュキーが digest の先頭 8 桁を含んでいません（dad54e0b / キー mise-Linux-X64-2026.7.12-00000000）",
			}, got)
		})

		t.Run("digest の先頭 8 桁のうち 7 桁しか含まなければ落とす", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, digest: digest, cacheKey: "mise-Linux-X64-2026.7.12-dad54e0"})

			assert.Len(t, got, 1)
		})

		t.Run("8 桁より短い digest でも止まらずに調べる", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findViolations(misePin{version: version, digest: "dad", cacheKey: goodKey}))
		})

		t.Run("読み取れない値をそれぞれ違反として報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"MISE_VERSION を読み取れません",
				"MISE_SHA256 を読み取れません",
				"キャッシュの key を読み取れません",
			}, findViolations(misePin{}))
		})
	})
}
