package module

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

func TestRealtimeRevocationModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信側のruntimeを伴わずに失効の経路を組める", func(t *testing.T) {
			t.Parallel()

			var revoker ucrealtime.AccessRevoker
			validateGraph(t, append(commonDeps(),
				InfrastructureModule(),
				RealtimeRevocationModule(),
				fx.Populate(&revoker),
			)...)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受信側のruntimeと同じgraphへ載せると二重提供で失敗する", func(t *testing.T) {
			t.Parallel()

			validateGraph(t, realtimeDeps()...)

			err := fx.ValidateApp(append(realtimeDeps(), RealtimeRevocationModule(), fx.NopLogger)...)

			require.ErrorContains(t, err, "*dynamodb.Client")
			require.ErrorContains(t, err, "already provided")
		})

		t.Run("発券用のadapterと同じgraphへ載せると二重提供で失敗する", func(t *testing.T) {
			t.Parallel()

			deps := append(commonDeps(), InfrastructureModule(), RealtimeAdapterModule())
			validateGraph(t, deps...)

			err := fx.ValidateApp(append(deps, RealtimeRevocationModule(), fx.NopLogger)...)

			require.ErrorContains(t, err, "*dynamodb.Client")
			require.ErrorContains(t, err, "already provided")
		})
	})
}
