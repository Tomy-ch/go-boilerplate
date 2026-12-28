package daogen

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	pkgexec "go-boilerplate/pkg/exec"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	roundTripDir     = "testdata/roundtrip"
	roundTripPackage = "go-boilerplate/internal/infrastructure/rdb/daogen/" + roundTripDir
	roundTripLimit   = 5 * time.Minute
)

func generateRoundTrip(t *testing.T, ddl string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+roundTripPackage+"\n\ngo 1.27\n"), 0o600))
	require.NoError(t, Write(newSchema(t, ddl), dir, []string{"type_samples", "nullable_time_samples"}))

	root, err := filepath.Abs(roundTripDir)
	require.NoError(t, err)
	files := map[string]string{}
	for name := range outputs(t, dir) {
		files[filepath.Join(root, name)] = filepath.Join(dir, name)
	}
	require.Len(t, files, 5)
	b, err := json.Marshal(map[string]any{"Replace": files})
	require.NoError(t, err)
	overlay := filepath.Join(dir, "overlay.json")
	require.NoError(t, pkgfs.OS{}.WriteFile(overlay, b, 0o600))
	return overlay
}

func TestGeneratedDAO(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成した DAO で書いた行を、PostgreSQL から読み直せる", func(t *testing.T) {
			t.Parallel()
			ddl, err := pkgfs.OS{}.ReadFile(filepath.Join(roundTripDir, "schema.sql"))
			require.NoError(t, err)
			overlay := generateRoundTrip(t, string(ddl))
			ctx, cancel := context.WithTimeout(context.Background(), roundTripLimit)
			defer cancel()

			// Output は、失敗したコマンドの標準出力を捨てる。中の go test が落ちても出力を読めるよう、その終了コードを出力の最後の行で受け取る。
			// -run と -skip は、GOFLAGS に在っても中の試験が減らないように、引数で決める。
			// vet は、overlay にしか無い model と query のディレクトリへ移れずに落ちるので切る。
			out, err := pkgexec.OS{}.Output(ctx, ".", nil, "sh", []string{
				"-c",
				`"$@" 2>&1; echo "exit=$?"`,
				"sh",
				"go",
				"test",
				"-race",
				"-count=1",
				"-v",
				"-timeout=4m",
				"-run=.",
				"-skip=",
				"-vet=off",
				"-tags=daogen_roundtrip",
				"-overlay=" + overlay,
				"./" + roundTripDir,
			})
			require.NoError(t, err)
			require.Regexp(t, `(?m)^ok\s[^\n]*\nexit=0\n\z`, string(out))
			for _, name := range []string{"TestTypes", "TestArrays", "TestDefaults", "TestDBTime", "TestGeneratedColumn", "TestTypeTag"} {
				assert.Contains(t, string(out), "--- PASS: "+name+" ")
			}
		})
	})
}
