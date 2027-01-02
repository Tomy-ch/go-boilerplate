package config

import (
	"fmt"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"
)

var (
	// errInvalidConfig は、コンフィグ設定に関するエラーを表します。
	errInvalidConfig = xerrors.Wrap(apperror.ErrInvalidArgument, "config error")
	// ErrInvalidAppMode は、無効なアプリケーションモードに関するエラーを表します。
	ErrInvalidAppMode = xerrors.Wrap(
		errInvalidConfig,
		fmt.Sprintf("invalid app mode, must be one of %s or %s", DevelopmentMode, ProductionMode),
	)
	// ErrInvalidLogLevel は、無効なログレベルに関するエラーを表します。
	ErrInvalidLogLevel = xerrors.Wrap(
		errInvalidConfig,
		fmt.Sprintf(
			"invalid log level, must be one of %s, %s, %s or %s",
			LogLevelDebug, LogLevelInfo, LogLevelWarn, LogLevelError,
		),
	)
	// ErrInvalidPortRange は、無効なポート範囲に関するエラーを表します。
	ErrInvalidPortRange = xerrors.Wrap(
		errInvalidConfig,
		fmt.Sprintf("invalid port range, must be between %d and %d", MinPort, MaxPort),
	)
	// ErrEmptyAllowedOrigins は、許可されたオリジンが空であってはならないことを示すエラーです。
	ErrEmptyAllowedOrigins = xerrors.Wrap(errInvalidConfig, "allowed origins must not be empty")
	// ErrHTTPOnlyAllowedForLocalhost は、HTTP スキームが localhost（127.0.0.1 含む）以外のオリジンに使用されたことを示す検証エラーです。
	ErrHTTPOnlyAllowedForLocalhost = xerrors.Wrap(
		errInvalidConfig,
		"http only localhost is allowed",
	)
	// ErrWildcardOriginNotProduction は、production モードで CORS 許可オリジンにワイルドカードが
	// 指定されたことを示す検証エラーです。
	ErrWildcardOriginNotProduction = xerrors.Wrap(
		errInvalidConfig,
		"wildcard allowed origin is not permitted in production mode",
	)
	// ErrFailedToLoadEnvFile は、埋め込み env ファイルの読み込みに失敗したことを示すエラーです。
	ErrFailedToLoadEnvFile = xerrors.Wrap(
		errInvalidConfig,
		"failed to load env file",
	)
	// ErrFailedToParseEnvFile は、埋め込み env ファイルの内容を解釈できないことを示すエラーです。
	ErrFailedToParseEnvFile = xerrors.Wrap(
		errInvalidConfig,
		"failed to parse the embedded env file",
	)
	// ErrInvalidTimeZone は、OS_TZ が IANA タイムゾーン名でないことを示すエラーです。
	ErrInvalidTimeZone = xerrors.Wrap(
		errInvalidConfig,
		"invalid time zone, OS_TZ must be an IANA time zone name",
	)
	// ErrFailedToParseConfig は、環境変数のパースに失敗したことを示すエラーです。
	ErrFailedToParseConfig = xerrors.Wrap(
		errInvalidConfig,
		"failed to parse environment variables",
	)
	// ErrInvalidReadHeaderTimeout は、ReadHeaderTimeoutが0以下であることを示すエラーです。
	ErrInvalidReadHeaderTimeout = xerrors.Wrap(
		errInvalidConfig,
		"invalid read header timeout, must be greater than 0",
	)
	// ErrInvalidReadTimeout は、ReadTimeoutが0以下であることを示すエラーです。
	ErrInvalidReadTimeout = xerrors.Wrap(
		errInvalidConfig,
		"invalid read timeout, must be greater than 0",
	)
	// ErrInvalidWriteTimeout は、WriteTimeoutが0以下であることを示すエラーです。
	ErrInvalidWriteTimeout = xerrors.Wrap(
		errInvalidConfig,
		"invalid write timeout, must be greater than 0",
	)
	// ErrInvalidIdleTimeout は、IdleTimeoutが0以下であることを示すエラーです。
	ErrInvalidIdleTimeout = xerrors.Wrap(
		errInvalidConfig,
		"invalid idle timeout, must be greater than 0",
	)
	// ErrReadHeaderTimeoutExceedsReadTimeout は、ReadHeaderTimeoutがReadTimeoutを超えていることを示すエラーです。
	ErrReadHeaderTimeoutExceedsReadTimeout = xerrors.Wrap(
		errInvalidConfig,
		"read header timeout exceeds read timeout",
	)
	// ErrWriteTimeoutBelowRequestTimeout は、WriteTimeout が RequestTimeout（per-request deadline budget）未満であることを示すエラーです。
	// net/http の WriteTimeout が RequestTimeout より短いと、deadline budget が発火する前に WriteTimeout が先に切断するため、
	// budget による制御が実質無効化されます。WriteTimeout は必ず RequestTimeout を超える値を設定してください。
	ErrWriteTimeoutBelowRequestTimeout = xerrors.Wrap(
		errInvalidConfig,
		"write timeout must be greater than or equal to request timeout",
	)
	// ErrShutdownTimeoutBelowRequestTimeout は、graceful shutdown 猶予（APP_SHUTDOWN_TIMEOUT）が
	// per-request deadline budget（SERVER_REQUEST_TIMEOUT）を下回っていることを示すエラーです。
	// SHUTDOWN_TIMEOUT < REQUEST_TIMEOUT だと、SIGTERM 受信時に drain がまだ予算内のリクエストを
	// 猶予切れで切断します。
	ErrShutdownTimeoutBelowRequestTimeout = xerrors.Wrap(
		errInvalidConfig,
		"shutdown timeout must be greater than or equal to request timeout",
	)
	// ErrBodyLimitBelowMaxUploadBytes は、リクエストボディ上限（SERVER_BODY_LIMIT_MB）が
	// アップロード上限（OBJECT_STORAGE_MAX_UPLOAD_BYTES）以下であることを示すエラーです。
	// ボディ上限は Pre ミドルウェアとして全リクエストへ先に適用されるため、これを下回るとアップロード
	// 上限に達する前に 413 が返り、エンドポイント側の上限が到達不能になります。マルチパートの
	// オーバーヘッド分の余裕も必要です。
	ErrBodyLimitBelowMaxUploadBytes = xerrors.Wrap(
		errInvalidConfig,
		"server body limit must be greater than object storage max upload bytes",
	)
	// ErrInvalidMetricsPortRange は、メトリクスサーバーの無効なポート範囲に関するエラーを表します。
	ErrInvalidMetricsPortRange = xerrors.Wrap(
		errInvalidConfig,
		fmt.Sprintf("invalid metrics port range, must be between %d and %d", MinPort, MaxPort),
	)
	// ErrInvalidDBPortRange は、データベースの無効なポート範囲に関するエラーを表します。
	ErrInvalidDBPortRange = xerrors.Wrap(
		errInvalidConfig,
		fmt.Sprintf("invalid database port range, must be between %d and %d", MinPort, MaxPort),
	)
	// ErrInvalidDBHost は、データベースのホストが、単独のホスト名でも IP アドレスでもないことを示すエラーです。
	ErrInvalidDBHost = xerrors.Wrap(
		errInvalidConfig,
		"invalid database host, DB_HOST must be a host name or an IP address without brackets or a port",
	)
	// ErrInvalidDBUser は、データベースのユーザー名が空であることを示すエラーです。
	ErrInvalidDBUser = xerrors.Wrap(
		errInvalidConfig,
		"invalid database user, DB_USER must not be empty",
	)
	// ErrInvalidDBName は、データベース名が空か、'/'・'@'・'=' のどれかを含むことを示すエラーです。
	ErrInvalidDBName = xerrors.Wrap(
		errInvalidConfig,
		"invalid database name, DB_NAME must not be empty or contain '/', '@' or '='",
	)
	// ErrInvalidDBPingTimeout は、データベースの無効なPingタイムアウトに関するエラーを表します。
	ErrInvalidDBPingTimeout = xerrors.Wrap(
		errInvalidConfig,
		"invalid database ping timeout, must be greater than 0",
	)
	// ErrInvalidSlowQueryWarnThreshold は、無効なスロークエリ警告閾値に関するエラーを表します。
	ErrInvalidSlowQueryWarnThreshold = xerrors.Wrap(
		errInvalidConfig,
		"invalid slow query warn threshold, must be greater than or equal to 0",
	)
	// ErrInvalidDBStatementTimeout は、StatementTimeout が負か、1ms 未満の端数を持つことを示すエラーです。
	ErrInvalidDBStatementTimeout = xerrors.Wrap(
		errInvalidConfig,
		"invalid database statement timeout, must be 0 or a positive whole number of milliseconds",
	)
	// ErrInvalidDBLockTimeout は、LockTimeout が負か、1ms 未満の端数を持つことを示すエラーです。
	ErrInvalidDBLockTimeout = xerrors.Wrap(
		errInvalidConfig,
		"invalid database lock timeout, must be 0 or a positive whole number of milliseconds",
	)
	// ErrInvalidExceedMaxConns は、MinConns が MaxConns を超えていることを示すエラーです。コネクションプールの最小接続数は最大接続数以下でなければなりません。
	ErrInvalidExceedMaxConns = xerrors.Wrap(
		errInvalidConfig,
		"invalid database max connections, min connections must be less than or equal to max connections",
	)
	// ErrFailedToParseCIDR は、CIDRのパースに失敗したことを示すエラーです。
	ErrFailedToParseCIDR = xerrors.Wrap(
		errInvalidConfig,
		"failed to parse CIDR, SECURITY_CIDR must be in CIDR notation",
	)
	// ErrEmbeddedEnvMismatch は、production モードなのに非本番の env がバイナリへ埋め込まれている（materialize-env 忘れ）ことを示すエラーです。
	ErrEmbeddedEnvMismatch = xerrors.Wrap(
		errInvalidConfig,
		"embedded env is non-production while running in production mode; run make materialize-env before building",
	)
)
