package reading

import (
	"regexp"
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
				assert.True(t, LooksSecret(`{"`+name+`": "abcdefghijklmnop"}`), name)
				assert.True(t, LooksSecret(`{'`+name+`':'abcdefghijklmnop'}`), name)
			}
		})

		t.Run("passとpwdへの代入は、短い値でも見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("DB_PASS=hunter2secret で繋いだ"))
			assert.True(t, LooksSecret("pwd: hunter2secret を渡している"))
			assert.True(t, LooksSecret(`{"pass":"`+`hunter2secret"}`))
			assert.True(t, LooksSecret(`{'db_pwd': '`+`hunter2secret'}`))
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
			assert.True(t, LooksSecret("curl --proxy-user "+"alice:hunter2secret"))
			assert.True(t, LooksSecret("curl --proxy-user="+"alice:hunter2secret"))
			assert.True(t, LooksSecret("curl --proxy-user\u3000"+"alice:hunter2secret"))
			assert.True(t, LooksSecret("curl --proxy-user\\\n  "+"alice:hunter2secret"))
			assert.True(t, LooksSecret(`curl "--proxy-user"=`+`alice:hunter2secret`))
			assert.True(t, LooksSecret(`["--user", "`+`alice@example.com:a!b@/#"]`))
			assert.True(t, LooksSecret(`["--user", "`+`alice:abc'defgh"]`))
			assert.True(t, LooksSecret(`['--user', '`+`alice:abc"defgh']`))
			assert.True(t, LooksSecret(`["--user", "`+`alice:ab\"cdefgh"]`))
			assert.True(t, LooksSecret("\"--user\"\u3000\""+"alice:hunter2secret\""))
			assert.True(t, LooksSecret(`["curl", "-u", "`+`alice:hunter2secret"]`))
			assert.True(t, LooksSecret(`['curl','--user','`+`alice:hunter2secret']`))
			assert.True(t, LooksSecret(`["--proxy-user", "`+`alice:hunter2secret"]`))
			assert.True(t, LooksSecret("[\n  \"-u\",\n  \""+"alice:hunter2secret\"\n]"))
			assert.True(t, LooksSecret(`"--user" "`+`alice:hunter2secret"`))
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
			assert.True(t, LooksSecret(`["-u", "`+`alice:123456"]`))
			assert.False(t, LooksSecret(`["-u", "`+`alice:12345"]`))
			assert.False(t, LooksSecret(`['-u', '`+`alice:12345']`))
		})

		t.Run("鍵らしい名前の引数に渡した値を、大文字と小文字を問わず見つける", func(t *testing.T) {
			t.Parallel()

			for _, name := range []string{
				"--token", "--secret", "--credential", "--password", "--passwd", "--api-key", "--api_key", "--apikey",
				"--db-replica-password", "--db2_password", "--PASSWORD",
			} {
				assert.True(t, LooksSecret(name+" "+"hunter2secret"), name)
				assert.True(t, LooksSecret(name+"\u3000"+"hunter2secret"), name)
				assert.True(t, LooksSecret(name+` "`+`hunter2secret"`), name)
				assert.True(t, LooksSecret(`["`+name+`","`+`hunter2secret"]`), name)
				assert.True(t, LooksSecret(`['`+name+`', '`+`hunter2secret']`), name)
			}

			assert.True(t, LooksSecret("--token "+"a1_-.+/bc2de"))
		})

		t.Run("鍵らしい名前の引数に渡した値は、12文字から見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("--password "+"abcdefghijkl"))
			assert.False(t, LooksSecret("--password "+"abcdefghijk"))
		})

		t.Run("引数に渡した鍵は、記号と大文字と数字を含めて、12文字から見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("cmd --token "+"!bcdeF@hijk9"))
			assert.False(t, LooksSecret("cmd --token "+"!bcdeF@hijk"))
			assert.True(t, LooksSecret(`["--token", "`+`!bcde'@hijk9"]`))
			assert.False(t, LooksSecret(`["--token", "`+`!bcde'@hijk"]`))
			assert.True(t, LooksSecret(`['--token', '`+`!bcde"@hijk9']`))
			assert.False(t, LooksSecret(`['--token', '`+`!bcde"@hijk']`))
		})

		t.Run("代入した鍵は、記号と大文字と数字を含めて、12文字から見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("token="+"9bcdeF@hijk!"))
			assert.False(t, LooksSecret("token="+"9bcdeF@hijk"))
			assert.True(t, LooksSecret(`{"token" : "`+`9bcde'@hijk!"}`))
			assert.False(t, LooksSecret(`{"token" : "`+`9bcde'@hijk"}`))
			assert.True(t, LooksSecret(`'token' = '`+`9bcde"@hijk!'`))
			assert.False(t, LooksSecret(`'token' = '`+`9bcde"@hijk'`))
		})

		t.Run("passとpwdへの代入は、記号を含めて、8文字から見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("db-pass="+"a!cdefgh"))
			assert.False(t, LooksSecret("db-pass="+"a!cdefg"))
			assert.True(t, LooksSecret("db.PwD="+"a!cdefgh"))
			assert.False(t, LooksSecret("db.PwD="+"a!cdefg"))
			assert.True(t, LooksSecret(`{'pwd':'`+`a!cdefgh'}`))
			assert.False(t, LooksSecret(`{'pwd':'`+`a!cdefg'}`))
		})

		t.Run("passとpwdの引数に渡した値は、記号を含めて、8文字から見つける", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("cmd --pass "+"a!cdefgh"))
			assert.False(t, LooksSecret("cmd --pass "+"a!cdefg"))
			assert.True(t, LooksSecret("cmd --db-PWD "+"a!cdefgh"))
			assert.False(t, LooksSecret("cmd --db-PWD "+"a!cdefg"))
			assert.True(t, LooksSecret(`["--db_pass", "`+`a!cdefgh"]`))
			assert.False(t, LooksSecret(`["--db_pass", "`+`a!cdefg"]`))
		})

		t.Run("引用符の中に逃がしの記号があって値を読み取れない引数も拒む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret(`'-u' '`+`alice:abc\de'`))
			assert.True(t, LooksSecret(`['-u', '`+`alice:ab\'cd"']`))
			assert.True(t, LooksSecret(`["-u", "`+`alice:\"abcde"]`))
			assert.False(t, LooksSecret(`["-u", "`+`alice:12345", "C:\\work"]`))
		})

		t.Run("値と見分けられない長い語が名前に続く文も拒む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, LooksSecret("--token authentication の説明"))
			assert.True(t, LooksSecret("--secret id=npmrc,src=.npmrc"))
			assert.True(t, LooksSecret("token: <your-token-here>"))
			assert.True(t, LooksSecret("password=************"))
			assert.True(t, LooksSecret("{password: false,enabled: true}"))
			assert.True(t, LooksSecret("--pwd /work/src/app で実行した"))
			assert.True(t, LooksSecret(`["docker", "run", "-u", "www-data:www-data"]`))
			assert.True(t, LooksSecret(`"-u", "注: 使わない引数"`))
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
			assert.False(t, LooksSecret(`["docker", "run", "-u", "1000:1000"]`))
			assert.False(t, LooksSecret(`["-u", "src/app:hunter2secret"]`))
			assert.False(t, LooksSecret(`['-u', 'src/app:hunter2secret']`))
			assert.False(t, LooksSecret(`["-u", "names.txt", "memo:hunter2secret"]`))
			assert.False(t, LooksSecret(`['-u', 'names.txt', 'memo:hunter2secret']`))
			assert.False(t, LooksSecret("x_--proxy-user alice:hunter2secret"))
			assert.False(t, LooksSecret(`["sort", "-u", "names.txt"]`))
			assert.False(t, LooksSecret(`"sort -u", "note: 重複を除いた"`))
			assert.False(t, LooksSecret(`["--user-agent", "alice:hunter2secret"]`))
		})

		t.Run("鍵らしい名前の引数を挙げただけの文と、値の置き場所や変数を渡す文には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, LooksSecret("`--token` は環境変数で渡す"))
			assert.False(t, LooksSecret("docker login --password-stdin を使う"))
			assert.False(t, LooksSecret("--token-file configuration.yaml"))
			assert.False(t, LooksSecret("--password $DB_PASSWORD_FROM_ENV"))
			assert.False(t, LooksSecret(`--password "${DB_PASSWORD_FROM_ENV}"`))
			assert.False(t, LooksSecret("password=$DB_PASSWORD_FROM_ENV"))
			assert.False(t, LooksSecret("DB_PASS=${DB_PASSWORD_FROM_ENV}"))
			assert.False(t, LooksSecret("config--token documentation を直した"))
			assert.False(t, LooksSecret("item2--token documentation"))
			assert.False(t, LooksSecret("item_--token documentation"))
			assert.False(t, LooksSecret("item---token documentation"))
			assert.False(t, LooksSecret("token, documentation を直した"))
			assert.False(t, LooksSecret("--token abcdefあghijkl"))
		})

		t.Run("短い識別子と短い値には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, LooksSecret("sk-abc の話"))
			assert.False(t, LooksSecret("pass: short"))
			assert.False(t, LooksSecret("token=short"))
			assert.False(t, LooksSecret(`{"token": "short", "description": "abcdefghijklmnop"}`))
		})

		t.Run("passやpwdに似た語には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, LooksSecret("テストが passing になった"))
			assert.False(t, LooksSecret("cwd=/work/src/app で実行した"))
			assert.False(t, LooksSecret("bypass=authentication"))
			assert.False(t, LooksSecret("tmpwd=/work/src/app"))
			assert.False(t, LooksSecret("--bypass authentication"))
			assert.False(t, LooksSecret("--pass-with-no-tests packages/sample"))
			assert.False(t, LooksSecret("item--pass authentication"))
			assert.False(t, LooksSecret("item2--pass authentication"))
			assert.False(t, LooksSecret("item_--pwd authentication"))
			assert.False(t, LooksSecret("item---pass authentication"))
			assert.False(t, LooksSecret(`{"cwd": "/work/src/app"}`))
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
			assert.True(t, passesLogin("curl --user\\\n  "+"alice:hunter2secret"))
		})

		t.Run("別の引数やJSONの中に書いた引数も見る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, passesLogin("sh -c 'curl -u "+"alice:hunter2secret'"))
			assert.True(t, passesLogin(`{"command":"curl -u \"`+`alice:hunter2secret\""}`))
		})

		t.Run("SSHのリモートも、同じ形なので拒む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, passesLogin("git push -u git@github.com:team/app.git main"))
			assert.True(t, passesLogin("curl --user 'git@example.com:team/sample'"))
		})

		t.Run("名前とくっついた引用符の中も見る", func(t *testing.T) {
			t.Parallel()
			assert.True(t, passesLogin(`curl -u"`+`alice:hunter2secret"`))
		})

		t.Run("引用符の中が長くても見る", func(t *testing.T) {
			t.Parallel()

			assert.True(t, passesLogin(`-u "`+strings.Repeat("a", maxArgument)+`:sample123" x`))
			assert.False(t, passesLogin(`-u "`+strings.Repeat("a", maxArgument)+` memo" x`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前だけで値が無ければ当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, passesLogin("-u"))
			assert.False(t, passesLogin("--user "))
		})

		t.Run("コマンドの全体を囲む引用符や、ふつうのpushには当たらない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, passesLogin(`"sort -u"を使う`))
			assert.False(t, passesLogin(`{"command":"sort -u","description":"重複を除く"}`))
			assert.False(t, passesLogin(`{"command":"git push -u origin main"}`))
		})
	})
}

func Test_hidesLogin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前のすぐ後が逃がしの記号なら、値を見ずに真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hidesLogin("--user\\\n", len(`--user\`)))
		})

		t.Run("名前のすぐ後の引用符に、値が続くかもしれなければ真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hidesLogin(`"--user" alice:`+"sample123", len(`"--user"`)))
			assert.True(t, hidesLogin(` -u"alice:`+`sample123"`, len(" -u")))
		})

		t.Run("名前から離れた値に、利用者名とパスワードがあれば真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hidesLogin(" -u alice:"+"sample123", len(" -u ")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符が引数の全体を閉じるだけなら偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hidesLogin(`--user","description":"x"}`, len(`--user"`)))
			assert.False(t, hidesLogin(` -u"を使う`, len(" -u")))
		})

		t.Run("値が利用者名とパスワードに見えなければ偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hidesLogin(" -u origin main", len(" -u ")))
		})
	})
}

func Test_mayBeLogin(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1語か1組の引用符に、利用者名とパスワードがあれば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, mayBeLogin("alice:"+"123456 x"))
			assert.True(t, mayBeLogin("'alice:"+"abc defgh'"))
		})

		t.Run("読み取れない値も真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, mayBeLogin(`alice\ smith`))
			assert.True(t, mayBeLogin(`"alice\"" x`))
			assert.True(t, mayBeLogin("\"alice\nsmith\" x"))
			assert.True(t, mayBeLogin(`"alice`))
			assert.True(t, mayBeLogin(`"origin"で送る`))
			assert.True(t, mayBeLogin(`"ab"'cd'`))
			assert.True(t, mayBeLogin(`a:b"c"`))
			assert.True(t, mayBeLogin("alice:' "+"sample123'"))
			assert.True(t, mayBeLogin(strings.Repeat("a", maxArgument+1)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み取れて、利用者名とパスワードに見えない値は偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, mayBeLogin(""))
			assert.False(t, mayBeLogin("origin main"))
			assert.False(t, mayBeLogin("'my user' x"))
			assert.False(t, mayBeLogin("alice:12345'"))
			assert.False(t, mayBeLogin(`origin"}`))
			assert.False(t, mayBeLogin(strings.Repeat("a", maxArgument)))
		})
	})
}

func Test_quoteHidesValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の中かすぐ後に、パスワードが続くかもしれなければ真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, quoteHidesValue(`"alice:x"`))
			assert.True(t, quoteHidesValue(`"alice\"`))
			assert.True(t, quoteHidesValue(`"alice:x`))
			assert.True(t, quoteHidesValue(`"alice":x`))
			assert.True(t, quoteHidesValue(`"alice"':x'`))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引数を閉じるだけの引用符なら偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, quoteHidesValue(`"`))
			assert.False(t, quoteHidesValue(`"を使う`))
			assert.False(t, quoteHidesValue("\"を使う\n理由: x"))
			assert.False(t, quoteHidesValue(`","description":"x"`))
		})
	})
}

func Test_endsArgument(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空か、空白で始まれば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, endsArgument(""))
			assert.True(t, endsArgument("\u3000a"))
			assert.False(t, endsArgument("a "))
		})
	})
}

func Test_startsInQuote(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("シェルの引用符で始まれば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, startsInQuote(`"a`))
			assert.True(t, startsInQuote("'a"))
			assert.False(t, startsInQuote("`a"))
			assert.False(t, startsInQuote(""))
		})
	})
}

func Test_keyValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した数の文字から当たる", func(t *testing.T) {
			t.Parallel()

			pattern := regexp.MustCompile("^" + keyValue(3) + "$")

			assert.True(t, pattern.MatchString("9Ab"))
			assert.True(t, pattern.MatchString("Ab9!"))
			assert.False(t, pattern.MatchString("9A"))
			assert.False(t, pattern.MatchString("a b"))
			assert.False(t, pattern.MatchString("$Ab"))
			assert.False(t, pattern.MatchString(`"$Ab`))
			assert.False(t, pattern.MatchString("'$Ab"))
		})

		t.Run("先頭の記号を値に数える", func(t *testing.T) {
			t.Parallel()

			pattern := regexp.MustCompile(keyValue(2))
			plain := "!a #a %a &a (a )a *a +a ,a -a .a /a :a ;a <a =a >a ?a @a [a \\a ]a ^a _a {a |a }a ~a"
			double := "\"!a \"#a \"%a \"&a \"'a \"(a \")a \"*a \"+a \",a \"-a \".a \"/a \":a \";a \"<a \"=a \">a \"?a \"@a " +
				"\"[a \"\\a \"]a \"^a \"_a \"`a \"{a \"|a \"}a \"~a"
			single := "'!a '\"a '#a '%a '&a '(a ')a '*a '+a ',a '-a '.a '/a ':a ';a '<a '=a '>a '?a '@a " +
				"'[a '\\a ']a '^a '_a '`a '{a '|a '}a '~a"

			assert.Equal(t, strings.Fields(plain), pattern.FindAllString(plain, -1))
			assert.Equal(t, strings.Fields(double), pattern.FindAllString(double, -1))
			assert.Equal(t, strings.Fields(single), pattern.FindAllString(single, -1))
		})

		t.Run("途中の記号を、囲みの引用符を除いて値に数える", func(t *testing.T) {
			t.Parallel()

			pattern := regexp.MustCompile(keyValue(2))

			assert.Equal(t, "a!#$%&()*+,-./:;<=>?@[\\]^_{|}~", pattern.FindString("a!#$%&()*+,-./:;<=>?@[\\]^_{|}~`"))
			assert.Equal(t, "\"a!#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", pattern.FindString("\"a!#$%&'()*+,-./:;<=>?@[\\]^_`{|}~\""))
			assert.Equal(t, "'a!\"#$%&()*+,-./:;<=>?@[\\]^_`{|}~", pattern.FindString("'a!\"#$%&()*+,-./:;<=>?@[\\]^_`{|}~'"))
		})
	})
}
