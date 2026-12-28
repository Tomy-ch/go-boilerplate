package provider

import (
	"context"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"

	"go.opentelemetry.io/contrib/bridges/otelzap"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
)

// NewLoggerProvider は LoggerProvider を構築して返す。
// LogsEnabled が偽の場合は processor を持たない no-op 相当の LoggerProvider を返す。
func NewLoggerProvider(
	obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig, res *resource.Resource,
) (*sdklog.LoggerProvider, error) {
	if err := validateOTLP(obsCfg, epCfg); err != nil {
		return nil, err
	}

	opts := []sdklog.LoggerProviderOption{sdklog.WithResource(res)}

	if obsCfg.LogsEnabled() {
		exporter, err := newLogExporter(context.Background(), obsCfg, epCfg)
		if err != nil {
			return nil, xerrors.Wrap(err, "failed to build log exporter")
		}
		opts = append(opts, sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)))
	}

	return sdklog.NewLoggerProvider(opts...), nil
}

// NewLogCore は zap ログを OTLP へ橋渡しする otelzap core を返す。log exporter が無効値のときは nil を返す。
func NewLogCore(
	obsCfg config.ObservabilityConfig, appCfg config.ApplicationConfig, lp *sdklog.LoggerProvider,
) logging.LogCore {
	if !obsCfg.LogsEnabled() {
		return nil
	}
	return otelzap.NewCore(appCfg.Name(), otelzap.WithLoggerProvider(lp))
}

func newLogExporter(
	ctx context.Context, obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig,
) (sdklog.Exporter, error) {
	endpoint, err := logsSignal.endpoint(obsCfg, epCfg)
	if err != nil {
		return nil, err
	}

	if obsCfg.OTLPProtocol() == protocolGRPC {
		return otlploggrpc.New(
			ctx,
			otlploggrpc.WithEndpointURL(endpoint),
			otlploggrpc.WithTLSCredentials(grpcCredentials(endpoint)),
			otlploggrpc.WithHeaders(nil),
			otlploggrpc.WithCompressor(grpcCompressorNone),
			otlploggrpc.WithTimeout(exportTimeout),
		)
	}

	return otlploghttp.New(
		ctx,
		otlploghttp.WithEndpointURL(endpoint),
		otlploghttp.WithTLSClientConfig(nil),
		otlploghttp.WithHeaders(nil),
		otlploghttp.WithCompression(otlploghttp.NoCompression),
		otlploghttp.WithTimeout(exportTimeout),
	)
}
