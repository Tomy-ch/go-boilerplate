package send

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_parseRepository(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ポートも含めて読み取る", func(t *testing.T) {
			t.Parallel()

			got, err := parseRepository(urlOf(t, "https://example.com:8443/team/app"))

			require.NoError(t, err)
			assert.Equal(t, repository{url: "https://example.com:8443/team/app", host: "example.com", slug: "team/app"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("httpsのowner/nameでなければ拒む", func(t *testing.T) {
			t.Parallel()

			for _, raw := range []string{
				"http://example.com/team/app", "https://a@example.com/team/app", "https://a:b@example.com/team/app",
				"https://example.com/team/app?t=2", "https://example.com/team/app#i", "https://example.com/team/app/issues",
				"https://example.com/team", "https://example.com/team%2Fapp/a",
			} {
				_, err := parseRepository(urlOf(t, raw))
				require.ErrorIs(t, err, errRepository, raw)
			}
		})
	})
}

func Test_repository_name(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ホストとowner/nameをつなぐ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "example.com/team/app", repository{host: "example.com", slug: "team/app"}.name())
		})
	})
}

func Test_repository_created(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("このリポジトリのIssueの番号を取り出す", func(t *testing.T) {
			t.Parallel()

			got, ok := repository{url: testURL}.created(testURL + "/issues/23")

			assert.True(t, ok)
			assert.Equal(t, 23, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリと、番号だけで終わらない応答を拒む", func(t *testing.T) {
			t.Parallel()

			for _, output := range []string{
				"", testURL + "/issues/0", testURL + "/issues/-1", testURL + "/issues/+1", testURL + "/issues/01",
				testURL + "/issues/9007199254740992", testURL + "/issues/99999999999999999999", testURL + "/issues/23/extra", testURL + "/issues/24?q=1",
				"https://example.com/team/app/issues/23", "https://github.com/team/other/issues/23",
			} {
				_, ok := repository{url: testURL}.created(output)
				assert.False(t, ok, output)
			}
		})
	})
}

func urlOf(t *testing.T, raw string) *url.URL {
	t.Helper()

	u, err := url.Parse(raw)
	require.NoError(t, err)

	return u
}
