package module

import (
	"reflect" //nolint:depguard // テスト専用。構造体の全フィールドを列挙せずに調べるのに reflect が必須で、手で列挙すると後から足されたフィールドの写し忘れを見落とす（本番コードは reflect を使わない）。
	"testing"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"

	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

// commonDeps は、各層モジュールのグラフ検証で共通して必要になる下位モジュール群を返す。
func commonDeps() []fx.Option {
	return []fx.Option{
		lifecycle.Module(),
		ConfigModule(&config.Config{}),
		LoggingModule(),
		ObservabilityModule(),
		SystemModule(),
		DatabaseModule(),
	}
}

// validateGraph は、与えたモジュール群の依存グラフが欠落なく結線されることを検証する。
// fx.NopLogger は構成検証時のログ出力を抑えるだけで、検証結果（戻り値）には影響しない。
func validateGraph(t *testing.T, opts ...fx.Option) {
	t.Helper()
	require.NoError(t, fx.ValidateApp(append(opts, fx.NopLogger)...))
}

// requireNoZeroField は、写し忘れでゼロ値のまま残ったフィールドを検出する。
// validateGraph はコンストラクタを実行しないため、この写し忘れを検出できない。
func requireNoZeroField(t *testing.T, target any) {
	t.Helper()
	v := reflect.Indirect(reflect.ValueOf(target))
	for i := range v.NumField() {
		require.Falsef(t, v.Field(i).IsZero(), "%s.%s がゼロ値", v.Type(), v.Type().Field(i).Name)
	}
}

// collectGroup は、opt を組み込んだ fx アプリで value group tag に集まった値を返す。
// provide<X> ヘルパー群が「渡したコンストラクタをそのグループへ登録する」ことの検証に使う。
func collectGroup[T any](t *testing.T, tag string, opt fx.Option) []T {
	t.Helper()
	var got []T
	app := fx.New(
		opt,
		fx.Invoke(fx.Annotate(func(vs []T) { got = vs }, fx.ParamTags(tag))),
		fx.NopLogger,
	)
	require.NoError(t, app.Err())
	return got
}
