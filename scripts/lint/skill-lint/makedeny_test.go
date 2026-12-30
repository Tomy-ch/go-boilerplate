package main

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func denyFiles(makefile, settings, rules string) fstest.MapFS {
	return fstest.MapFS{
		"makefile":     {Data: []byte(makefile)},
		claudeSettings: {Data: []byte(settings)},
		codexMakeRules: {Data: []byte(rules)},
	}
}

func denies(names ...string) makeDeny {
	denied := map[string]bool{}
	for _, name := range names {
		denied[name] = true
	}

	return func(target string) bool { return denied[target] }
}

func Test_inspectMakeDenies(t *testing.T) {
	t.Parallel()

	const (
		settings = `{"permissions":{"deny":["Bash(make serve *)","Bash(make ai-serve *)","Edit(docs/**)"]}}`
		rules    = `prefix_rule(pattern = ["make", ["serve", "ai-serve"]], decision = "forbidden")`
	)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両方が同じターゲットを禁止していれば指摘しない", func(t *testing.T) {
			t.Parallel()

			findings, err := inspectMakeDenies(openFiles(t, denyFiles("serve:\nserve-stop:\nai-%:\n", settings, rules)), nil)
			require.NoError(t, err)
			assert.Empty(t, findings)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("規則の差と、登録の誤りをまとめて指摘する", func(t *testing.T) {
			t.Parallel()

			repo := openFiles(t, denyFiles("serve:\ntools:\n", settings, `prefix_rule(pattern = ["make", "tools"], decision = "forbidden")`))
			findings, err := inspectMakeDenies(repo, []oneSidedDeny{{"gone", codexSide, "理由"}})
			require.NoError(t, err)
			assert.Equal(t, []finding{
				missingMakeDeny("serve", claudeSide),
				missingMakeDeny("tools", codexSide),
				staleOneSidedDeny(oneSidedDeny{target: "gone"}, "という make ターゲットはありません（登録を削除してください）"),
			}, findings)
		})

		t.Run("段数付きの名前は、どの段数も止める規則だけを禁止と数える", func(t *testing.T) {
			t.Parallel()

			for _, rule := range []string{"down-%", "down-1"} {
				repo := openFiles(t, denyFiles(".PHONY: down-%\ndown-%:\n", `{"permissions":{"deny":["Bash(make down-*)"]}}`,
					`prefix_rule(pattern = ["make", "`+rule+`"], decision = "forbidden")`))
				findings, err := inspectMakeDenies(repo, nil)
				require.NoError(t, err)
				assert.Equal(t, []finding{missingMakeDeny("down-%", claudeSide)}, findings, rule)
			}
		})

		t.Run("片方の設定が無ければ、もう片方の禁止を差として指摘する", func(t *testing.T) {
			t.Parallel()

			files := denyFiles("serve:\n", settings, rules)
			delete(files, claudeSettings)
			findings, err := inspectMakeDenies(openFiles(t, files), nil)
			require.NoError(t, err)
			require.Len(t, findings, 1)
			assert.Equal(t, claudeSettings, findings[0].file)

			files = denyFiles("serve:\n", settings, rules)
			delete(files, codexMakeRules)
			findings, err = inspectMakeDenies(openFiles(t, files), nil)
			require.NoError(t, err)
			require.Len(t, findings, 1)
			assert.Equal(t, codexMakeRules, findings[0].file)
		})

		t.Run("Codex の規則を読み取れなければ、その場所だけを指摘する", func(t *testing.T) {
			t.Parallel()

			findings, err := inspectMakeDenies(openFiles(t, denyFiles("serve:\n", settings, "\nRULES = []")), nil)
			require.NoError(t, err)
			require.Len(t, findings, 1)
			assert.Equal(t, codexMakeRules, findings[0].file)
			assert.Equal(t, 2, findings[0].line)
		})

		t.Run("設定を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			for _, broken := range []string{claudeSettings, codexMakeRules} {
				files := denyFiles("serve:\n", settings, rules)
				repo := openFiles(t, files)
				repo.files = brokenFS{MapFS: files, broken: broken}
				_, err := inspectMakeDenies(repo, nil)
				require.ErrorIs(t, err, fs.ErrPermission, broken)
			}
		})
	})
}

func Test_repository_claudeMakeDeny(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("deny の Bash の規則だけを使う", func(t *testing.T) {
			t.Parallel()

			settings := `{"permissions":{"allow":["Bash(make lint)"],"deny":["Edit(make tools)","Bash(make serve)"]}}`
			deny, err := openFiles(t, denyFiles("", settings, "")).claudeMakeDeny()
			require.NoError(t, err)
			assert.True(t, deny("serve"))
			assert.False(t, deny("lint"))
			assert.False(t, deny("tools"))
		})

		t.Run("改名前の名前の禁止を、いまの名前の禁止と数えない", func(t *testing.T) {
			t.Parallel()

			deny, err := openFiles(t, denyFiles("", `{"permissions":{"deny":["Bash(make fix-collation*)"]}}`, "")).claudeMakeDeny()
			require.NoError(t, err)
			assert.False(t, deny("sql-fix-collation"))
		})

		t.Run("設定が無ければ、何も禁止していないとする", func(t *testing.T) {
			t.Parallel()

			deny, err := openFiles(t, fstest.MapFS{}).claudeMakeDeny()
			require.NoError(t, err)
			assert.False(t, deny("serve"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON として読めなければ、ファイルの名前を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := openFiles(t, denyFiles("", `{`, "")).claudeMakeDeny()
			require.ErrorContains(t, err, claudeSettings)
		})

		t.Run("設定を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := openFiles(t, deniedFS{MapFS: denyFiles("", `{}`, ""), denied: claudeSettings}).claudeMakeDeny()
			require.ErrorIs(t, err, fs.ErrPermission)
		})
	})
}

func Test_claudeCommandPattern(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ワイルドカードの位置で、止める範囲を分ける", func(t *testing.T) {
			t.Parallel()

			for _, tc := range []struct {
				rule      string
				matches   []string
				unmatched []string
			}{
				{"Bash(make serve)", []string{"make serve"}, []string{"make serve DB=a", "make serve-stop"}},
				{"Bash(make serve *)", []string{"make serve", "make serve DB=a"}, []string{"make serve-stop"}},
				{"Bash(make serve:*)", []string{"make serve", "make serve DB=a"}, []string{"make serve-stop"}},
				{"Bash(make serve*)", []string{"make serve", "make serve-stop"}, []string{"make ai-serve"}},
				{"Bash(make * serve)", []string{"make -s serve"}, []string{"make serve", "make -s serve-stop"}},
				{"Bash(make * serve *)", []string{"make -s serve DB=a"}, []string{"make -s serve"}},
				{"Bash(make a.b)", []string{"make a.b"}, []string{"make a-b"}},
				{"Bash(make down-*)", []string{"make down-1", "make down-" + anyStem}, []string{"make down"}},
			} {
				pattern, ok := claudeCommandPattern(tc.rule)
				require.True(t, ok, tc.rule)
				for _, command := range tc.matches {
					assert.True(t, pattern.MatchString(command), "%s: %s", tc.rule, command)
				}
				for _, command := range tc.unmatched {
					assert.False(t, pattern.MatchString(command), "%s: %s", tc.rule, command)
				}
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Bash の規則でなければ受け取らない", func(t *testing.T) {
			t.Parallel()

			for _, rule := range []string{"Edit(make serve)", "Bash", "Bash(make serve"} {
				_, ok := claudeCommandPattern(rule)
				assert.False(t, ok, rule)
			}
		})
	})
}

func Test_repository_codexMakeDeny(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("置き場の全部のファイルの規則を合わせる", func(t *testing.T) {
			t.Parallel()

			files := denyFiles("", "", `prefix_rule(pattern = ["make", "a"], decision = "forbidden")`)
			files[codexRules+"/other.rules"] = &fstest.MapFile{Data: []byte(`prefix_rule(pattern = ["make", "b"], decision = "forbidden")`)}
			files[codexRules+"/README.md"] = &fstest.MapFile{Data: []byte("読まない")}
			deny, unreadable, err := openFiles(t, files).codexMakeDeny()
			require.NoError(t, err)
			assert.Empty(t, unreadable)
			assert.True(t, deny("a"))
			assert.True(t, deny("b"))
			assert.False(t, deny("c"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読み取れないファイルを、行を添えて全部指摘する", func(t *testing.T) {
			t.Parallel()

			files := denyFiles("", "", "x")
			files[codexRules+"/other.rules"] = &fstest.MapFile{Data: []byte("\n\ny")}
			_, unreadable, err := openFiles(t, files).codexMakeDeny()
			require.NoError(t, err)
			require.Len(t, unreadable, 2)
			assert.Equal(t, 1, unreadable[0].line)
			assert.Equal(t, 3, unreadable[1].line)
		})

		t.Run("置き場かファイルを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			for _, broken := range []string{codexRules, codexMakeRules} {
				files := denyFiles("", "", "")
				repo := openFiles(t, files)
				repo.files = brokenFS{MapFS: files, broken: broken}
				_, _, err := repo.codexMakeDeny()
				require.ErrorIs(t, err, fs.ErrPermission, broken)
			}
		})
	})
}

func Test_checkMakeDenies(t *testing.T) {
	t.Parallel()

	index := newMakeTargetIndex([]string{"serve:\ndown-%:\nai-%:\n"})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録した側だけが禁止していれば指摘しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkMakeDenies(index, denies(), denies("serve", "ai-serve"), []oneSidedDeny{{"serve", codexSide, "理由"}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("素の名前・静かに走らせる名前・段数付きの名前のそれぞれで、足りない側を指摘する", func(t *testing.T) {
			t.Parallel()

			findings := checkMakeDenies(index, denies("serve", "ai-serve", "down-"+anyStem), denies("serve"), nil)
			require.Len(t, findings, 2)
			assert.Equal(t, codexMakeRules, findings[0].file)
			assert.Contains(t, findings[0].message, "`make down-%` を禁止しているのは Claude だけです")
			assert.Contains(t, findings[1].message, "`make ai-serve` を禁止しているのは Claude だけです")
		})

		t.Run("差が消えたか、逆の側になった登録を指摘する", func(t *testing.T) {
			t.Parallel()

			declared := []oneSidedDeny{{"serve", codexSide, "理由"}}
			findings := checkMakeDenies(index, denies("serve", "ai-serve"), denies("serve"), declared)
			require.Len(t, findings, 2)
			assert.Contains(t, findings[0].message, "`make serve` が Codex だけの禁止ではない")
			assert.Contains(t, findings[1].message, "`make ai-serve` が Codex だけの禁止ではない")
		})
	})
}

func Test_denyingSide(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("片側だけが禁止している時に、その側を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, denyingSide(true, true))
			assert.Empty(t, denyingSide(false, false))
			assert.Equal(t, claudeSide, denyingSide(true, false))
			assert.Equal(t, codexSide, denyingSide(false, true))
		})
	})
}

func Test_missingMakeDeny(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("禁止していない側のファイルを指す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, claudeSettings, missingMakeDeny("a", codexSide).file)
			found := missingMakeDeny("a", claudeSide)
			assert.Equal(t, codexMakeRules, found.file)
			assert.Contains(t, found.message, allowlistFile)
		})
	})
}

func Test_checkOneSidedDenies(t *testing.T) {
	t.Parallel()

	index := newMakeTargetIndex([]string{"serve:\n"})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("初期化の後始末が消すターゲットの登録は、残っていても指摘しない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkOneSidedDenies(index, []oneSidedDeny{{"serve", codexSide, "理由"}, {"setup-gone", codexSide, "理由"}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("理由の無い登録と、在りもしない名前の登録を指摘する", func(t *testing.T) {
			t.Parallel()

			findings := checkOneSidedDenies(index, []oneSidedDeny{{"serve", codexSide, "\u3000"}, {"gone", codexSide, "理由"}})
			require.Len(t, findings, 2)
			assert.Contains(t, findings[0].message, "`serve` に理由がありません")
			assert.Contains(t, findings[1].message, "`gone` という make ターゲットはありません")
		})
	})
}

func Test_staleOneSidedDeny(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録のファイルと名前を示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, finding{allowlistFile, 1, "cross-env", "`oneSidedDenies` の `a` は古い"},
				staleOneSidedDeny(oneSidedDeny{target: "a"}, "は古い"))
		})
	})
}
