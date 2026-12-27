package dbslot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	notGenerationDBMessage = "生成用のデータベースではないため、作り直しません"
	noGenerationDBMessage  = "所有する生成用データベースがありません"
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

			got := runSchemaGenRecipe(t, "gen_schema_wt12", "schema-gen-db")
			require.NoError(t, got.err, got.output)
			assert.Equal(t, recreateCalls("gen_schema_wt12"), got.writes())
		})

		t.Run("所有する生成用データベースをダンプする", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema_wt12", "-o", "schema-gen-db", "dump-schema")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 1)
			assert.Contains(t, got.writes()[0], "[-e][DB_NAME=gen_schema_wt12][go_tool_runner][make][dump-schema-ci][work-dir=")
		})

		t.Run("所有する生成用データベースの図を描く", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema_wt12", "-o", "schema-gen-db", "gen-db-schema")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 3)
			assert.Contains(t, got.writes()[2], "docker DB=gen_schema_wt12[run]")
			assert.Contains(t, got.writes()[2], "[--env][DB]")
			assert.Contains(t, got.writes()[2], `--database="$DB"`)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("形式が正しくても、所有しない生成用データベースは作り直さない", func(t *testing.T) {
			t.Parallel()

			world := schemaGenWorld("gen_schema")
			world.denyNamed = true

			requireStopped(t, runRecipe(t, world, "schema-gen-db"), "not owned: gen_schema")
		})

		t.Run("make -n では、作り直しを実行しない", func(t *testing.T) {
			t.Parallel()

			got := runSchemaGenRecipe(t, "gen_schema", "-n", "schema-gen-db")
			require.NoError(t, got.err, got.output)
			assert.Empty(t, got.writes())
		})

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

// schemaGenWorld は、生成用データベースの名前だけを差し替えた、スロットの無い主 checkout です。
func schemaGenWorld(name string) recipeWorld {
	world := mainCheckoutWorld()
	world.env.SchemaGenDB = name

	return world
}

func runSchemaGenRecipe(t *testing.T, name string, args ...string) recipeResult {
	t.Helper()

	return runRecipe(t, schemaGenWorld(name), args...)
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
