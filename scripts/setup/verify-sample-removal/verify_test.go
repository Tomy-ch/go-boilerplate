package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_findFailures(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての検査が通れば、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findFailures(evidence{
				registered: []string{"internal/domain/user"}, exists: func(string) bool { return false },
				gitStatus: " D internal/domain/user/user.go\x00", makeHelp: "make serve\n",
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("7 種類の失敗を、すべて集める", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"未削除の登録パス: internal/domain/user",
				"登録外の削除を検出: internal/domain/order/order.go",
				"番号を詰めたファイルが無いか、中身が違います: m/2 -> m/1",
				"マイグレーションの up と down の数が違います: 1 と 0",
				"make ターゲット setup-remove-sample-api が残っています",
				"残留サンプル参照:\na.go:1:usercount",
				"撤去後に孤立した定義: openapi/components/schemas/A.yaml（撤去対象への登録漏れ）",
			}, findFailures(evidence{
				registered: []string{"internal/domain/user"}, exists: func(string) bool { return true },
				gitStatus: " D internal/domain/order/order.go\x00", makeHelp: "make setup-remove-sample-api\n",
				renumbered: []renumbering{{From: "m/2", To: "m/1", SHA256: "x"}}, digest: func(string) string { return "" },
				migrations: []string{"1_a.up.sql"},
				dangling:   "a.go:1:usercount\n", components: []string{"openapi/components/schemas/A.yaml"},
			}))
		})
	})
}

func Test_parseSnapshot(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消したはずのパスを返す", func(t *testing.T) {
			t.Parallel()

			got, err := parseSnapshot([]byte(`{"registeredPaths":["a","b"]}`))

			require.NoError(t, err)
			assert.Equal(t, record{RegisteredPaths: []string{"a", "b"}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の一覧は、照合せずに通さない", func(t *testing.T) {
			t.Parallel()

			_, err := parseSnapshot([]byte(`{"registeredPaths":[]}`))

			require.ErrorIs(t, err, errSnapshot)
		})

		t.Run("一覧が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseSnapshot([]byte(`{}`))

			require.ErrorIs(t, err, errSnapshot)
		})

		t.Run("空のパスを含めば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseSnapshot([]byte(`{"registeredPaths":["a",null]}`))

			require.ErrorIs(t, err, errSnapshot)
		})

		t.Run("番号を詰めた記録に欠けた項目があれば、照合せずに通さない", func(t *testing.T) {
			t.Parallel()

			for _, item := range []string{`{"to":"b","sha256":"c"}`, `{"from":"a","sha256":"c"}`, `{"from":"a","to":"b"}`} {
				_, err := parseSnapshot([]byte(`{"registeredPaths":["a"],"renumbered":[` + item + `]}`))

				require.ErrorIs(t, err, errRenumbered, item)
			}
		})

		t.Run("一覧が配列でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseSnapshot([]byte(`{"registeredPaths":"a"}`))

			require.ErrorContains(t, err, "撤去の記録を読めません")
		})

		t.Run("JSON でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := parseSnapshot([]byte("not json"))

			require.ErrorContains(t, err, "撤去の記録を読めません")
		})
	})
}

func Test_expectedDeletions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録したパスに、番号を詰めたファイルの元の名前だけを足す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a", "m/2"}, expectedDeletions(evidence{
				registered: []string{"a"}, renumbered: []renumbering{{From: "m/2", To: "m/1"}},
			}))
		})
	})
}

func Test_findLostMigrations(t *testing.T) {
	t.Parallel()

	moved := []renumbering{{From: "m/3", To: "m/1", SHA256: "x"}, {From: "m/4", To: "m/2", SHA256: "y"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どのファイルも元と同じなら、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findLostMigrations(moved, func(rel string) string { return map[string]string{"m/1": "x", "m/2": "y"}[rel] }))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元と違うファイルだけを、元と先で示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"番号を詰めたファイルが無いか、中身が違います: m/4 -> m/2"},
				findLostMigrations(moved, func(string) string { return "x" }))
		})
	})
}

func Test_findNumberingGaps(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("up と down がどちらも 1 から続けば、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findNumberingGaps([]string{"1_a.up.sql", "1_a.down.sql", "2_b.up.sql", "2_b.down.sql", "README.md"}))
		})

		t.Run("マイグレーションが無ければ、空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findNumberingGaps(nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 から始まらない向きを示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"down のマイグレーションの番号が 1 から続いていません: [2]"},
				findNumberingGaps([]string{"1_a.up.sql", "2_a.down.sql"}))
		})

		t.Run("番号の重複と抜けを、それぞれの向きで示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"up のマイグレーションの番号が 1 から続いていません: [1 1]",
				"down のマイグレーションの番号が 1 から続いていません: [1 3]",
			}, findNumberingGaps([]string{"1_a.up.sql", "1_b.up.sql", "1_a.down.sql", "3_b.down.sql"}))
		})

		t.Run("片方の向きが足りなければ、数の違いを示す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"マイグレーションの up と down の数が違います: 2 と 1"},
				findNumberingGaps([]string{"1_a.up.sql", "1_a.down.sql", "2_b.up.sql"}))
		})
	})
}

func Test_parseDeletedPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ステージした削除と、していない削除を取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a.go", "b/c.go"}, parseDeletedPaths(" D a.go\x00D  b/c.go\x00 M m.go\x00?? u.go\x00"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("削除でない行は拾わない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, parseDeletedPaths("A  D.go\x00 M D.go\x00?? D.go\x00\x00"))
		})

		t.Run("改名と複製は、後ろに続く元のパスごと飛ばす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"z.go"}, parseDeletedPaths("R  new.go\x00Dockerfile\x00C  copy.go\x00 D x.go\x00 D z.go\x00"))
		})
	})
}

func Test_findUnremoved(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消えていれば、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findUnremoved([]string{"a"}, func(string) bool { return false }))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残っているパスを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"未削除の登録パス: b"}, findUnremoved([]string{"a", "b"}, func(rel string) bool { return rel == "b" }))
		})
	})
}

func Test_findUnregisteredDeletions(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録したパスとその配下は、想定どおりとする", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findUnregisteredDeletions(deletions{registered: []string{"a/user"}, actual: []string{"a/user", "a/user/user.go"}}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("登録していない削除を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]string{"登録外の削除を検出: a/order.go"},
				findUnregisteredDeletions(deletions{registered: []string{"a/user"}, actual: []string{"a/order.go"}}),
			)
		})

		t.Run("名前の先頭が同じだけの別のパスを、登録済みとしない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(
				t,
				[]string{"登録外の削除を検出: a/userrole/r.go"},
				findUnregisteredDeletions(deletions{registered: []string{"a/user"}, actual: []string{"a/userrole/r.go"}}),
			)
		})
	})
}

func Test_findLeftoverMakeTarget(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("消えていれば、何も返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findLeftoverMakeTarget("make serve\n"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残っていれば返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"make ターゲット setup-remove-sample-api が残っています"}, findLeftoverMakeTarget("make setup-remove-sample-api  説明\n"))
		})
	})
}

func Test_findDanglingReferences(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空白だけなら、参照は無い", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findDanglingReferences("\n  \n"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見つかった行を添える", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"残留サンプル参照:\na.go:1: usercount"}, findDanglingReferences("a.go:1: usercount\n"))
		})
	})
}

func Test_findOrphans(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入口から届く定義は、孤立としない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findOrphans([]string{"openapi/components/schemas/A.yaml"}, map[string]bool{"openapi/components/schemas/A.yaml": true}))
		})

		t.Run("汎用として残す定義は、届かなくてもよい", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, findOrphans([]string{
				"openapi/components/schemas/errors/BadRequest400.yaml", "openapi/components/schemas/PaginationMetadataResponse.yaml",
				"openapi/components/schemas/CursorPaginationMetadataResponse.yaml",
			}, nil))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("届かない定義を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"撤去後に孤立した定義: openapi/components/schemas/A.yaml（撤去対象への登録漏れ）"},
				findOrphans([]string{"openapi/components/schemas/A.yaml"}, nil))
		})
	})
}

func Test_extractFileRefs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("引用符の有無と、記号の後ろの空白の違いによらず取り出す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"../a.yaml", "./b.yaml", "c.yaml", "d.yaml"},
				extractFileRefs("$ref: '../a.yaml'\n$ref: \"./b.yaml\"\n$ref:c.yaml\n$ref:\u3000d.yaml\u3000x"))
		})

		t.Run("ファイルの中を指す部分は落とす", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"./a.yaml"}, extractFileRefs("$ref: './a.yaml#/components/schemas/A'"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じファイルの中を指すものは含めない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, extractFileRefs("$ref: '#/components/schemas/A'\ntype: object"))
		})
	})
}

func Test_reachableFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照元からの相対で、下まで辿る", func(t *testing.T) {
			t.Parallel()

			graph := map[string][]string{"o/o.yaml": {"./p/p.yaml"}, "o/p/p.yaml": {"../c/r/r.yaml"}, "o/c/r/r.yaml": {"../../c/s.yaml"}}

			got, err := reachableFiles("o/o.yaml", func(rel string) ([]string, error) { return graph[rel], nil })

			require.NoError(t, err)
			assert.Equal(t, map[string]bool{"o/o.yaml": true, "o/p/p.yaml": true, "o/c/r/r.yaml": true, "o/c/s.yaml": true}, got)
		})

		t.Run("参照が輪になっていても止まる", func(t *testing.T) {
			t.Parallel()

			graph := map[string][]string{"a.yaml": {"./b.yaml"}, "b.yaml": {"./a.yaml"}}

			got, err := reachableFiles("a.yaml", func(rel string) ([]string, error) { return graph[rel], nil })

			require.NoError(t, err)
			assert.Equal(t, map[string]bool{"a.yaml": true, "b.yaml": true}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("参照を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := reachableFiles("a.yaml", func(string) ([]string, error) { return nil, os.ErrPermission })

			require.ErrorIs(t, err, os.ErrPermission)
		})
	})
}

func Test_keptComponents(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("汎用として残す定義が、すべて実在する", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			require.False(t, slices.Contains(keptComponents, ""))

			for _, rel := range keptComponents {
				_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
				assert.NoError(t, err, rel)
			}
		})
	})
}
