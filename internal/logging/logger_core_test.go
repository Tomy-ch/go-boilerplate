package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

var (
	jsonPosition    = regexp.MustCompile(`"caller":"([^"]+)","msg":"([^"]+)"`)
	consolePosition = regexp.MustCompile(`\t(\S+\.go:\d+)\t(\S+\.go:\d+)`)
)

// sourceLine は、これを呼び出した行を、ログの caller と同じ表記で返します。
func sourceLine() string {
	_, file, line, _ := runtime.Caller(1)

	return filepath.Base(filepath.Dir(file)) + "/" + filepath.Base(file) + ":" + strconv.Itoa(line)
}

func infoThroughWrapper(l Logger, msg string) { l.CallerSkip(1).Info(context.Background(), msg) }

func infoThroughTwoWrappers(l Logger, msg string) { infoThroughWrapper(l.CallerSkip(1), msg) }

// logPositions は、呼び出した行を msg に入れたログを、レベルと派生の仕方を変えて出し、件数を返します。
func logPositions(l Logger) int {
	ctx := context.Background()

	l.Debug(ctx, sourceLine())
	l.Info(ctx, sourceLine())
	l.Warn(ctx, sourceLine())
	l.Error(ctx, sourceLine())
	l.Named("child").Info(ctx, sourceLine())
	infoThroughWrapper(l, sourceLine())
	infoThroughTwoWrappers(l.Named("child"), sourceLine())
	WithCore(l, zapcore.NewNopCore()).Info(ctx, sourceLine())
	infoThroughWrapper(WithCore(l, zapcore.NewNopCore()).Named("child"), sourceLine())

	return 9
}

// assertPositions は、pattern が拾う caller と msg の組が want 件あり、すべて同じ行を指すことを検証します。
func assertPositions(t *testing.T, pattern *regexp.Regexp, out string, want int) {
	t.Helper()

	got := pattern.FindAllStringSubmatch(out, -1)
	require.Len(t, got, want, out)
	for _, m := range got {
		assert.Equal(t, m[2], m[1])
	}
}

func Test_mustOpenSink(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解決可能なsinkはWriteSyncerを返す", func(t *testing.T) {
			t.Parallel()
			assert.NotNil(t, mustOpenSink("stdout"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未登録スキームのsinkはpanicする", func(t *testing.T) {
			t.Parallel()
			assert.Panics(t, func() { _ = mustOpenSink("bogus-scheme://x") })
		})
	})
}

func Test_buildLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定レベル以上のログを出力先へ書き込む", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewJSONEncoder(encoderConfig(zapcore.LowercaseLevelEncoder))
			l := buildLogger(enc, zapcore.AddSync(&buf), zapcore.InfoLevel, zapcore.ErrorLevel, true, nil)

			l.Info(context.Background(), "hello")
			assert.Contains(t, buf.String(), "hello")
		})

		t.Run("指定レベル未満のログは書き込まれない", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewJSONEncoder(encoderConfig(zapcore.LowercaseLevelEncoder))
			l := buildLogger(enc, zapcore.AddSync(&buf), zapcore.InfoLevel, zapcore.ErrorLevel, true, nil)

			l.Debug(context.Background(), "should not appear")
			assert.Empty(t, buf.String())
		})

		t.Run("json設定でErrorログのstacktraceが配列で出力される", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewJSONEncoder(encoderConfig(zapcore.LowercaseLevelEncoder))
			l := buildLogger(enc, zapcore.AddSync(&buf), zapcore.InfoLevel, zapcore.ErrorLevel, true, nil)
			l.Error(context.Background(), "simulated server error")

			var got map[string]any
			require.NoError(t, json.Unmarshal(bytes.TrimRight(buf.Bytes(), "\n"), &got))

			st, ok := got["stacktrace"]
			require.True(t, ok, "stacktrace key must exist")
			arr, ok := st.([]any)
			require.True(t, ok, "stacktrace must be JSON array, got %T", st)
			require.NotEmpty(t, arr)
		})

		t.Run("console設定ではstacktraceが改行付きの単一文字列として出力される", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewConsoleEncoder(encoderConfig(zapcore.CapitalColorLevelEncoder))
			l := buildLogger(enc, zapcore.AddSync(&buf), zapcore.DebugLevel, zapcore.ErrorLevel, false, nil)
			l.Error(context.Background(), "simulated server error")

			out := buf.String()
			require.Contains(t, out, "\n", "console output must keep newlines")
			require.NotContains(t, out, `"stacktrace":[`, "console output must not contain JSON array form of stack")
			assert.GreaterOrEqual(t, strings.Count(out, "\n"), 2)
		})
	})
}

func TestNewJSONLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON用Loggerを返す", func(t *testing.T) {
			t.Parallel()
			logger := NewJSONLogger(LevelInfo(), LevelError(), nil)
			require.NotNil(t, logger)
		})
	})
}

func TestNewConsoleLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("console用Loggerを返す", func(t *testing.T) {
			t.Parallel()
			logger := NewConsoleLogger(LevelDebug(), LevelWarn(), nil)
			require.NotNil(t, logger)
		})
	})
}

func Test_newJSONLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("小文字のレベルと配列のstacktraceを1行のJSONで書く", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			newJSONLogger(zapcore.AddSync(&buf), LevelInfo(), LevelError(), nil).Error(context.Background(), "失敗")

			var got struct {
				Level      string   `json:"level"`
				Stacktrace []string `json:"stacktrace"`
			}
			require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
			assert.Equal(t, "error", got.Level)
			assert.NotEmpty(t, got.Stacktrace)
		})

		t.Run("callerはレベルや派生の仕方によらずログを出した行を指す", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			want := logPositions(newJSONLogger(zapcore.AddSync(&buf), LevelDebug(), LevelError(), nil))

			assertPositions(t, jsonPosition, buf.String(), want)
		})
	})
}

func Test_newConsoleLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("自動のstacktraceは改行付きの文字列で明示の項目は配列で書く", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			newConsoleLogger(zapcore.AddSync(&buf), LevelInfo(), LevelError(), nil).Error(context.Background(), "失敗",
				Stacktrace(InternalStackTraceKey, xerrors.New("boom")))

			assert.Regexp(t, `"internal_stacktrace":\s*\["`, buf.String())
			assert.Regexp(t, `\n\S+\n\t\S+:\d+`, buf.String())
		})

		t.Run("callerはレベルや派生の仕方によらずログを出した行を指す", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			want := logPositions(newConsoleLogger(zapcore.AddSync(&buf), LevelDebug(), LevelError(), nil))

			assertPositions(t, consolePosition, buf.String(), want)
		})
	})
}

func Test_encoderConfig(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON/console共通のログキー名を返す", func(t *testing.T) {
			t.Parallel()

			cfg := encoderConfig(zapcore.LowercaseLevelEncoder)

			assert.Equal(t, "ts", cfg.TimeKey)
			assert.Equal(t, "level", cfg.LevelKey)
			assert.Equal(t, "logger", cfg.NameKey)
			assert.Equal(t, "caller", cfg.CallerKey)
			assert.Equal(t, "msg", cfg.MessageKey)
			assert.Equal(t, stacktraceKey, cfg.StacktraceKey)
		})

		t.Run("渡したencodeLevelがそのままレベルエンコーダに設定される", func(t *testing.T) {
			t.Parallel()

			called := false
			cfg := encoderConfig(func(zapcore.Level, zapcore.PrimitiveArrayEncoder) { called = true })

			require.NotNil(t, cfg.EncodeLevel)
			cfg.EncodeLevel(zapcore.InfoLevel, nil)
			assert.True(t, called)
		})

		t.Run("時刻はISO8601形式でエンコードされる", func(t *testing.T) {
			t.Parallel()

			cfg := encoderConfig(zapcore.LowercaseLevelEncoder)
			enc := zapcore.NewJSONEncoder(cfg)

			buf, err := enc.EncodeEntry(zapcore.Entry{
				Level:   zapcore.InfoLevel,
				Time:    time.Date(2026, time.July, 28, 9, 30, 0, 0, time.UTC),
				Message: "hello",
			}, nil)
			require.NoError(t, err)

			var got map[string]any
			require.NoError(t, json.Unmarshal(bytes.TrimRight(buf.Bytes(), "\n"), &got))
			assert.Equal(t, "2026-07-28T09:30:00.000Z", got["ts"])
			assert.Equal(t, "info", got["level"])
		})
	})
}
