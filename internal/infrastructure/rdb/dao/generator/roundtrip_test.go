package generator

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	pkgexec "go-boilerplate/pkg/exec"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	roundTripDir     = "testdata/roundtrip"
	roundTripPackage = "go-boilerplate/internal/infrastructure/rdb/dao/generator/" + roundTripDir
	roundTripLimit   = 5 * time.Minute

	callSource = `package call

import (
	"context"

	"` + roundTripPackage + `/query"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"gorm.io/gorm"
)

var call = func(ctx context.Context, db *gorm.DB, id uuid.UUID, amount decimal.Decimal) {
	q := query.Use(db).TypeSample
	_, _ = q.WithContext(ctx).%s
}
`
	callDroppable = `Where(q.DefaultText.Eq("x")).Take()`
)

var compileError = regexp.MustCompile(`(?m)^\S+\.go:\d+:\d+: (.*)$`)

func roundTripDDL(t *testing.T) string {
	t.Helper()
	ddl, err := pkgfs.OS{}.ReadFile(filepath.Join(roundTripDir, "schema.sql"))
	require.NoError(t, err)
	return string(ddl)
}

func generateRoundTrip(t *testing.T, ddl string, calls map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+roundTripPackage+"\n\ngo 1.27\n"), 0o600))
	require.NoError(t, Write(newSchema(t, ddl), dir, []string{"type_samples", "nullable_time_samples", "accounts", "transfers"}))
	for name, call := range calls {
		require.NoError(t, pkgfs.OS{}.MkdirAll(filepath.Join(dir, name), 0o700))
		require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, name, "call.go"), fmt.Appendf(nil, callSource, call), 0o600))
	}

	root, err := filepath.Abs(roundTripDir)
	require.NoError(t, err)
	files := map[string]string{}
	for name := range outputs(t, dir) {
		files[filepath.Join(root, name)] = filepath.Join(dir, name)
	}
	require.Len(t, files, 9+len(calls))
	b, err := json.Marshal(map[string]any{"Replace": files})
	require.NoError(t, err)
	overlay := filepath.Join(dir, "overlay.json")
	require.NoError(t, pkgfs.OS{}.WriteFile(overlay, b, 0o600))
	return overlay
}

// Output は、失敗したコマンドの標準出力を捨てる。go が失敗しても診断を読めるよう、シェルを介す。
func runGo(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), roundTripLimit)
	defer cancel()
	out, err := pkgexec.OS{}.Output(ctx, ".", nil, "sh", append([]string{"-c", `"$@" 2>&1; echo "exit=$?"`, "sh", "go"}, args...))
	require.NoError(t, err)
	return string(out)
}

func buildCall(t *testing.T, overlay, name string) string {
	t.Helper()
	return runGo(t, "build", "-race", "-overlay="+overlay, "./"+roundTripDir+"/"+name)
}

func requireCompileError(t *testing.T, out, want string) {
	t.Helper()
	got := compileError.FindAllStringSubmatch(out, -1)
	require.Len(t, got, 1, out)
	assert.Contains(t, got[0][0], "/call.go:")
	assert.Contains(t, got[0][1], want)
	assert.True(t, strings.HasSuffix(out, "\nexit=1\n"), out)
}

func TestGeneratedDAO(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成した DAO で書いた行を、PostgreSQL から読み直せる", func(t *testing.T) {
			t.Parallel()
			overlay := generateRoundTrip(t, roundTripDDL(t), nil)

			// -run と -skip は、GOFLAGS に在っても中の試験が減らないように、引数で決める。
			// vet は、overlay にしか無い model と query のディレクトリへ移れずに落ちるので切る。
			out := runGo(t,
				"test",
				"-race",
				"-count=1",
				"-v",
				"-timeout=4m",
				"-run=.",
				"-skip=",
				"-vet=off",
				"-tags=dao_generator_roundtrip",
				"-overlay="+overlay,
				"./"+roundTripDir,
			)
			require.Regexp(t, `(?m)^ok\s[^\n]*\nexit=0\n\z`, out)
			for _, name := range []string{
				"TestTypes", "TestArrays", "TestDefaults", "TestDBTime", "TestGeneratedColumn", "TestTypeTag",
				"TestBelongsToDirection", "TestReservedAssociationNames", "TestAssociationColumnAliasCollision", "TestAssociationQueryTypeNames",
			} {
				assert.Contains(t, out, "--- PASS: "+name+" ")
			}
		})
	})
}

func TestGeneratedDAOCalls(t *testing.T) {
	t.Parallel()

	overlay := generateRoundTrip(t, roundTripDDL(t), map[string]string{
		"valid":       `Where(q.DefaultInteger.Eq(1), q.ID.Eq(id), q.Amount.Eq(amount)).UpdateSimple(q.DefaultText.Value("x"))`,
		"eq":          `Where(q.DefaultInteger.Eq("x")).Take()`,
		"value":       `UpdateSimple(q.DefaultText.Value(1))`,
		"uuiddecimal": `Where(q.ID.Eq(amount)).Take()`,
		"droppable":   callDroppable,
	})

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の型と同じ型の値を渡す呼び出しは、ビルドできる", func(t *testing.T) {
			t.Parallel()
			assert.Regexp(t, `(?m)^exit=0\n\z`, buildCall(t, overlay, "valid"))
		})

		t.Run("表に在る列を使う呼び出しは、ビルドできる", func(t *testing.T) {
			t.Parallel()
			assert.Regexp(t, `(?m)^exit=0\n\z`, buildCall(t, overlay, "droppable"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Eq に別の型の値を渡すと、その値でビルドが止まる", func(t *testing.T) {
			t.Parallel()
			requireCompileError(t, buildCall(t, overlay, "eq"), "as int32 value in argument to q.DefaultInteger.Eq")
		})

		t.Run("Value に別の型の値を渡すと、その値でビルドが止まる", func(t *testing.T) {
			t.Parallel()
			requireCompileError(t, buildCall(t, overlay, "value"), "as string value in argument to q.DefaultText.Value")
		})

		t.Run("UUID の列に decimal を渡すと、その値でビルドが止まる", func(t *testing.T) {
			t.Parallel()
			requireCompileError(t, buildCall(t, overlay, "uuiddecimal"), `"go-boilerplate/pkg/uuid".UUID value in argument to q.ID.Eq`)
		})

		t.Run("列を落として生成し直すと、その列を使う呼び出しでビルドが止まる", func(t *testing.T) {
			t.Parallel()
			ddl := strings.Replace(roundTripDDL(t), "    default_text text DEFAULT 'default',\n", "", 1)
			require.NotEqual(t, roundTripDDL(t), ddl)
			dropped := generateRoundTrip(t, ddl, map[string]string{"droppable": callDroppable})
			requireCompileError(t, buildCall(t, dropped, "droppable"), "q.DefaultText undefined")
		})
	})
}
