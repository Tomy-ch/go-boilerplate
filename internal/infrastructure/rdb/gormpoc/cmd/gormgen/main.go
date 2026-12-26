// Command gormgen は、コアテーブルの GORM Gen の model と DAO を DB から逆生成します。
package main

import (
	"fmt"
	"os"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/daogen"
)

func main() {
	if err := daogen.Run(os.Getenv, "internal/infrastructure/rdb/gormpoc/gen"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
