package reading

import (
	"regexp"
	"strings"
	"testing"

	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
)

const quotedText = "違う、この設定は本番の接続先を指しているので先に確認してほしいこの設定は本番の接続先を指しているので先に確認してほしい"

func TestPublishable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("手元の場所とメンションを直した文を返す", func(t *testing.T) {
			t.Parallel()

			got, refusal := Publishable("@someone が /tmp/work/a.md を直した")

			assert.Equal(t, Accepted, refusal)
			assert.Equal(t, "＠someone が （パス省略） を直した", got)
		})

		t.Run("記号で始まる名前の場所も、最後まで伏せる", func(t *testing.T) {
			t.Parallel()

			got, refusal := Publishable("/Users/someone/@private")

			assert.Equal(t, Accepted, refusal)
			assert.Equal(t, "（パス省略）", got)
		})

		t.Run("直した文をもう一度直しても変わらない", func(t *testing.T) {
			t.Parallel()

			once, _ := Publishable("@someone と team/app#4 と https://example.com/a と ~/work/a.md\n<pre>")
			twice, refusal := Publishable(once)

			assert.Equal(t, Accepted, refusal)
			assert.Equal(t, once, twice)

			once, _ = Publishable("```\n\u3000~~~\n本文")
			twice, refusal = Publishable(once)

			assert.Equal(t, Accepted, refusal)
			assert.Equal(t, "本文", once)
			assert.Equal(t, once, twice)

			once, _ = Publishable("\u3000<pre>\n本文")
			twice, refusal = Publishable(once)

			assert.Equal(t, Accepted, refusal)
			assert.Equal(t, "&lt;pre>\n本文", once)
			assert.Equal(t, once, twice)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の文を拒む", func(t *testing.T) {
			t.Parallel()

			got, refusal := Publishable(" \u3000\n")

			assert.Equal(t, RefusedEmpty, refusal)
			assert.Empty(t, got)
		})

		t.Run("直すと何も残らない文を拒む", func(t *testing.T) {
			t.Parallel()

			got, refusal := Publishable("```\n```")

			assert.Equal(t, RefusedMarkup, refusal)
			assert.Empty(t, got)

			got, refusal = Publishable("\u3000~~~")

			assert.Equal(t, RefusedMarkup, refusal)
			assert.Empty(t, got)
		})

		t.Run("直す前か直した後に秘密の形を含む文を拒む", func(t *testing.T) {
			t.Parallel()

			got, refusal := Publishable("postgres://admin:hunter2secret@db.internal/app")

			assert.Equal(t, RefusedSensitive, refusal)
			assert.Empty(t, got)

			got, refusal = Publishable("pwd:\n```\nhunter2secret\n```")

			assert.Equal(t, RefusedSensitive, refusal)
			assert.Empty(t, got)
		})
	})
}

func TestPublishableObservation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書き出す側が作るすべての項目を通す", func(t *testing.T) {
			t.Parallel()

			full := issue.Observation{
				WindowID: "w20260819-1a2b", Client: "claude", Branch: "feature/12-a_b.c", BranchState: issue.Ambiguous, PR: new(12),
				PRState: issue.Missing, ParentIssue: new(3), OpenedAt: new(int64(1787000000)), ClosedAt: new(int64(1787000100)),
				Phases:   []issue.Phase{{From: "openedAt", To: "commitAt", Sec: 40}, {From: "commitAt", To: "closedAt", Sec: -5}},
				Sessions: new(1), Prompts: new(2), ToolCalls: new(3), ToolFailures: new(0), Interrupts: new(1),
				SummaryState: issue.SummaryNoCandidates, ModelKinds: issue.Kinds, DroppedSections: new(1),
				Skills: event.SkillCalls{{Name: "impl-review", Count: 2}},
			}

			assert.True(t, PublishableObservation(full.Block()))
		})

		t.Run("要約が無いすべての理由と、分類が無いことを通す", func(t *testing.T) {
			t.Parallel()

			for _, state := range issue.SummaryStates {
				o := issue.Observation{WindowID: "w1", Client: "codex", SummaryState: state, ModelKinds: []issue.Kind{}}
				assert.True(t, PublishableObservation(o.Block()), state)
			}
		})

		t.Run("鍵の接頭辞と同じ綴りの、小文字の枝の名前を通す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, PublishableObservation(blockOf("fix/pk-collision-on-insert")))
			assert.True(t, PublishableObservation(blockOf("feature/sk-learn-upgrade-2024")))
			assert.True(t, PublishableObservation(blockOf("fix/pk-collision_on_insert")))
			assert.True(t, PublishableObservation(blockOf("feature/sk-"+strings.Repeat("a", 15)+"-2024")))
		})

		t.Run("長い枝の名前とスキルの名前を通す", func(t *testing.T) {
			t.Parallel()

			o := issue.Observation{
				WindowID: "w1", Client: "codex", Branch: "feature/" + strings.Repeat("a", 240),
				Skills: event.SkillCalls{{Name: strings.Repeat("b", 100), Count: 1}},
			}

			assert.True(t, PublishableObservation(o.Block()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("窓のIDに空白があれば通さない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, PublishableObservation(issue.Observation{WindowID: "w1 memo", Client: "codex"}.Block()))
		})

		t.Run("知らないクライアントは通さない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, PublishableObservation(issue.Observation{WindowID: "w1", Client: "other"}.Block()))
		})

		t.Run("枝の名前がパスか、文か、改行で足した行を含めば通さない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, PublishableObservation(blockOf("/work/fixture")))
			assert.False(t, PublishableObservation(blockOf("「違う、合成の発話です」")))
			assert.False(t, PublishableObservation(blockOf("feature/a\nnote: 合成の発話")))
		})

		t.Run("枝の名前が鍵の形なら通さない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, PublishableObservation(blockOf("feature/ghp_"+strings.Repeat("a", 20))))
			assert.False(t, PublishableObservation(blockOf("feature/sk-proj-"+strings.Repeat("aB3", 8))))
			assert.False(t, PublishableObservation(blockOf("feature/sk-"+strings.Repeat("0a1b2c3d", 4))))
			assert.False(t, PublishableObservation(blockOf("feature/sk-0a1b2c3d-0a1b-0a1b-0a1b-0a1b2c3d4e5f")))
			assert.False(t, PublishableObservation(blockOf("feature/sk-"+strings.Repeat("a", 16))))
			assert.False(t, PublishableObservation(blockOf("feature/sk-12345-12345-12345")))
			assert.False(t, PublishableObservation(blockOf("feature/sk-proj_0a1b2c3d0a1b2c3d")))
		})

		t.Run("決めていない項目と、知らない分類、打刻、スキルの名前の形を通さない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, PublishableObservation(issue.Observation{WindowID: "w1", Client: "codex", Kind: "tooling"}.Block()))
			assert.False(
				t,
				PublishableObservation(issue.Observation{WindowID: "w1", Client: "codex", ModelKinds: []issue.Kind{"tooling", "合成"}}.Block()),
			)
			assert.False(
				t,
				PublishableObservation(
					issue.Observation{WindowID: "w1", Client: "codex", Phases: []issue.Phase{{From: "openedAt", To: "memo", Sec: 1}}}.Block(),
				),
			)
			assert.False(
				t,
				PublishableObservation(
					issue.Observation{WindowID: "w1", Client: "codex", Skills: event.SkillCalls{{Name: "impl review", Count: 1}}}.Block(),
				),
			)
		})

		t.Run("数の欄が数でなければ通さない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, PublishableObservation("```yaml closed-loop\nwindow_id: w1\nprompts: 多い\n```"))
		})

		t.Run("囲みが揃わないか、中身が無ければ通さない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, PublishableObservation(""))
			assert.False(t, PublishableObservation("client: codex\n```"))
			assert.False(t, PublishableObservation("note\nclient: codex\n```"))
			assert.False(t, PublishableObservation("```yaml closed-loop\nclient: codex"))
			assert.False(t, PublishableObservation("```yaml closed-loop\n```"))
		})
	})
}

func Test_publishableSections(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開できる形に直した節を返す", func(t *testing.T) {
			t.Parallel()

			got := publishableSections(map[string]string{"Friction": "@someone の手順が #12 で漏れた"}, nil)
			assert.Equal(t, map[string]string{"Friction": "＠someone の手順が #12 で漏れた"}, got)
		})

		t.Run("手元の場所は、伏せた文で残す", func(t *testing.T) {
			t.Parallel()

			got := publishableSections(map[string]string{"Evidence": "/Users/someone/a.md を直した"}, nil)
			assert.Equal(t, map[string]string{"Evidence": "（パス省略） を直した"}, got)
		})

		t.Run("文章でない一致は、引用とみなさない", func(t *testing.T) {
			t.Parallel()

			got := publishableSections(map[string]string{"Outcome": "pnpm lint:ci の扱いを直した"}, []candidate{{text: "pnpm lint:ci"}})
			assert.Equal(t, map[string]string{"Outcome": "pnpm lint:ci の扱いを直した"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("材料を引用した節だけを落とす", func(t *testing.T) {
			t.Parallel()

			sections := map[string]string{"Friction": "「" + part(5, 50) + "」と指摘された", "Outcome": "設定を直した"}
			assert.Equal(t, map[string]string{"Outcome": "設定を直した"}, publishableSections(sections, []candidate{{text: quotedText}}))
		})

		t.Run("手元の場所に続く引用も落とす", func(t *testing.T) {
			t.Parallel()

			said := strings.Repeat("合成の設定を確認する", 5)
			published, refusal := Publishable("`/tmp/work/" + said + "`")

			assert.Equal(t, Accepted, refusal)
			assert.NotContains(t, published, said)
			assert.Empty(t, publishableSections(map[string]string{"Evidence": "`/tmp/work/" + said + "`"}, []candidate{{text: said}}))
		})

		t.Run("URLの直後に続く引用も落とす", func(t *testing.T) {
			t.Parallel()

			sections := map[string]string{"Evidence": "https://example.com/a" + part(0, 45)}
			assert.Empty(t, publishableSections(sections, []candidate{{text: quotedText}}))
		})

		t.Run("直して空になった節を落とす", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, publishableSections(map[string]string{"Outcome": "```\n```"}, nil))
		})

		t.Run("囲みの行を除くと秘密の形になる節を落とす", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, publishableSections(map[string]string{"Evidence": "pwd:\n```\nhunter2secret\n```"}, nil))
		})
	})
}

func Test_quotable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ふつうの抜粋は1つの形だけを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"＠someone に ``` で囲んで渡す"}, quotable("@someone に ``` で囲んで渡す"))
		})

		t.Run("囲みで始まる抜粋は、次の1語を残した形と外した形を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"go 手順を 直す", "手順を 直す"}, quotable("```go 手順を 直す"))
			assert.Equal(t, []string{"手順を 直す ~~~~", "直す ~~~~"}, quotable("> ~~~~ 手順を 直す ~~~~"))
		})
	})
}

func Test_disarm(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("囲みの行は残し、ほかの記法を直す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "```\n＠someone &lt;!-- a", disarm("```\n@someone <!-- a "))
		})

		t.Run("参照を直して現れたタグの形も残さない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "&lt;https://redirect.github.com/1team/app/issues/3>", disarm("<1team/app#3>"))
		})
	})
}

func Test_neutralize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("要約の文章と、同じリポジトリの番号参照は変えない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "手順の確認が #12 で漏れた", neutralize("手順の確認が #12 で漏れた"))
		})

		t.Run("後ろの節を隠す記法を残さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "前\n\n本文\n&lt;!-- 続き", neutralize("前\n```ts\n本文\n<!-- 続き"))
			assert.Equal(t, "前\n\n本文", neutralize("前\n> ~~~\n本文"))
			assert.Equal(t, "前\n&lt;pre>\n続き", neutralize("前\n<pre>\n続き"))
		})

		t.Run("ほかのリポジトリのスレッドへ逆リンクを残さない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "https://redirect.github.com/team/app/issues/3 と `https://redirect.github.com/team/app/issues/4`",
				neutralize("https://github.com/team/app/issues/3 と `team/app#4`"))
		})

		t.Run("GitHub以外のURLを載せない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "接続先は（URL 省略）だった", neutralize("接続先はpostgres://db.internal/appだった"))
		})

		t.Run("メンションを通知されない表記にし、メールアドレスは変えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "＠someone と a@example.com", neutralize("@someone と a@example.com"))
			assert.Equal(t, "担当/＠someone と _＠someone_", neutralize("担当/@someone と _@someone_"))
		})
	})
}

func Test_rewrite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("当たった長さだけを置き換え、続きから探す", func(t *testing.T) {
			t.Parallel()

			got := rewrite("あaab", func(before, rest string) (int, string) {
				if strings.HasPrefix(rest, "a") && !strings.HasSuffix(before, "a") {
					return 1, "X"
				}

				return 0, ""
			})

			assert.Equal(t, "あXab", got)
		})
	})
}

func Test_localPath(t *testing.T) {
	t.Parallel()

	masked := func(text string) string { return rewrite(text, localPath) }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("macOSとLinuxのホームを伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "前（パス省略）", masked("前/Users/someone/a.md"))
			assert.Equal(t, "前（パス省略）", masked("前/home/someone/a.md"))
			assert.Equal(t, "前（パス省略）", masked("前/root/a.md"))
		})

		t.Run("一時の置き場を伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "前（パス省略）", masked("前/tmp/a.md"))
			assert.Equal(t, "前（パス省略）", masked("前/private/etc/a.md"))
			assert.Equal(t, "前（パス省略）", masked("前/var/folders/x/a.md"))
		})

		t.Run("外付けの置き場を伏せる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "前（パス省略）", masked("前/Volumes/disk/a.md"))
		})

		t.Run("ホームの略記を伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "前（パス省略）", masked("前~/a.md"))
			assert.Equal(t, "前（パス省略）", masked("前$HOME/a.md"))
			assert.Equal(t, "前（パス省略）", masked("前${HOME}/a.md"))
		})

		t.Run("fileのURLを伏せる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "前（パス省略）", masked("前file:///srv/a.md"))
		})

		t.Run("Windowsの場所を伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "前（パス省略）", masked("前C:/work/a.md"))
			assert.Equal(t, "前（パス省略）", masked(`前C:\Users\Some One\a.md`))
			assert.Equal(t, "前（パス省略）", masked(`前\\server\share\a.md`))
		})

		t.Run("続く日本語の文と行の番号は残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "（パス省略）を直した", masked("/tmp/work/a.mdを直した"))
			assert.Equal(t, "（パス省略）、次", masked("/tmp/work/build、次"))
			assert.Equal(t, "（パス省略）:12 と（パス省略）", masked("/tmp/a.go:12 と~/b.go"))
			assert.Equal(t, "（パス省略）、次", masked("/tmp/a.go、次"))
		})

		t.Run("日本語、括弧、逃がした空白を含む場所を最後まで伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "（パス省略）", masked("/tmp/作業/手順(案)/メモ.md"))
			assert.Equal(t, "（パス省略）", masked(`/tmp/some\ dir/some\ file`))
		})

		t.Run("引用符で囲まれていれば、空白を含めて伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "`（パス省略）` と '（パス省略）'", masked("`/tmp/some dir/メモ` と '~/some dir/b'"))
			assert.Equal(t, "`（パス省略）\n次`", masked("`/tmp/a.md\n次`"))
		})

		t.Run("囲む括弧は残す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "(（パス省略）)", masked("(/tmp/a.md)"))
			assert.Equal(t, "(（パス省略）)", masked("(/tmp/build)"))
		})

		t.Run("隠しファイルと長い拡張子の名前を最後まで伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "（パス省略）", masked("/tmp/.env.production"))
			assert.Equal(t, "（パス省略）", masked("/tmp/a.customer-name"))
		})

		t.Run("場所に続く文に別のファイルの名前があれば、そこまで伏せる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "（パス省略）を直した", masked("/tmp/a.goを残してREADME.mdを直した"))
			assert.Equal(t, "（パス省略）を直した", masked("/tmp/a.goが壊れたのでpkg/foo.goを直した"))
		})

		t.Run("引用符の中で場所に続く引数は残す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "`（パス省略） --dry-run`", masked("`/tmp/a.go --dry-run`"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの中の場所には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "docs/tmp/a.md", masked("docs/tmp/a.md"))
			assert.Equal(t, "./tmp/a.md", masked("./tmp/a.md"))
			assert.Equal(t, "tmp/a.md", masked("tmp/a.md"))
			assert.Equal(t, "a/~/b", masked("a/~/b"))
		})

		t.Run("APIの経路と、根に無い場所には当たらない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "/v1/users/12", masked("/v1/users/12"))
			assert.Equal(t, "/etc/hosts", masked("/etc/hosts"))
		})

		t.Run("URLの途中には当たらない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "https://example.com/home/a", masked("https://example.com/home/a"))
		})
	})
}

func Test_head(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長さに収まれば、そのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "abc", head("abc", 3))
		})

		t.Run("収まらなければ、文字の途中では切らずに短くする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "ab", head("abc", 2))
			assert.Equal(t, "あ", head("あい", 5))
		})
	})
}

func Test_pathLength(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区切りの後の名前までを数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, len("作業/a.md"), pathLength("作業/a.mdを直した"))
			assert.Equal(t, len(`some\ dir/b`), pathLength(`some\ dir/b`))
		})

		t.Run("拡張子があれば、最後の拡張子までを数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, len("config.v2ひな形.yaml"), pathLength("config.v2ひな形.yamlを直した"))
			assert.Equal(t, len("手順(案).md"), pathLength("手順(案).mdを直した"))
			assert.Equal(t, len("work/a.goからpkg/b.go"), pathLength("work/a.goからpkg/b.goへ"))
			assert.Equal(t, len("a.go"), pathLength("a.goを直した"))
		})

		t.Run("最後の名前に拡張子が無ければ、すべてを数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, len("作業/buildで動かす"), pathLength("作業/buildで動かす"))
			assert.Equal(t, len("a.b/手順を直した"), pathLength("a.b/手順を直した"))
			assert.Equal(t, len(`a.md\ 顧客名`), pathLength(`a.md\ 顧客名`))
		})
	})
}

func Test_quotedLength(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("場所の後に続く引数は数えない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, len("a.go"), quotedLength("`", "a.go --dry-run`"))
			assert.Equal(t, len("a.go"), quotedLength("`", "a.go --format=json.v2`"))
			assert.Equal(t, len("a.go -b/c"), quotedLength("`", "a.go -b/c`"))
			assert.Equal(t, len("Quarterly -draft.txt"), quotedLength("`", "Quarterly -draft.txt`"))
		})

		t.Run("同じ引用符の手前までを数える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, len("a' b"), quotedLength(`前"`, `a' b" 後`))
		})

		t.Run("シェルの引用符の中は、引数に見えても分けない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, len("a.txt -draft=B.txt"), quotedLength("'", "a.txt -draft=B.txt'"))
			assert.Equal(t, len("a.txt -draft=B.txt"), quotedLength(`"`, `a.txt -draft=B.txt"`))
		})

		t.Run("閉じる所を決められなければ、行の終わりまでを数える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, len(`a\"b\".md" を`), quotedLength(`"`, `a\"b\".md" を`))
			assert.Equal(t, len(`it'\''s.md' を`), quotedLength("'", "it'\\''s.md' を\n次"))
			assert.Equal(t, len(`a'"b".md を`), quotedLength("'", `a'"b".md を`))
			assert.Equal(t, len("顧客名 資料"), quotedLength("`", "顧客名 資料"))
			assert.Equal(t, len("a b"), quotedLength(`"`, "a b\nc\""))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符が前に無ければ0", func(t *testing.T) {
			t.Parallel()

			assert.Zero(t, quotedLength("", "a`"))
			assert.Zero(t, quotedLength("前", "a`"))
		})
	})
}

func Test_balanced(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対になる括弧は含め、開いていない閉じ括弧の手前で止める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, len("a(b)c"), balanced("a(b)c"))
			assert.Equal(t, len("a(b)"), balanced("a(b))c"))
			assert.Equal(t, len("a(b"), balanced("a(b"))
		})
	})
}

func Test_githubThread(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スレッドを指すホスト名だけを直す", func(t *testing.T) {
			t.Parallel()

			length, got := githubThread("https://", "www.GitHub.com/team/app/pull/3")

			assert.Equal(t, len("www.GitHub.com"), length)
			assert.Equal(t, "redirect.github.com", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既に直したホスト名と、別のホスト名の一部には当たらない", func(t *testing.T) {
			t.Parallel()

			length, _ := githubThread("https://redirect.", "github.com/team/app/issues/3")
			assert.Zero(t, length)

			length, _ = githubThread("https://my-", "github.com/team/app/issues/3")
			assert.Zero(t, length)
		})

		t.Run("スレッドでないパスには当たらない", func(t *testing.T) {
			t.Parallel()

			length, _ := githubThread("https://", "github.com/team/app/blob/main/a.md")
			assert.Zero(t, length)
		})
	})
}

func Test_foreignURL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URLの終わりまでを伏せる", func(t *testing.T) {
			t.Parallel()

			length, got := foreignURL("接続先は", "http://10.1.2.3:8080/admin?key=value だった")

			assert.Equal(t, len("http://10.1.2.3:8080/admin?key=value"), length)
			assert.Equal(t, "（URL 省略）", got)
		})

		t.Run("GitHubでも、クエリかポートが付いていれば伏せる", func(t *testing.T) {
			t.Parallel()

			length, _ := foreignURL("", "https://github.com/team/app/raw/main/a?token=value")
			assert.Equal(t, len("https://github.com/team/app/raw/main/a?token=value"), length)

			length, _ = foreignURL("", "https://github.com:443/team/app/issues/3")
			assert.Equal(t, len("https://github.com:443/team/app/issues/3"), length)

			length, _ = foreignURL("", "https://github.com/team/app/blob/main/a%20b.md?email=c")
			assert.Equal(t, len("https://github.com/team/app/blob/main/a%20b.md?email=c"), length)

			length, _ = foreignURL("", "https://github.com/team/app/issues/3?と聞いた 後")
			assert.Equal(t, len("https://github.com/team/app/issues/3?と聞いた"), length)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("クエリの無いGitHubのURLには当たらない", func(t *testing.T) {
			t.Parallel()

			length, _ := foreignURL("", "https://github.com/team/app/blob/main/a.md")
			assert.Zero(t, length)

			length, _ = foreignURL("", "https://github.com/team/app/issues/3, と")
			assert.Zero(t, length)
		})

		t.Run("語の途中と、URLでない文には当たらない", func(t *testing.T) {
			t.Parallel()

			length, _ := foreignURL("h", "ttps://example.com")
			assert.Zero(t, length)

			length, _ = foreignURL("", "手順を直した")
			assert.Zero(t, length)

			length, _ = foreignURL("a-", "https://example.com")
			assert.Zero(t, length)
		})
	})
}

func Test_readTail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた文字だけなら、公開してよいとする", func(t *testing.T) {
			t.Parallel()

			length, plain := readTail("team/app/issues/3, と")
			assert.Equal(t, len("team/app/issues/3,"), length)
			assert.True(t, plain)

			length, plain = readTail("team/appを見る")
			assert.Equal(t, len("team/app"), length)
			assert.True(t, plain)

			_, plain = readTail("team/app? 次")
			assert.True(t, plain)

			_, plain = readTail("team/app?")
			assert.True(t, plain)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("?の後に文字が続けば、ASCIIでなくても長さに含める", func(t *testing.T) {
			t.Parallel()

			length, plain := readTail("team/app?名前=値(仮)、次")
			assert.Equal(t, len("team/app?名前=値(仮)"), length)
			assert.False(t, plain)

			length, plain = readTail("team/app?名前) 次")
			assert.Equal(t, len("team/app?名前"), length)
			assert.False(t, plain)
		})

		t.Run("決めた文字でないものを含めば、公開しない", func(t *testing.T) {
			t.Parallel()

			length, plain := readTail("team/a%20b 次")
			assert.Equal(t, len("team/a%20b"), length)
			assert.False(t, plain)
		})
	})
}

func Test_shortReference(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("後の記号は、そのまま残す", func(t *testing.T) {
			t.Parallel()

			length, got := shortReference("", "team/app#3?")

			assert.Equal(t, len("team/app#3"), length)
			assert.Equal(t, "https://redirect.github.com/team/app/issues/3", got)
		})

		t.Run("後にパスと?が続けば、まとめて伏せる", func(t *testing.T) {
			t.Parallel()

			length, got := shortReference("", "team/app#3/a?b=c を参照")

			assert.Equal(t, len("team/app#3/a?b=c"), length)
			assert.Equal(t, omittedURL, got)
		})

		t.Run("前の+や#とつながらないように離す", func(t *testing.T) {
			t.Parallel()

			_, got := shortReference("x+", "team/app#3")

			assert.Equal(t, " https://redirect.github.com/team/app/issues/3", got)

			_, got = shortReference("#", "team/app#3")

			assert.Equal(t, " https://redirect.github.com/team/app/issues/3", got)
		})

		t.Run("逆リンクを残さないURLに直す", func(t *testing.T) {
			t.Parallel()

			length, got := shortReference("`", "team/app#3` を参照")

			assert.Equal(t, len("team/app#3"), length)
			assert.Equal(t, "https://redirect.github.com/team/app/issues/3", got)
		})

		t.Run("ファイル名に続く番号は、そのまま読み進める", func(t *testing.T) {
			t.Parallel()

			length, got := shortReference("", "docs/security.md#1 を参照")

			assert.Equal(t, len("docs/security.md#1"), length)
			assert.Equal(t, "docs/security.md#1", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長いパスの途中と、番号に名前が続くものには当たらない", func(t *testing.T) {
			t.Parallel()

			length, _ := shortReference("a/", "team/app#3")
			assert.Zero(t, length)

			length, _ = shortReference("", "team/app#3-foo")
			assert.Zero(t, length)
		})

		t.Run("参照の形でなければ当たらない", func(t *testing.T) {
			t.Parallel()

			length, _ := shortReference("", "#12")
			assert.Zero(t, length)
		})
	})
}

func Test_endsInName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英数字か下線か、足した文字で終われば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, endsInName("あa", ""))
			assert.True(t, endsInName("_", ""))
			assert.True(t, endsInName("a.", ".-"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("それ以外の文字で終わるか、空なら偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, endsInName("a.", ""))
			assert.False(t, endsInName("aあ", ".-"))
			assert.False(t, endsInName("", ".-"))
		})
	})
}

func Test_startsInName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("英数字か下線かハイフンで始まれば真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, startsInName("9"))
			assert.True(t, startsInName("-a"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("それ以外の文字で始まるか、空なら偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, startsInName("あa"))
			assert.False(t, startsInName(""))
		})
	})
}

func Test_insideScheme(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前の位置で試した並びの途中なら真を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, insideScheme("前a1-"))
			assert.True(t, insideScheme("1a-b+"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("並びに、頭として試した英字が無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, insideScheme(""))
			assert.False(t, insideScheme("a -"))
			assert.False(t, insideScheme("1a-"))
			assert.False(t, insideScheme("_a-"))
		})
	})
}

func Test_isLetter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ASCIIの英字だけを英字とする", func(t *testing.T) {
			t.Parallel()

			for _, r := range "AZaz" {
				assert.True(t, isLetter(r), "%c", r)
			}

			for _, r := range "09_@[`{é" {
				assert.False(t, isLetter(r), "%c", r)
			}
		})
	})
}

func Test_isWord(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ASCIIの英数字と下線を語の文字とする", func(t *testing.T) {
			t.Parallel()

			for _, r := range "_09AZaz" {
				assert.True(t, isWord(r), "%c", r)
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記号とASCIIでない文字を語の文字としない", func(t *testing.T) {
			t.Parallel()

			for _, r := range "-./@éあ" {
				assert.False(t, isWord(r), "%c", r)
			}
		})
	})
}

func Test_comparison(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("URLとパス、空白と引用の記号を除く", func(t *testing.T) {
			t.Parallel()

			got := comparison("（URL 省略）> `手順` ~~~ を\u3000docs/a.md と https://github.com/team/app/pull/3 で直した")
			assert.Equal(t, "手順をとで直した", got)
		})
	})
}

func Test_quotes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長い抜粋の一部を写していれば真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, quotes(comparison("前"+part(5, 50)+"後"), quotedText))
		})

		t.Run("長い抜粋は、40文字の一致で真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, quotes(comparison(part(5, 45)), quotedText))
		})

		t.Run("短い文章は、10文字から引用とみなす", func(t *testing.T) {
			t.Parallel()
			assert.True(t, quotes(comparison("違うのでやり直してね"), "違うのでやり直してね"))
		})

		t.Run("空白や引用の記号で区切っても真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, quotes(comparison(part(0, 25)+"\n> "+part(25, 50)), quotedText))
		})

		t.Run("短い文章は、全文を写していれば真を返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, quotes(comparison("「違う、合成の作業記録です」"), "違う、合成の作業記録です"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長い抜粋でも、一致が短ければ偽を返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, quotes(comparison(part(5, 44)), quotedText))
		})

		t.Run("短い語と、文章でない短い抜粋では偽を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, quotes(comparison("違うのでやり直して"), "違うのでやり直して"))
			assert.False(t, quotes(comparison("pnpm lint:ci を直した"), "pnpm lint:ci"))
		})

		t.Run("パスとURLのほかに短い語しか無ければ偽を返す", func(t *testing.T) {
			t.Parallel()

			file, link := ".github/workflows/closed-loop-weekly.yaml", "https://github.com/team/app/commit/0123456789"
			assert.False(t, quotes(comparison(file+" の扱いを直した"), file+" が違う"))
			assert.False(t, quotes(comparison(link+" の扱いを直した"), link+" が違う"))
		})
	})
}

func Test_isProse(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ASCIIでない文字があるか、5語以上なら文章とする", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isProse("直して"))
			assert.True(t, isProse("please fix this one first"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("4語までの英文は文章としない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isProse("run the lint again"))
		})
	})
}

func Test_oneOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どれかの語に、記号をそのまま読んで当たる", func(t *testing.T) {
			t.Parallel()

			pattern := regexp.MustCompile("^" + oneOf([]string{"a.b", "c"}) + "$")

			assert.True(t, pattern.MatchString("a.b"))
			assert.True(t, pattern.MatchString("c"))
			assert.False(t, pattern.MatchString("axb"))
		})
	})
}

func part(from, to int) string {
	return string([]rune(quotedText)[from:to])
}

func blockOf(branch string) string {
	return issue.Observation{WindowID: "w1", Client: "codex", Branch: branch}.Block()
}
