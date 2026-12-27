package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// appendingCore は、受け取った項目に added を足して保持する core です。
type appendingCore struct {
	zapcore.Core

	added zap.Field
	got   []zap.Field
}

// Enabled は、すべてのレベルを有効にします。
func (*appendingCore) Enabled(zapcore.Level) bool { return true }

// Check は、自身を CheckedEntry に追加します。
func (c *appendingCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	return ce.AddCore(ent, c)
}

// Write は、受け取ったスライスへ直接 added を足します。
func (c *appendingCore) Write(_ zapcore.Entry, fs []zap.Field) error {
	fs = append(fs, c.added)
	c.got = fs

	return nil
}

// renderWithCore は、build が作る Logger に core を付けて同じログを出し、書かれた全文を core ごとに返します。
func renderWithCore(
	t *testing.T, build func(zapcore.WriteSyncer, Level, Level, TraceExtractor) Logger, cores ...LogCore,
) []string {
	t.Helper()

	ctx := t.Context()
	clock := fixedClock{at: time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)}
	rendered := make([]string, 0, len(cores))
	for _, core := range cores {
		var buf bytes.Buffer
		base, ok := build(zapcore.AddSync(&buf), LevelInfo(), LevelError(), nil).(*logger)
		require.True(t, ok)
		base.log = base.log.WithOptions(zap.WithClock(clock))

		l := WithCore(base, core)
		l.Info(ctx, "項目なし")
		l.Error(ctx, "項目と自動のstacktraceあり", String("key", "value"))
		rendered = append(rendered, buf.String())
	}

	return rendered
}

func TestWithCore(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("coreがnilなら元のLoggerをそのまま返す", func(t *testing.T) {
			t.Parallel()
			base := NewConsoleLogger(LevelDebug(), LevelError(), nil)
			got := WithCore(base, nil)
			assert.Same(t, base, got)
		})

		t.Run("coreを渡すと別のLoggerを返し追加coreへTeeされる", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
			extra := zapcore.NewCore(enc, zapcore.AddSync(&buf), zapcore.DebugLevel)

			base := NewConsoleLogger(LevelDebug(), LevelError(), nil)
			got := WithCore(base, extra)

			assert.NotSame(t, base, got)
			got.Info(context.Background(), "tee-test")
			assert.Contains(t, buf.String(), "tee-test")
		})

		t.Run("extractがTee後のLoggerへ伝播する", func(t *testing.T) {
			t.Parallel()

			base, called := newExtractSpyLogger(t)
			enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
			extra := zapcore.NewCore(enc, zapcore.AddSync(&bytes.Buffer{}), zapcore.DebugLevel)

			got, ok := WithCore(base, extra).(*logger)
			require.True(t, ok)
			require.NotNil(t, got.extract)
			got.extract(context.Background())
			assert.True(t, *called)
		})

		t.Run("追加coreは元Loggerの最小レベルでゲートされる", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
			// 追加 core 自体は Debug まで通すが、元 Logger は Info のため Debug はゲートされる。
			extra := zapcore.NewCore(enc, zapcore.AddSync(&buf), zapcore.DebugLevel)

			base := NewConsoleLogger(LevelInfo(), LevelError(), nil)
			got := WithCore(base, extra)

			got.Debug(context.Background(), "gated-out")
			assert.NotContains(t, buf.String(), "gated-out")

			got.Info(context.Background(), "passed")
			assert.Contains(t, buf.String(), "passed")
		})

		t.Run("追加core自身のレベル未満のログはゲートされ書き込まれない", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
			// 元 Logger は Debug のため tee は Info でも呼ばれるが、追加 core は Error 以上のみ有効。
			extra := zapcore.NewCore(enc, zapcore.AddSync(&buf), zapcore.ErrorLevel)

			base := NewConsoleLogger(LevelDebug(), LevelError(), nil)
			got := WithCore(base, extra)

			got.Info(context.Background(), "gated-info")
			assert.NotContains(t, buf.String(), "gated-info")

			got.Error(context.Background(), "passed-error")
			assert.Contains(t, buf.String(), "passed-error")
		})

		t.Run("元のcoreと追加のcoreの両方へ呼び出しのctxを渡す", func(t *testing.T) {
			t.Parallel()

			ctx := context.WithValue(t.Context(), callCtxKey{}, "呼び出し")
			baseCore, baseLogs := observer.New(zapcore.DebugLevel)
			extraCore, extraLogs := observer.New(zapcore.DebugLevel)
			WithCore(newLogger(zap.New(baseCore), nil), extraCore).Info(ctx, "msg", Int("n", 1))

			want := []zap.Field{zap.Int("n", 1), {Type: zapcore.SkipType, Interface: ctx}}
			require.Equal(t, 1, baseLogs.Len())
			require.Equal(t, 1, extraLogs.Len())
			assert.Equal(t, want, baseLogs.All()[0].Context)
			assert.Equal(t, want, extraLogs.All()[0].Context)
			assert.Same(t, ctx, baseLogs.All()[0].Context[1].Interface)
			assert.Same(t, ctx, extraLogs.All()[0].Context[1].Interface)
		})

		t.Run("coreがnilなら元のcoreへctxを渡さない", func(t *testing.T) {
			t.Parallel()

			baseCore, baseLogs := observer.New(zapcore.DebugLevel)
			WithCore(newLogger(zap.New(baseCore), nil), nil).Info(t.Context(), "msg", Int("n", 1))

			require.Equal(t, 1, baseLogs.Len())
			assert.Equal(t, []zap.Field{zap.Int("n", 1)}, baseLogs.All()[0].Context)
		})

		t.Run("coreごとに足した項目はほかのcoreへ混ざらない", func(t *testing.T) {
			t.Parallel()

			base := &appendingCore{Core: zapcore.NewNopCore(), added: zap.Int("base", 1)}
			extra := &appendingCore{Core: zapcore.NewNopCore(), added: zap.Int("extra", 2)}
			WithCore(newLogger(zap.New(base), nil), extra).Info(t.Context(), "msg", Int("a", 1), Int("b", 2))

			written := []zap.Field{zap.Int("a", 1), zap.Int("b", 2), {Type: zapcore.SkipType, Interface: t.Context()}}
			assert.Equal(t, append(slices.Clone(written), base.added), base.got)
			assert.Equal(t, append(slices.Clone(written), extra.added), extra.got)
		})

		t.Run("coreを足してもJSONの出力は変わらない", func(t *testing.T) {
			t.Parallel()

			got := renderWithCore(t, newJSONLogger, nil, zapcore.NewNopCore())

			assert.Contains(t, got[0], "項目なし")
			assert.Contains(t, got[0], "項目と自動のstacktraceあり")
			assert.Contains(t, got[0], `"key":"value"`)
			assert.Contains(t, got[0], `"stacktrace":["go-boilerplate/internal/logging.renderWithCore",`)
			assert.Equal(t, got[0], got[1])
		})

		t.Run("coreを足してもconsoleの出力は変わらない", func(t *testing.T) {
			t.Parallel()

			got := renderWithCore(t, newConsoleLogger, nil, zapcore.NewNopCore())

			assert.Contains(t, got[0], "項目なし")
			assert.Contains(t, got[0], "項目と自動のstacktraceあり")
			assert.Contains(t, got[0], "{\"key\": \"value\"}\ngo-boilerplate/internal/logging.renderWithCore\n")
			assert.Equal(t, got[0], got[1])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("logger以外のLogger実装はゲートできず受け取った値をそのまま返す", func(t *testing.T) {
			t.Parallel()

			other := &struct{ Logger }{NewConsoleLogger(LevelDebug(), LevelError(), nil)}
			enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
			extra := zapcore.NewCore(enc, zapcore.AddSync(&bytes.Buffer{}), zapcore.DebugLevel)

			assert.Same(t, other, WithCore(other, extra))
		})
	})
}

func Test_levelGatedCore_Check(t *testing.T) {
	t.Parallel()

	newGatedCore := func(t *testing.T) (levelGatedCore, *bytes.Buffer) {
		t.Helper()
		var buf bytes.Buffer
		enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
		inner := zapcore.NewCore(enc, zapcore.AddSync(&buf), zapcore.DebugLevel)
		return levelGatedCore{Core: inner, min: zapcore.WarnLevel}, &buf
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("min以上のレベルは自身をCheckedEntryへ追加し書き込みへ到達する", func(t *testing.T) {
			t.Parallel()

			gated, buf := newGatedCore(t)
			ce := gated.Check(zapcore.Entry{Level: zapcore.ErrorLevel, Message: "hi"}, nil)

			require.NotNil(t, ce)
			ce.Write()
			assert.Contains(t, buf.String(), "hi")
		})

		t.Run("min未満のレベルは追加せず受け取ったCheckedEntryをそのまま返す", func(t *testing.T) {
			t.Parallel()

			gated, buf := newGatedCore(t)
			entry := zapcore.Entry{Level: zapcore.InfoLevel, Message: "hi"}
			received := (*zapcore.CheckedEntry)(nil).AddCore(entry, zapcore.NewNopCore())

			got := gated.Check(entry, received)

			require.Same(t, received, got)
			got.Write()
			assert.Empty(t, buf.String())
		})
	})
}

func Test_levelGatedCore_With(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("minを保持しつつ内側coreへフィールドを伝播した新coreを返す", func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
			inner := zapcore.NewCore(enc, zapcore.AddSync(&buf), zapcore.DebugLevel)
			gated := levelGatedCore{Core: inner, min: zapcore.WarnLevel}

			got := gated.With([]zapcore.Field{zap.String("svc", "demo")})

			gc, ok := got.(levelGatedCore)
			require.True(t, ok)
			assert.Equal(t, zapcore.WarnLevel, gc.min)
			assert.False(t, gc.Enabled(zapcore.InfoLevel))
			assert.True(t, gc.Enabled(zapcore.WarnLevel))

			require.NoError(t, gc.Write(zapcore.Entry{Level: zapcore.WarnLevel, Message: "hi"}, nil))
			var m map[string]any
			require.NoError(t, json.Unmarshal(bytes.TrimRight(buf.Bytes(), "\n"), &m))
			assert.Equal(t, "demo", m["svc"])
		})
	})
}

func Test_levelGatedCore_Enabled(t *testing.T) {
	t.Parallel()

	newCore := func(t *testing.T, innerLevel, gateLevel zapcore.Level) levelGatedCore {
		t.Helper()
		enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{MessageKey: "msg"})
		inner := zapcore.NewCore(enc, zapcore.AddSync(&bytes.Buffer{}), innerLevel)
		return levelGatedCore{Core: inner, min: gateLevel}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("min以上かつ内側coreも有効なレベルはtrueを返す", func(t *testing.T) {
			t.Parallel()
			gated := newCore(t, zapcore.DebugLevel, zapcore.WarnLevel)
			assert.True(t, gated.Enabled(zapcore.WarnLevel))
		})

		t.Run("min未満のレベルは内側coreが有効でもfalseを返す", func(t *testing.T) {
			t.Parallel()
			gated := newCore(t, zapcore.DebugLevel, zapcore.WarnLevel)
			assert.False(t, gated.Enabled(zapcore.InfoLevel))
		})

		t.Run("min以上でも内側coreが無効ならfalseを返す", func(t *testing.T) {
			t.Parallel()
			gated := newCore(t, zapcore.ErrorLevel, zapcore.WarnLevel)
			assert.False(t, gated.Enabled(zapcore.WarnLevel))
		})
	})
}
