package logging

import (
	"fmt"
	"math"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const testKey = "key"

// tracedError は、詳細の書式で決まった複数行を返すエラーです。
type tracedError struct{}

// Error は、要約を返します。
func (tracedError) Error() string { return "要約" }

// Format は、%+v のときだけスタックトレースを足して書き出します。
func (e tracedError) Format(s fmt.State, verb rune) {
	_, _ = fmt.Fprint(s, e.Error())
	if verb == 'v' && s.Flag('+') {
		_, _ = fmt.Fprint(s, "\nframe\n\t/path/to/file.go:10")
	}
}

// writtenField は、core へ渡す直前の形に直した 1 項目を返します。
func writtenField(t *testing.T, f *Field) zap.Field {
	t.Helper()

	got := newLogger(zap.NewNop(), nil).fieldsForWrite(t.Context(), []*Field{f})
	require.Len(t, got, 1)

	return got[0]
}

func TestString(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の項目を書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.String(testKey, "string"), writtenField(t, String(testKey, "string")))
		})
	})
}

func TestStrings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列の配列の項目を書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Strings(testKey, []string{"one", "two"}), writtenField(t, Strings(testKey, []string{"one", "two"})))
		})

		t.Run("nilは空の配列の項目として書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Strings(testKey, nil), writtenField(t, Strings(testKey, nil)))
		})
	})
}

func TestInt(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("整数の項目を書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Int(testKey, 42), writtenField(t, Int(testKey, 42)))
		})
	})
}

func TestInt64(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("64ビット整数の項目を書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Int64(testKey, math.MaxInt64), writtenField(t, Int64(testKey, math.MaxInt64)))
		})
	})
}

func TestFloat64(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("浮動小数点数の項目を書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Float64(testKey, 3.14), writtenField(t, Float64(testKey, 3.14)))
		})
	})
}

func TestBool(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("真偽値の項目を書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Bool(testKey, true), writtenField(t, Bool(testKey, true)))
		})
	})
}

func TestTime(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時刻をナノ秒までのRFC3339の文字列で書く", func(t *testing.T) {
			t.Parallel()

			v := time.Date(2026, time.January, 2, 3, 4, 5, 678_900_000, time.UTC)

			assert.Equal(t, zap.String(testKey, "2026-01-02T03:04:05.6789Z"), writtenField(t, Time(testKey, v)))
		})
	})
}

func TestDurationMs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間間隔をミリ秒の浮動小数点数で書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Float64(testKey, 1.5), writtenField(t, DurationMs(testKey, 1500*time.Microsecond)))
		})
	})
}

func TestError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーの項目を書く", func(t *testing.T) {
			t.Parallel()

			err := xerrors.New("something went wrong")

			assert.Equal(t, zap.NamedError(testKey, err), writtenField(t, Error(testKey, err)))
		})

		t.Run("nilのエラーは何も出力しない項目として書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Field{Type: zapcore.SkipType}, writtenField(t, Error(testKey, nil)))
		})
	})
}

func TestStacktrace(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スタックトレースを行の配列で書く", func(t *testing.T) {
			t.Parallel()

			want := zap.Strings(testKey, []string{"要約", "frame", "/path/to/file.go:10"})

			assert.Equal(t, want, writtenField(t, Stacktrace(testKey, tracedError{})))
		})

		t.Run("nilのエラーは空の配列の項目として書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Strings(testKey, nil), writtenField(t, Stacktrace(testKey, nil)))
		})
	})
}

func TestSplitStackLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数行を改行で分割し各行の先頭タブを除いた行配列を返す", func(t *testing.T) {
			t.Parallel()

			input := "frame1\n\t/path/to/file.go:10\nframe2\n\t/path/to/other.go:20"
			expected := []string{
				"frame1",
				"/path/to/file.go:10",
				"frame2",
				"/path/to/other.go:20",
			}
			assert.Equal(t, expected, SplitStackLines(input))
		})

		t.Run("先頭タブが複数連続していても全て除去される", func(t *testing.T) {
			t.Parallel()

			input := "frame1\n\t\t/path/to/file.go:10"
			expected := []string{"frame1", "/path/to/file.go:10"}
			assert.Equal(t, expected, SplitStackLines(input))
		})

		t.Run("cockroachdb_errorsのガター（空白・パイプ・タブ）を行頭から除去する", func(t *testing.T) {
			t.Parallel()

			input := "  | go-boilerplate/pkg/xerrors.Join\n  | \t/app/pkg/xerrors/errors.go:34\n  -- stack trace:"
			expected := []string{
				"go-boilerplate/pkg/xerrors.Join",
				"/app/pkg/xerrors/errors.go:34",
				"-- stack trace:",
			}
			assert.Equal(t, expected, SplitStackLines(input))
		})

		t.Run("末尾改行は分割結果から除去される", func(t *testing.T) {
			t.Parallel()

			input := "frame1\nframe2\n"
			expected := []string{"frame1", "frame2"}
			assert.Equal(t, expected, SplitStackLines(input))
		})

		t.Run("空文字列の場合、nilを返す", func(t *testing.T) {
			t.Parallel()

			assert.Nil(t, SplitStackLines(""))
		})
	})
}

func TestAny(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の型に合う項目を書く", func(t *testing.T) {
			t.Parallel()

			v := map[string]int{"one": 1, "two": 2}

			assert.Equal(t, zap.Any(testKey, v), writtenField(t, Any(testKey, v)))
			assert.Equal(t, zap.String(testKey, "string"), writtenField(t, Any(testKey, "string")))
		})

		t.Run("nilはnullの項目として書く", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, zap.Any(testKey, nil), writtenField(t, Any(testKey, nil)))
		})
	})
}

func Test_latencyMs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ミリ秒変換が正しい", func(t *testing.T) {
			t.Parallel()
			ms := latencyMs(250 * time.Millisecond)
			require.InEpsilon(t, float64(250), ms, 0.01)
		})
	})
}
