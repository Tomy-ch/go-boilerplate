package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

const (
	version = "2026.7.12"
	digest  = "dad54e0b843908324282b8673f9c0ebc3a4da0c49ad2da309a49bfbc918ba180"
	goodKey = "mise-${{ runner.os }}-${{ runner.arch }}-2026.7.12-dad54e0b"
	noKey   = "キャッシュの key を読み取れません（取得のステップの BINARY か、mise という名前のファイルを path に持つキャッシュを探します）"
)

// action は、mise の実行ファイルを cacheKey で出し入れし、取得する setup-mise の定義を返す。
// steps は、その前に置くステップの行。
func action(cacheKey string, steps ...string) string {
	return strings.Join(append(append([]string{"runs:", "  steps:"}, steps...),
		"    - uses: actions/cache@v6",
		"      with:",
		"        path: ${{ steps.paths.outputs.binary }}",
		"        key: "+cacheKey,
		"    - run: install",
		"      env:",
		"        MISE_VERSION: "+version+" # 版",
		"        MISE_SHA256: "+digest,
		"        BINARY: ${{ steps.paths.outputs.binary }}",
		"",
	), "\n")
}

func readAction(t *testing.T, body string) misePin {
	t.Helper()

	steps, err := workflow.ParseAction(actionFile, body)
	require.NoError(t, err)

	pin, err := readPin(steps)
	require.NoError(t, err)

	return pin
}

func Test_readPin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版 / digest / キャッシュキーを読み取る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, misePin{version: version, digest: digest, cacheKeys: []string{goodKey}}, readAction(t, action(goodKey)))
		})

		t.Run("別のキャッシュのキーを、mise のキーとして読まない", func(t *testing.T) {
			t.Parallel()

			got := readAction(t, action("mise-old",
				"    - uses: actions/cache@v6", "      with:", "        path: ~/other", "        key: "+goodKey))

			assert.Equal(t, []string{"mise-old"}, got.cacheKeys)
		})

		t.Run("同じ実行ファイルを出し入れするキャッシュが複数あれば、すべて読む", func(t *testing.T) {
			t.Parallel()

			got := readAction(t, action("save",
				"    - uses: actions/cache/restore@v6", "      with:", "        path: ${{ steps.paths.outputs.binary }}", "        key: restore"))

			assert.Equal(t, []string{"restore", "save"}, got.cacheKeys)
		})

		t.Run("空の値を空で返す", func(t *testing.T) {
			t.Parallel()

			got := readAction(t, "runs:\n  steps:\n    - env:\n        MISE_VERSION: 1\n        MISE_SHA256:\n")

			assert.Equal(t, misePin{version: "1"}, got)
		})

		t.Run("実行ファイルの場所が分からなければ、場所の無いキャッシュのキーを mise のものと見なさない", func(t *testing.T) {
			t.Parallel()

			got := readAction(t, "runs:\n  steps:\n    - with:\n        key: a\n    - env:\n        MISE_VERSION: 1\n")

			assert.Empty(t, got.cacheKeys)
		})

		t.Run("キャッシュでないアクションの key を、mise のキーとして読まない", func(t *testing.T) {
			t.Parallel()

			got := readAction(t, action("mise-old",
				"    - uses: ./.github/actions/x", "      with:", "        path: ${{ steps.paths.outputs.binary }}", "        key: "+goodKey))

			assert.Equal(t, []string{"mise-old"}, got.cacheKeys)
		})

		t.Run("空のキーを、読み飛ばさずに空で返す", func(t *testing.T) {
			t.Parallel()

			got := readAction(t, action(goodKey,
				"    - uses: actions/cache/restore@v6", "      with:", "        path: ${{ steps.paths.outputs.binary }}", "        key:"))

			assert.Equal(t, []string{"", goodKey}, got.cacheKeys)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("mise を取得するステップが無ければ、値の不一致と区別して失敗する", func(t *testing.T) {
			t.Parallel()

			steps, err := workflow.ParseAction(actionFile, "runs:\n  steps:\n    - run: x\n")
			require.NoError(t, err)

			_, err = readPin(steps)

			require.ErrorIs(t, err, errNoInstall)
		})
	})
}

func Test_cachesBinary(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("path が実行ファイルの場所と同じなら含む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, cachesBinary("${{ steps.p.outputs.binary }}", "${{ steps.p.outputs.binary }}"))
		})

		t.Run("複数の path の 1 つが実行ファイルの場所なら含む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, cachesBinary("~/x\n${{ steps.p.outputs.binary }}\n", "${{ steps.p.outputs.binary }}"))
		})

		t.Run("別の式で書いた、mise という名前のファイルも含む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, cachesBinary("${{ steps.p.outputs.bin }}/mise", "${{ steps.p.outputs.binary }}"))
		})

		t.Run("ほかのファイルなら含まない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, cachesBinary("~/other", "${{ steps.p.outputs.binary }}"))
		})

		t.Run("実行ファイルの場所が分からなければ、空の path を含むと見なさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, cachesBinary("", ""))
		})
	})
}

func Test_findViolations(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("揃っていれば違反を報告しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findViolations(misePin{version: version, digest: digest, cacheKeys: []string{goodKey}}))
		})

		t.Run("8 桁より短い digest でも止まらずに調べる", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findViolations(misePin{version: version, digest: "dad", cacheKeys: []string{goodKey}}))
		})

		t.Run("キャッシュキーが版を含まなければ落とす", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, digest: digest, cacheKeys: []string{"mise-Linux-X64-2026.6.0-dad54e0b"}})

			assert.Equal(t, []string{
				"キャッシュキーが版を含んでいません（版 2026.7.12 / キー mise-Linux-X64-2026.6.0-dad54e0b）",
			}, got)
		})

		t.Run("キャッシュキーが digest の先頭を含まなければ落とす", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, digest: digest, cacheKeys: []string{"mise-Linux-X64-2026.7.12-00000000"}})

			assert.Equal(t, []string{
				"キャッシュキーが digest の先頭 8 桁を含んでいません（dad54e0b / キー mise-Linux-X64-2026.7.12-00000000）",
			}, got)
		})

		t.Run("digest の先頭 8 桁のうち 7 桁しか含まなければ落とす", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, digest: digest, cacheKeys: []string{"mise-Linux-X64-2026.7.12-dad54e0"}})

			assert.Equal(t, []string{
				"キャッシュキーが digest の先頭 8 桁を含んでいません（dad54e0b / キー mise-Linux-X64-2026.7.12-dad54e0）",
			}, got)
		})

		t.Run("読み取れない値をそれぞれ違反として報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"MISE_VERSION を読み取れません",
				"MISE_SHA256 を読み取れません",
				noKey,
			}, findViolations(misePin{}))
		})

		t.Run("短い digest がキーに無ければ落とす", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, digest: "abc", cacheKeys: []string{goodKey}})

			assert.Equal(t, []string{
				"キャッシュキーが digest の先頭 8 桁を含んでいません（abc / キー " + goodKey + "）",
			}, got)
		})

		t.Run("版だけを読み取れなければ、残りを照合せずそれだけを報告する", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{digest: digest, cacheKeys: []string{"mise-old"}})

			assert.Equal(t, []string{"MISE_VERSION を読み取れません"}, got)
		})

		t.Run("digest だけを読み取れなければ、残りを照合せずそれだけを報告する", func(t *testing.T) {
			t.Parallel()

			got := findViolations(misePin{version: version, cacheKeys: []string{"mise-old"}})

			assert.Equal(t, []string{"MISE_SHA256 を読み取れません"}, got)
		})

		t.Run("キーだけを読み取れなければ、それだけを報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{noKey}, findViolations(misePin{version: version, digest: digest}))
		})

		t.Run("キャッシュが複数あれば、2 つ目以降のずれも報告する", func(t *testing.T) {
			t.Parallel()

			stale := strings.Replace(goodKey, version, "2026.6.0", 1)
			got := findViolations(misePin{version: version, digest: digest, cacheKeys: []string{goodKey, stale}})

			assert.Equal(t, []string{"キャッシュキーが版を含んでいません（版 2026.7.12 / キー " + stale + "）"}, got)
		})

		t.Run("版の後ろに桁が続くキーを、同じ版と見なさない", func(t *testing.T) {
			t.Parallel()

			stale := strings.Replace(goodKey, version, version+"0", 1)

			assert.Equal(t, []string{"キャッシュキーが版を含んでいません（版 " + version + " / キー " + stale + "）"},
				findViolations(misePin{version: version, digest: digest, cacheKeys: []string{stale}}))
		})

		t.Run("ほかのキーが揃っていても、空のキーを見落とさない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{noKey}, findViolations(misePin{version: version, digest: digest, cacheKeys: []string{goodKey, ""}}))
		})
	})
}
