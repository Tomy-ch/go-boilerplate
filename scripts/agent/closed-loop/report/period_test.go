package report

import (
	"testing"
	"time"

	"go-boilerplate/scripts/agent/closed-loop/event"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// at は、JST の時刻（2006-01-02 15:04:05）を返します。
func at(t *testing.T, value string) time.Time {
	t.Helper()

	// 期待値は、実装の jst でなく固定の差から作る。
	parsed, err := time.Parse(time.RFC3339, value[:10]+"T"+value[11:]+"+09:00")
	require.NoError(t, err)

	return parsed
}

func periodOf(t *testing.T, first, last string) Period {
	t.Helper()

	return Period{From: at(t, first+" 00:00:00").Unix(), To: at(t, last+" 23:59:59").Unix()}
}

func TestResolve(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("両端を指定すれば、実行時刻に依らずJSTのその期間になる", func(t *testing.T) {
			t.Parallel()

			got, err := Resolve(new("2026-08-01"), new("2026-08-07"), at(t, "2027-01-01 12:00:00"))

			require.NoError(t, err)
			assert.Equal(t, periodOf(t, "2026-08-01", "2026-08-07"), got)
		})

		t.Run("同じ日を指定するとその1日になる", func(t *testing.T) {
			t.Parallel()

			got, err := Resolve(new("2026-08-19"), new("2026-08-19"), at(t, "2026-08-25 00:00:00"))

			require.NoError(t, err)
			assert.Equal(t, periodOf(t, "2026-08-19", "2026-08-19"), got)
		})

		t.Run("toを省略すると、UTCでは前日でもJSTの今日までになる", func(t *testing.T) {
			t.Parallel()

			got, err := Resolve(new("2026-08-01"), nil, at(t, "2026-08-19 01:00:00").UTC())

			require.NoError(t, err)
			assert.Equal(t, periodOf(t, "2026-08-01", "2026-08-19"), got)
		})

		t.Run("fromを省略するとtoの7日前からになる", func(t *testing.T) {
			t.Parallel()

			got, err := Resolve(nil, new("2026-08-19"), at(t, "2026-08-25 00:00:00"))

			require.NoError(t, err)
			assert.Equal(t, periodOf(t, "2026-08-12", "2026-08-19"), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("fromの形式が違えば拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := Resolve(new("2026/08/01"), nil, at(t, "2026-08-19 00:00:00"))

			require.ErrorIs(t, err, errDayFormat)
		})

		t.Run("toが存在しない日なら拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := Resolve(nil, new("2026-13-99"), at(t, "2026-08-19 00:00:00"))

			require.ErrorIs(t, err, errDay)
		})

		t.Run("fromがtoより後なら、両方の値を示して拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := Resolve(new("2026-08-20"), new("2026-08-01"), at(t, "2026-08-19 00:00:00"))

			require.ErrorIs(t, err, errReversed)
			require.ErrorContains(t, err, "from=2026-08-20 to=2026-08-01")
		})

		t.Run("toを省略していても、fromが未来なら拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := Resolve(new("2027-01-01"), nil, at(t, "2026-08-19 00:00:00"))

			require.ErrorIs(t, err, errReversed)
			require.ErrorContains(t, err, "to=(既定)")
		})
	})
}

func TestResolveWeekly(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("月曜0時ちょうどから、前日の日曜までの週を対象にする", func(t *testing.T) {
			t.Parallel()
			assertWeek(t, "2026-12-21 00:00:00", "2026-12-14", "2026-12-20")
		})

		t.Run("日曜の最後の秒では、終わっていないその週を対象にしない", func(t *testing.T) {
			t.Parallel()
			assertWeek(t, "2026-12-20 23:59:59", "2026-12-07", "2026-12-13")
		})

		t.Run("月曜の予定が火曜に遅れて始まっても、同じ週を対象にする", func(t *testing.T) {
			t.Parallel()
			assertWeek(t, "2026-12-22 01:00:00", "2026-12-14", "2026-12-20")
		})

		t.Run("週の途中でも、直近に完了した月曜から日曜を対象にする", func(t *testing.T) {
			t.Parallel()
			assertWeek(t, "2026-12-24 12:00:00", "2026-12-14", "2026-12-20")
		})

		t.Run("年をまたぐ週を区切る", func(t *testing.T) {
			t.Parallel()
			assertWeek(t, "2027-01-05 00:00:00", "2026-12-28", "2027-01-03")
		})

		t.Run("開始日だけを指定すると、前日までを対象にする", func(t *testing.T) {
			t.Parallel()

			got, err := ResolveWeekly(new("2026-12-16"), nil, at(t, "2026-12-24 01:00:00"))

			require.NoError(t, err)
			assert.Equal(t, periodOf(t, "2026-12-16", "2026-12-23"), got)
		})

		t.Run("終了日だけを指定すると、その日を含む7日間を対象にする", func(t *testing.T) {
			t.Parallel()

			got, err := ResolveWeekly(nil, new("2026-09-03"), at(t, "2026-10-01 00:00:00"))

			require.NoError(t, err)
			assert.Equal(t, periodOf(t, "2026-08-28", "2026-09-03"), got)
		})

		t.Run("完了した1日だけも扱える", func(t *testing.T) {
			t.Parallel()

			got, err := ResolveWeekly(new("2026-09-30"), new("2026-09-30"), at(t, "2026-10-01 00:00:00"))

			require.NoError(t, err)
			assert.Equal(t, periodOf(t, "2026-09-30", "2026-09-30"), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("終了日が当日なら拒否する", func(t *testing.T) {
			t.Parallel()
			assertWeekRejected(t, nil, new("2026-10-01"), errWeekUnfinished)
		})

		t.Run("終了日が未来なら拒否する", func(t *testing.T) {
			t.Parallel()
			assertWeekRejected(t, nil, new("2026-10-02"), errWeekUnfinished)
		})

		t.Run("終了日が存在しない日なら拒否する", func(t *testing.T) {
			t.Parallel()
			assertWeekRejected(t, nil, new("2026-02-30"), errDay)
		})

		t.Run("開始日の形式が違えば拒否する", func(t *testing.T) {
			t.Parallel()
			assertWeekRejected(t, new("9/1"), nil, errDayFormat)
		})

		t.Run("開始日が終了日より後なら拒否する", func(t *testing.T) {
			t.Parallel()
			assertWeekRejected(t, new("2026-09-04"), new("2026-09-03"), errReversed)
		})

		t.Run("開始日が当日なら、前日までの期間が逆転するので拒否する", func(t *testing.T) {
			t.Parallel()
			assertWeekRejected(t, new("2026-10-01"), nil, errReversed)
		})
	})
}

func assertWeek(t *testing.T, now, first, last string) {
	t.Helper()

	got, err := ResolveWeekly(nil, nil, at(t, now))

	require.NoError(t, err)
	assert.Equal(t, periodOf(t, first, last), got)
}

func assertWeekRejected(t *testing.T, from, to *string, want error) {
	t.Helper()

	_, err := ResolveWeekly(from, to, at(t, "2026-10-01 00:00:00"))

	require.ErrorIs(t, err, want)
}

func TestFormatDay(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UTCでは前日になるJSTの0時を、JSTの日付にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "2026-09-04", FormatDay(at(t, "2026-09-04 00:00:00").Unix()))
		})

		t.Run("その1秒前は、前の日付にする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "2026-09-03", FormatDay(at(t, "2026-09-03 23:59:59").Unix()))
		})
	})
}

func TestPeriod_Contains(t *testing.T) {
	t.Parallel()

	period := Period{From: 100, To: 200}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("始端ちょうどを含む", func(t *testing.T) {
			t.Parallel()
			assert.True(t, period.Contains(100))
		})

		t.Run("終端ちょうどを含む", func(t *testing.T) {
			t.Parallel()
			assert.True(t, period.Contains(200))
		})

		t.Run("始端の1秒前を外す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, period.Contains(99))
		})

		t.Run("終端の1秒後を外す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, period.Contains(201))
		})
	})
}

func TestPeriod_overlaps(t *testing.T) {
	t.Parallel()

	period := Period{From: 100, To: 200}
	lasting := func(from, to int64) event.Facts { return event.Facts{StartedAt: &from, EndedAt: &to} }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期間に収まるセッションを含む", func(t *testing.T) {
			t.Parallel()
			assert.True(t, period.overlaps(lasting(120, 150)))
		})

		t.Run("期間の前から始まり、始端ちょうどに終わるセッションを含む", func(t *testing.T) {
			t.Parallel()
			assert.True(t, period.overlaps(lasting(50, 100)))
		})

		t.Run("終端ちょうどに始まり、期間の後で終わるセッションを含む", func(t *testing.T) {
			t.Parallel()
			assert.True(t, period.overlaps(lasting(200, 300)))
		})

		t.Run("期間全体を覆うセッションを含む", func(t *testing.T) {
			t.Parallel()
			assert.True(t, period.overlaps(lasting(50, 300)))
		})

		t.Run("始端の1秒前に終わるセッションを外す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, period.overlaps(lasting(50, 99)))
		})

		t.Run("終端の1秒後に始まるセッションを外す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, period.overlaps(lasting(201, 300)))
		})

		t.Run("開始時刻の無いセッションを外す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, period.overlaps(event.Facts{EndedAt: new(int64(150))}))
		})

		t.Run("終了時刻の無いセッションを外す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, period.overlaps(event.Facts{StartedAt: new(int64(150))}))
		})
	})
}

func Test_between(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最終日の最後の秒までを含む", func(t *testing.T) {
			t.Parallel()

			got := between(at(t, "2026-08-01 00:00:00"), at(t, "2026-08-02 00:00:00"))

			assert.Equal(t, periodOf(t, "2026-08-01", "2026-08-02"), got)
		})
	})
}

func Test_startOfDay(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UTCの時刻からでも、JSTの日の始まりを返す", func(t *testing.T) {
			t.Parallel()

			got := startOfDay(at(t, "2026-08-19 08:59:59").UTC())

			assert.Equal(t, at(t, "2026-08-19 00:00:00").Unix(), got.Unix())
		})
	})
}

func Test_dayOr(t *testing.T) {
	t.Parallel()

	fallback := at(t, "2026-08-19 00:00:00")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定した日のJSTの0時を返す", func(t *testing.T) {
			t.Parallel()

			got, err := dayOr(new("2026-08-01"), fallback)

			require.NoError(t, err)
			assert.Equal(t, at(t, "2026-08-01 00:00:00").Unix(), got.Unix())
		})

		t.Run("指定が無ければ既定を返す", func(t *testing.T) {
			t.Parallel()

			got, err := dayOr(nil, fallback)

			require.NoError(t, err)
			assert.Equal(t, fallback, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空文字は形式の誤りとする", func(t *testing.T) {
			t.Parallel()

			_, err := dayOr(new(""), fallback)

			require.ErrorIs(t, err, errDayFormat)
		})

		t.Run("存在しない日は、値を示して拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := dayOr(new("2026-02-30"), fallback)

			require.ErrorIs(t, err, errDay)
			require.ErrorContains(t, err, "2026-02-30")
		})
	})
}
