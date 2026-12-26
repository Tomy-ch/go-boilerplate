// Package report は、セッションの記録を期間で切り、横断して集計します。
package report

import (
	"regexp"
	"time"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
)

const daysPerWeek = 7

const jstOffsetSec = 9 * 60 * 60

var (
	errDayFormat      = xerrors.New("日付は YYYY-MM-DD で指定する")
	errDay            = xerrors.New("日付として解釈できない")
	errReversed       = xerrors.New("期間が逆転している")
	errWeekUnfinished = xerrors.New("週次集計の終了日は完了済みの日を指定してください")
)

// jst は、日を切るタイムゾーン。実行環境の TZ に従うと、同じ指定が環境によって別の期間を指す。
var jst = time.FixedZone("JST", jstOffsetSec)

var dayPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Period は、集計の期間です。どちらも epoch 秒で、両端を含みます。
type Period struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// Resolve は、YYYY-MM-DD の指定を JST の期間にします。to が nil なら now の日まで、from が nil なら to の
// 7 日前からです。
func Resolve(from, to *string, now time.Time) (Period, error) {
	last, err := dayOr(to, startOfDay(now))
	if err != nil {
		return Period{}, err
	}

	first, err := dayOr(from, last.AddDate(0, 0, -daysPerWeek))
	if err != nil {
		return Period{}, err
	}

	if first.After(last) {
		until := "(既定)"
		if to != nil {
			until = *to
		}

		return Period{}, xerrors.Wrap(errReversed, "from="+*from+" to="+until)
	}

	return between(first, last), nil
}

// ResolveWeekly は、週次の集計の期間を JST の完了した日だけで決めます。どちらも nil なら、直近に完了した月曜から
// 日曜です。from だけなら now の前日まで、to だけなら to を含む 7 日間です。
func ResolveWeekly(from, to *string, now time.Time) (Period, error) {
	today := startOfDay(now)
	yesterday := today.AddDate(0, 0, -1)

	if from == nil && to == nil {
		sinceMonday := (int(today.Weekday()) + daysPerWeek - int(time.Monday)) % daysPerWeek
		sunday := yesterday.AddDate(0, 0, -sinceMonday)

		return between(sunday.AddDate(0, 0, 1-daysPerWeek), sunday), nil
	}

	last, err := dayOr(to, yesterday)
	if err != nil {
		return Period{}, err
	}

	if !last.Before(today) {
		return Period{}, errWeekUnfinished
	}

	first, err := dayOr(from, last.AddDate(0, 0, 1-daysPerWeek))
	if err != nil {
		return Period{}, err
	}

	if first.After(last) {
		return Period{}, errReversed
	}

	return between(first, last), nil
}

// FormatDay は、epoch 秒を JST の日付にします。
func FormatDay(epoch int64) string {
	return time.Unix(epoch, 0).In(jst).Format(time.DateOnly)
}

// Contains は、epoch 秒が期間に入るかどうかを返します。
func (p Period) Contains(epoch int64) bool {
	return epoch >= p.From && epoch <= p.To
}

// overlaps は、セッションが期間に掛かるかどうかを返します。期間をまたぐ長いセッションも含みます。
func (p Period) overlaps(facts event.Facts) bool {
	return facts.StartedAt != nil && facts.EndedAt != nil && *facts.StartedAt <= p.To && *facts.EndedAt >= p.From
}

// between は、first の始まりから last の終わりまでの期間を返します。
func between(first, last time.Time) Period {
	return Period{From: first.Unix(), To: last.AddDate(0, 0, 1).Unix() - 1}
}

func startOfDay(t time.Time) time.Time {
	year, month, day := t.In(jst).Date()

	return time.Date(year, month, day, 0, 0, 0, 0, jst)
}

// dayOr は、day を JST の 0 時にします。day が nil なら fallback を返します。
func dayOr(day *string, fallback time.Time) (time.Time, error) {
	if day == nil {
		return fallback, nil
	}

	if !dayPattern.MatchString(*day) {
		return time.Time{}, xerrors.Wrap(errDayFormat, *day)
	}

	parsed, err := time.ParseInLocation(time.DateOnly, *day, jst)
	if err != nil {
		return time.Time{}, xerrors.Wrap(errDay, *day)
	}

	return parsed, nil
}
