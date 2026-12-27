package observability

import (
	"net/url"
	"slices"
	"strings"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"
)

const exporterOTLP = "otlp"

// OTLP プロトコル指定（OBS_OTLP_PROTOCOL）。
const (
	protocolHTTP = "http/protobuf"
	protocolGRPC = "grpc"
)

// OTLP HTTP の signal 別送出パス。
const (
	otlpTracesPath  = "/v1/traces"
	otlpMetricsPath = "/v1/metrics"
	otlpLogsPath    = "/v1/logs"
)

var (
	errInvalidExporter = xerrors.New(
		"must be otlp, none, or empty (the backend product is chosen in the OpenTelemetry Collector)",
	)
	errInvalidOTLPProtocol = xerrors.New("OBS_OTLP_PROTOCOL must be http/protobuf or grpc")
	errInvalidOTLPEndpoint = xerrors.New(
		"ENDPOINT_OTLP must be a base URL of the form http(s)://host[:port][/path] while an OBS_*_EXPORTER is otlp",
	)
	errOTLPEndpointHasSignalPath = xerrors.New(
		"ENDPOINT_OTLP must not end with /v1/traces, /v1/metrics, or /v1/logs (it is appended for each signal)",
	)
)

var (
	tracesSignal = otlpSignal{
		exporterEnv: "OBS_TRACES_EXPORTER", path: otlpTracesPath, exporter: (*config.ObservabilityConfig).TracesExporter,
	}
	metricsSignal = otlpSignal{
		exporterEnv: "OBS_METRICS_EXPORTER", path: otlpMetricsPath, exporter: (*config.ObservabilityConfig).MetricsExporter,
	}
	logsSignal = otlpSignal{
		exporterEnv: "OBS_LOGS_EXPORTER", path: otlpLogsPath, exporter: (*config.ObservabilityConfig).LogsExporter,
	}
)

// otlpSignal は、OTLP で送る信号 1 種類の、設定の変数名と HTTP の送出パスです。
type otlpSignal struct {
	exporterEnv string
	path        string
	exporter    func(*config.ObservabilityConfig) string
}

// endpoint は、有効な信号の設定を検査し、exporter の WithEndpointURL に渡す URL を返します。
// WithEndpointURL はパスを補わないので、HTTP では信号のパスまで含めます。
// URL は資格情報を含み得るため、エラーに設定値や url.Parse のエラーを含めません。
func (s otlpSignal) endpoint(obsCfg *config.ObservabilityConfig, epCfg *config.EndpointConfig) (string, error) {
	if !strings.EqualFold(s.exporter(obsCfg), exporterOTLP) {
		return "", xerrors.Wrap(errInvalidExporter, s.exporterEnv)
	}

	protocol := obsCfg.OTLPProtocol()
	if protocol != protocolGRPC && protocol != protocolHTTP && protocol != "" {
		return "", errInvalidOTLPProtocol
	}

	base, err := url.Parse(epCfg.OTLP())
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" {
		return "", errInvalidOTLPEndpoint
	}

	if protocol == protocolGRPC {
		return base.String(), nil
	}

	if hasSignalPath(base) {
		return "", errOTLPEndpointHasSignalPath
	}

	return base.JoinPath(s.path).String(), nil
}

func hasSignalPath(u *url.URL) bool {
	path := strings.TrimRight(u.Path, "/")

	return slices.ContainsFunc([]string{otlpTracesPath, otlpMetricsPath, otlpLogsPath}, func(signalPath string) bool {
		return strings.HasSuffix(path, signalPath)
	})
}
