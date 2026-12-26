package architest

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	exportedMethodRe = regexp.MustCompile(`^func \((?:\w+ )?\*?[A-Z]\w*\) ([A-Z]\w*)\(`)
	setterNameRe     = regexp.MustCompile(`^Set(?:[^a-z]|$)`)
	mockConfigRe     = regexp.MustCompile(`\bMockConfigForTest\b`)
	testingImportRe  = regexp.MustCompile(`^(?:import |\t)"testing"$`)
)

// TestConfigHasNoSetter は、config の公開型が Set で始まるメソッドを持たないことを機械検証する。
// テスト用に作った Setter も外の package から呼べてしまい、確定した設定を書き換える道になる。
func TestConfigHasNoSetter(t *testing.T) {
	t.Parallel()

	methods := 0
	var violations []string
	err := walkProductionGoFiles(filepath.Join(moduleRoot(t), "internal", "config"), func(path string, content []byte) {
		found, setters := collectConfigSetters(strings.Split(string(content), "\n"), path)
		methods += found
		violations = append(violations, setters...)
	})
	require.NoError(t, err)

	require.NotZero(t, methods, "config の公開型のメソッドが 0 件（走査か正規表現を疑う）")

	sort.Strings(violations)
	require.Empty(t, violations,
		"config の公開型に Setter がある。テストごとの値は MockConfigForTest の編集の関数で与えること。")
}

// TestMockConfigIsConfinedToTestSupport は、_test.go 以外で MockConfigForTest を使うファイルが、
// testing を import するテストの支援に限られることを機械検証する。
func TestMockConfigIsConfinedToTestSupport(t *testing.T) {
	t.Parallel()

	users := 0
	var violations []string
	for _, root := range moduleSubdirs(t, "internal", "cmd", "pkg") {
		err := walkProductionGoFiles(root, func(path string, content []byte) {
			found, outside := collectMockConfigOutsideTestSupport(strings.Split(string(content), "\n"), path)
			users += found
			violations = append(violations, outside...)
		})
		require.NoError(t, err)
	}

	require.NotZero(t, users, "MockConfigForTest が 1 件も見つからない（走査か正規表現を疑う）")

	sort.Strings(violations)
	require.Empty(t, violations,
		"production code が MockConfigForTest を使っている。検証を通した設定は config.New から受け取ること。")
}

func Test_collectConfigSetters(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開型の Setter を、レシーバーの書き方によらず行番号つきで挙げる", func(t *testing.T) {
			t.Parallel()

			methods, got := collectConfigSetters([]string{
				"func (s *ServerConfig) SetPort(port int) { s.port = port }",
				"func (s ServerConfig) SetHost(tb testing.TB, host string) {",
				"func (*ServerConfig) Set(",
				"func (s *ServerConfig) Port() int { return s.port }",
			}, "config.go")

			assert.Equal(t, 4, methods)
			assert.Equal(t, []string{
				"config.go:1: 公開型の Setter: func (s *ServerConfig) SetPort(port int) { s.port = port }",
				"config.go:2: 公開型の Setter: func (s ServerConfig) SetHost(tb testing.TB, host string) {",
				"config.go:3: 公開型の Setter: func (*ServerConfig) Set(",
			}, got)
		})

		t.Run("Set で始まる別の語、関数、非公開の型、コメントは挙げない", func(t *testing.T) {
			t.Parallel()

			methods, got := collectConfigSetters([]string{
				"func (s *ServerConfig) Settings() string { return s.settings }",
				"func SetUpConfig() (*Config, error) {",
				"func (s *stoppedTB) SetPort(port int) {",
				"// func (s *ServerConfig) SetPort(port int) {",
			}, "config.go")

			assert.Equal(t, 1, methods)
			assert.Empty(t, got)
		})
	})
}

func Test_collectMockConfigOutsideTestSupport(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("testing を import しないファイルは、関数の値としての参照も挙げる", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport([]string{
				`import "go-boilerplate/internal/config"`,
				"var build = config.MockConfigForTest",
			}, "module.go")

			assert.Equal(t, 1, users)
			assert.Equal(t, []string{
				"module.go:2: テストの支援ではないファイルの MockConfigForTest: var build = config.MockConfigForTest",
			}, got)
		})

		t.Run("testing を import するファイルは、import の書き方によらず挙げない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport([]string{
				"import (", "\t\"testing\"", ")", "cfg := config.MockConfigForTest(tb)",
			}, "test_kit.go")
			assert.Equal(t, 1, users)
			assert.Empty(t, got)

			users, got = collectMockConfigOutsideTestSupport([]string{
				`import "testing"`, "cfg := config.MockConfigForTest(tb)",
			}, "test_kit.go")
			assert.Equal(t, 1, users)
			assert.Empty(t, got)
		})

		t.Run("コメントの中の言及は数えない", func(t *testing.T) {
			t.Parallel()

			users, got := collectMockConfigOutsideTestSupport([]string{
				"// MockConfigForTest を使わない。",
				"x := 1 // config.MockConfigForTest(tb)",
			}, "module.go")

			assert.Zero(t, users)
			assert.Empty(t, got)
		})
	})
}

func collectConfigSetters(lines []string, file string) (int, []string) {
	methods := 0
	var setters []string
	for i, line := range stripCommentsAndRawStrings(lines) {
		m := exportedMethodRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		methods++
		if setterNameRe.MatchString(m[1]) {
			setters = append(setters, describe(file, i, lines[i], "公開型の Setter"))
		}
	}
	return methods, setters
}

func collectMockConfigOutsideTestSupport(lines []string, file string) (int, []string) {
	users, supportsTest := 0, false
	var refs []string
	for i, line := range stripCommentsAndRawStrings(lines) {
		if testingImportRe.MatchString(line) {
			supportsTest = true
		}
		if mockConfigRe.MatchString(line) {
			users++
			refs = append(refs, describe(file, i, lines[i], "テストの支援ではないファイルの MockConfigForTest"))
		}
	}
	if supportsTest {
		return users, nil
	}
	return users, refs
}
