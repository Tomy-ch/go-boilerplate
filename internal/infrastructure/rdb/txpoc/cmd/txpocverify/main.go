// Command txpocverify は、tx 所有権 PoC の生の証跡を照合し、検査済みの写しを書きます。
package main

import (
	"os"

	"go-boilerplate/internal/infrastructure/rdb/txpoc/evidence"
)

func main() {
	os.Exit(evidence.Run(os.Args[1:], os.Getenv, os.Stderr))
}
