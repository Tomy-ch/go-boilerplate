package reading

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLooksSecret(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sk、pk、rkで始まる鍵を見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("なんで sk-abcdefghijklmnop0123 が通らない"))
			assert.True(t, LooksSecret("なんで pk-abcdefghijklmnop0123 が通らない"))
			assert.True(t, LooksSecret("なんで rk-abcdefghijklmnop0123 が通らない"))
		})

		t.Run("GitHubのトークンを、すべての種類で見つける", func(t *testing.T) {
			t.Parallel()

			for _, kind := range []string{"p", "o", "u", "s", "r"} {
				assert.True(t, LooksSecret("gh"+kind+"_0123456789abcdefghij を使って"), kind)
			}
		})

		t.Run("GitHubの権限を絞ったトークンを見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, LooksSecret("github_pat_"+strings.Repeat("a1", 12)+" を使った"))
		})

		t.Run("AWSの鍵のIDを、長期も一時も見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("AKIAIOSFODNN7EXAMPLE が違う"))
			assert.True(t, LooksSecret("ASIAIOSFODNN7EXAMPLE が違う"))
		})

		t.Run("Slackのトークンを、すべての種類で見つける", func(t *testing.T) {
			t.Parallel()

			for _, kind := range []string{"a", "b", "p", "o", "s", "r"} {
				assert.True(t, LooksSecret("xox"+kind+"-0123456789-abcdefghij"), kind)
			}
		})

		t.Run("JWTを見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, LooksSecret("eyJ"+strings.Repeat("a", 12)+"."+strings.Repeat("b", 12)+"."+strings.Repeat("c", 12)))
		})

		t.Run("秘密鍵の見出しを見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("-----BEGIN RSA PRIVATE KEY-----"))
			assert.True(t, LooksSecret("-----BEGIN PRIVATE KEY-----"))
		})

		t.Run("URLに埋め込まれた資格情報を見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, LooksSecret("postgres://admin:hunter2secret@db.internal/app が繋がらない"))
		})

		t.Run("鍵らしい名前への代入を、大文字と小文字を問わず見つける", func(t *testing.T) {
			t.Parallel()

			for _, name := range []string{
				"SONAR_TOKEN", "secret", "credential", "password", "Passwd", "api_key", "api-key", "ApiKey",
			} {
				assert.True(t, LooksSecret(name+"=abcdefghijklmnop"), name)
				assert.True(t, LooksSecret(name+`: "abcdefghijklmnop"`), name)
			}
		})

		t.Run("passとpwdへの代入は、短い値でも見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("DB_PASS=hunter2secret で繋いだ"))
			assert.True(t, LooksSecret("pwd: hunter2secret を渡している"))
		})

		t.Run("代入の記号の前後が全角の空白でも見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("token\u3000=\u3000abcdefghijklmnop"))
			assert.True(t, LooksSecret("\u3000pass:\u00a0hunter2secret"))
		})

		t.Run("curlの-uに渡した資格情報を見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, LooksSecret("curl -u "+"alice:hunter2secret https://example.com/api"))
		})

		t.Run("引数で渡した利用者名とパスワードを、どの書き方でも見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("-u "+"alice:hunter2secret"))
			assert.True(t, LooksSecret("`-u "+"alice:hunter2secret` を渡した"))
			assert.True(t, LooksSecret("curl -u="+"alice:hunter2secret"))
			assert.True(t, LooksSecret("curl --user "+"alice:hunter2secret"))
			assert.True(t, LooksSecret("curl --user="+"alice@example.com:hunter2secret"))
			assert.True(t, LooksSecret("curl -u"+"alice:hunter2secret"))
		})

		t.Run("引用符で囲んだ利用者名とパスワードは、空白を含んでいても見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("curl --user '"+"alice:abc defgh'"))
			assert.True(t, LooksSecret(`curl -u "`+`Some One:hunter2secret"`))
		})

		t.Run("引用符が引数の一部だけを囲んでいても見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret(`-u "alice"`+`:123456`))
			assert.True(t, LooksSecret(`-ualice:`+`"abc defgh"`))
			assert.True(t, LooksSecret(`--user=ali"ce:`+`hunter2 secret"`))
			assert.True(t, LooksSecret(`-u alice:`+`"abc"def`))
			assert.False(t, LooksSecret(`-u "alice" memo:123456`))
		})

		t.Run("引数で渡したパスワードは、6文字から見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("-u "+"alice:123456"))
			assert.False(t, LooksSecret("-u "+"alice:12345"))
			assert.True(t, LooksSecret(`-u "`+`alice:123456"`))
			assert.False(t, LooksSecret(`-u "`+`alice:12345"`))
		})

		t.Run("Bearerに続くトークンを、大文字と小文字を問わず見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("Authorization: Bearer abcdefghij0123456789KLMNOP"))
			assert.True(t, LooksSecret("authorization: bearer abcdefghij0123456789KLMNOP"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ふつうの発話には当たらない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, LooksSecret("それは違う。CommandService に移さなくてよかった"))
		})

		t.Run("鍵らしい名前を挙げただけの発話には当たらない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, LooksSecret("token の扱いをどうするか相談したい"))
		})

		t.Run("別の引数の名前の一部と、値の短い引数には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, LooksSecret("--no-user alice:hunter2secret"))
			assert.False(t, LooksSecret("--user-agent alice:hunter2secret"))
			assert.False(t, LooksSecret("sort-u alice:hunter2secret"))
			assert.False(t, LooksSecret("x--user alice:hunter2secret"))
			assert.False(t, LooksSecret("-u src/app:hunter2secret"))
			assert.False(t, LooksSecret("docker run -u 1000:1000"))
		})

		t.Run("短い識別子と短い値には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, LooksSecret("sk-abc の話"))
			assert.False(t, LooksSecret("pass: short"))
			assert.False(t, LooksSecret("token=short"))
		})

		t.Run("passやpwdに似た語には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, LooksSecret("テストが passing になった"))
			assert.False(t, LooksSecret("cwd=/work/src/app で実行した"))
		})
	})
}

func Test_passesLogin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("当たらない引数の後にある引数も見る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, passesLogin("git push -u origin && curl -u "+"alice:hunter2secret"))
			assert.True(t, passesLogin("-u -u "+"alice:hunter2secret"))
		})

		t.Run("次の行に続く引数も見る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, passesLogin("curl -u \\\n  "+"alice:hunter2secret"))
		})

		t.Run("別の引数やJSONの中に書いた引数も見る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, passesLogin("sh -c 'curl -u "+"alice:hunter2secret'"))
			assert.True(t, passesLogin(`{"command":"curl -u \"`+`alice:hunter2secret\""}`))
		})

		t.Run("引用符の中が長くても見る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, passesLogin(`-u alice:"a `+strings.Repeat("x", maxArgument)+`"`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前だけで値が無ければ当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, passesLogin("-u"))
			assert.False(t, passesLogin("--user "))
		})
	})
}

func Test_argument(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符を外し、つながった部分を1つにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, `a b"cd`, argument(`"a b"'"c'd e`))
		})

		t.Run("逃がした文字は、区切りや引用符とみなさない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, `a b"c`, argument(`a\ b\"c d`))
			assert.Equal(t, `a"\b`, argument(`"a\"\b" c`))
			assert.Equal(t, `a\b`, argument(`'a\'b c`))
		})

		t.Run("上限を超えた所でやめる", func(t *testing.T) {
			t.Parallel()
			assert.Len(t, argument(strings.Repeat("a", maxArgument+1)), maxArgument)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ行で閉じない引用符は読み飛ばす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "ab", argument(`a'b`))
			assert.Equal(t, "ab", argument("a'b\nc'"))
		})
	})
}

func Test_closes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ行にある、逃がしていない引用符で閉じる", func(t *testing.T) {
			t.Parallel()

			assert.True(t, closes(`a\"b" c`, '"'))
			assert.True(t, closes(`a\' b`, '\''))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("逃がした引用符と、次の行の引用符では閉じない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, closes(`a\"`, '"'))
			assert.False(t, closes("a\nb'", '\''))
			assert.False(t, closes("a\rb'", '\''))
		})
	})
}

func Test_escapes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の外ではどの文字も、二重引用符の中では決まった文字だけを逃がす", func(t *testing.T) {
			t.Parallel()

			assert.True(t, escapes(0, "a"))
			assert.True(t, escapes('"', "$a"))
			assert.False(t, escapes('"', "a"))
			assert.False(t, escapes('\'', "'"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("続く文字が無ければ逃がさない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, escapes(0, ""))
			assert.False(t, escapes('"', ""))
		})
	})
}
