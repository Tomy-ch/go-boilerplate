package window

import (
	"os"
	"path/filepath"
	"testing"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitCommonDir(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("絶対パスで問い合わせ、改行を除いて返す", func(t *testing.T) {
			t.Parallel()

			var asked []string

			dir, err := GitCommonDir(func(args ...string) (string, error) {
				asked = args

				return "/clone/.git\n", nil
			})

			require.NoError(t, err)
			assert.Equal(t, "/clone/.git", dir)
			assert.Equal(t, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, asked)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("絶対パスを返さないgitでは、置き場を決めない", func(t *testing.T) {
			t.Parallel()

			_, err := GitCommonDir(func(...string) (string, error) { return "--path-format=absolute\n.git\n", nil })

			require.ErrorIs(t, err, errGitCommonDir)
		})

		t.Run("gitが失敗すれば、その原因を返す", func(t *testing.T) {
			t.Parallel()

			cause := xerrors.New("exit status 128")

			_, err := GitCommonDir(func(...string) (string, error) { return "", cause })

			require.ErrorIs(t, err, cause)
		})
	})
}

func TestRecordsIn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("共通ディレクトリの下に、打刻と試行とロックと索引をまとめる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, Records{
				Base:     "/clone/.git",
				Dir:      "/clone/.git/gbp-closed-loop",
				Marks:    "/clone/.git/gbp-closed-loop/marks",
				Attempts: "/clone/.git/gbp-closed-loop/send-attempts",
				Lock:     "/clone/.git/gbp-closed-loop/send.flock",
				Index:    "/clone/.git/gbp-closed-loop/index.json",
			}, RecordsIn("/clone/.git"))
		})

		t.Run("打刻のスクリプトと同じ置き場を返す", func(t *testing.T) {
			t.Parallel()

			script, err := os.ReadFile("../../../../.agents/closed-loop/marks.sh")
			require.NoError(t, err)

			name := filepath.Base(filepath.Dir(RecordsIn("/clone/.git").Marks))

			assert.Contains(t, string(script), `LOOP_DIR="${GIT_COMMON}/`+name+`"`)
		})
	})
}
