package dbslot

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	infraFlagCall = "go SHARED=gobp-shared[run][./cmd/][db-slot][infra-flag]"
	othersInUse   = "others-in-use"
	recreateGiven = "INFRA_NO_RECREATE="
)

// infraUps は、共有インフラのプロジェクトへ打った up を、順に返します。
func infraUps(got recipeResult) []string {
	var ups []string

	for _, call := range got.calls {
		if strings.Contains(call, "[compose][-p][gobp-shared]") && strings.Contains(call, "[up]") {
			ups = append(ups, call)
		}
	}

	return ups
}

func requireInfraUps(t *testing.T, got recipeResult, count int, recreate bool) {
	t.Helper()

	require.NoError(t, got.err, got.output)

	ups := infraUps(got)
	require.Len(t, ups, count)

	for _, up := range ups {
		assert.Equal(t, recreate, !strings.Contains(up, "[--no-recreate]"), up)
	}
}

func TestInfraRecipes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("主 checkout の infra-up は、ほかに使用中の checkout が無ければ定義に合わせる", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "infra-up")
			requireInfraUps(t, got, 1, true)
			assert.Contains(t, got.calls, infraFlagCall)
		})

		t.Run("主 checkout の infra-up は、ほかの checkout が使用中なら作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, withMarkers(mainCheckoutWorld(), othersInUse), "infra-up"), 1, false)
		})

		t.Run("使用中かの判定は、up を打つプロジェクトについて行う", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withEnviron(mainCheckoutWorld(), "GOBP_DB_SHARED_PROJECT=another"), "infra-up", "INFRA_PROJECT=gobp-shared")
			requireInfraUps(t, got, 1, true)
			assert.Contains(t, got.calls, infraFlagCall)
		})

		t.Run("garage_init の実行は、依存する garage を作り直さない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(mainCheckoutWorld(), othersInUse), "infra-up")
			require.NoError(t, got.err, got.output)
			require.Len(t, got.writes(), 2)
			assert.Contains(t, got.writes()[1], "[run][--rm][--build][--no-deps]")
			assert.Contains(t, got.writes()[1], "[garage_init]")
		})

		t.Run("all は、tools と serve-build のどちらの起動でも作り直さない", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(mainCheckoutWorld(), othersInUse), "all")
			requireInfraUps(t, got, 2, false)
			assert.Contains(t, infraUps(got)[0], "[--profile][tools]")
			assert.Contains(t, infraUps(got)[1], "[--profile][development]")
		})

		t.Run("realtime-reset も、ほかの checkout が使用中なら作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, withMarkers(mainCheckoutWorld(), othersInUse), "realtime-reset"), 1, false)
		})

		t.Run("slot-acquire が呼ぶ realtime-reset も、作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, noSlotWorld(), "slot-acquire"), 1, false)
		})

		t.Run("コマンド行で空を渡せば、使用中でも定義に合わせる", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, withMarkers(mainCheckoutWorld(), othersInUse), "serve", recreateGiven)
			requireInfraUps(t, got, 1, true)
			assert.NotContains(t, got.calls, infraFlagCall)
		})

		t.Run("tools も、コマンド行で空を渡せば定義に合わせる", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, withMarkers(mainCheckoutWorld(), othersInUse), "tools", recreateGiven), 1, true)
		})

		t.Run("環境に残った空の値では、保護を外さない", func(t *testing.T) {
			t.Parallel()

			world := withEnviron(withMarkers(mainCheckoutWorld(), othersInUse), recreateGiven)

			requireInfraUps(t, runRecipe(t, world, "infra-up"), 1, false)
			requireInfraUps(t, runRecipe(t, world, "-e", "infra-up"), 1, false)
		})

		t.Run("環境の --no-recreate は、使用中の checkout が無くても効く", func(t *testing.T) {
			t.Parallel()

			world := withEnviron(mainCheckoutWorld(), recreateGiven+noRecreateFlag)

			requireInfraUps(t, runRecipe(t, world, "infra-up"), 1, false)
		})

		t.Run("infra-start は、空を渡されても作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, mainCheckoutWorld(), "infra-start", recreateGiven, "INFRA_NO_RECREATE_SH="), 1, false)
		})

		t.Run("ai- を付けた infra-start も、作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, mainCheckoutWorld(), "ai-infra-start", recreateGiven), 1, false)
		})

		t.Run("ai- を付けた dev-up も、作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, mainCheckoutWorld(), "ai-dev-up", recreateGiven, "INFRA_NO_RECREATE_SH="), 1, false)
		})

		t.Run("ai- を付けた dev-up-build も、作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, mainCheckoutWorld(), "ai-dev-up-build", recreateGiven, "INFRA_NO_RECREATE_SH="), 1, false)
		})

		t.Run("ai- を付けた dev-up-build-clean も、作り直さない", func(t *testing.T) {
			t.Parallel()

			requireInfraUps(t, runRecipe(t, mainCheckoutWorld(), "ai-dev-up-build-clean", recreateGiven, "INFRA_NO_RECREATE_SH="), 1, false)
		})

		t.Run("dev-up は、空を渡されても共有インフラを作り直さずに、アプリを起動する", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "dev-up", recreateGiven, "INFRA_NO_RECREATE_SH=")
			requireInfraUps(t, got, 1, false)
			assert.False(t, got.written("[build]"))
			assert.True(t, got.written("[up][-d][--wait][api_server][mock_auth_server]"))
			assert.True(t, got.written("[db-slot][heartbeat]"))
		})

		t.Run("dev-up-build は、イメージを組んでから、作り直さずに起動する", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "dev-up-build", recreateGiven, "INFRA_NO_RECREATE_SH=")
			requireInfraUps(t, got, 1, false)
			assert.Contains(t, got.writes()[0], "[build][api_server][mock_auth_server]")
			assert.True(t, got.written("[up][-d][--wait][api_server][mock_auth_server]"))
		})

		t.Run("dev-up-build-clean は、キャッシュを使わずに組んでから、作り直さずに起動する", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "dev-up-build-clean", recreateGiven, "INFRA_NO_RECREATE_SH=")
			requireInfraUps(t, got, 1, false)
			assert.Contains(t, got.writes()[0], "[build][--no-cache][--pull][api_server][mock_auth_server]")
			assert.True(t, got.written("[up][-d][--wait][api_server][mock_auth_server]"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("使用中かの判定を実行できなければ、tools は何も起動しない", func(t *testing.T) {
			t.Parallel()

			requireStopped(t, runRecipe(t, withMarkers(mainCheckoutWorld(), "env-fails"), "tools"), "tools")
		})

		t.Run("ai- を重ねた名前は、何も実行せずに断る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "ai-ai-infra-down")
			requireStopped(t, got, "ai- を重ねた ai-ai-infra-down は実行しません")
			assert.Empty(t, got.calls)
		})

		t.Run("ai- を重ねた名前は、make -i でも断る", func(t *testing.T) {
			t.Parallel()

			got := runRecipe(t, mainCheckoutWorld(), "-i", "ai-ai-infra-down")
			requireStopped(t, got, "ai- を重ねた ai-ai-infra-down は実行しません")
			assert.Empty(t, got.calls)
		})

		t.Run("make -i では dev-up を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "dev-up"))
		})

		t.Run("make -i では dev-up-build を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "dev-up-build"))
		})

		t.Run("make -i では dev-up-build-clean を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "dev-up-build-clean"))
		})

		t.Run("make -i では infra-start を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "infra-start"))
		})

		t.Run("make -i では tools を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "tools"))
		})

		t.Run("make -i では all を断る", func(t *testing.T) {
			t.Parallel()

			requireIgnoredErrorsRefused(t, runRecipe(t, mainCheckoutWorld(), "-i", "all"))
		})
	})
}
