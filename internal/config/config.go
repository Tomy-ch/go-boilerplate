// Package config は、アプリケーションの設定を管理します。
package config

import (
	"math"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/caarlos0/env/v11"
)

// exporterNone は、送出を明示的に無効化する exporter 値。
const exporterNone = "none"

var hostNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// New は、環境変数から設定を読み込み、埋め込まれた env との組み合わせも含めて検証したうえで Config を構築して返します。
// 型変換の失敗、値の範囲・相互整合性の違反、CIDR の解析失敗のいずれでもエラーを返します。
func New() (Config, error) {
	cfg, err := env.ParseAs[Loader]()
	if err != nil {
		return Config{}, newParseConfigError(err)
	}

	if err := validateConfig(cfg); err != nil {
		return Config{}, err
	}

	if err := validateLocalSignIn(cfg, embeddedAppEnv); err != nil {
		return Config{}, err
	}

	cidr, err := parseCIDR(cfg.Security.CIDR)
	if err != nil {
		return Config{}, err
	}

	return buildConfig(cfg, cidr), nil
}

// buildConfig は、入力から Config を組み立てます。入力の検証はしません。
// 引数が持つスライスとポインタは複製するため、組み立てた後に引数を書き換えても Config は変わりません。
func buildConfig(cfg Loader, cidr *net.IPNet) Config {
	observability := cfg.Observability
	observability.TargetStatusCodes = nil

	security := cfg.Security
	security.AllowedOrigins = slices.Clone(security.AllowedOrigins)
	security.CIDR = ""

	secureCookie := cfg.SecureCookie
	if secureCookie.Secure != nil {
		secureCookie.Secure = new(*secureCookie.Secure)
	}

	auth := cfg.Auth
	auth.AllowedAlgorithms = slices.Clone(auth.AllowedAlgorithms)

	return Config{
		localSignIn: buildLocalSignInConfig(cfg.LocalSignIn),
		os:          OperatingSystemConfig{env: cfg.OS},
		app:         ApplicationConfig{env: cfg.App},
		server:      ServerConfig{env: cfg.Server},
		metrics:     MetricsConfig{env: cfg.Metrics},
		observability: ObservabilityConfig{
			env:                 observability,
			targetStatusCodeSet: buildStatusCodeSet(cfg.Observability.TargetStatusCodes),
		},
		database:      DatabaseConfig{env: cfg.Database},
		dbconnection:  DBConnectionConfig{env: cfg.DBConnection},
		security:      SecurityConfig{env: security, cidr: cloneIPNet(cidr)},
		secureCookie:  SecureCookieConfig{env: secureCookie},
		worker:        WorkerConfig{env: cfg.Worker},
		consumerQueue: ConsumerQueueConfig{env: cfg.ConsumerQueue},
		outbox:        OutboxConfig{env: cfg.Outbox},
		auth:          AuthConfig{env: auth},
		objectStorage: ObjectStorageConfig{env: cfg.ObjectStorage},
		realtime:      RealtimeConfig{env: cfg.Realtime},
		endpoint:      EndpointConfig{env: cfg.Endpoint},
	}
}

// validateConfig は、Loaderの内容を検証します。
func validateConfig(cfg Loader) error {
	if err := validateApplicationConfig(cfg.App); err != nil {
		return err
	}

	if err := validateServerConfig(cfg.Server); err != nil {
		return err
	}

	if err := validateMetricsConfig(cfg.Metrics); err != nil {
		return err
	}

	if err := validateDatabaseConfig(cfg.Database); err != nil {
		return err
	}
	if err := validateExplainConfig(cfg.App.Env, cfg.Database, time.Now()); err != nil {
		return err
	}

	if err := validateDBConnectionConfig(cfg.DBConnection); err != nil {
		return err
	}

	if err := validateSecurityConfig(cfg.Security, cfg.App); err != nil {
		return err
	}

	if err := validateEmbeddedEnv(cfg.App); err != nil {
		return err
	}

	return nil
}

// validateEmbeddedEnv は、production モードで、バイナリに焼き込まれた env の APP_ENV が非本番なら
// ErrEmbeddedEnvMismatch を返します。deny 型なので未知の環境ラベルは通し、development モードは検査しません
// （何を防ぐ検査かは env/README.md「Notes」の Embedded-env provenance guard）。
func validateEmbeddedEnv(appCfg applicationEnv) error {
	if appCfg.Mode != ProductionMode {
		return nil
	}

	switch embeddedAppEnv {
	case EnvLocal, EnvCI, EnvTest, EnvDast, EnvDevelopment, "":
		return ErrEmbeddedEnvMismatch
	default:
		return nil
	}
}

// validateApplicationConfig は、アプリケーション設定を検証します。
func validateApplicationConfig(appCfg applicationEnv) error {
	if appCfg.Mode != DevelopmentMode && appCfg.Mode != ProductionMode {
		return ErrInvalidAppMode
	}
	switch appCfg.LogLevel {
	case LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError:
	default:
		return ErrInvalidLogLevel
	}
	return nil
}

// validatePortRange は、ポート番号が許容範囲内かを検証します。
func validatePortRange(port int, outOfRangeErr error) error {
	if port < MinPort || MaxPort < port {
		return outOfRangeErr
	}
	return nil
}

// validateServerConfig は、サーバー設定を検証します。
func validateServerConfig(srvCfg serverEnv) error {
	if err := validatePortRange(srvCfg.Port, ErrInvalidPortRange); err != nil {
		return err
	}

	if srvCfg.ReadHeaderTimeout <= 0 {
		return ErrInvalidReadHeaderTimeout
	}

	if srvCfg.ReadTimeout <= 0 {
		return ErrInvalidReadTimeout
	}

	if srvCfg.WriteTimeout <= 0 {
		return ErrInvalidWriteTimeout
	}

	if srvCfg.IdleTimeout <= 0 {
		return ErrInvalidIdleTimeout
	}

	if srvCfg.ReadHeaderTimeout > srvCfg.ReadTimeout {
		return ErrReadHeaderTimeoutExceedsReadTimeout
	}

	if srvCfg.WriteTimeout < srvCfg.RequestTimeout {
		return ErrWriteTimeoutBelowRequestTimeout
	}
	return nil
}

// validateMetricsConfig は、メトリクスサーバーのポート番号が有効範囲内であることを検証します。
func validateMetricsConfig(metricsCfg metricsEnv) error {
	return validatePortRange(metricsCfg.Port, ErrInvalidMetricsPortRange)
}

// ValidateServerShutdown は、graceful shutdown 猶予が処理中リクエストの予算を下回らないことを検証します。
// 値の妥当性ルールは config の責務だが、この制約は HTTP サーバーを組むプロセスにのみ意味を持つため、
// New() では全プロファイル共通に走らせない。
func ValidateServerShutdown(appCfg ApplicationConfig, srvCfg ServerConfig) error {
	return validateServerShutdown(appCfg.ShutdownTimeout(), srvCfg.RequestTimeout())
}

// validateServerShutdown は、shutdown >= request を検証します。
func validateServerShutdown(shutdown, request time.Duration) error {
	if shutdown < request {
		return ErrShutdownTimeoutBelowRequestTimeout
	}
	return nil
}

// ValidateUploadBodyLimit は、リクエストボディ上限がアップロード上限を上回ることを検証します。
// ValidateServerShutdown と同じ理由で、New() では走らせない。
func ValidateUploadBodyLimit(srvCfg ServerConfig, objCfg ObjectStorageConfig) error {
	return validateUploadBodyLimit(srvCfg.BodyLimitMB(), objCfg.MaxUploadBytes())
}

// validateUploadBodyLimit は、bodyLimitMB をバイト換算した値が maxUploadBytes を上回ることを検証します。
// マルチパートのオーバーヘッド分をどれだけ積むかは運用判断のため、ここでは等値も不可とするだけに留めます。
func validateUploadBodyLimit(bodyLimitMB int, maxUploadBytes int64) error {
	if int64(bodyLimitMB)*BytesPerMB <= maxUploadBytes {
		return ErrBodyLimitBelowMaxUploadBytes
	}
	return nil
}

func validateExplainConfig(appEnv string, dbCfg databaseEnv, now time.Time) error {
	if !dbCfg.ExplainEnabled {
		return nil
	}
	if !slices.Contains([]string{EnvLocal, EnvCI, EnvTest, EnvDevelopment, EnvStaging, EnvProduction}, appEnv) {
		return xerrors.Wrap(errInvalidConfig, "DB_EXPLAIN_ENABLED is not supported in this APP_ENV")
	}
	if dbCfg.ExplainUntil == "" {
		if appEnv == EnvProduction {
			return xerrors.Wrap(errInvalidConfig, "DB_EXPLAIN_UNTIL is required when DB_EXPLAIN_ENABLED is true in prd")
		}
		return nil
	}
	until, err := time.Parse(time.RFC3339, dbCfg.ExplainUntil)
	if err != nil {
		return xerrors.Wrap(errInvalidConfig, "DB_EXPLAIN_UNTIL must be an RFC 3339 timestamp")
	}
	remaining := until.Sub(now)
	if remaining <= 0 {
		return nil
	}
	if remaining > time.Hour {
		return xerrors.Wrap(errInvalidConfig, "DB_EXPLAIN_UNTIL must be no more than one hour ahead")
	}
	threshold := dbCfg.SlowQueryWarnThreshold
	if threshold < time.Millisecond || threshold > math.MaxInt32*time.Millisecond || threshold%time.Millisecond != 0 {
		return xerrors.Wrap(
			errInvalidConfig,
			"DB_SLOW_QUERY_WARN_THRESHOLD must be a whole number of milliseconds in [1, 2147483647] in timed explain mode",
		)
	}
	return nil
}

// validateDatabaseConfig は、データベース設定を検証します。
func validateDatabaseConfig(dbCfg databaseEnv) error {
	if err := validatePortRange(dbCfg.Port, ErrInvalidDBPortRange); err != nil {
		return err
	}
	if !isHostNameOrIP(dbCfg.Host) {
		return ErrInvalidDBHost
	}
	if dbCfg.User == "" {
		return ErrInvalidDBUser
	}
	if dbCfg.Name == "" || strings.ContainsAny(dbCfg.Name, "/@=") {
		return ErrInvalidDBName
	}
	if dbCfg.PingTimeout <= 0 {
		return ErrInvalidDBPingTimeout
	}
	if dbCfg.SlowQueryWarnThreshold < 0 {
		return ErrInvalidSlowQueryWarnThreshold
	}
	if dbCfg.StatementTimeout < 0 || dbCfg.StatementTimeout%time.Millisecond != 0 {
		return ErrInvalidDBStatementTimeout
	}
	if dbCfg.LockTimeout < 0 || dbCfg.LockTimeout%time.Millisecond != 0 {
		return ErrInvalidDBLockTimeout
	}
	return nil
}

func isHostNameOrIP(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return hostNamePattern.MatchString(host)
	}
	return addr.Zone() == "" || hostNamePattern.MatchString(addr.Zone())
}

// validateDBConnectionConfig は、データベース接続設定を検証します。
func validateDBConnectionConfig(dbConnCfg dbConnectionEnv) error {
	if dbConnCfg.MinConns > dbConnCfg.MaxConns {
		return ErrInvalidExceedMaxConns
	}
	return nil
}

// validateSecurityConfig は、セキュリティ設定を検証します。
//
// ワイルドカードの許可オリジンを production モードで拒否するのは、url.Parse がこれを scheme 無しの
// 相対参照として受理し、下の HTTP 判定にも掛からないためです（env/README.md「Notes」の
// Wildcard origin guard）。
func validateSecurityConfig(secCfg securityEnv, appCfg applicationEnv) error {
	if len(secCfg.AllowedOrigins) == 0 {
		return ErrEmptyAllowedOrigins
	}

	for _, origin := range secCfg.AllowedOrigins {
		if origin == WildcardOrigin {
			if appCfg.Mode == ProductionMode {
				return ErrWildcardOriginNotProduction
			}
			continue
		}

		parsedURL, err := url.Parse(origin)
		if err != nil {
			return ErrHTTPOnlyAllowedForLocalhost
		}
		// スキームは url.Parse で小文字正規化されるが、念のため EqualFold で大小無視判定する。
		if strings.EqualFold(parsedURL.Scheme, "http") &&
			parsedURL.Hostname() != "localhost" && parsedURL.Hostname() != "127.0.0.1" {
			return ErrHTTPOnlyAllowedForLocalhost
		}
	}

	return nil
}

// parseCIDR は、CIDR 文字列を *net.IPNet へ解析します。解析が検証を兼ねる（parse, don't validate）ので
// validateConfig には CIDR の検査を置きません。
func parseCIDR(s string) (*net.IPNet, error) {
	_, cidr, err := net.ParseCIDR(s)
	if err != nil {
		return nil, ErrFailedToParseCIDR
	}
	return cidr, nil
}

func cloneIPNet(n *net.IPNet) *net.IPNet {
	if n == nil {
		return nil
	}
	return &net.IPNet{IP: slices.Clone(n.IP), Mask: slices.Clone(n.Mask)}
}

// buildStatusCodeSet は、HTTPステータスコードのセットを構築します。
func buildStatusCodeSet(codes []int) map[int]bool {
	m := make(map[int]bool, len(codes))
	for _, code := range codes {
		m[code] = true
	}
	return m
}

// isActiveExporter は、exporter 指定が送出を行う有効値かどうかを返します。
// 空文字（未設定）と "none" は無効（送出しない）とみなします。
func isActiveExporter(v string) bool {
	return v != "" && !strings.EqualFold(v, exporterNone)
}
