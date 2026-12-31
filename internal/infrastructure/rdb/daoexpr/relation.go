package daoexpr

import (
	"strings"

	"gorm.io/gen/field"
)

// RelationPath は、渡した順に関連をたどる経路を返します。
// 各関連の条件や並び順は引き継ぎません。返された経路に指定してください。
func RelationPath(first, second field.RelationField, rest ...field.RelationField) field.RelationField {
	var path strings.Builder
	path.WriteString(first.Path())
	path.WriteString(".")
	path.WriteString(second.Path())
	for _, step := range rest {
		path.WriteString(".")
		path.WriteString(step.Path())
	}
	return field.NewRelation(path.String(), "")
}
