package dbslot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// recipeMakefile は、db-slot env の代わりに NAME を渡して gen.mk のレシピを動かします。
	recipeMakefile = `DB_SLOT_ENV = SCHEMA_GEN_DB='$(NAME)'
include gen.mk
.PHONY: require-db-owner db-migrate-up
require-db-owner db-migrate-up: ;
`

	// dockerStub は、引数を 1 行に 1 つずつ記録します。1 を返すのは、データベースが在ると db-ensure に答えるためです。
	dockerStub = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$DOCKER_LOG\"\necho 1\n"

	notGenerationDBMessage = "生成用のデータベースではないため、作り直しません"
	noGenerationDBMessage  = "所有する生成用データベースがありません"
)

// recipeResult は、レシピの出力と、docker が受け取った引数です。
type recipeResult struct {
	output     string
	dockerArgs []string
	err        error
}

// TestSchemaGenRecipes は、.makefiles/database/gen.mk が SCHEMA_GEN_DB の指す生成用データベースだけを扱い、
// 所有していなければ docker を呼ばずに止まることを検証する。
func TestSchemaGenRecipes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主 checkout の生成用データベースだけを作り直す", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema", "schema-gen-db")
			require.NoError(t, got.err)
			assert.Equal(t, []string{
				"DROP DATABASE IF EXISTS gen_schema",
				"CREATE DATABASE gen_schema TEMPLATE template0",
			}, got.databaseStatements())
		})

		t.Run("スロットの生成用データベースだけを作り直す", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema_wt12", "schema-gen-db")
			require.NoError(t, got.err)
			assert.Equal(t, []string{
				"DROP DATABASE IF EXISTS gen_schema_wt12",
				"CREATE DATABASE gen_schema_wt12 TEMPLATE template0",
			}, got.databaseStatements())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前が空なら作り直さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "", "schema-gen-db"), notGenerationDBMessage)
		})

		t.Run("作業用データベースは作り直さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "local", "schema-gen-db"), notGenerationDBMessage)
		})

		t.Run("スロットの作業用データベースは作り直さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "wt2_local", "schema-gen-db"), notGenerationDBMessage)
		})

		t.Run("生成用の名前の後ろに続きがあれば作り直さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema_wt12_local", "schema-gen-db"), notGenerationDBMessage)
		})

		t.Run("スロット番号の無い生成用の名前は作り直さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema_wt", "schema-gen-db"), notGenerationDBMessage)
		})

		t.Run("作り直した後に所有を失ったらダンプしない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "", "-o", "schema-gen-db", "dump-schema"), noGenerationDBMessage)
		})

		t.Run("作り直した後に所有を失ったら図を描かない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "", "-o", "schema-gen-db", "gen-db-schema"), noGenerationDBMessage)
		})
	})
}

// databaseStatements は、docker へ渡した引数のうち、データベースを作るか消す SQL を返します。
func (r recipeResult) databaseStatements() []string {
	var statements []string

	for _, arg := range r.dockerArgs {
		if strings.Contains(arg, "DROP DATABASE") || strings.Contains(arg, "CREATE DATABASE") {
			statements = append(statements, arg)
		}
	}

	return statements
}

func requireStopped(t *testing.T, got recipeResult, message string) {
	t.Helper()

	var exitErr *exec.ExitError

	require.ErrorAs(t, got.err, &exitErr)
	assert.Contains(t, got.output, message)
	assert.Empty(t, got.dockerArgs)
}

func runSchemaGenRecipe(t *testing.T, name string, args ...string) recipeResult {
	t.Helper()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "docker.log")

	recipe, err := os.ReadFile(filepath.Join("..", "..", "..", ".makefiles", "database", "gen.mk"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen.mk"), recipe, filePerm))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Makefile"), []byte(recipeMakefile), filePerm))
	require.NoError(t, os.WriteFile(logPath, nil, filePerm))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(dockerStub), 0o700)) //nolint:gosec // 起動するスタブなので実行権限が要る

	cmd := exec.CommandContext(t.Context(), "make", append(args, "NAME="+name)...) //nolint:gosec // 引数はテストの中の固定値だけ
	cmd.Dir = dir
	// 親の make の MAKEFLAGS などを持ち込まない。
	cmd.Env = []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + dir, "DOCKER_LOG=" + logPath}

	output, runErr := cmd.CombinedOutput()

	logged, err := os.ReadFile(logPath) //nolint:gosec // テストが作った一時ファイル
	require.NoError(t, err)

	return recipeResult{output: string(output), dockerArgs: strings.FieldsFunc(string(logged), func(r rune) bool { return r == '\n' }), err: runErr}
}
