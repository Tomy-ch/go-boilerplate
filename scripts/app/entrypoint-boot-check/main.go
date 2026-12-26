// Package main は、job と worker の入口が起動し、知らない名前を拒むところまで届くかを確かめるツール。
//
//	entrypoint-boot-check <job|worker>
//
// 存在しない名前を渡して起動し、「unknown job」「unknown worker」で拒まれたときだけ 0 で終える。
// 拒むより前に落ちた場合（依存の組み立て、DB への接続など）は、その出力を見せて失敗する。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// exitUsage は、使い方の誤りを表す終了コード。
const exitUsage = 2

func main() {
	os.Exit(run(context.Background(), ".", os.Args[1:], os.Stdout, os.Stderr))
}

// run は、root のアプリケーションで args[0] の入口を確かめ、プロセスの終了コードを返します。
func run(ctx context.Context, root string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "job" && args[0] != "worker") {
		_, _ = fmt.Fprintln(stderr, "usage: entrypoint-boot-check <job|worker>")

		return exitUsage
	}

	entrypoint := args[0]
	output, bootErr := boot(ctx, root, entrypoint)

	_, _ = fmt.Fprintf(stdout, "----- %s output -----\n%s\n------------------------\n", entrypoint, output)

	if reason := judge(entrypoint, output, bootErr); reason != "" {
		_, _ = fmt.Fprintln(stderr, "FAIL: "+reason)

		return 1
	}

	_, _ = fmt.Fprintf(stdout, "OK: the %[1]s entrypoint booted (DI / DB constructed) and correctly rejected an unknown %[1]s\n", entrypoint)

	return 0
}

// boot は、存在しない名前を渡して entrypoint を起動し、標準出力と標準エラー出力を合わせて返します。
// エラーは、プロセスが 0 以外で終わったか、起動できなかったことを表します。
func boot(ctx context.Context, root, entrypoint string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "run", "./cmd/", entrypoint, "__ci_boot_check_no_such_"+entrypoint+"__") //nolint:gosec // 入口は 2 つの固定値だけ
	cmd.Dir = root

	output, err := cmd.CombinedOutput()

	return strings.TrimRight(string(output), "\n"), err
}

// judge は、起動の結果が知らない名前の拒否だったかを判定し、違えば理由を返します。拒否なら空文字列を返します。
func judge(entrypoint, output string, bootErr error) string {
	if bootErr == nil {
		return "exit 0 returned for an unknown " + entrypoint + " (dispatch may not be working)"
	}

	if !strings.Contains(output, "unknown "+entrypoint) {
		return "non-zero exit but not via the 'unknown " + entrypoint + "' path (boot / DI / DB connection may have failed): " + bootErr.Error()
	}

	return ""
}
