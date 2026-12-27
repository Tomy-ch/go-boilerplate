package architest

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	awsClientDir     = "internal/infrastructure/awsclient"
	awsConfigLoader  = "LoadDefaultConfig"
	awsResolveCall   = "awsclient.Resolve"
	awsSafeErrorCall = "awsclient.SafeError"
	awsContractCall  = "awskit.CheckErrorText"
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
		require.NoError(t, walkProductionGoFiles(root, func(path string, content []byte) {
			tokens := scanGoTokens(content)
			dir := filepath.Dir(path)
			if usesIdentifier(tokens, awsConfigLoader) {
				loaders++
				if !strings.HasSuffix(filepath.ToSlash(dir), awsClientDir) {
					violations = append(violations, path+": AWS SDK の設定を直接作っている。awsclient.Resolve を使うこと。")
				}
			}
			if usesQualified(tokens, awsResolveCall) {
				adapters[dir] = &awsAdapter{}
			}
		}))
	}
	require.Equal(t, 1, loaders, "AWS SDK の設定を作るファイルが 1 件ではない")
	require.NotEmpty(t, adapters, "awsclient.Resolve を使うパッケージが 0 件（走査を疑う）")

	for dir, adapter := range adapters {
		inspectAWSAdapter(t, dir, adapter)
		if !adapter.safeError {
			violations = append(violations, dir+": SDK のエラーを awsclient.SafeError に通していない。")
		}
		if !adapter.contract {
			violations = append(violations, dir+": エラーの文の契約の試験（"+awsContractCall+"）が無い。")
		}
	}
	sort.Strings(violations)
	assert.Empty(t, violations)
}

func Test_usesIdentifier(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コードの中の名前だけを数え、コメントと文字列は数えない", func(t *testing.T) {
			t.Parallel()

			assert.True(t, usesIdentifier(scanGoTokens(goSource("var f = config.LoadDefaultConfig")), awsConfigLoader))
			assert.False(t, usesIdentifier(scanGoTokens(goSource("// LoadDefaultConfig", `var s = "LoadDefaultConfig"`)), awsConfigLoader))
		})
	})
}

func Test_usesQualified(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("パッケージ名と名前の組が同じときだけ true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, usesQualified(scanGoTokens(goSource("var f = awsclient.SafeError(err)")), awsSafeErrorCall))
			assert.False(t, usesQualified(scanGoTokens(goSource("var f = other.SafeError(err)")), awsSafeErrorCall))
			assert.False(t, usesQualified(scanGoTokens(goSource("// awsclient.SafeError(err)")), awsSafeErrorCall))
		})
	})
}

// inspectAWSAdapter は、dir の直下の Go ファイルを読み、結果を adapter に入れる。
func inspectAWSAdapter(t *testing.T, dir string, adapter *awsAdapter) {
	t.Helper()

	files, err := pkgfs.OS{}.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	for _, file := range files {
		content, err := pkgfs.OS{}.ReadFile(file)
		require.NoError(t, err)
		tokens := scanGoTokens(content)
		if strings.HasSuffix(file, "_test.go") {
			adapter.contract = adapter.contract || usesQualified(tokens, awsContractCall)
		} else {
			adapter.safeError = adapter.safeError || usesQualified(tokens, awsSafeErrorCall)
		}
	}
}

func usesIdentifier(tokens []goToken, name string) bool {
	for _, tok := range tokens {
		if tok.text == name {
			return true
		}
	}
	return false
}

// usesQualified は、「パッケージ名.名前」の形の qualified が使われているかを返す。
func usesQualified(tokens []goToken, qualified string) bool {
	pkg, name, _ := strings.Cut(qualified, ".")
	for i, tok := range tokens {
		if tok.text == name && tokenText(tokens, i-1) == "." && tokenText(tokens, i-2) == pkg {
			return true
		}
	}
	return false
}
