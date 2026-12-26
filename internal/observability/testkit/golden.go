package testkit

import "strings"

// ExpandModule は、期待値の <module> をモジュール名へ展開します。
// 名前を Go のコードにだけ置くのは、モジュール名を置き換える道具が .golden を対象にしないためです。
func ExpandModule(golden string) string {
	return strings.ReplaceAll(golden, "<module>", "go-boilerplate")
}
