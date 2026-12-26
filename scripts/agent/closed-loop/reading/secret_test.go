package reading

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_looksSecret(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sk、pk、rkで始まる鍵を見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, looksSecret("なんで sk-abcdefghijklmnop0123 が通らない"))
			assert.True(t, looksSecret("なんで pk-abcdefghijklmnop0123 が通らない"))
			assert.True(t, looksSecret("なんで rk-abcdefghijklmnop0123 が通らない"))
		})

		t.Run("GitHubのトークンを、すべての種類で見つける", func(t *testing.T) {
			t.Parallel()

			for _, kind := range []string{"p", "o", "u", "s", "r"} {
				assert.True(t, looksSecret("gh"+kind+"_0123456789abcdefghij を使って"), kind)
			}
		})

		t.Run("GitHubの権限を絞ったトークンを見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, looksSecret("github_pat_"+strings.Repeat("a1", 12)+" を使った"))
		})

		t.Run("AWSの鍵のIDを、長期も一時も見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, looksSecret("AKIAIOSFODNN7EXAMPLE が違う"))
			assert.True(t, looksSecret("ASIAIOSFODNN7EXAMPLE が違う"))
		})

		t.Run("Slackのトークンを、すべての種類で見つける", func(t *testing.T) {
			t.Parallel()

			for _, kind := range []string{"a", "b", "p", "o", "s", "r"} {
				assert.True(t, looksSecret("xox"+kind+"-0123456789-abcdefghij"), kind)
			}
		})

		t.Run("JWTを見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, looksSecret("eyJ"+strings.Repeat("a", 12)+"."+strings.Repeat("b", 12)+"."+strings.Repeat("c", 12)))
		})

		t.Run("秘密鍵の見出しを見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, looksSecret("-----BEGIN RSA PRIVATE KEY-----"))
			assert.True(t, looksSecret("-----BEGIN PRIVATE KEY-----"))
		})

		t.Run("URLに埋め込まれた資格情報を見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, looksSecret("postgres://admin:hunter2secret@db.internal/app が繋がらない"))
		})

		t.Run("鍵らしい名前への代入を、大文字と小文字を問わず見つける", func(t *testing.T) {
			t.Parallel()

			for _, name := range []string{
				"SONAR_TOKEN", "secret", "credential", "password", "Passwd", "api_key", "api-key", "ApiKey",
			} {
				assert.True(t, looksSecret(name+"=abcdefghijklmnop"), name)
				assert.True(t, looksSecret(name+`: "abcdefghijklmnop"`), name)
			}
		})

		t.Run("passとpwdへの代入は、短い値でも見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, looksSecret("DB_PASS=hunter2secret で繋いだ"))
			assert.True(t, looksSecret("pwd: hunter2secret を渡している"))
		})

		t.Run("代入の記号の前後が全角の空白でも見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, looksSecret("token\u3000=\u3000abcdefghijklmnop"))
			assert.True(t, looksSecret("\u3000pass:\u00a0hunter2secret"))
		})

		t.Run("curlの-uに渡した資格情報を見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, looksSecret("curl -u alice:hunter2secret https://example.com/api"))
		})

		t.Run("Bearerに続くトークンを、大文字と小文字を問わず見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, looksSecret("Authorization: Bearer abcdefghij0123456789KLMNOP"))
			assert.True(t, looksSecret("authorization: bearer abcdefghij0123456789KLMNOP"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ふつうの発話には当たらない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, looksSecret("それは違う。CommandService に移さなくてよかった"))
		})

		t.Run("鍵らしい名前を挙げただけの発話には当たらない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, looksSecret("token の扱いをどうするか相談したい"))
		})

		t.Run("短い識別子と短い値には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, looksSecret("sk-abc の話"))
			assert.False(t, looksSecret("pass: short"))
			assert.False(t, looksSecret("token=short"))
		})

		t.Run("passやpwdに似た語には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, looksSecret("テストが passing になった"))
			assert.False(t, looksSecret("cwd=/work/src/app で実行した"))
		})
	})
}
