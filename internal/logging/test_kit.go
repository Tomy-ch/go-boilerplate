package logging

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest"
	"go.uber.org/zap/zaptest/observer"
)

var (
	errNotJSONObject  = xerrors.New("オブジェクトで始まらない")
	errTrailingOutput = xerrors.New("オブジェクトの後に余分な内容がある")
)

// fixedClock は、常に同じ時刻を返す zapcore.Clock です。
type fixedClock struct {
	at time.Time
}

// NewTestLogger は、テスト用のLoggerインスタンスを生成します。
func NewTestLogger(t *testing.T) Logger {
	t.Helper()
	return newLogger(zaptest.NewLogger(t), nil)
}

// NewObservedTestLogger は、出力を捕捉できるテスト用 Logger と観測ログを返します。
func NewObservedTestLogger(t *testing.T) (Logger, *observer.ObservedLogs) {
	t.Helper()
	core, observed := observer.New(zapcore.DebugLevel)
	return newLogger(zap.New(core), nil), observed
}

// NewObservedTestLoggerWithCaller は、caller 情報付きで出力を捕捉できるテスト用 Logger と観測ログを返します。
func NewObservedTestLoggerWithCaller(t *testing.T) (Logger, *observer.ObservedLogs) {
	t.Helper()
	core, observed := observer.New(zapcore.DebugLevel)
	return newLogger(zap.New(core, zap.AddCaller()), nil), observed
}

// NewJSONTestLogger は、NewJSONLogger と同じ構成で書き先だけをバッファに替えた Logger と、書かれた全文を返す関数を返します。
// 時刻は at に固定します。全文を返す関数は、書き込みがすべて終わってから呼びます。
func NewJSONTestLogger(
	t *testing.T, level, stacktraceLevel Level, extract TraceExtractor, at time.Time,
) (Logger, func() string) {
	t.Helper()

	buf := &bytes.Buffer{}
	l, ok := newJSONLogger(zapcore.Lock(zapcore.AddSync(buf)), level, stacktraceLevel, extract).(*logger)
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
		rendered, err := renderJSONLine(line)
		require.NoError(t, err)
		b.WriteString(rendered + "---\n")
	}

	return b.String()
}

func renderJSONLine(line string) (string, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	begin, err := dec.Token()
	if err != nil {
		return "", err
	}
	if begin != json.Delim('{') {
		return "", errNotJSONObject
	}

	var b strings.Builder
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return "", err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return "", err
		}
		quoted := fmt.Sprintf("%q", key)
		fmt.Fprintf(&b, "%s=%s\n", quoted[1:len(quoted)-1], value)
	}
	if _, err := dec.Token(); err != nil {
		return "", err
	}
	if _, err := dec.Token(); !xerrors.Is(err, io.EOF) {
		return "", errTrailingOutput
	}

	return b.String(), nil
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
