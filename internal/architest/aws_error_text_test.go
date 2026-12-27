package architest

import (
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	awsClientDir    = "internal/infrastructure/awsclient"
	awsClientImport = "go-boilerplate/" + awsClientDir
	awsKitImport    = awsClientImport + "/testkit"
	awsConfigImport = "github.com/aws/aws-sdk-go-v2/config"
	awsContractName = "CheckErrorText"
)

// awsAdapter は、AWS SDK の設定を得るパッケージが、エラーの文を直す関数と契約の試験を使っているかです。
type awsAdapter struct {
	safeError bool
	contract  bool
}

// TestAWSErrorsAreSanitized は、AWS SDK の設定を awsclient だけが作り、その設定を使うパッケージが、
// SDK のエラーを awsclient.SafeError に通し、契約の試験を持つことを機械検証する。
// scripts の確認用の道具は、エラーを端末にだけ出すため対象にしない。
func TestAWSErrorsAreSanitized(t *testing.T) {
	t.Parallel()

	adapters := map[string]*awsAdapter{}
	var violations []string
	loaders := 0
	for _, root := range moduleSubdirs(t, "cmd", "internal") {
		require.NoError(t, walkProductionGoFiles(root, func(file string, content []byte) {
			tokens := scanGoTokens(content)
			dir := filepath.Dir(file)
			if refersImported(tokens, awsConfigImport, "LoadDefaultConfig") {
				loaders++
				if !strings.HasSuffix(filepath.ToSlash(dir), awsClientDir) {
					violations = append(violations, file+": AWS SDK の設定を直接作っている。awsclient.Resolve を使うこと。")
				}
			}
			if callsImported(tokens, awsClientImport, "Resolve") {
				adapters[dir] = &awsAdapter{}
			}
		}))
	}
	require.NotZero(t, loaders, "AWS SDK の設定を作るファイルが 0 件（走査を疑う）")
	require.NotEmpty(t, adapters, "awsclient.Resolve を使うパッケージが 0 件（走査を疑う）")

	for dir, adapter := range adapters {
		inspectAWSAdapter(t, dir, adapter)
		violations = append(violations, adapter.violations(dir)...)
	}
	sort.Strings(violations)
	assert.Empty(t, violations)
}

func Test_importedName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名があれば別名を、無ければパスの終わりを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "awsclient", importedName(scanGoTokens(goSource(`import "`+awsClientImport+`"`)), awsClientImport))
			assert.Equal(t, "client", importedName(scanGoTokens(goSource(`import client "`+awsClientImport+`"`)), awsClientImport))
			assert.Equal(t, "client", importedName(
				scanGoTokens(goSource("import (", "\t\"testing\"", "\tclient \""+awsClientImport+"\"", ")")), awsClientImport,
			))
			assert.Empty(t, importedName(scanGoTokens(goSource(`import "testing"`)), awsClientImport))
		})
	})
}

func Test_callsImported(t *testing.T) {
	t.Parallel()

	calls := func(lines ...string) bool {
		return callsImported(scanGoTokens(goSource(lines...)), awsClientImport, "SafeError")
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名の import を通した呼び出しも true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, calls(`import "`+awsClientImport+`"`, "var e = awsclient.SafeError(err)"))
			assert.True(t, calls(`import client "`+awsClientImport+`"`, "var e = client.SafeError(err)"))
		})

		t.Run("値としての参照、別のパッケージ、コメントは数えない", func(t *testing.T) {
			t.Parallel()

			assert.False(t, calls(`import "`+awsClientImport+`"`, "var _ = awsclient.SafeError"))
			assert.False(t, calls(`import "`+awsClientImport+`"`, "var e = other.SafeError(err)"))
			assert.False(t, calls(`import "`+awsClientImport+`"`, "// awsclient.SafeError(err)"))
			assert.False(t, calls("var e = awsclient.SafeError(err)"))
		})
	})
}

func Test_refersImported(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しも、値としての参照も true を返す", func(t *testing.T) {
			t.Parallel()

			refers := func(line string) bool {
				return refersImported(scanGoTokens(goSource(`import "`+awsClientImport+`"`, line)), awsClientImport, "SafeError")
			}

			assert.True(t, refers("var e = awsclient.SafeError(err)"))
			assert.True(t, refers("var f = awsclient.SafeError"))
			assert.False(t, refers("var f = other.SafeError"))
		})
	})
}

func (a awsAdapter) violations(dir string) []string {
	var found []string
	if !a.safeError {
		found = append(found, dir+": SDK のエラーを awsclient.SafeError に通していない。")
	}
	if !a.contract {
		found = append(found, dir+": エラーの文の契約の試験（"+awsContractName+"）が無い。")
	}
	return found
}

func inspectAWSAdapter(t *testing.T, dir string, adapter *awsAdapter) {
	t.Helper()

	files, err := pkgfs.OS{}.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	for _, file := range files {
		content, err := pkgfs.OS{}.ReadFile(file)
		require.NoError(t, err)
		tokens := scanGoTokens(content)
		if strings.HasSuffix(file, "_test.go") {
			adapter.contract = adapter.contract || callsImported(tokens, awsKitImport, awsContractName)
		} else {
			adapter.safeError = adapter.safeError || callsImported(tokens, awsClientImport, "SafeError")
		}
	}
}

// importedName は、importPath のパッケージを、このファイルで呼ぶ名前を返す。import していなければ空。
func importedName(tokens []goToken, importPath string) string {
	for i, tok := range tokens {
		if tok.text != `"`+importPath+`"` {
			continue
		}
		if i > 0 && tokens[i-1].line == tok.line && tokens[i-1].text != "import" {
			return tokens[i-1].text
		}
		return path.Base(importPath)
	}
	return ""
}

// callsImported は、importPath のパッケージの関数 name を、別名も含めて呼んでいるかを返す。
func callsImported(tokens []goToken, importPath, name string) bool {
	return slices.ContainsFunc(importedReferences(tokens, importPath, name), func(i int) bool {
		return tokenText(tokens, i+1) == "("
	})
}

// refersImported は、importPath のパッケージの name を、値としての参照も含めて使っているかを返す。
func refersImported(tokens []goToken, importPath, name string) bool {
	return len(importedReferences(tokens, importPath, name)) > 0
}

// importedReferences は、importPath のパッケージの name が現れる位置を返す。
func importedReferences(tokens []goToken, importPath, name string) []int {
	pkg := importedName(tokens, importPath)
	if pkg == "" {
		return nil
	}
	var found []int
	for i, tok := range tokens {
		if tok.text == name && tokenText(tokens, i-1) == "." && tokenText(tokens, i-2) == pkg {
			found = append(found, i)
		}
	}
	return found
}
