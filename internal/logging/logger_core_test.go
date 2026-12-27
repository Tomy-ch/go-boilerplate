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

// consoleEntry は、console の 1 行からレベル、caller、msg を取り出します。
var consoleEntry = regexp.MustCompile(`(?m)^\S+\t\x1b\[\d+m([A-Z]+)\x1b\[0m\t(?:child\t)?(\S+)\t(.+)$`)

// loggedEntry は、出力から取り出した 1 件のログです。
type loggedEntry struct {
	Level  string `json:"level"`
	Caller string `json:"caller"`
	Msg    string `json:"msg"`
}

// sourceLine は、これを呼び出した行を、ログの caller と同じ表記で返します。
func sourceLine() string {
	_, file, line, _ := runtime.Caller(1)

	return filepath.Base(filepath.Dir(file)) + "/" + filepath.Base(file) + ":" + strconv.Itoa(line)
}

func infoThroughWrapper(l Logger, msg string) { l.CallerSkip(1).Info(context.Background(), msg) }

func infoThroughTwoWrappers(l Logger, msg string) { infoThroughWrapper(l.CallerSkip(1), msg) }

// logPositions は、レベルと派生の仕方を変えて、呼び出した行と経路の名前を msg に入れたログを出します。
func logPositions(l Logger) {
	ctx := context.Background()

	l.Debug(ctx, sourceLine()+" debug")
	l.Info(ctx, sourceLine()+" info")
	l.Warn(ctx, sourceLine()+" warn")
	l.Error(ctx, sourceLine()+" error")
	l.Named("child").Info(ctx, sourceLine()+" named")
	infoThroughWrapper(l, sourceLine()+" wrapper")
	infoThroughTwoWrappers(l.Named("child"), sourceLine()+" two wrappers")
	WithCore(l, zapcore.NewNopCore()).Info(ctx, sourceLine()+" core")
	infoThroughWrapper(WithCore(l, zapcore.NewNopCore()).Named("child"), sourceLine()+" core wrapper")
}

// assertPositions は、logPositions の全経路が 1 件ずつ期待するレベルで出て、caller がログを出した行を指すことを検証します。
func assertPositions(t *testing.T, got []loggedEntry) {
	t.Helper()

	routes := make([]string, 0, len(got))
	for _, e := range got {
		line, route, ok := strings.Cut(e.Msg, " ")
		require.True(t, ok, e.Msg)
		assert.Equal(t, line, e.Caller, route)
		routes = append(routes, strings.ToLower(e.Level)+": "+route)
	}
	assert.Equal(t, []string{
		"debug: debug", "info: info", "warn: warn", "error: error", "info: named",
		"info: wrapper", "info: two wrappers", "info: core", "info: core wrapper",
	}, routes)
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
			logPositions(newJSONLogger(zapcore.AddSync(&buf), LevelDebug(), LevelError(), nil))

			var got []loggedEntry
			for dec := json.NewDecoder(&buf); dec.More(); {
				var e loggedEntry
				require.NoError(t, dec.Decode(&e))
				got = append(got, e)
			}
			assertPositions(t, got)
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
			logPositions(newConsoleLogger(zapcore.AddSync(&buf), LevelDebug(), LevelError(), nil))

			matches := consoleEntry.FindAllStringSubmatch(buf.String(), -1)
			got := make([]loggedEntry, 0, len(matches))
			for _, m := range matches {
				got = append(got, loggedEntry{Level: m[1], Caller: m[2], Msg: m[3]})
			}
			assertPositions(t, got)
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
