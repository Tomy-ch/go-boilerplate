package architest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// schemaGenRecipeFile は、スキーマ生成用のデータベースを削除して作り直すレシピの定義元です。
	schemaGenRecipeFile = ".makefiles/database/gen.mk"

	// schemaGenMakefile は、schema-gen-db だけを動かす Makefile です。db-slot env の代わりに NAME を渡します。
	schemaGenMakefile = `DB_SLOT_ENV = SCHEMA_GEN_DB='$(NAME)'
include gen.mk
.PHONY: require-db-owner db-migrate-up
require-db-owner db-migrate-up: ;
`

	// dockerStub は、受け取った引数を DOCKER_LOG へ書き足すだけの docker です。
	dockerStub = "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$DOCKER_LOG\"\necho 1\n"
)

// TestSchemaGenDBRecipeDropsOnlyGenerationDatabase は、schema-gen-db のレシピが、生成用でない名前や
// 空の名前を受け取ったときに、docker を 1 度も呼ばずに止まることを検証する。
func TestSchemaGenDBRecipeDropsOnlyGenerationDatabase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スロットを持たない主 checkout の生成用データベースを作り直す", func(t *testing.T) {
			t.Parallel()

			calls, err := runSchemaGenDB(t, "gen_schema")
			require.NoError(t, err)
			assert.Contains(t, calls, "DROP DATABASE IF EXISTS gen_schema -c")
		})

		t.Run("スロットの生成用データベースを作り直す", func(t *testing.T) {
			t.Parallel()

			calls, err := runSchemaGenDB(t, "gen_schema_wt12")
			require.NoError(t, err)
			assert.Contains(t, calls, "DROP DATABASE IF EXISTS gen_schema_wt12 -c")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("所有する生成用データベースが無く名前が空なら削除の前に止まる", func(t *testing.T) {
			t.Parallel()

			calls, err := runSchemaGenDB(t, "")
			require.Error(t, err)
			assert.Empty(t, calls)
		})

		t.Run("作業用データベースの名前なら削除の前に止まる", func(t *testing.T) {
			t.Parallel()

			calls, err := runSchemaGenDB(t, "local")
			require.Error(t, err)
			assert.Empty(t, calls)
		})

		t.Run("スロットの作業用データベースの名前なら削除の前に止まる", func(t *testing.T) {
			t.Parallel()

			calls, err := runSchemaGenDB(t, "wt2_local")
			require.Error(t, err)
			assert.Empty(t, calls)
		})
	})
}

// runSchemaGenDB は、name を生成用データベース名として schema-gen-db を走らせ、docker が受け取った引数を返します。
func runSchemaGenDB(t *testing.T, name string) (string, error) {
	t.Helper()

	dir := t.TempDir()
	log := filepath.Join(dir, "docker.log")
	recipe := readRepoFile(t, moduleRoot(t), schemaGenRecipeFile)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen.mk"), []byte(recipe), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Makefile"), []byte(schemaGenMakefile), 0o600))
	require.NoError(t, os.WriteFile(log, nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(dockerStub), 0o700)) //nolint:gosec // 実行するスタブなので実行権限が要る

	cmd := exec.CommandContext(t.Context(), "make", "schema-gen-db", "NAME="+name) //nolint:gosec // 引数はテストの中の固定値だけ
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + dir, "DOCKER_LOG=" + log}
	out, runErr := cmd.CombinedOutput()
	t.Logf("make の出力:\n%s", out)

	return readRepoFile(t, dir, "docker.log"), runErr
}
