// Package provider は、OpenTelemetry のリソースと、OTLP で送出する Provider、その後始末ハンドルを構築します。
package provider

import (
	"context"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/system"
	"go-boilerplate/pkg/xerrors"

	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

// NewResource は service 識別情報を付与した OpenTelemetry リソースを生成する。
func NewResource(appCfg config.ApplicationConfig, bi system.BuildInfo) (*resource.Resource, error) {
	attrs := resource.NewSchemaless(
		semconv.ServiceName(appCfg.Name()),
		semconv.DeploymentEnvironmentName(appCfg.Env()),
		semconv.ServiceVersion(bi.Version()),
		attribute.String("service.revision", bi.Revision()),
		attribute.String("service.build_date", bi.BuildDate()),
	)

	res, err := resource.Merge(resource.Default(), attrs)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to merge otel resource")
	}

	return res, nil
}

// NewTracerProvider は TracerProvider と W3C 伝播器をグローバル登録し、構築した TracerProvider を返す。
// TracesEnabled が偽でも span 自体は有効な TraceID / SpanID を持って生成され続け、止まるのは OTLP への
// エクスポートのみ（log-trace 相関はこの経路でも成立する）。sampler は ParentBased(AlwaysSample) に固定し、OTEL_TRACES_SAMPLER では変わらない。
func NewTracerProvider(
	obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig, res *resource.Resource,
) (*sdktrace.TracerProvider, error) {
	if err := validateOTLP(obsCfg, epCfg); err != nil {
		return nil, err
	}

	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
	}

	if obsCfg.TracesEnabled() {
		exporter, err := newSpanExporter(context.Background(), obsCfg, epCfg)
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to build span exporter")
		}
		opts = append(opts, sdktrace.WithBatcher(exporter))
	}

	tp := sdktrace.NewTracerProvider(opts...)

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(observability.NewTextMapPropagator())

	return tp, nil
}

// NewMeterProvider は MeterProvider をグローバル登録し、構築した MeterProvider を返す。
// MetricsEnabled が真の場合は Go ランタイムメトリクスの収集 goroutine も開始し、偽の場合は Reader を
// 持たない no-op 相当の MeterProvider を返す。
func NewMeterProvider(
	obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig, res *resource.Resource,
) (*sdkmetric.MeterProvider, error) {
	if err := validateOTLP(obsCfg, epCfg); err != nil {
		return nil, err
	}

	opts := []sdkmetric.Option{sdkmetric.WithResource(res)}

	if obsCfg.MetricsEnabled() {
		reader, err := newMetricReader(context.Background(), obsCfg, epCfg)
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to build metric reader")
		}
		opts = append(opts, sdkmetric.WithReader(reader))
	}

	mp := sdkmetric.NewMeterProvider(opts...)

	if obsCfg.MetricsEnabled() {
		if err := runtime.Start(runtime.WithMeterProvider(mp)); err != nil {
			// mp は既に PeriodicReader（送出 goroutine）を抱えているため、失敗時は Shutdown して回収する。
			_ = mp.Shutdown(context.Background())
			return nil, xerrors.Wrap(err, "failed to start runtime metrics")
		}
	}

	otel.SetMeterProvider(mp)

	return mp, nil
}

func newSpanExporter(
	ctx context.Context, obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig,
) (sdktrace.SpanExporter, error) {
	endpoint, err := tracesSignal.endpoint(obsCfg, epCfg)
	if err != nil {
		return nil, err
	}

	if obsCfg.OTLPProtocol() == protocolGRPC {
		return otlptracegrpc.New(
			ctx,
			otlptracegrpc.WithEndpointURL(endpoint),
			otlptracegrpc.WithTLSCredentials(grpcCredentials(endpoint)),
			otlptracegrpc.WithHeaders(nil),
			otlptracegrpc.WithCompressor(grpcCompressorNone),
			otlptracegrpc.WithTimeout(exportTimeout),
		)
	}

	return otlptracehttp.New(
		ctx,
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithTLSClientConfig(nil),
		otlptracehttp.WithHeaders(nil),
		otlptracehttp.WithCompression(otlptracehttp.NoCompression),
		otlptracehttp.WithTimeout(exportTimeout),
		otlptracehttp.WithEncoding(otlptracehttp.EncodingProtobuf),
	)
}

func newMetricReader(
	ctx context.Context, obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig,
) (sdkmetric.Reader, error) {
	exporter, err := newMetricExporter(ctx, obsCfg, epCfg)
	if err != nil {
		return nil, err
	}
	return sdkmetric.NewPeriodicReader(exporter), nil
}

func newMetricExporter(
	ctx context.Context, obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig,
) (sdkmetric.Exporter, error) {
	endpoint, err := metricsSignal.endpoint(obsCfg, epCfg)
	if err != nil {
		return nil, err
	}

	if obsCfg.OTLPProtocol() == protocolGRPC {
		return otlpmetricgrpc.New(
			ctx,
			otlpmetricgrpc.WithEndpointURL(endpoint),
			otlpmetricgrpc.WithTLSCredentials(grpcCredentials(endpoint)),
			otlpmetricgrpc.WithHeaders(nil),
			otlpmetricgrpc.WithCompressor(grpcCompressorNone),
			otlpmetricgrpc.WithTimeout(exportTimeout),
			otlpmetricgrpc.WithTemporalitySelector(sdkmetric.DefaultTemporalitySelector),
			otlpmetricgrpc.WithAggregationSelector(sdkmetric.DefaultAggregationSelector),
		)
	}

	return otlpmetrichttp.New(
		ctx,
		otlpmetrichttp.WithEndpointURL(endpoint),
		otlpmetrichttp.WithTLSClientConfig(nil),
		otlpmetrichttp.WithHeaders(nil),
		otlpmetrichttp.WithCompression(otlpmetrichttp.NoCompression),
		otlpmetrichttp.WithTimeout(exportTimeout),
		otlpmetrichttp.WithTemporalitySelector(sdkmetric.DefaultTemporalitySelector),
		otlpmetrichttp.WithAggregationSelector(sdkmetric.DefaultAggregationSelector),
	)
}

// ProvideTracerProvider は具象 TracerProvider を otel の trace.TracerProvider IF として返す。
func ProvideTracerProvider(tp *sdktrace.TracerProvider) trace.TracerProvider { return tp }

// ProvideMeterProvider は具象 MeterProvider を otel の metric.MeterProvider IF として返す。
func ProvideMeterProvider(mp *sdkmetric.MeterProvider) metric.MeterProvider { return mp }
