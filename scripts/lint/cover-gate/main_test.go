package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeProfile(t *testing.T, covered, uncovered int) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "coverage.out")
	body := fmt.Sprintf("mode: set\na.go:1.1,2.2 %d 1\na.go:3.1,4.2 %d 0\n", covered, uncovered)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	return path
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("しきい値ちょうどなら合格として終える", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"-profile", writeProfile(t, 95, 5), "-threshold", "95"}))
		})

		t.Run("しきい値を渡さなければ、90% ちょうどを合格にする", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"-profile", writeProfile(t, 9, 1)}))
		})

		t.Run("しきい値 0 を受ける", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"-profile", writeProfile(t, 0, 1), "-threshold", "0"}))
		})

		t.Run("しきい値 100 を受ける", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"-profile", writeProfile(t, 1, 0), "-threshold", "100"}))
		})

		t.Run("ヘルプ要求は失敗にしない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, run([]string{"-h"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("丸めると下限に届く値でも、下限割れとして失敗する", func(t *testing.T) {
			t.Parallel()

			err := run([]string{"-profile", writeProfile(t, 9499, 501), "-threshold", "95"})

			require.ErrorIs(t, err, errBelowThreshold)
			require.ErrorContains(t, err, "94.99%")
		})

		t.Run("しきい値を渡さなければ、既定の下限で判定する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run([]string{"-profile", writeProfile(t, 899, 101)}), errBelowThreshold)
		})

		t.Run("プロファイルが無ければそのパスと生成の案内を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			profile := filepath.Join(t.TempDir(), "absent.out")

			err := run([]string{"-profile", profile})

			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, profile)
			require.ErrorContains(t, err, "先にカバレッジ付きのテストを実行してください")
		})

		t.Run("プロファイルとして読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "broken.out")
			require.NoError(t, os.WriteFile(path, []byte("not a profile\n"), 0o600))

			err := run([]string{"-profile", path})

			require.ErrorIs(t, err, errInvalidProfile)
			require.ErrorContains(t, err, "総カバレッジを取得できません")
		})

		t.Run("100 を超えるしきい値は、プロファイルを読む前に失敗にする", func(t *testing.T) {
			t.Parallel()

			err := run([]string{"-profile", filepath.Join(t.TempDir(), "absent.out"), "-threshold", "101"})

			require.ErrorIs(t, err, errInvalidThreshold)
		})

		t.Run("負のしきい値は、プロファイルを読む前に失敗にする", func(t *testing.T) {
			t.Parallel()

			err := run([]string{"-profile", filepath.Join(t.TempDir(), "absent.out"), "-threshold", "-1"})

			require.ErrorIs(t, err, errInvalidThreshold)
		})

		t.Run("しきい値 100 では、1 文でも通っていなければ失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run([]string{"-profile", writeProfile(t, 999, 1), "-threshold", "100"}), errBelowThreshold)
		})

		t.Run("未知のフラグは失敗にする", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, run([]string{"-bogus"}), "failed to parse flags")
		})
	})
}

func Test_countStatements(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ブロックの数ではなく文の数を足す", func(t *testing.T) {
			t.Parallel()

			got, err := countStatements("mode: set\na.go:1.1,2.2 3 1\na.go:3.1,4.2 1 0\n")

			require.NoError(t, err)
			assert.Equal(t, statements{covered: 3, total: 4}, got)
		})

		t.Run("重複するブロックは 1 回だけ数え、どれかで通っていれば通ったとみなす", func(t *testing.T) {
			t.Parallel()

			got, err := countStatements("mode: atomic\na.go:1.1,2.2 3 0\na.go:1.1,2.2 3 7\na.go:1.1,2.2 3 0\nb.go:1.1,2.2 1 0\n")

			require.NoError(t, err)
			assert.Equal(t, statements{covered: 3, total: 4}, got)
		})

		t.Run("文の合計が上限ちょうどなら数える", func(t *testing.T) {
			t.Parallel()

			got, err := countStatements("mode: set\na.go:1.1,2.2 2147483646 1\nb.go:1.1,2.2 1 0\n")

			require.NoError(t, err)
			assert.Equal(t, statements{covered: 2_147_483_646, total: 2_147_483_647}, got)
		})

		t.Run("count の mode も読む", func(t *testing.T) {
			t.Parallel()

			got, err := countStatements("mode: count\na.go:1.1,2.2 3 4\n")

			require.NoError(t, err)
			assert.Equal(t, statements{covered: 3, total: 3}, got)
		})

		t.Run("位置の数の書き方が違っても、同じブロックとみなす", func(t *testing.T) {
			t.Parallel()

			got, err := countStatements("mode: set\na.go:1.1,2.2 3 0\na.go:01.1,2.02 3 1\n")

			require.NoError(t, err)
			assert.Equal(t, statements{covered: 3, total: 3}, got)
		})

		t.Run("go tool cover の合計と、丸めた値が一致する", func(t *testing.T) {
			t.Parallel()

			// go tool cover はプロファイルが指すソースを開くので、実在するファイルの関数の中を指す。
			source, err := os.ReadFile("main.go")
			require.NoError(t, err)

			before, _, found := strings.Cut(string(source), "\nfunc run(")
			require.True(t, found)

			line := strings.Count(before, "\n") + 3
			block := func(offset, number, count int) string {
				return fmt.Sprintf("go-boilerplate/scripts/lint/cover-gate/main.go:%d.2,%d.9 %d %d\n", line+offset, line+offset, number, count)
			}
			profile := "mode: set\n" + block(0, 5, 0) + block(1, 2, 0) + block(0, 5, 1) + block(1, 2, 0)
			path := filepath.Join(t.TempDir(), "coverage.out")
			require.NoError(t, os.WriteFile(path, []byte(profile), 0o600))

			out, err := exec.CommandContext(t.Context(), "go", "tool", "cover", "-func="+path).Output() //nolint:gosec // テストが作った一時ファイル
			require.NoError(t, err)

			got, err := countStatements(profile)

			require.NoError(t, err)
			require.Equal(t, statements{covered: 5, total: 7}, got)
			assert.Regexp(t, `(?m)^total:\s+\(statements\)\s+`+fmt.Sprintf(`%.1f%%$`, 100*float64(got.covered)/float64(got.total)), string(out))
		})

		t.Run("go tool cover が合計に入れない、関数の外の関数リテラルの文も数える", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			source := filepath.Join(dir, "a.go")
			require.NoError(t, os.WriteFile(source, []byte("package a\n\nfunc F() {\n\t_ = 1\n}\n\nvar G = func() {\n\t_ = 2\n}\n"), 0o600))

			profile := "mode: set\n" + source + ":3.10,5.2 1 1\n" + source + ":7.16,9.2 1 0\n"
			path := filepath.Join(dir, "coverage.out")
			require.NoError(t, os.WriteFile(path, []byte(profile), 0o600))

			out, err := exec.CommandContext(t.Context(), "go", "tool", "cover", "-func="+path).Output() //nolint:gosec // テストが作った一時ファイル
			require.NoError(t, err)

			got, err := countStatements(profile)

			require.NoError(t, err)
			assert.Equal(t, statements{covered: 1, total: 2}, got)
			assert.Regexp(t, `(?m)^total:\s+\(statements\)\s+100\.0%$`, string(out))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("mode の行が無ければ拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := countStatements("a.go:1.1,2.2 1 1\n")

			require.ErrorIs(t, err, errInvalidProfile)
			require.ErrorContains(t, err, "no mode line")
		})

		t.Run("知らない mode を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := countStatements("mode: other\na.go:1.1,2.2 1 1\n")

			require.ErrorIs(t, err, errInvalidProfile)
		})

		t.Run("文が 1 つも無ければ、合格にも 0% にもせず拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := countStatements("mode: set\n")

			require.ErrorIs(t, err, errInvalidProfile)
			require.ErrorContains(t, err, "no statements")
		})

		t.Run("文の合計が計算できる範囲を超えれば拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := countStatements("mode: set\na.go:1.1,2.2 2147483647 0\nb.go:1.1,2.2 1 0\n")

			require.ErrorIs(t, err, errInvalidProfile)
			require.ErrorContains(t, err, "too many statements")
		})

		t.Run("壊れた行があれば拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := countStatements("mode: set\na.go:1.1,2.2 1 1\nbroken\n")

			require.ErrorIs(t, err, errInvalidProfile)
			require.ErrorContains(t, err, "broken")
		})

		t.Run("同じブロックの文の数が食い違えば拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := countStatements("mode: set\na.go:1.1,2.2 1 1\na.go:1.1,2.2 2 1\n")

			require.ErrorIs(t, err, errInvalidProfile)
			require.ErrorContains(t, err, "inconsistent statements")
		})
	})
}

func Test_parseBlock(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置、文の数、通ったかを取り出す", func(t *testing.T) {
			t.Parallel()

			got, err := parseBlock("a b:c.go:1.2,3.4 5 9000000000")

			require.NoError(t, err)
			assert.Equal(t, block{at: position{"a b:c.go", 1, 2, 3, 4}, statements: 5, covered: true}, got)
		})

		t.Run("回数が 0 なら通っていないとする", func(t *testing.T) {
			t.Parallel()

			got, err := parseBlock("a.go:1.1,2.2 3 0")

			require.NoError(t, err)
			assert.False(t, got.covered)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("位置の形でなければ、数が正しくても拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseBlock("broken 1 1")

			require.ErrorIs(t, err, errInvalidProfile)
		})

		t.Run("文の数が負なら拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseBlock("a.go:1.1,2.2 -3 1")

			require.ErrorIs(t, err, errInvalidProfile)
		})

		t.Run("文の数が大きすぎれば拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseBlock("a.go:1.1,2.2 110000000000000000 0")

			require.ErrorIs(t, err, errInvalidProfile)
		})

		t.Run("回数が大きすぎれば拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := parseBlock("a.go:1.1,2.2 1 99999999999999999999")

			require.ErrorIs(t, err, errInvalidProfile)
		})
	})
}

func Test_judge(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("しきい値を超えていれば合格にする", func(t *testing.T) {
			t.Parallel()

			message, ok := judge(statements{covered: 9234, total: 10_000}, 90)

			assert.True(t, ok)
			assert.Equal(t, "✅ 総カバレッジ 92.34% (しきい値 90%)", message)
		})

		t.Run("しきい値ちょうどは合格にする", func(t *testing.T) {
			t.Parallel()

			message, ok := judge(statements{covered: 9, total: 10}, 90)

			assert.True(t, ok)
			assert.Contains(t, message, "90.00%")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("丸めれば 95.0% になる 94.95% を不合格にする", func(t *testing.T) {
			t.Parallel()

			message, ok := judge(statements{covered: 9495, total: 10_000}, 95)

			assert.False(t, ok)
			assert.Equal(t, "❌ 総カバレッジ 94.95% がしきい値 95% を下回っています", message)
		})

		t.Run("下限に 1 文だけ届かない値を、下限と同じには見せない", func(t *testing.T) {
			t.Parallel()

			message, ok := judge(statements{covered: 949_999, total: 1_000_000}, 95)

			assert.False(t, ok)
			assert.Contains(t, message, "94.99%")
		})

		t.Run("カバレッジ 0% も不合格にする", func(t *testing.T) {
			t.Parallel()

			_, ok := judge(statements{covered: 0, total: 1}, 90)

			assert.False(t, ok)
		})
	})
}
