package provider

import (
	"net/url"
	"slices"
	"strconv"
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
	errInvalidOTLPProtocol = xerrors.New("OBS_OTLP_PROTOCOL must be http/protobuf (the default when empty) or grpc")
	errInvalidOTLPEndpoint = xerrors.New(
		"ENDPOINT_OTLP must be a base URL of the form http(s)://host[:port][/path] while an OBS_*_EXPORTER is otlp",
	)
	errOTLPEndpointHasUnsentParts = xerrors.New(
		"ENDPOINT_OTLP must not carry user info, a query, or a fragment, because they are never sent " +
			"(authentication belongs in the OpenTelemetry Collector)",
	)
	errOTLPEndpointHasSignalPath = xerrors.New(
		"ENDPOINT_OTLP must not end with /v1/traces, /v1/metrics, or /v1/logs (it is appended for each signal)",
	)
)

var (
	tracesSignal = otlpSignal{
		exporterEnv: "OBS_TRACES_EXPORTER", path: otlpTracesPath,
		enabled: config.ObservabilityConfig.TracesEnabled, exporter: config.ObservabilityConfig.TracesExporter,
	}
	metricsSignal = otlpSignal{
		exporterEnv: "OBS_METRICS_EXPORTER", path: otlpMetricsPath,
		enabled: config.ObservabilityConfig.MetricsEnabled, exporter: config.ObservabilityConfig.MetricsExporter,
	}
	logsSignal = otlpSignal{
		exporterEnv: "OBS_LOGS_EXPORTER", path: otlpLogsPath,
		enabled: config.ObservabilityConfig.LogsEnabled, exporter: config.ObservabilityConfig.LogsExporter,
	}
)

type otlpSignal struct {
	exporterEnv string
	path        string
	enabled     func(config.ObservabilityConfig) bool
	exporter    func(config.ObservabilityConfig) string
}

// validateOTLP は、有効な信号のどれかが送出できない設定ならエラーを返します。
// どの Provider も、グローバル登録や送出の goroutine を始める前に呼びます。
func validateOTLP(obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig) error {
	for _, signal := range []otlpSignal{tracesSignal, metricsSignal, logsSignal} {
		if !signal.enabled(obsCfg) {
			continue
		}
		if _, err := signal.endpoint(obsCfg, epCfg); err != nil {
			return err
		}
	}

	return nil
}

// endpoint は、有効な信号の送信先を、exporter の WithEndpointURL に渡す形で返します。
// WithEndpointURL はパスを補わないので、HTTP では信号のパスまで含めます。
// URL は資格情報を含み得るため、エラーに設定値や url.Parse のエラーを含めません。
func (s otlpSignal) endpoint(obsCfg config.ObservabilityConfig, epCfg config.EndpointConfig) (string, error) {
	if !strings.EqualFold(s.exporter(obsCfg), exporterOTLP) {
		return "", xerrors.Wrap(errInvalidExporter, s.exporterEnv)
	}

	protocol := obsCfg.OTLPProtocol()
	if protocol != protocolGRPC && protocol != protocolHTTP && protocol != "" {
		return "", errInvalidOTLPProtocol
	}

	base, err := url.Parse(epCfg.OTLP())
	if err != nil {
		return "", errInvalidOTLPEndpoint
	}
	if base.User != nil || base.ForceQuery || base.RawQuery != "" || strings.Contains(epCfg.OTLP(), "#") {
		return "", errOTLPEndpointHasUnsentParts
	}
	if !isHTTPBase(base) {
		return "", errInvalidOTLPEndpoint
	}

	if protocol == protocolGRPC {
		return base.String(), nil
	}

	base = base.JoinPath()
	if hasSignalPath(base.EscapedPath()) {
		return "", errOTLPEndpointHasSignalPath
	}

	return base.JoinPath(s.path).String(), nil //nolint:gosec // path に入るのは、このファイルの定数だけ
}

func isHTTPBase(u *url.URL) bool {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() == "" {
		return true
	}

	port, err := strconv.Atoi(u.Port())

	return err == nil && config.MinPort <= port && port <= config.MaxPort
}

func hasSignalPath(escapedPath string) bool {
	segments := strings.Split(strings.TrimRight(escapedPath, "/"), "/")
	for i, segment := range segments {
		if decoded, err := url.PathUnescape(segment); err == nil {
			segments[i] = url.PathEscape(decoded)
		}
	}
	path := strings.Join(segments, "/")

	return slices.ContainsFunc([]string{otlpTracesPath, otlpMetricsPath, otlpLogsPath}, func(signalPath string) bool {
		return strings.HasSuffix(path, signalPath)
	})
}
