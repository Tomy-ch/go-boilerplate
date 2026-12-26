package main

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("list は、一覧を出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, run(t.Context(), []string{"list"}, newFakeGh(checkRun(1, "a", "queued")).github(), &out))

			assert.Contains(t, out.String(), "#7\t")
		})

		t.Run("hold は、実行を止める", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", "queued"))

			require.NoError(t, run(t.Context(), []string{"hold", "7"}, gh.github(), &bytes.Buffer{}))

			assert.Equal(t, []string{"cancel 1"}, gh.posted)
		})

		t.Run("resume は、実行を起こす", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh(checkRun(1, "a", conclusionCancelled))

			require.NoError(t, run(t.Context(), []string{"resume", "7"}, gh.github(), &bytes.Buffer{}))

			assert.Equal(t, []string{"rerun 1"}, gh.posted)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サブコマンドが無ければ、使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.Context(), nil, newFakeGh().github(), &bytes.Buffer{}), errUsage)
		})

		t.Run("知らないサブコマンドには、使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, run(t.Context(), []string{"stop"}, newFakeGh().github(), &bytes.Buffer{}), errUsage)
		})
	})
}

func Test_runList(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("workers を渡さなければ、枠を出さない", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, runList(t.Context(), []string{"-workers", ""}, newFakeGh().github(), &out))

			assert.NotContains(t, out.String(), "枠")
		})

		t.Run("workers を渡すと、枠を出す", func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			require.NoError(t, runList(t.Context(), []string{"-workers", "4"}, newFakeGh().github(), &out))

			assert.Contains(t, out.String(), "枠: 4 本 / 空き: 4 本")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("余分な引数には、使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, runList(t.Context(), []string{"7"}, newFakeGh().github(), &bytes.Buffer{}), errUsage)
		})

		t.Run("知らないフラグには、使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, runList(t.Context(), []string{"-x"}, newFakeGh().github(), &bytes.Buffer{}), errUsage)
		})

		t.Run("workers が数でなければ、GitHub を呼ばずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()

			require.ErrorIs(t, runList(t.Context(), []string{"-workers", "多い"}, gh.github(), &bytes.Buffer{}), errNumber)

			assert.Empty(t, gh.calls)
		})

		t.Run("一覧を読めなければ、何も出さずに失敗する", func(t *testing.T) {
			t.Parallel()

			gh := newFakeGh()
			gh.answer = answering("pr list", "", errGh)
			var out bytes.Buffer

			require.ErrorIs(t, runList(t.Context(), nil, gh.github(), &out), errGh)

			assert.Empty(t, out.String())
		})
	})
}

func Test_runControl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号を数にして渡す", func(t *testing.T) {
			t.Parallel()

			got := 0
			control := func(_ context.Context, number int, _ io.Writer) error {
				got = number

				return nil
			}

			require.NoError(t, runControl(t.Context(), []string{"7"}, &bytes.Buffer{}, control))

			assert.Equal(t, 7, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("番号が無ければ、使い方を返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, runControl(t.Context(), nil, &bytes.Buffer{}, nil), errUsage)
		})

		t.Run("番号が空なら、操作しない", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, runControl(t.Context(), []string{""}, &bytes.Buffer{}, nil), errNumber)
		})
	})
}

func Test_positive(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("1 を受け入れる", func(t *testing.T) {
			t.Parallel()

			got, err := positive("PR", "1")

			require.NoError(t, err)
			assert.Equal(t, 1, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0 を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := positive("PR", "0")

			require.ErrorIs(t, err, errNumber)
		})

		t.Run("負の数を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := positive("PR", "-1")

			require.ErrorIs(t, err, errNumber)
		})

		t.Run("数でない値を拒み、名前と値を示す", func(t *testing.T) {
			t.Parallel()

			_, err := positive("WORKERS", "x")

			require.ErrorIs(t, err, errNumber)
			require.ErrorContains(t, err, "WORKERS=x")
		})
	})
}

func Test_sleep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時間が来たら戻る", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, sleep(t.Context(), time.Nanosecond))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取り消されたら、待たずに戻る", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.ErrorIs(t, sleep(ctx, time.Hour), context.Canceled)
		})
	})
}
