// Auditpocverify は、SQL の実行の記録を期待値と照合し、すべて一致したときだけ検査済みの写しを書きます。
package main

import (
	"os"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/audit"
	pkgfs "go-boilerplate/pkg/fs"
)

func main() {
	os.Exit(audit.Run(os.Args[1:], audit.Env{
		Getenv: os.Getenv,
		Files:  pkgfs.OS{},
		DirFS:  os.DirFS,
		Stderr: os.Stderr,
	}))
}
