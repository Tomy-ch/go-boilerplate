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

			require.Error(t, fx.ValidateApp(append(commonDeps(),
				InfrastructureModule(),
				RealtimeRevocationModule(),
				realtimeModule(),
				fx.NopLogger,
			)...))
		})
	})
}
