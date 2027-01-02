// Package appmetadata は、アプリ名とタイトルを書く行を定義する。
package appmetadata

import (
	"os"
	"path/filepath"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/textline"
)

// AppName は、アプリ名を書く欄の名前。
const AppName = "APP_NAME"

const (
	envDir      = "env"
	openapiFile = "openapi/openapi.yaml"
	copilotFile = ".github/copilot-instructions.md"
)

// Values は、アプリ名とタイトル。
type Values struct {
	AppName      string
	OpenAPITitle string
	CopilotTitle string
}

// Field は、値を書くファイルと欄と行。
type Field struct {
	File string
	Name string
	Line textline.Line
}

// Fields は、values を書く欄を全部返す。
func Fields(root string, values Values) ([]Field, error) {
	entries, err := os.ReadDir(filepath.Join(root, envDir))
	if err != nil {
		return nil, xerrors.Wrap(err, envDir+" を列挙できません")
	}

	var fields []Field

	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), ".env") {
			fields = append(fields, field(envDir+"/"+entry.Name(), AppName, AppName+"=", values.AppName))
		}
	}

	return append(fields,
		field(openapiFile, "info.title", "  title: ", values.OpenAPITitle),
		field(copilotFile, "先頭の見出し", "# ", values.CopilotTitle),
	), nil
}

func field(file, name, prefix, value string) Field {
	return Field{File: file, Name: name, Line: textline.Line{Prefix: prefix, Text: prefix + value}}
}
