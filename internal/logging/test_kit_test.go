package logging

import (
	"context"
	"regexp"
	"testing"
	"time"

	"go-boilerplate/internal/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewTestLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("メソッドチェーンと出力でpanicしないLoggerを返す", func(t *testing.T) {
			t.Parallel()

			lg := NewTestLogger(t)

			require.NotPanics(t, func() {
				lg.Named("test").CallerSkip(1).Info(context.Background(), "message", String("key", "value"))
			})
		})
	})
}

func TestNewObservedTestLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("出力を捕捉するLoggerと観測ログを返す", func(t *testing.T) {
			t.Parallel()

			lg, observed := NewObservedTestLogger(t)
			require.NotNil(t, lg)
			require.NotNil(t, observed)

			lg.Info(context.Background(), "hello", String("key", "value"))

			logs := observed.All()
			require.Len(t, logs, 1)
			assert.Equal(t, "hello", logs[0].Message)
		})
	})
}

func TestNewObservedTestLoggerWithCaller(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("caller情報付きで出力を捕捉するLoggerと観測ログを返す", func(t *testing.T) {
			t.Parallel()

			lg, observed := NewObservedTestLoggerWithCaller(t)
			require.NotNil(t, lg)
			require.NotNil(t, observed)

			lg.Info(context.Background(), "hello", String("key", "value"))

			logs := observed.All()
			require.Len(t, logs, 1)
			assert.Equal(t, "hello", logs[0].Message)
			assert.True(t, logs[0].Caller.Defined)
		})
	})
}

func TestNewTestLogFieldBuilder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("MockConfig由来のobsCfg/osCfgを保持するBuilderを返す", func(t *testing.T) {
			t.Parallel()

			cfg := config.MockConfigForTest(t)
			osCfg := config.NewOperatingSystemConfig(cfg)
			obsCfg := config.NewObservabilityConfig(cfg)

			actual := NewTestLogFieldBuilder(t)

			expected := &logFieldBuilder{
				obsCfg: obsCfg,
				osCfg:  osCfg,
			}
			assert.Equal(t, expected, actual)
		})
	})
}

func TestNewJSONTestLogger(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した時刻とレベルでJSONの行を書き溜める", func(t *testing.T) {
			t.Parallel()

			lg, out := NewJSONTestLogger(t, LevelInfo(), LevelError(), nil, time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC))
			lg.Debug(context.Background(), "debug")
			lg.Info(context.Background(), "first")
			lg.Info(context.Background(), "second")

			got := regexp.MustCompile(`caller="[^"]+"`).ReplaceAllString(RenderJSONLog(t, out()), "caller")
			const head = "level=\"info\"\nts=\"2026-01-02T03:04:05.000Z\"\ncaller\n"
			assert.Equal(t, head+"msg=\"first\"\n---\n"+head+"msg=\"second\"\n---\n", got)
		})
	})
}

func TestRenderJSONLog(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーの順と重複と数値の表記を保って描画する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "b=9223372036854775807\na={\"y\":1,\"x\":2}\nb=1.50\n---\nc=\"1\"\n---\n",
				RenderJSONLog(t, `{"b":9223372036854775807,"a":{"y":1,"x":2},"b":1.50}`+"\n"+`{"c":"1"}`+"\n"))
		})

		t.Run("項目の欠落を差分として示す", func(t *testing.T) {
			t.Parallel()

			assert.NotEqual(t, RenderJSONLog(t, `{"a":1,"b":2}`), RenderJSONLog(t, `{"a":1}`))
		})

		t.Run("項目の順の入れ替わりを差分として示す", func(t *testing.T) {
			t.Parallel()

			assert.NotEqual(t, RenderJSONLog(t, `{"a":1,"b":2}`), RenderJSONLog(t, `{"b":2,"a":1}`))
		})
	})
}

func Test_renderJSONLine(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1つのオブジェクトを項目ごとの行で返す", func(t *testing.T) {
			t.Parallel()

			got, err := renderJSONLine(`{"a":1,"b":"x"}` + "\n")

			require.NoError(t, err)
			assert.Equal(t, "a=1\nb=\"x\"\n", got)
		})

		t.Run("キーに含まれる改行を項目の区切りと区別する", func(t *testing.T) {
			t.Parallel()

			got, err := renderJSONLine(`{"a=1\nb":2}`)

			require.NoError(t, err)
			assert.Equal(t, `a=1\nb=2`+"\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オブジェクトで始まらない行はエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := renderJSONLine(`[1]`)
			require.Error(t, err)
		})

		t.Run("閉じ括弧の無い行はエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := renderJSONLine(`{"a":1`)
			require.Error(t, err)
		})

		t.Run("後ろに余分な内容のある行はエラーを返す", func(t *testing.T) {
			t.Parallel()

			_, err := renderJSONLine(`{"a":1} trailing`)
			require.Error(t, err)
		})
	})
}

func Test_fixedClock_Now(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("固定した時刻を返し続ける", func(t *testing.T) {
			t.Parallel()

			at := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
			clock := fixedClock{at: at}

			assert.Equal(t, at, clock.Now())
			assert.Equal(t, at, clock.Now())
		})
	})
}

func Test_fixedClock_NewTicker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した間隔で発火するTickerを返す", func(t *testing.T) {
			t.Parallel()

			ticker := fixedClock{}.NewTicker(time.Millisecond)
			defer ticker.Stop()

			assert.False(t, (<-ticker.C).IsZero())
		})
	})
}
