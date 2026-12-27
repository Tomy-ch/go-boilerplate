package logging

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// callCtxKey は、呼び出しの ctx を見分けるための値のキーです。
type callCtxKey struct{}

// newExtractSpyLogger は、extract の呼び出しを記録する logger と呼び出し有無のフラグを返すテストヘルパーです。
func newExtractSpyLogger(t *testing.T) (*logger, *bool) {
	t.Helper()

	called := false
	return &logger{
		log: zap.NewNop(),
		extract: func(context.Context) (string, string, bool) {
			called = true
			return "t", "s", true
		},
	}, &called
}

func Test_newLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("出力メソッド自身の1段だけを飛ばし相関IDの抽出を引き継ぐ", func(t *testing.T) {
			t.Parallel()

			core, logs := observer.New(zapcore.DebugLevel)
			extract := func(context.Context) (string, string, bool) { return "t", "s", true }
			newLogger(zap.New(core, zap.AddCaller()), extract).Info(context.Background(), sourceLine())

			require.Equal(t, 1, logs.Len())
			entry := logs.All()[0]
			assert.Equal(t, entry.Message, entry.Caller.TrimmedPath())
			assert.Equal(t, map[string]any{"trace_id": "t", "span_id": "s"}, entry.ContextMap())
		})
	})
}

func Test_logger_CallerSkip(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("AddCallerSkipオプション適用済みのLoggerを返す", func(t *testing.T) {
			t.Parallel()

			log := zap.NewNop()
			baseLogger := &logger{log: log}

			skip := 3
			expected := &logger{
				log: log.WithOptions(zap.AddCallerSkip(skip)),
			}
			actual := baseLogger.CallerSkip(skip)
			assert.Equal(t, expected, actual)
		})

		t.Run("extractがCallerSkip後のLoggerへ伝播する", func(t *testing.T) {
			t.Parallel()

			base, called := newExtractSpyLogger(t)

			child, ok := base.CallerSkip(1).(*logger)
			require.True(t, ok)
			require.NotNil(t, child.extract)
			child.extract(context.Background())
			assert.True(t, *called)
		})
	})
}

func Test_logger_Named(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Named適用済みのLoggerを返す", func(t *testing.T) {
			t.Parallel()

			log := zap.NewNop()
			baseLogger := &logger{log: log}
			name := "testLogger"

			expected := &logger{
				log: log.Named(name),
			}
			actual := baseLogger.Named(name)
			assert.Equal(t, expected, actual)
		})

		t.Run("extractが子Loggerへ伝播する", func(t *testing.T) {
			t.Parallel()

			base, called := newExtractSpyLogger(t)

			child, ok := base.Named("child").(*logger)
			require.True(t, ok)
			require.NotNil(t, child.extract)
			child.extract(context.Background())
			assert.True(t, *called)
		})
	})
}

// newBufLogger は、書き込み内容を検証可能なバッファ付き logger を生成する。
func newBufLogger() (*logger, *bytes.Buffer) {
	var buf bytes.Buffer
	enc := zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig())
	core := zapcore.NewCore(enc, zapcore.AddSync(&buf), zapcore.DebugLevel)
	return &logger{log: zap.New(core)}, &buf
}

func Test_logger_Debug(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Debugレベルでメッセージとフィールドが出力される", func(t *testing.T) {
			t.Parallel()

			l, buf := newBufLogger()
			l.Debug(context.Background(), "debug message", String("key", "value"))

			out := buf.String()
			assert.Contains(t, out, "debug message")
			assert.Contains(t, out, "key")
			assert.Contains(t, out, "value")
		})
	})
}

func Test_logger_Info(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Infoレベルでメッセージとフィールドが出力される", func(t *testing.T) {
			t.Parallel()

			l, buf := newBufLogger()
			l.Info(context.Background(), "info message", String("key", "value"))

			out := buf.String()
			assert.Contains(t, out, "info message")
			assert.Contains(t, out, "key")
			assert.Contains(t, out, "value")
		})
	})
}

func Test_logger_Warn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Warnレベルでメッセージとフィールドが出力される", func(t *testing.T) {
			t.Parallel()

			l, buf := newBufLogger()
			l.Warn(context.Background(), "warn message", String("key", "value"))

			out := buf.String()
			assert.Contains(t, out, "warn message")
			assert.Contains(t, out, "key")
			assert.Contains(t, out, "value")
		})
	})
}

func Test_logger_Error(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Errorレベルでメッセージとフィールドが出力される", func(t *testing.T) {
			t.Parallel()

			l, buf := newBufLogger()
			l.Error(context.Background(), "error message", String("key", "value"))

			out := buf.String()
			assert.Contains(t, out, "error message")
			assert.Contains(t, out, "key")
			assert.Contains(t, out, "value")
		})
	})
}

func Test_logger_fieldsForWrite(t *testing.T) {
	t.Parallel()

	extract := func(context.Context) (string, string, bool) { return "t", "s", true }
	want := []zap.Field{zap.String("trace_id", "t"), zap.String("span_id", "s"), zap.Int("n", 1)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追加のcoreが無ければctxの項目を足さない", func(t *testing.T) {
			t.Parallel()

			l := newLogger(zap.NewNop(), extract)

			assert.Equal(t, want, l.fieldsForWrite(t.Context(), []*Field{Int("n", 1)}))
		})

		t.Run("extractorが無いか無効を返すとtraceの項目を足さない", func(t *testing.T) {
			t.Parallel()

			invalid := func(context.Context) (string, string, bool) { return "t", "s", false }
			fields := []*Field{Int("n", 1)}

			assert.Equal(t, want[2:], newLogger(zap.NewNop(), nil).fieldsForWrite(t.Context(), fields))
			assert.Equal(t, want[2:], newLogger(zap.NewNop(), invalid).fieldsForWrite(t.Context(), fields))
		})

		t.Run("呼び出しの項目が無くてもtraceの項目を足す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, want[:2], newLogger(zap.NewNop(), extract).fieldsForWrite(t.Context(), nil))
		})

		t.Run("ゼロ値のFieldは鍵が空のnullとして書く", func(t *testing.T) {
			t.Parallel()

			got := newLogger(zap.NewNop(), nil).fieldsForWrite(t.Context(), []*Field{{}})

			assert.Equal(t, []zap.Field{zap.Any("", nil)}, got)
		})

		t.Run("ctxがnilなら値がnilのままの項目を足す", func(t *testing.T) {
			t.Parallel()

			var nilCtx context.Context
			l, ok := WithCore(newLogger(zap.NewNop(), nil), zapcore.NewNopCore()).(*logger)
			require.True(t, ok)

			assert.Equal(t, []zap.Field{{Type: zapcore.SkipType}}, l.fieldsForWrite(nilCtx, nil))
		})

		t.Run("coreが項目を足してもほかのcoreと配列を共有しない", func(t *testing.T) {
			t.Parallel()

			l, ok := WithCore(newLogger(zap.NewNop(), nil), zapcore.NewNopCore()).(*logger)
			require.True(t, ok)

			got := l.fieldsForWrite(t.Context(), []*Field{Int("n", 1)})

			assert.Zero(t, cap(got)-len(got))
		})

		t.Run("Anyに渡したポインタはtraceの抽出より後に読む", func(t *testing.T) {
			t.Parallel()

			n := 1
			l := newLogger(zap.NewNop(), func(context.Context) (string, string, bool) {
				n = 2

				return "", "", false
			})

			assert.Equal(t, []zap.Field{zap.Int("n", 2)}, l.fieldsForWrite(t.Context(), []*Field{Any("n", &n)}))
		})

		t.Run("追加のcoreがあれば派生したLoggerでも呼び出しのctxを末尾に1つ足す", func(t *testing.T) {
			t.Parallel()

			ctx := context.WithValue(t.Context(), callCtxKey{}, "呼び出し")
			l, ok := WithCore(newLogger(zap.NewNop(), extract), zapcore.NewNopCore()).Named("child").CallerSkip(1).(*logger)
			require.True(t, ok)

			got := l.fieldsForWrite(ctx, []*Field{Int("n", 1)})

			require.Len(t, got, len(want)+1)
			assert.Equal(t, want, got[:len(want)])
			assert.Equal(t, zapcore.SkipType, got[len(want)].Type)
			assert.Equal(t, ctx, got[len(want)].Interface)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilのFieldを渡すとpanicする", func(t *testing.T) {
			t.Parallel()

			l := newLogger(zap.NewNop(), nil)

			assert.Panics(t, func() { l.fieldsForWrite(t.Context(), []*Field{nil}) })
		})
	})
}
