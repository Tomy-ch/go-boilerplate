package architest

import (
	"bytes"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"text/scanner"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type goToken struct {
	text string
	line int
	col  int
}

type funcDecl struct {
	name      string
	isMethod  bool
	hasParams bool
}

// TestConfigHasNoSetter は、config に Set で始まるメソッドと、引数を取る Set で始まる関数が無いことを機械検証する。
// 非公開の型のメソッドも、別名や埋め込みを通して公開の型から呼べるため、レシーバーの型を問わない。
func TestConfigHasNoSetter(t *testing.T) {
	t.Parallel()

	methods := 0
	var violations []string
	err := walkProductionGoFiles(filepath.Join(moduleRoot(t), "internal", "config"), func(path string, content []byte) {
		found, setters := collectConfigSetters(content, path)
		methods += found
		violations = append(violations, setters...)
	})
	require.NoError(t, err)

	require.NotZero(t, methods, "config のメソッドが 0 件（走査か字句の読み取りを疑う）")

	sort.Strings(violations)
	assert.Empty(t, violations,
		"config に Setter がある。テストごとの値は MockConfigForTest の編集の関数で与えること。")
}

// TestMockConfigIsConfinedToTestSupport は、_test.go 以外で MockConfigForTest を参照するファイルが、
// testing を import するものに限られることを機械検証する。
func TestMockConfigIsConfinedToTestSupport(t *testing.T) {
	t.Parallel()

	users := 0
	var violations []string
	for _, root := range moduleSubdirs(t, "cmd", "internal", "pkg", "scripts") {
		files := 0
		err := walkProductionGoFiles(root, func(path string, content []byte) {
			files++
			found, outside := collectMockConfigOutsideTestSupport(content, path)
			users += found
			violations = append(violations, outside...)
		})
		require.NoError(t, err)
		require.NotZero(t, files, "%s の Go ファイルが 0 件（走査を疑う）", root)
	}

	require.NotZero(t, users, "MockConfigForTest の参照が 0 件（走査か字句の読み取りを疑う）")

	sort.Strings(violations)
	assert.Empty(t, violations,
		"production code が MockConfigForTest を使っている。検証を通した設定は config.New から受け取ること。")
}

// TestConfigIsLoadedOnlyByEntrypoints は、internal の production code が設定の読み込みを参照しないことを機械検証する。
func TestConfigIsLoadedOnlyByEntrypoints(t *testing.T) {
	t.Parallel()

	entrypoints := 0
	err := walkProductionGoFiles(filepath.Join(moduleRoot(t), "cmd"), func(path string, content []byte) {
		entrypoints += len(collectConfigLoads(content, path))
	})
	require.NoError(t, err)
	require.NotZero(t, entrypoints, "cmd に設定の読み込みが 0 件（走査か字句の読み取りを疑う）")

	configDir := filepath.Join(moduleRoot(t), "internal", "config") + string(filepath.Separator)
	files := 0
	var violations []string
	err = walkProductionGoFiles(filepath.Join(moduleRoot(t), "internal"), func(path string, content []byte) {
		if strings.HasPrefix(path, configDir) {
			return
		}
		files++
		violations = append(violations, collectConfigLoads(content, path)...)
	})
	require.NoError(t, err)
	require.NotZero(t, files, "internal の Go ファイルが 0 件（走査を疑う）")

	sort.Strings(violations)
	assert.Empty(t, violations,
		"internal が設定を読み込んでいる。cmd が 1 回だけ読み込み、引数で渡すこと。")
}

func Test_collectConfigSetters(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Set で始まるメソッドを、レシーバーの書き方によらず行番号つきで挙げる", func(t *testing.T) {
			t.Parallel()

			methods, got := collectConfigSetters(goSource(
				"func (s *ServerConfig) SetPort(port int) { s.port = port }",
				"func (*ServerConfig) Set(port int) {}",
				"func (s *serverAlias) Setport(port int) {}",
				"func (s *ServerConfig[T]) SetHost(host T) {}",
				"func (",
				"\ts /* 対象 */ *ServerConfig,",
				") SetMode(mode string) {}",
				"func (s *ServerConfig) Port() int { return s.port }",
			), "config.go")

			assert.Equal(t, 6, methods)
			assert.Equal(t, []string{
				"config.go:1: 設定の Setter: func (s *ServerConfig) SetPort(port int) { s.port = port }",
				"config.go:2: 設定の Setter: func (*ServerConfig) Set(port int) {}",
				"config.go:3: 設定の Setter: func (s *serverAlias) Setport(port int) {}",
				"config.go:4: 設定の Setter: func (s *ServerConfig[T]) SetHost(host T) {}",
				"config.go:5: 設定の Setter: func (",
			}, got)
		})

		t.Run("引数を取る Set で始まる関数を挙げる", func(t *testing.T) {
			t.Parallel()

			methods, got := collectConfigSetters(goSource(
				"func SetServerPort(s *ServerConfig, port int) {}",
				"func SetValue[T any](s *T) {}",
			), "config.go")

			assert.Zero(t, methods)
			assert.Equal(t, []string{
				"config.go:1: 設定の Setter: func SetServerPort(s *ServerConfig, port int) {}",
				"config.go:2: 設定の Setter: func SetValue[T any](s *T) {}",
			}, got)
		})

		t.Run("引数の無い関数、別の名前、コメントと文字列の中は挙げない", func(t *testing.T) {
			t.Parallel()

			methods, got := collectConfigSetters(goSource(
				"func SetUpConfig() (*Config, error) {",
				"}",
				"func (s *ServerConfig) TargetSet() bool { return true }",
				"// func (s *ServerConfig) SetPort(port int) {}",
				"const sample = `",
				"func (s *ServerConfig) SetPort(port int) {}",
				"`",
			), "config.go")

			assert.Equal(t, 1, methods)
			assert.Empty(t, got)
		})

		t.Run("バッククォートのルーンの後にある Setter も挙げる", func(t *testing.T) {
			t.Parallel()

			_, got := collectConfigSetters(goSource(
				"const quote = '`'",
				"func (s *ServerConfig) SetPort(port int) {}",
			), "config.go")

			assert.Equal(t, []string{
				"config.go:2: 設定の Setter: func (s *ServerConfig) SetPort(port int) {}",
			}, got)
		})
	})
}

func Test_collectMockConfigOutsideTestSupport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("testing を import しないファイルは、関数の値としての参照も挙げる", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport(goSource(
				`import "go-boilerplate/internal/config"`,
				"var build = config.MockConfigForTest",
			), "module.go")

			assert.Equal(t, 1, users)
			assert.Equal(t, []string{
				"module.go:2: テストの支援ではないファイルの MockConfigForTest: var build = config.MockConfigForTest",
			}, got)
		})

		t.Run("testing に似た名前の import と、import ではない文字列は、支援とみなさない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport(goSource(
				"import (",
				"\t\"net/http/httptest\"",
				"\t\"testing/fstest\"",
				")",
				"var names = []string{",
				"\t\"testing\",",
				"}",
				"var build = config.MockConfigForTest",
			), "module.go")

			assert.Equal(t, 1, users)
			assert.Len(t, got, 1)
		})

		t.Run("単独の import で testing を読むファイルは挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport(goSource(
				`import "testing"`,
				"var build = config.MockConfigForTest",
			), "test_kit.go")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("別名の import で testing を読むファイルは挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport(goSource(
				`import stdtesting "testing"`,
				"var build = config.MockConfigForTest",
			), "test_kit.go")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("raw string の import で testing を読むファイルは挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport(goSource(
				"import `testing`",
				"var build = config.MockConfigForTest",
			), "test_kit.go")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("まとめた import で testing を読むファイルは、行末のコメントがあっても挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport(goSource(
				"import (",
				"\t\"context\"",
				"\t\"testing\" // 支援",
				")",
				"var build = config.MockConfigForTest",
			), "test_kit.go")

			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("宣言、コメント、文字列の中の名前は参照に数えない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport(goSource(
				"// MockConfigForTest を使わない。",
				"func MockConfigForTest() {}",
				`const name = "MockConfigForTest"`,
			), "module.go")

			assert.Zero(t, users)
			assert.Empty(t, got)
		})
	})
}

func Test_collectConfigLoads(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("呼び出しと関数の値としての参照を、行番号つきで挙げる", func(t *testing.T) {
			t.Parallel()

			got := collectConfigLoads(goSource(
				"import (",
				"\t\"context\"",
				"\t\"go-boilerplate/internal/config\"",
				")",
				"var provide = config.SetUpConfig",
				"func load() { _ = config.Load() }",
				"func build() { _, _ = config.New() }",
			), "module.go")

			assert.Equal(t, []string{
				"module.go:5: 設定の読み込み: var provide = config.SetUpConfig",
				"module.go:6: 設定の読み込み: func load() { _ = config.Load() }",
				"module.go:7: 設定の読み込み: func build() { _, _ = config.New() }",
			}, got)
		})

		t.Run("別名とドットの import は、読み込みに使わなくても、それ自体を挙げる", func(t *testing.T) {
			t.Parallel()

			got := collectConfigLoads(goSource(
				`import appconfig "go-boilerplate/internal/config"`,
				"import (",
				"\t. `go-boilerplate/internal/config`",
				")",
				"var cfg *appconfig.Config",
			), "module.go")

			assert.Equal(t, []string{
				`module.go:1: 別名の import: import appconfig "go-boilerplate/internal/config"`,
				"module.go:3: 別名の import: . `go-boilerplate/internal/config`",
			}, got)
		})

		t.Run("元の名前の後に別名を重ねても、両方を挙げる", func(t *testing.T) {
			t.Parallel()

			got := collectConfigLoads(goSource(
				"import (",
				"\t\"go-boilerplate/internal/config\"",
				"\tother \"go-boilerplate/internal/\\x63onfig\"",
				")",
				"var provide = config.New",
				"var reload = other.Load",
			), "module.go")

			assert.Equal(t, []string{
				`module.go:3: 別名の import: other "go-boilerplate/internal/\x63onfig"`,
				"module.go:5: 設定の読み込み: var provide = config.New",
			}, got)
		})

		t.Run("import の区切りを、行の分け方によらず見分ける", func(t *testing.T) {
			t.Parallel()

			got := collectConfigLoads(goSource(
				`import ("fmt"; "go-boilerplate/internal/config")`,
				"import . /*",
				`*/ "go-boilerplate/internal/config"`,
				"var provide = config.New",
			), "module.go")

			assert.Equal(t, []string{
				`module.go:3: 別名の import: */ "go-boilerplate/internal/config"`,
				"module.go:4: 設定の読み込み: var provide = config.New",
			}, got)
		})

		t.Run("SubConfig の取り出し、別の package、コメントと文字列の中は挙げない", func(t *testing.T) {
			t.Parallel()

			got := collectConfigLoads(goSource(
				"import (",
				"\t\"go-boilerplate/internal/config\"",
				"\tawsconfig \"example.com/aws/config\"",
				")",
				"var provide = config.NewServerConfig",
				"var aws = awsconfig.New",
				"var field = holder.config.New",
				"// config.New を呼ばない。",
				`const name = "config.New"`,
			), "module.go")

			assert.Empty(t, got)
		})

		t.Run("config を import しないファイルの同じ名前は挙げない", func(t *testing.T) {
			t.Parallel()

			got := collectConfigLoads(goSource(
				`import "example.com/other/config"`,
				"var provide = config.New",
				"var paths = []string{",
				"\t\"go-boilerplate/internal/config\",",
				"}",
			), "module.go")

			assert.Empty(t, got)
		})
	})
}

func goSource(lines ...string) []byte {
	return []byte(strings.Join(lines, "\n"))
}

func collectConfigSetters(content []byte, file string) (int, []string) {
	lines := strings.Split(string(content), "\n")
	tokens := scanGoTokens(content)
	methods := 0
	var setters []string
	for i, tok := range tokens {
		if !isTopLevel(tok, "func") {
			continue
		}
		decl := parseFuncDecl(tokens[i+1:])
		if decl.isMethod {
			methods++
		}
		if strings.HasPrefix(decl.name, "Set") && (decl.isMethod || decl.hasParams) {
			setters = append(setters, describe(file, tok.line-1, lines[tok.line-1], "設定の Setter"))
		}
	}
	return methods, setters
}

func collectMockConfigOutsideTestSupport(content []byte, file string) (int, []string) {
	lines := strings.Split(string(content), "\n")
	tokens := scanGoTokens(content)
	var refs []string
	for i, tok := range tokens {
		if tok.text == "MockConfigForTest" && tokenText(tokens, i-1) != "func" {
			refs = append(refs, describe(file, tok.line-1, lines[tok.line-1], "テストの支援ではないファイルの MockConfigForTest"))
		}
	}
	if importsTesting(tokens) {
		return len(refs), nil
	}
	return len(refs), refs
}

func collectConfigLoads(content []byte, file string) []string {
	lines := strings.Split(string(content), "\n")
	tokens := scanGoTokens(content)
	imported, renamed := configImports(tokens)
	var found []string
	for _, line := range renamed {
		found = append(found, describe(file, line-1, lines[line-1], "別名の import"))
	}
	if !imported {
		return found
	}
	for i, tok := range tokens {
		if tok.text != "config" || tokenText(tokens, i-1) == "." || tokenText(tokens, i+1) != "." {
			continue
		}
		switch tokenText(tokens, i+2) {
		case "Load", "New", "SetUpConfig":
			found = append(found, describe(file, tok.line-1, lines[tok.line-1], "設定の読み込み"))
		}
	}
	return found
}

// configImports は、設定の package を元の名前で import しているかと、別の名前を付けた import の行番号を返す。
func configImports(tokens []goToken) (bool, []int) {
	imported := false
	var renamed []int
	for i, tok := range tokens {
		if !isTopLevel(tok, "import") {
			continue
		}
		specs := importSpecs(tokens[i+1:])
		for j, spec := range specs {
			if path, err := strconv.Unquote(spec.text); err != nil || path != "go-boilerplate/internal/config" {
				continue
			}
			if j > 0 && specs[j-1].text != ";" && !isStringLiteral(specs[j-1]) {
				renamed = append(renamed, spec.line)
				continue
			}
			imported = true
		}
	}
	return imported, renamed
}

func importSpecs(rest []goToken) []goToken {
	grouped := tokenText(rest, 0) == "("
	if grouped {
		rest = rest[1:]
	}
	for i, tok := range rest {
		if grouped && tok.text == ")" {
			return rest[:i]
		}
		if !grouped && isStringLiteral(tok) {
			return rest[:i+1]
		}
	}
	return rest
}

func isStringLiteral(tok goToken) bool {
	return strings.HasPrefix(tok.text, "\"") || strings.HasPrefix(tok.text, "`")
}

func scanGoTokens(content []byte) []goToken {
	var s scanner.Scanner
	s.Init(bytes.NewReader(content))
	s.Mode = scanner.GoTokens
	s.Error = func(*scanner.Scanner, string) {}

	var tokens []goToken
	for r := s.Scan(); r != scanner.EOF; r = s.Scan() {
		tokens = append(tokens, goToken{text: s.TokenText(), line: s.Line, col: s.Column})
	}
	return tokens
}

// isTopLevel は、tok がパッケージ直下の宣言を始める keyword かを返す。gofmt はそれを必ず行頭に置く。
func isTopLevel(tok goToken, keyword string) bool {
	return tok.col == 1 && tok.text == keyword
}

func parseFuncDecl(rest []goToken) funcDecl {
	var decl funcDecl
	if tokenText(rest, 0) == "(" {
		decl.isMethod = true
		rest = skipGroup(rest, "(", ")")
	}
	decl.name = tokenText(rest, 0)
	if tokenText(rest, 1) == "[" {
		rest = skipGroup(rest[1:], "[", "]")
	} else if len(rest) > 0 {
		rest = rest[1:]
	}
	decl.hasParams = tokenText(rest, 0) == "(" && tokenText(rest, 1) != ")"
	return decl
}

func skipGroup(tokens []goToken, open, closing string) []goToken {
	depth := 0
	for i, tok := range tokens {
		switch tok.text {
		case open:
			depth++
		case closing:
			depth--
		}
		if depth == 0 {
			return tokens[i+1:]
		}
	}
	return nil
}

func importsTesting(tokens []goToken) bool {
	for i, tok := range tokens {
		if !isTopLevel(tok, "import") {
			continue
		}
		if tokenText(tokens, i+1) != "(" {
			if isTestingPath(tokenText(tokens, i+1)) || isTestingPath(tokenText(tokens, i+2)) {
				return true
			}
			continue
		}
		for j := i + 2; j < len(tokens) && tokens[j].text != ")"; j++ {
			if isTestingPath(tokens[j].text) {
				return true
			}
		}
	}
	return false
}

func isTestingPath(literal string) bool {
	return literal == `"testing"` || literal == "`testing`"
}

func tokenText(tokens []goToken, i int) string {
	if i < 0 || i >= len(tokens) {
		return ""
	}
	return tokens[i].text
}
