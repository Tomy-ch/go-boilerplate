package module

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/objectstorage"
	"go-boilerplate/internal/observability"
	otelhttpclient "go-boilerplate/internal/observability/httpclient"
	objectstoragebd "go-boilerplate/internal/usecase/boundary/objectstorage"
)

func Test_objectStorageModule_GraphIsValid(t *testing.T) {
	t.Parallel()

	opts := append(commonDeps(), objectStorageModule())
	validateGraph(t, opts...)
}

func Test_objectStorageModule(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オブジェクトストレージ境界の Storage を提供する", func(t *testing.T) {
			t.Parallel()

			var storage objectstoragebd.Storage

			validateGraph(t, append(commonDeps(), objectStorageModule(), fx.Populate(&storage))...)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未配線では Storage が解決できずグラフ検証に失敗する", func(t *testing.T) {
			t.Parallel()

			var storage objectstoragebd.Storage

			opts := append(commonDeps(), fx.Populate(&storage), fx.NopLogger)
			require.Error(t, fx.ValidateApp(opts...))
		})
	})
}

func Test_provideObjectStorage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定とTracerFactoryからStorage実装を構築する", func(t *testing.T) {
			t.Parallel()

			mock := config.MockConfigForTest(t)
			cfg := config.NewObjectStorageConfig(mock)
			epCfg := config.NewEndpointConfig(mock)
			tf := observability.NewNoopTracerFactory(t)

			outbound := otelhttpclient.NewDisabledOutboundHTTPClient(true)
			got, err := provideObjectStorage(cfg, epCfg, outbound, tf)
			require.NoError(t, err)

			// 実装の差し替え（別 adapter や decorator の混入）を型で固定する。
			want, err := objectstorage.New(t.Context(), cfg, epCfg, outbound, tf)
			require.NoError(t, err)
			assert.IsType(t, want, got)
		})
	})
}
