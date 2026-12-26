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
	recipeMakefile = `DB_SLOT_ENV = SCHEMA_GEN_DB='$(NAME)'
tool_run = docker compose run --rm $(2) $(1)
include $(GEN_MK)
.PHONY: require-db-owner db-migrate-up
require-db-owner: ;
db-migrate-up: ; @echo 'migrate=$(DB)'
`

	// dockerCallEnd は、docker の呼び出しの記録の区切りです。引数は改行を含みます。
	dockerCallEnd = "\x1e"

	// dockerStub の出力は、db-ensure の存在確認（1）と、図の有無の検査（<svg）の両方を満たします。
	dockerStub = `#!/bin/sh
{ printf 'DB=%s' "$DB"; printf '[%s]' "$@"; printf '\036'; } >> "$DOCKER_LOG"
echo '1 <svg >'
`

	notGenerationDBMessage = "生成用のデータベースではないため、作り直しません"
	noGenerationDBMessage  = "所有する生成用データベースがありません"
)

type recipeResult struct {
	output      string
	dockerCalls []string
	err         error
}

func TestSchemaGenRecipes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主 checkout の生成用データベースだけを作り直す", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema", "schema-gen-db")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, recreateCalls("gen_schema"), got.dockerCalls)
			assert.Contains(t, got.output, "migrate=gen_schema\n")
		})

		t.Run("スロットの生成用データベースだけを作り直す", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema_wt12", "schema-gen-db")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, recreateCalls("gen_schema_wt12"), got.dockerCalls)
			assert.Contains(t, got.output, "migrate=gen_schema_wt12\n")
		})

		t.Run("所有する生成用データベースをダンプする", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema_wt12", "-o", "schema-gen-db", "dump-schema")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, []string{
				"DB=[compose][run][--rm][-e][DB_NAME=gen_schema_wt12][go_tool_runner][make][dump-schema-ci][work-dir=]",
			}, got.dockerCalls)
		})

		t.Run("所有する生成用データベースの図を描く", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema_wt12", "-o", "schema-gen-db", "gen-db-schema")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.dockerCalls, 3)
			assert.Contains(t, got.dockerCalls[2], "DB=gen_schema_wt12[run]")
			assert.Contains(t, got.dockerCalls[2], "[--env][DB]")
			assert.Contains(t, got.dockerCalls[2], `--database="$DB"`)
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

		t.Run("名前が空ならダンプしない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "", "-o", "schema-gen-db", "dump-schema"), noGenerationDBMessage)
		})

		t.Run("名前が空なら図を描かない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "", "-o", "schema-gen-db", "gen-db-schema"), noGenerationDBMessage)
		})
	})
}

func recreateCalls(name string) []string {
	const psql = "[compose][exec][-T][database][psql][-U][postgres]"

	return []string{
		"DB=" + psql + "[-v][ON_ERROR_STOP=1][-c][DROP DATABASE IF EXISTS " + name + "]" +
			"[-c][CREATE DATABASE " + name + " TEMPLATE template0]",
		"DB=" + name + psql + "[-tAc][SELECT 1 FROM pg_database WHERE datname = '" + name + "']",
		"DB=" + name + psql + "[-d][" + name + "][-c][CREATE EXTENSION IF NOT EXISTS pg_trgm;]",
	}
}

func requireStopped(t *testing.T, got recipeResult, message string) {
	t.Helper()

	var exitErr *exec.ExitError

	require.ErrorAs(t, got.err, &exitErr)
	assert.Contains(t, got.output, message)
	assert.Empty(t, got.dockerCalls)
}

func runSchemaGenRecipe(t *testing.T, name string, args ...string) recipeResult {
	t.Helper()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "docker.log")

	genMk, err := filepath.Abs(filepath.Join("..", "..", "..", ".makefiles", "database", "gen.mk"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Makefile"), []byte(recipeMakefile), filePerm))
	require.NoError(t, os.WriteFile(logPath, nil, filePerm))

	makePath, err := exec.LookPath("make")
	require.NoError(t, err)

	cmd := exec.CommandContext(t.Context(), makePath, append(args, "NAME="+name, "GEN_MK="+genMk)...) //nolint:gosec // 引数はテストの中の固定値だけ
	cmd.Dir = dir
	// 親の環境を継がない。親の make の MAKEFLAGS と、本物の docker へ届く PATH を持ち込まないため。
	cmd.Env = []string{"PATH=" + stubBin(t), "HOME=" + dir, "DOCKER_LOG=" + logPath}

	output, runErr := cmd.CombinedOutput()

	logged, err := os.ReadFile(logPath) //nolint:gosec // テストが作った一時ファイル
	require.NoError(t, err)

	calls := strings.Split(string(logged), dockerCallEnd)

	return recipeResult{output: string(output), dockerCalls: calls[:len(calls)-1], err: runErr}
}

// stubBin は、偽の docker と、レシピが使うコマンドだけを置いたディレクトリを返します。
func stubBin(t *testing.T) string {
	t.Helper()

	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "docker"), []byte(dockerStub), 0o700)) //nolint:gosec // 起動するスタブなので実行権限が要る

	for _, tool := range []string{"echo", "grep", "mkdir", "mv"} {
		path, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(bin, tool)))
	}

	return bin
}
