// Pgpocverify は、PostgreSQL 固有機能の PoC の記録を期待値と照合します。
package main

import (
	"os"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	pkgfs "go-boilerplate/pkg/fs"
)

func main() {
	os.Exit(pgverify.Run(os.Args[1:], pgverify.Env{
		Getenv: os.Getenv,
		Files:  pkgfs.OS{},
		DirFS:  os.DirFS,
		Stderr: os.Stderr,
		Tests:  pgverify.CaseTests,
	}))
}
