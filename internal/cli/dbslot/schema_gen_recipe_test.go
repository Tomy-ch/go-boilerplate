package dbslot

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	notGenerationDBMessage = "生成用のデータベースではないため、作り直しません"
	noGenerationDBMessage  = "no schema-generation database"
	lockNotHeldMessage     = "lock not held"
)

func TestSchemaGenRecipes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主 checkout の生成用データベースだけを作り直す", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema", "schema-gen-db")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, recreateCalls("gen_schema"), got.writes())
		})

		t.Run("スロットの生成用データベースだけを作り直す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "schema-gen-db")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, recreateCalls("gen_schema_wt3"), got.writes())
		})

		t.Run("所有する生成用データベースをダンプする", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "dump-schema")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 5)
			assert.Equal(t, recreateCalls("gen_schema_wt3"), got.writes()[:4])
			assert.Contains(t, got.writes()[4], "[-e][DB_NAME=gen_schema_wt3][go_tool_runner][make][dump-schema-ci][work-dir=")
		})

		t.Run("所有する生成用データベースの図を描く", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "gen-db-schema")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 7)
			assert.Equal(t, recreateCalls("gen_schema_wt3"), got.writes()[:4])
			assert.Contains(t, got.writes()[6], "docker DB=gen_schema_wt3[run]")
			assert.Contains(t, got.writes()[6], "[--env][DB]")
			assert.Contains(t, got.writes()[6], `--database="$DB"`)
		})

		t.Run("所有する生成用データベースから、DAO を 1 度だけ作り直す", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "gen-dao")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 5)
			assert.Equal(t, recreateCalls("gen_schema_wt3"), got.writes()[:4])
			assert.Contains(t, got.writes()[4], "[-e][DB_NAME=gen_schema_wt3][go_tool_runner][make][gen-dao-ci]")
		})

		t.Run("gen-query は、DAO を 1 度だけ、作り直したデータベースから作る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, slotWorld(GitLinkedWorktree), "-j2", "gen-query")
			require.NoError(t, got.err, got.output)
			all := strings.Join(got.calls, "\n")
			assert.Equal(t, 1, strings.Count(all, "[gen-dao-ci]"))
			assert.Contains(t, all, "[-e][DB_NAME=gen_schema_wt3][go_tool_runner][make][gen-dao-ci]")
		})

		t.Run("make -n では、ロックも取らず、何も実行しない", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema", "-n", "schema-gen-db", "dump-schema", "gen-db-schema", "gen-dao", "gen-query")
			require.NoError(t, got.err, got.output)
			assert.Empty(t, got.calls)
		})

		t.Run("gen-query は、1 つのロックの中で、作り直しを 1 回だけ行い、生成物の書き出しまで進む", func(t *testing.T) {
			t.Parallel()

			requireOneGeneration(t, runRecipe(t, slotWorld(GitLinkedWorktree), "gen-query"),
				"[dump-schema-ci]", "gobp-schema-docs", "[gen-dao-ci]", "[merge-dml-ci]", "[sqlc-generate-ci]")
		})

		t.Run("gen-query は、make -j でも、1 つのロックの中で終わる", func(t *testing.T) {
			t.Parallel()

			requireOneGeneration(t, runRecipe(t, slotWorld(GitLinkedWorktree), "-j2", "gen-query"),
				"[dump-schema-ci]", "gobp-schema-docs", "[gen-dao-ci]", "[merge-dml-ci]", "[sqlc-generate-ci]")
		})

		t.Run("gen-query は、最後の書き出しまで、本物のロックを引き継ぐ", func(t *testing.T) {
			t.Parallel()

			self, err := os.Executable()
			require.NoError(t, err)

			got := runRecipe(t, withEnviron(mainCheckoutWorld(), "LOCKER="+self), "-j2", "gen-query")

			require.NoError(t, got.err, got.output)
			assert.True(t, got.written("[sqlc-generate-ci]"))
		})

		t.Run("gen-query-repo は、1 つのロックの中で、生成物の書き出しまで進む", func(t *testing.T) {
			t.Parallel()

			requireOneGeneration(t, runRecipe(t, slotWorld(GitLinkedWorktree), "gen-query-repo"),
				"[dump-schema-ci]", "[type=repository]", "[sqlc-generate-ci]")
		})

		t.Run("gen-query-qs は、1 つのロックの中で、生成物の書き出しまで進む", func(t *testing.T) {
			t.Parallel()

			requireOneGeneration(t, runRecipe(t, slotWorld(GitLinkedWorktree), "gen-query-qs"),
				"[dump-schema-ci]", "[type=query_service]", "[sqlc-generate-ci]")
		})

		t.Run("gen-query-sysq は、1 つのロックの中で、生成物の書き出しまで進む", func(t *testing.T) {
			t.Parallel()

			requireOneGeneration(t, runRecipe(t, slotWorld(GitLinkedWorktree), "gen-query-sysq"),
				"[dump-schema-ci]", "[type=system_cqrs]", "[sqlc-generate-ci]")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形式が正しくても、所有しない生成用データベースは作り直さない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, denied(), "schema-gen-db"), "not owned: gen_schema")
		})

		t.Run("所有する生成用データベースが無ければ、何も始めない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "", "gen-query"), noGenerationDBMessage)
		})

		t.Run("make -i では、ロックを取る前に断る", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema", "-i", "gen-query")
			require.Error(t, got.err)
			assert.Empty(t, got.calls)
		})

		t.Run("ロックを持たずに gen-query の本体を呼べば、書き出しへ進まない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "gen-query-locked"), lockNotHeldMessage)
		})

		t.Run("make -i で gen-query の本体を呼んでも、書き出しへ進まない", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema", "-i", "gen-query-locked")
			require.Error(t, got.err)
			assert.Empty(t, got.calls)
		})

		t.Run("ロックを持たずに gen-query-repo の本体を呼べば、書き出しへ進まない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "gen-query-repo-locked"), lockNotHeldMessage)
		})

		t.Run("ロックを持たずに gen-query-qs の本体を呼べば、書き出しへ進まない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "gen-query-qs-locked"), lockNotHeldMessage)
		})

		t.Run("ロックを持たずに gen-query-sysq の本体を呼べば、書き出しへ進まない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "gen-query-sysq-locked"), lockNotHeldMessage)
		})

		t.Run("ロックを持たずに作り直しの本体を呼べば止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "schema-gen-db-locked"), lockNotHeldMessage)
		})

		t.Run("ロックを持たずにダンプの本体を呼べば止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "-o", "schema-gen-db-locked", "dump-schema-locked"), lockNotHeldMessage)
		})

		t.Run("ロックを持たずに図の本体を呼べば止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "-o", "schema-gen-db-locked", "gen-db-schema-locked"), lockNotHeldMessage)
		})

		t.Run("ロックを持たずに DAO の本体を呼べば止まる", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "gen-dao-locked"), lockNotHeldMessage)
			requireStopped(t, runSchemaGenRecipe(t, "gen_schema", "-o", "schema-gen-db-locked", "gen-dao-locked"), lockNotHeldMessage)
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
	})
}

// runSchemaGenRecipe は、解決された生成用データベースの名前だけを差し替えた、主 checkout で動かします。
func runSchemaGenRecipe(t *testing.T, name string, args ...string) recipeResult {
	t.Helper()

	world := mainCheckoutWorld()
	world.env.SchemaGenDB = name

	return runRecipe(t, world, args...)
}

// requireOneGeneration は、ロックを 1 度だけ取り、スロット 3 の作り直しを 1 回だけ行い、steps がすべて動き、最後の step が
// dump-schema-ci より後だったことを確かめます。
func requireOneGeneration(t *testing.T, got recipeResult, steps ...string) {
	t.Helper()

	require.NoError(t, got.err, got.output)
	all := strings.Join(got.calls, "\n")
	assert.Equal(t, 1, strings.Count(all, "[with-schema-gen]"))
	assert.Equal(t, 1, strings.Count(all, "DROP DATABASE"))
	assert.Equal(t, recreateCalls("gen_schema_wt3"), got.writes()[:4])
	for _, step := range steps {
		assert.Contains(t, all, step)
	}
	assert.Greater(t, strings.Index(all, steps[len(steps)-1]), strings.Index(all, "[dump-schema-ci]"))
}

func recreateCalls(name string) []string {
	const psql = "[compose][exec][-T][database][psql][-U][postgres]"

	return []string{
		"docker DB=" + psql + "[-v][ON_ERROR_STOP=1][-c][DROP DATABASE IF EXISTS " + name + "]" +
			"[-c][CREATE DATABASE " + name + " TEMPLATE template0]",
		"docker DB=" + name + psql + "[-tAc][SELECT 1 FROM pg_database WHERE datname = '" + name + "']",
		"docker DB=" + name + psql + "[-d][" + name + "][-c][CREATE EXTENSION IF NOT EXISTS pg_trgm;]",
		"docker DB=" + name + "[compose][-f][docker-compose.yaml][-f][docker/tools/compose.yaml][run][--rm]" +
			"[go_tool_runner][make][db-migrate-ci-up][DB=" + name + "]",
	}
}
