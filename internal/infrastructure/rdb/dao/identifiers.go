// Package dao は、生成 DAO と関連ツールが使う識別子の処理を提供します。
package dao

import "gorm.io/gorm/schema"

// ColumnLookupName は、GORM が name を列として照合するときに使う変換後の名前を返します。
func ColumnLookupName(name string) string {
	return schema.NamingStrategy{}.ColumnName("", name)
}
