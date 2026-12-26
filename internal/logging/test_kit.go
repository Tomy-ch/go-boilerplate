package logging

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/config"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest"
	"go.uber.org/zap/zaptest/observer"
)

// fixedClock は、常に同じ時刻を返す zapcore.Clock です。
type fixedClock struct {
	at time.Time
}

// NewTestLogger は、テスト用のLoggerインスタンスを生成します。
func NewTestLogger(t *testing.T) Logger {
	t.Helper()
	return &logger{log: zaptest.NewLogger(t)}
}

// NewObservedTestLogger は、出力を捕捉できるテスト用 Logger と観測ログを返します。
func NewObservedTestLogger(t *testing.T) (Logger, *observer.ObservedLogs) {
	t.Helper()
	core, observed := observer.New(zapcore.DebugLevel)
	return &logger{log: zap.New(core)}, observed
}

// NewObservedTestLoggerWithCaller は、caller 情報付きで出力を捕捉できるテスト用 Logger と観測ログを返します。
func NewObservedTestLoggerWithCaller(t *testing.T) (Logger, *observer.ObservedLogs) {
	t.Helper()
	core, observed := observer.New(zapcore.DebugLevel)
	return &logger{log: zap.New(core, zap.AddCaller())}, observed
}

// NewJSONTestLogger は、NewJSONLogger と同じ構成で書き先だけをバッファに替えた Logger と、書かれた全文を返す関数を返します。
// 時刻は at に固定します。
func NewJSONTestLogger(
	t *testing.T, level, stacktraceLevel Level, extract TraceExtractor, at time.Time,
) (Logger, func() string) {
	t.Helper()

	buf := &bytes.Buffer{}
	enc := zapcore.NewJSONEncoder(encoderConfig(zapcore.LowercaseLevelEncoder))
	l, ok := buildLogger(enc, zapcore.AddSync(buf), level.zl, stacktraceLevel.zl, true, extract).(*logger)
	require.True(t, ok)
	l.log = l.log.WithOptions(zap.WithClock(fixedClock{at: at}))

	return l, buf.String
}

// RenderJSONLog は、JSON ログの各行を「キー=値」へ、現れた順のまま 1 項目 1 行で描画します。
// map へ復号すると失われるキーの順と重複、数値の表記を保ちます。
func RenderJSONLog(t *testing.T, out string) string {
	t.Helper()

	var b strings.Builder
	for line := range strings.Lines(out) {
		dec := json.NewDecoder(strings.NewReader(line))
		_, err := dec.Token()
		require.NoError(t, err)
		for dec.More() {
			key, err := dec.Token()
			require.NoError(t, err)
			var value json.RawMessage
			require.NoError(t, dec.Decode(&value))
			fmt.Fprintf(&b, "%v=%s\n", key, value)
		}
		b.WriteString("---\n")
	}

	return b.String()
}

// Now は、固定した時刻を返します。
func (c fixedClock) Now() time.Time { return c.at }

// NewTicker は、実時間の Ticker を返します。
func (fixedClock) NewTicker(d time.Duration) *time.Ticker { return time.NewTicker(d) }

// NewTestLogFieldBuilder は、テスト用のLogFieldBuilderインスタンスを生成します。
func NewTestLogFieldBuilder(t *testing.T) LogFieldBuilder {
	t.Helper()

	cfg := config.MockConfigForTest(t)
	osCfg := config.NewOperatingSystemConfig(cfg)
	obsCfg := config.NewObservabilityConfig(cfg)
	return NewLogFields(obsCfg, osCfg)
}
