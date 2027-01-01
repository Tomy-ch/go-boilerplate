package config

import (
	"net"
	"time"
)

// Realtime Delivery の table の固定名。環境ごとの識別子（RealtimeConfig.TableSuffix）を末尾に付けて使う。
const (
	realtimeEventLogTable      = "realtime_event_log"
	realtimeStreamTicketTable  = "realtime_stream_ticket"
	realtimeInstanceLeaseTable = "realtime_instance_lease"
)

// Config は、アプリケーション全体の設定をサブ設定ごとに束ねたルート設定です。
type Config struct {
	os            OperatingSystemConfig
	app           ApplicationConfig
	server        ServerConfig
	metrics       MetricsConfig
	observability ObservabilityConfig
	database      DatabaseConfig
	dbconnection  DBConnectionConfig
	security      SecurityConfig
	secureCookie  SecureCookieConfig
	worker        WorkerConfig
	consumerQueue ConsumerQueueConfig
	outbox        OutboxConfig
	auth          AuthConfig
	objectStorage ObjectStorageConfig
	realtime      RealtimeConfig
	endpoint      EndpointConfig
	localSignIn   LocalSignInConfig
}

// OperatingSystemConfig は、OS レベルの設定（タイムゾーン）を保持します。
type OperatingSystemConfig struct {
	env operatingSystemEnv
}

// ApplicationConfig は、アプリの識別情報・動作モード・シャットダウン制御の設定を保持します。
type ApplicationConfig struct {
	env applicationEnv
}

// ServerConfig は、HTTP サーバーの待ち受けアドレスと各種タイムアウトを保持します。
type ServerConfig struct {
	env serverEnv
}

// MetricsConfig は、メトリクスエンドポイントの待ち受け情報と認証情報を保持します。
type MetricsConfig struct {
	env metricsEnv
}

// ObservabilityConfig は、OTLP exporter 設定（trace/metric/log の送出先種別・プロトコル）と、
// DB クエリ引数マスク・監視対象ステータスコードの設定を保持します。
type ObservabilityConfig struct {
	env                 observabilityEnv
	targetStatusCodeSet map[int]bool
}

// DatabaseConfig は、データベースの接続情報とタイムアウト閾値を保持します。
type DatabaseConfig struct {
	env databaseEnv
}

// DBConnectionConfig は、データベース接続プールのサイズと寿命の設定を保持します。
type DBConnectionConfig struct {
	env dbConnectionEnv
}

// SecurityConfig は、CORS・許可 CIDR・セキュリティヘッダー等のセキュリティ設定を保持します。
type SecurityConfig struct {
	env  securityEnv
	cidr *net.IPNet
}

// SecureCookieConfig は、セキュアクッキーの属性（Secure / SameSite / Domain）の強制設定を保持します。
type SecureCookieConfig struct {
	env secureCookieEnv
}

// WorkerConfig は、worker engine の engine-core 設定（broker 非依存）を保持します。
type WorkerConfig struct {
	env workerEnv
}

// ConsumerQueueConfig は、worker が consume する broker（SQS 互換）の adapter 設定を保持します。
type ConsumerQueueConfig struct {
	env consumerQueueEnv
}

// OutboxConfig は、transactional outbox relay の設定を保持します。
type OutboxConfig struct {
	env outboxEnv
}

// AuthConfig は、access token（JWT）検証の設定を保持します。
type AuthConfig struct {
	env authEnv
}

// ObjectStorageConfig は、S3 互換オブジェクトストレージ（ローカルは Garage）の接続設定と
// アップロード上限を保持します。
type ObjectStorageConfig struct {
	env objectStorageEnv
}

// RealtimeConfig は、Realtime Delivery の store（DynamoDB 互換）と fan-out（SNS / SQS 互換）の接続設定を保持します。
type RealtimeConfig struct {
	env realtimeEnv
}

// EndpointConfig は、このアプリが接続する外部サービスの所在を保持します。
// いずれも空文字を取り得ます。空が何を意味するかは接続先ごとに異なるため、各アクセサに記します。
type EndpointConfig struct {
	env endpointEnv
}

// NewOperatingSystemConfig は、OSの設定を返します。
func NewOperatingSystemConfig(cfg Config) OperatingSystemConfig { return cfg.os }

// TimeZone は、OSのタイムゾーンを返します。
func (o OperatingSystemConfig) TimeZone() string { return o.env.Timezone }

// NewApplicationConfig は、アプリケーションの設定を返します。
func NewApplicationConfig(cfg Config) ApplicationConfig { return cfg.app }

// Env は、デプロイ環境ラベルを返します（自由値）。例: "local" / "staging" / "production"。
func (a ApplicationConfig) Env() string { return a.env.Env }

// Mode は、アプリの動作モードを返します（"development" / "production" のみ）。
func (a ApplicationConfig) Mode() string { return a.env.Mode }

// LogLevel は、ログ出力レベル（"debug" / "info" / "warn" / "error"）を返します。
func (a ApplicationConfig) LogLevel() string { return a.env.LogLevel }

// Name は、アプリケーションの名前を返します。
func (a ApplicationConfig) Name() string { return a.env.Name }

// ShutdownTimeout は、アプリケーションのシャットダウンタイムアウトを返します。
func (a ApplicationConfig) ShutdownTimeout() time.Duration { return a.env.ShutdownTimeout }

// IsProductionMode は、アプリケーションが本番環境モードかどうかを返します。
func (a ApplicationConfig) IsProductionMode() bool {
	return a.env.Mode == ProductionMode
}

// IsDevelopmentMode は、アプリケーションが開発環境モードかどうかを返します。
func (a ApplicationConfig) IsDevelopmentMode() bool {
	return a.env.Mode == DevelopmentMode
}

// NewServerConfig は、サーバーの設定を返します。
func NewServerConfig(cfg Config) ServerConfig { return cfg.server }

// Host は、サーバーがリッスンするホスト名を返します。
func (s ServerConfig) Host() string { return s.env.Host }

// Port は、サーバーがリッスンするポート番号を返します。
func (s ServerConfig) Port() int { return s.env.Port }

// ReadHeaderTimeout は、サーバーのヘッダー読み取りタイムアウトを返します。
func (s ServerConfig) ReadHeaderTimeout() time.Duration { return s.env.ReadHeaderTimeout }

// ReadTimeout は、サーバーの読み取りタイムアウトを返します。
func (s ServerConfig) ReadTimeout() time.Duration { return s.env.ReadTimeout }

// WriteTimeout は、サーバーの書き込みタイムアウトを返します。
func (s ServerConfig) WriteTimeout() time.Duration { return s.env.WriteTimeout }

// IdleTimeout は、サーバーのアイドルタイムアウトを返します。
func (s ServerConfig) IdleTimeout() time.Duration { return s.env.IdleTimeout }

// BodyLimitMB は、リクエストボディのサイズ上限を MB（10進, 1MB=1,000,000 byte）で返します。
func (s ServerConfig) BodyLimitMB() int { return s.env.BodyLimitMB }

// RequestTimeout は、REST リクエスト全体の deadline budget を返します（入口で1点設定し ctx で全層伝播）。
func (s ServerConfig) RequestTimeout() time.Duration { return s.env.RequestTimeout }

// NewMetricsConfig は、メトリクスの設定を返します。
func NewMetricsConfig(cfg Config) MetricsConfig { return cfg.metrics }

// Host は、メトリクスサーバーがリッスンするホスト名を返します。
func (m MetricsConfig) Host() string { return m.env.Host }

// Port は、メトリクスサーバーがリッスンするポート番号を返します。
func (m MetricsConfig) Port() int { return m.env.Port }

// UserName は、メトリクスサーバーの認証に使用するユーザー名を返します。
func (m MetricsConfig) UserName() string { return m.env.UserName }

// Password は、メトリクスサーバーの認証に使用するパスワードを返します。
func (m MetricsConfig) Password() string { return m.env.Password }

// NewObservabilityConfig は、可観測の設定を返します。
func NewObservabilityConfig(cfg Config) ObservabilityConfig { return cfg.observability }

// Enabled は、可観測が有効かどうかを返します。
func (o ObservabilityConfig) Enabled() bool {
	return o.TracesEnabled() || o.MetricsEnabled() || o.LogsEnabled()
}

// TracesExporter は、trace exporter の設定値をそのまま返します。
func (o ObservabilityConfig) TracesExporter() string { return o.env.TracesExporter }

// MetricsExporter は、metric exporter の設定値をそのまま返します。
func (o ObservabilityConfig) MetricsExporter() string { return o.env.MetricsExporter }

// LogsExporter は、log exporter の設定値をそのまま返します。
func (o ObservabilityConfig) LogsExporter() string { return o.env.LogsExporter }

// TracesEnabled は、trace exporter が有効値かどうかを返します。
func (o ObservabilityConfig) TracesEnabled() bool { return isActiveExporter(o.env.TracesExporter) }

// MetricsEnabled は、metric exporter が有効値かどうかを返します。
func (o ObservabilityConfig) MetricsEnabled() bool { return isActiveExporter(o.env.MetricsExporter) }

// LogsEnabled は、log exporter が有効値かどうかを返します。
func (o ObservabilityConfig) LogsEnabled() bool { return isActiveExporter(o.env.LogsExporter) }

// OTLPProtocol は、OTLP exporter のプロトコル（"http/protobuf" / "grpc"）を返します。
func (o ObservabilityConfig) OTLPProtocol() string { return o.env.OTLPProtocol }

// MaskedDBQueryArgs は、可観測モードでDBクエリの引数をマスクするかどうかを返します。
func (o ObservabilityConfig) MaskedDBQueryArgs() bool { return o.env.MaskedDBQueryArgs }

// IsTargetStatusCode は、HTTPステータスコードが可観測モードの監視対象かを返します。
func (o ObservabilityConfig) IsTargetStatusCode(code int) bool { return o.targetStatusCodeSet[code] }

// NewDatabaseConfig は、データベースの設定を返します。
func NewDatabaseConfig(cfg Config) DatabaseConfig { return cfg.database }

// Host は、データベースのホスト名を返します。
func (d DatabaseConfig) Host() string { return d.env.Host }

// Port は、データベースのポート番号を返します。
func (d DatabaseConfig) Port() int { return d.env.Port }

// User は、データベースのユーザー名を返します。
func (d DatabaseConfig) User() string { return d.env.User }

// Password は、データベースのパスワードを返します。
func (d DatabaseConfig) Password() string { return d.env.Password }

// DBName は、データベースの名前を返します。
func (d DatabaseConfig) DBName() string { return d.env.Name }

// SSLMode は、データベースのSSLモードを返します。
func (d DatabaseConfig) SSLMode() string { return d.env.SSLMode }

// PingTimeout は、データベースのpingタイムアウトを返します。
func (d DatabaseConfig) PingTimeout() time.Duration { return d.env.PingTimeout }

// SlowQueryWarnThreshold は、スロークエリ警告の閾値を返します。
//
// この値より長く実行されたクエリは警告レベルでログ出力されます。
// 0以下の値の場合、スロークエリ警告は無効になります。
func (d DatabaseConfig) SlowQueryWarnThreshold() time.Duration { return d.env.SlowQueryWarnThreshold }

// ExplainEnabled は、接続プールで PostgreSQL の実行計画を記録する設定が有効かを返します。
func (d DatabaseConfig) ExplainEnabled() bool { return d.env.ExplainEnabled }

// ExplainUntil は、実行計画の記録期限を返します。期限が未指定の場合はゼロ値を返します。
func (d DatabaseConfig) ExplainUntil() time.Time { return d.env.ExplainUntil }

// StatementTimeout は、SQL 文の実行時間上限を返します（0 なら DB かロールの既定に従う）。ctx を無視する runaway query の backstop。
func (d DatabaseConfig) StatementTimeout() time.Duration { return d.env.StatementTimeout }

// LockTimeout は、ロック獲得待ちの上限を返します（0 なら DB かロールの既定に従う）。長時間ロック待ちの backstop。
func (d DatabaseConfig) LockTimeout() time.Duration { return d.env.LockTimeout }

// TxMaxRetries は、トランザクションのリトライ最大試行回数を返します。
//
// serialization failure / deadlock 検出時の有限リトライ上限です。
// 0 以下の場合は実装側の既定値（3回）にフォールバックします。
func (d DatabaseConfig) TxMaxRetries() int { return d.env.TxMaxRetries }

// TxRetryBaseBackoff は、トランザクションリトライ backoff の初期値（指数 backoff の基準値）を返します。
// 0 以下の場合は実装側の既定値にフォールバックします。
func (d DatabaseConfig) TxRetryBaseBackoff() time.Duration { return d.env.TxRetryBaseBackoff }

// TxRetryMaxBackoff は、トランザクションリトライ backoff の上限値（1試行あたりの最大待機時間）を返します。
// 0 以下の場合は実装側の既定値にフォールバックします。
func (d DatabaseConfig) TxRetryMaxBackoff() time.Duration { return d.env.TxRetryMaxBackoff }

// NewDBConnectionConfig は、データベース接続の設定を返します。
func NewDBConnectionConfig(cfg Config) DBConnectionConfig { return cfg.dbconnection }

// MaxConns は、データベースの最大オープン接続数を返します。
func (c DBConnectionConfig) MaxConns() int32 { return c.env.MaxConns }

// MinConns は、pgxpool の最小プールサイズ（最小接続数）を返します。
func (c DBConnectionConfig) MinConns() int32 { return c.env.MinConns }

// MaxLifetime は、データベースの接続の最大寿命を返します。
func (c DBConnectionConfig) MaxLifetime() time.Duration { return c.env.MaxLifetime }

// MaxIdleTime は、データベースの接続の最大アイドル時間を返します。
func (c DBConnectionConfig) MaxIdleTime() time.Duration { return c.env.MaxIdleTime }

// NewSecurityConfig は、セキュリティの設定を返します。
func NewSecurityConfig(cfg Config) SecurityConfig { return cfg.security }

// AllowedOrigins は、CORSを許可するオリジンのリストを返します。
func (s SecurityConfig) AllowedOrigins() []string {
	return append([]string(nil), s.env.AllowedOrigins...)
}

// CIDR は、セキュリティ設定で使用されるCIDRを返します。
func (s SecurityConfig) CIDR() *net.IPNet { return cloneIPNet(s.cidr) }

// ContentTypeNosniff は、X-Content-Type-Optionsヘッダーの値を返します。
func (s SecurityConfig) ContentTypeNosniff() string { return s.env.ContentTypeNosniff }

// XFrameOptions は、X-Frame-Optionsヘッダーの値を返します。
func (s SecurityConfig) XFrameOptions() string { return s.env.XFrameOptions }

// HSTSMaxAge は、HSTSの最大年齢を返します。
func (s SecurityConfig) HSTSMaxAge() time.Duration { return s.env.HSTSMaxAge }

// HSTSExcludeSubdomains は、HSTSでサブドメインを除外するかどうかを返します。
func (s SecurityConfig) HSTSExcludeSubdomains() bool { return s.env.HSTSExcludeSubdomains }

// HSTSPreloadEnabled は、HSTSのプリロードが有効かどうかを返します。
func (s SecurityConfig) HSTSPreloadEnabled() bool { return s.env.HSTSPreloadEnabled }

// ReferrerPolicy は、Referrer-Policyヘッダーの値を返します。
func (s SecurityConfig) ReferrerPolicy() string { return s.env.ReferrerPolicy }

// CrossOriginResourcePolicy は、Cross-Origin-Resource-Policyヘッダーの値を返します。
// 空文字はヘッダーを出さないことを表します。
func (s SecurityConfig) CrossOriginResourcePolicy() string { return s.env.CrossOriginResourcePolicy }

// NewSecureCookieConfig は、セキュアクッキーの設定を返します。
func NewSecureCookieConfig(cfg Config) SecureCookieConfig { return cfg.secureCookie }

// Secure は、Secure 属性の強制設定を返します。nil は「上書きしない」ことを意味します。
func (s SecureCookieConfig) Secure() *bool {
	if s.env.Secure == nil {
		return nil
	}
	v := *s.env.Secure
	return &v
}

// SameSite は、SameSite 属性の強制設定を返します。空文字列は「上書きしない」ことを意味します。
func (s SecureCookieConfig) SameSite() string { return s.env.SameSite }

// Domain は、Domain 属性の強制設定を返します。空文字列は「上書きしない」ことを意味します。
func (s SecureCookieConfig) Domain() string { return s.env.Domain }

// NewWorkerConfig は、worker engine の設定を返します。
func NewWorkerConfig(cfg Config) WorkerConfig { return cfg.worker }

// Concurrency は、同時に Handle を実行する最大数を返します。
func (w WorkerConfig) Concurrency() int { return w.env.Concurrency }

// MaxInFlight は、受信済み・未確定の最大メッセージ数を返します。
func (w WorkerConfig) MaxInFlight() int { return w.env.MaxInFlight }

// BatchSize は、サーキットが Closed のときに 1 回の Receive で取得する最大件数を返します。
func (w WorkerConfig) BatchSize() int { return w.env.BatchSize }

// ExtendInterval は、Extend を呼ぶ周期を返します（0 以下で無効）。
func (w WorkerConfig) ExtendInterval() time.Duration { return w.env.ExtendInterval }

// DrainTimeout は、停止時に in-flight の完了を待つ上限を返します。
func (w WorkerConfig) DrainTimeout() time.Duration { return w.env.DrainTimeout }

// ReceiveCountWarnThreshold は、再配送回数の警告閾値を返します（0 以下で無効）。
func (w WorkerConfig) ReceiveCountWarnThreshold() int { return w.env.ReceiveCountWarnThreshold }

// CircuitFailureThreshold は、サーキットを Open にする連続失敗数を返します（0 以下で無効）。
func (w WorkerConfig) CircuitFailureThreshold() int { return w.env.CircuitFailureThreshold }

// CircuitOpenBackoffInitial は、Open の初回 cooldown を返します。
func (w WorkerConfig) CircuitOpenBackoffInitial() time.Duration {
	return w.env.CircuitOpenBackoffInitial
}

// CircuitOpenBackoffMax は、Open の cooldown 上限を返します。
func (w WorkerConfig) CircuitOpenBackoffMax() time.Duration { return w.env.CircuitOpenBackoffMax }

// CircuitHalfOpenProbe は、Half-open 時に試行する最大件数を返します。届いた全件が成功したときだけ Closed に戻ります。
func (w WorkerConfig) CircuitHalfOpenProbe() int { return w.env.CircuitHalfOpenProbe }

// HealthListenAddr は、liveness/readiness を公開する health listener の待ち受けアドレスを返します。
func (w WorkerConfig) HealthListenAddr() string { return w.env.HealthListenAddr }

// ProgressStaleAfter は、readiness 判定で「進捗なし」とみなすまでの時間を返します。
func (w WorkerConfig) ProgressStaleAfter() time.Duration { return w.env.ProgressStaleAfter }

// NackBackoffInitial は、retryable 失敗時の per-message 再配送 backoff の初回待機を返します。
func (w WorkerConfig) NackBackoffInitial() time.Duration { return w.env.NackBackoffInitial }

// NackBackoffMax は、per-message 再配送 backoff の上限を返します。
func (w WorkerConfig) NackBackoffMax() time.Duration { return w.env.NackBackoffMax }

// NewConsumerQueueConfig は、worker が consume する broker の adapter 設定を返します。
func NewConsumerQueueConfig(cfg Config) ConsumerQueueConfig { return cfg.consumerQueue }

// Region は、SQS の署名に用いるリージョンを返します。
func (c ConsumerQueueConfig) Region() string { return c.env.Region }

// URL は、consume 対象キューの URL を返します。
func (c ConsumerQueueConfig) URL() string { return c.env.URL }

// DLQURL は、滞留量の収集対象とする DLQ の URL を返します（空なら収集しません）。
func (c ConsumerQueueConfig) DLQURL() string { return c.env.DLQURL }

// AccessKeyID は、明示注入する静的資格情報のアクセスキー ID を返します（空なら chain へ委ねます）。
func (c ConsumerQueueConfig) AccessKeyID() string { return c.env.AccessKeyID }

// SecretAccessKey は、明示注入する静的資格情報のシークレットアクセスキーを返します（空なら chain へ委ねます）。
func (c ConsumerQueueConfig) SecretAccessKey() string { return c.env.SecretAccessKey }

// MaxMessages は、1 回の受信で取得する最大件数を返します。
func (c ConsumerQueueConfig) MaxMessages() int32 { return c.env.MaxMessages }

// WaitTimeSeconds は、long-poll の待機秒数を返します。
func (c ConsumerQueueConfig) WaitTimeSeconds() int32 { return c.env.WaitTimeSeconds }

// VisibilityTimeout は、受信メッセージの可視性タイムアウト秒数を返します。
func (c ConsumerQueueConfig) VisibilityTimeout() int32 { return c.env.VisibilityTimeout }

// NewOutboxConfig は、outbox relay の設定を返します。
func NewOutboxConfig(cfg Config) OutboxConfig { return cfg.outbox }

// Publisher は、publish 先の種別（"http" / "sqs"）を返します。
func (o OutboxConfig) Publisher() string { return o.env.Publisher }

// QueueRegion は、SQS の署名に用いるリージョンを返します。
func (o OutboxConfig) QueueRegion() string { return o.env.QueueRegion }

// QueueURL は、publish 先キューの URL を返します。
func (o OutboxConfig) QueueURL() string { return o.env.QueueURL }

// QueueAccessKeyID は、SQS の静的資格情報のアクセスキー ID を返します。
func (o OutboxConfig) QueueAccessKeyID() string { return o.env.QueueAccessKeyID }

// QueueSecretAccessKey は、SQS の静的資格情報のシークレットアクセスキーを返します。
func (o OutboxConfig) QueueSecretAccessKey() string { return o.env.QueueSecretAccessKey }

// PollInterval は、pending を捌き切った後に次 poll まで待機する時間を返します。
func (o OutboxConfig) PollInterval() time.Duration { return o.env.PollInterval }

// ErrorBackoff は、relay バッチがエラーを返した後に待機する時間を返します。
func (o OutboxConfig) ErrorBackoff() time.Duration { return o.env.ErrorBackoff }

// BatchSize は、1 回の poll で claim する pending 行数を返します。
func (o OutboxConfig) BatchSize() int { return o.env.BatchSize }

// NewAuthConfig は、認証（JWT 検証）の設定を返します。
func NewAuthConfig(cfg Config) AuthConfig { return cfg.auth }

// Issuer は、検証する iss クレームの期待値を返します。
func (a AuthConfig) Issuer() string { return a.env.Issuer }

// Audience は、検証する aud クレームの期待値を返します。
func (a AuthConfig) Audience() string { return a.env.Audience }

// AllowedAlgorithms は、許可する署名アルゴリズムの allowlist を返します。
func (a AuthConfig) AllowedAlgorithms() []string {
	return append([]string(nil), a.env.AllowedAlgorithms...)
}

// ClockSkew は、exp / nbf 検証時のクロックずれ許容幅を返します。
func (a AuthConfig) ClockSkew() time.Duration { return a.env.ClockSkew }

// JWKSCacheTTL は、取得した JWKS をキャッシュする期間を返します。
func (a AuthConfig) JWKSCacheTTL() time.Duration { return a.env.JWKSCacheTTL }

// DiscoveryTTL は、OIDC discovery 文書の再取得間隔を返します。
func (a AuthConfig) DiscoveryTTL() time.Duration { return a.env.JWKSDiscoveryTTL }

// UnknownKidCooldown は、未知 kid での JWKS 再取得の最小間隔を返します。
func (a AuthConfig) UnknownKidCooldown() time.Duration { return a.env.JWKSUnknownKIDCooldown }

// NewObjectStorageConfig は、オブジェクトストレージの設定を返します。
func NewObjectStorageConfig(cfg Config) ObjectStorageConfig { return cfg.objectStorage }

// Region は、署名に用いるリージョンを返します。
func (o ObjectStorageConfig) Region() string { return o.env.Region }

// Bucket は、オブジェクトを格納するバケット名を返します。
func (o ObjectStorageConfig) Bucket() string { return o.env.Bucket }

// AccessKeyID は、静的資格情報のアクセスキー ID を返します。
func (o ObjectStorageConfig) AccessKeyID() string { return o.env.AccessKeyID }

// SecretAccessKey は、静的資格情報のシークレットアクセスキーを返します。
func (o ObjectStorageConfig) SecretAccessKey() string { return o.env.SecretAccessKey }

// UsePathStyle は、path-style アクセスを使うかどうかを返します（Garage / MinIO は true）。
func (o ObjectStorageConfig) UsePathStyle() bool { return o.env.UsePathStyle }

// MaxUploadBytes は、アップロード可能な最大バイト数を返します。
// ServerConfig.BodyLimitMB（マルチパートのオーバーヘッドを含む）を上回る値を設定すると、
// グローバルな body limit が先に 413 を返すためこの上限は到達不能になります。
func (o ObjectStorageConfig) MaxUploadBytes() int64 { return o.env.MaxUploadBytes }

// NewRealtimeConfig は、Realtime Delivery の store の設定を返します。
func NewRealtimeConfig(cfg Config) RealtimeConfig { return cfg.realtime }

// Region は、署名に用いるリージョンを返します。
func (r RealtimeConfig) Region() string { return r.env.Region }

// TableSuffix は、table 名の末尾に付く環境識別子を返します。
func (r RealtimeConfig) TableSuffix() string { return r.env.TableSuffix }

// EventLogTable は、EventLog の table 名（realtime_event_log_<suffix>）を返します。
func (r RealtimeConfig) EventLogTable() string {
	return realtimeEventLogTable + "_" + r.env.TableSuffix
}

// StreamTicketTable は、StreamTicket の table 名（realtime_stream_ticket_<suffix>）を返します。
func (r RealtimeConfig) StreamTicketTable() string {
	return realtimeStreamTicketTable + "_" + r.env.TableSuffix
}

// InstanceLeaseTable は、InstanceLease の table 名（realtime_instance_lease_<suffix>）を返します。
func (r RealtimeConfig) InstanceLeaseTable() string {
	return realtimeInstanceLeaseTable + "_" + r.env.TableSuffix
}

// Topic は、wakeup と失効通知を載せる topic の識別子（AWS では ARN）を返します。空なら fan-out の配線は起動できません。
func (r RealtimeConfig) Topic() string { return r.env.Topic }

// QueuePrefix は、instance queue 名の先頭を返します。
func (r RealtimeConfig) QueuePrefix() string { return r.env.QueuePrefix }

// DLQ は、instance queue の redrive 先の識別子（AWS では ARN）を返します。空なら RedrivePolicy を付けません。
func (r RealtimeConfig) DLQ() string { return r.env.DLQ }

// AccessKeyID は、静的資格情報のアクセスキー ID を返します。
func (r RealtimeConfig) AccessKeyID() string { return r.env.AccessKeyID }

// SecretAccessKey は、静的資格情報のシークレットアクセスキーを返します。
func (r RealtimeConfig) SecretAccessKey() string { return r.env.SecretAccessKey }

// MaxConnections は、1 instance が同時に保持する SSE 接続数の上限を返します。
func (r RealtimeConfig) MaxConnections() int { return r.env.MaxConnections }

// ReplayConcurrency は、replay と catch-up が 1 instance で同時に走る本数の上限を返します。
func (r RealtimeConfig) ReplayConcurrency() int { return r.env.ReplayConcurrency }

// NewEndpointConfig は、接続先の設定を返します。
func NewEndpointConfig(cfg Config) EndpointConfig { return cfg.endpoint }

// OTLP は、OTLP exporter の送出先の土台になる URL を返します。exporter がすべて無効なら空でかまいません。
func (e EndpointConfig) OTLP() string { return e.env.OTLP }

// JWKS は、公開鍵の取得先を返します。空なら OIDC discovery で issuer から解決します。
func (e EndpointConfig) JWKS() string { return e.env.JWKS }

// ObjectStorage は、S3 互換エンドポイントを返します。空なら SDK 既定の解決に委ねます。
func (e EndpointConfig) ObjectStorage() string { return e.env.ObjectStorage }

// Realtime は、Realtime Delivery の store のエンドポイントを返します。空なら SDK 既定の解決に委ねます。
func (e EndpointConfig) Realtime() string { return e.env.Realtime }

// RealtimePubSub は、Realtime Delivery の fan-out（SNS / SQS 互換）のエンドポイントを返します。空なら SDK 既定の解決に委ねます。
func (e EndpointConfig) RealtimePubSub() string { return e.env.RealtimePubSub }

// Outbox は、PUBLISHER=http のときの送出先を返します。
func (e EndpointConfig) Outbox() string { return e.env.Outbox }

// OutboxQueue は、publish 端の SQS 互換エンドポイントを返します。空なら SDK 既定の解決に委ねます。
func (e EndpointConfig) OutboxQueue() string { return e.env.OutboxQueue }

// ConsumerQueue は、consume 端の SQS 互換エンドポイントを返します。空なら SDK 既定の解決に委ねます。
func (e EndpointConfig) ConsumerQueue() string { return e.env.ConsumerQueue }

// sample-api:begin

// ExchangeRate は、外部為替レートサービスのベース URL を返します。空ならこの機能を使いません。
func (e EndpointConfig) ExchangeRate() string { return e.env.ExchangeRate }

// sample-api:end
