//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package observability は、OTel ベースの分散トレース・メトリクス・ログ計装ユーティリティを提供します。
// LayerTracer によるアーキテクチャ層別 span、伝搬の補助、OTLP Provider のセットアップ関数が含まれます。
package observability

import (
	"context"

	"go-boilerplate/pkg/fnmeta"

	"go.opentelemetry.io/otel/trace"
)

const (
	delimiter = "."
	// Controller は、コントローラー層を表すレイヤー名です。
	Controller layerName = "controller"
	// Usecase は、ユースケース層を表すレイヤー名です。
	Usecase layerName = "usecase"
	// Infra は、インフラ層を表すレイヤー名です。
	Infra layerName = "infrastructure"
)

type layerName string

// LayerTracer は、アーキテクチャレイヤー単位のトレース span を提供するトレーサーです。
type LayerTracer struct {
	tracer   trace.Tracer
	layer    layerName
	pkgName  string
	funcName string
}

// Start は、新しい span を開始し、span を含む新しい Context と、span を終了するための endSpan 関数を返す。
func (lt LayerTracer) Start(
	ctx context.Context,
	opts ...trace.SpanStartOption,
) (context.Context, func()) {
	if lt.funcName == "" {
		full := getCallerFullName()
		lt.funcName = fnmeta.ExtractFunctionName(full)
	}

	return lt.startSpan(ctx, spanName(lt.layer, lt.pkgName, lt.funcName), opts...)
}

// StartNamed は、funcName を関数の名前として span を開始します。それ以外は Start と同じです。
func (lt LayerTracer) StartNamed(
	ctx context.Context,
	funcName string,
	opts ...trace.SpanStartOption,
) (context.Context, func()) {
	return lt.startSpan(ctx, spanName(lt.layer, lt.pkgName, funcName), opts...)
}

// StartWithLink は、carrier が指す trace への link を張って span を開始します。
// carrier は親にはならず、親の選び方は Start と同じです。carrier が空か読めなければ、その link は張りません。
func (lt LayerTracer) StartWithLink(
	ctx context.Context,
	carrier map[string]string,
	opts ...trace.SpanStartOption,
) (context.Context, func()) {
	if lt.funcName == "" {
		full := getCallerFullName()
		lt.funcName = fnmeta.ExtractFunctionName(full)
	}

	if link, ok := linkFromCarrier(carrier); ok {
		opts = append(opts, trace.WithLinks(link))
	}

	return lt.startSpan(ctx, spanName(lt.layer, lt.pkgName, lt.funcName), opts...)
}

// linkFromCarrier は、carrier の trace context を span link に変えます。
func linkFromCarrier(carrier map[string]string) (trace.Link, bool) {
	sc := trace.SpanContextFromContext(
		extractFromCarrier(context.Background(), carrier, traceContextPropagator),
	)
	if !sc.IsValid() {
		return trace.Link{}, false
	}

	return trace.Link{SpanContext: sc}, true
}

// RunWithSpan は、指定された関数 fn を新しい span 内で実行し、結果を返す。
//
// 典型的な呼び出し方:
//
//	ctx, result, err := observability.RunWithSpan(ctx, lt, observability.Usecase, "user", "FullName", func(ctx context.Context) (T, error) {
//	    // 処理内容
//	})
func RunWithSpan[T any](
	parentCtx context.Context,
	lt LayerTracer,
	layer layerName,
	pkg, funcName string,
	fn func(ctx context.Context) (T, error),
) (context.Context, T, error) {
	childCtx, end := lt.startSpan(parentCtx, spanName(layer, pkg, funcName))
	defer end()

	v, err := fn(childCtx)
	if err != nil {
		var zero T
		return childCtx, zero, err
	}

	return childCtx, v, nil
}

func (lt LayerTracer) startSpan(
	ctx context.Context,
	name string,
	opts ...trace.SpanStartOption,
) (context.Context, func()) {
	childCtx, span := lt.tracer.Start(ctx, name, opts...)

	// SDK の End は中で recover() を呼び、defer から直接呼ぶと panic を exception の event として記録する。
	return childCtx, func() { span.End() }
}

func spanName(layer layerName, pkgName, funcName string) string {
	return string(layer) + delimiter + pkgName + delimiter + funcName
}
