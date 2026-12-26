// Package main は、カバレッジプロファイルの総カバレッジがしきい値以上かを検査するツール。
//
//	-profile:   `go test -coverprofile` が出力したプロファイル（既定 coverage.out）
//	-threshold: 下回ってはならない総カバレッジのパーセント（既定 90）
//
// boilerplate 本体（internal / pkg）と scripts/ 配下の開発ツールが、別々のプロファイルと
// しきい値でこのツールを共有する。どちらも下限割れは失敗になる。
//
// `go tool cover -func` の `total:` 行は小数第 1 位に丸めてあり、下限が 95 でも 94.95% が
// 合格になる。そのため、丸める前の値をプロファイルの文の数から数える。
package main

import (
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

// defaultThreshold は、総カバレッジの下限の既定値（docs/rules.md の 90% フロア）。
// 実際の値は呼び出し側の make が -threshold で渡す。
const defaultThreshold = 90

const (
	percentBase   = 100
	decimalPlaces = 100
)

var (
	modePattern  = regexp.MustCompile(`^mode: (?:set|count|atomic)$`)
	blockPattern = regexp.MustCompile(`^(.+):(\d+)\.(\d+),(\d+)\.(\d+) (\d+) (\d+)$`)

	errInvalidThreshold = xerrors.New("threshold out of range")
	errInvalidProfile   = xerrors.New("invalid coverage profile")
	// errBelowThreshold は、総カバレッジが下限を割ったことを表す。
	errBelowThreshold = xerrors.New("coverage below threshold")
)

type statements struct {
	covered int64
	total   int64
}

type position struct {
	file                                 string
	startLine, startCol, endLine, endCol int
}

type block struct {
	at         position
	statements int
	covered    bool
}

// main は 1:1 テスト規約の対象外で分岐を検査できないため、判断は run に置きます。
func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:]); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("cover-gate", flag.ContinueOnError)
	profile := fs.String("profile", "coverage.out", "検査するカバレッジプロファイル")
	threshold := fs.Int("threshold", defaultThreshold, "総カバレッジの下限（パーセント）")

	if err := fs.Parse(args); err != nil {
		// ヘルプ要求は失敗ではないので 0 で終える。usage は flag が既に出力している。
		if xerrors.Is(err, flag.ErrHelp) {
			return nil
		}

		return xerrors.Wrap(err, "failed to parse flags")
	}

	if *threshold < 0 || *threshold > percentBase {
		return xerrors.Wrap(errInvalidThreshold, strconv.Itoa(*threshold))
	}

	content, err := os.ReadFile(*profile) //nolint:gosec // 呼び出し側の make が渡すプロファイル
	if err != nil {
		return xerrors.Wrap(err, "❌ "+*profile+" を読めません（先にカバレッジ付きのテストを実行してください）")
	}

	measured, err := countStatements(string(content))
	if err != nil {
		return xerrors.Wrap(err, "❌ 総カバレッジを取得できません")
	}

	message, ok := judge(measured, *threshold)
	if !ok {
		return xerrors.Wrap(errBelowThreshold, message)
	}

	log.Print(message)

	return nil
}

func countStatements(profile string) (statements, error) {
	mode, body, _ := strings.Cut(profile, "\n")
	if !modePattern.MatchString(strings.TrimRight(mode, "\r")) {
		return statements{}, xerrors.Wrap(errInvalidProfile, "no mode line")
	}

	blocks := map[position]block{}

	for line := range strings.Lines(body) {
		parsed, err := parseBlock(strings.TrimRight(line, "\r\n"))
		if err != nil {
			return statements{}, err
		}

		if known, ok := blocks[parsed.at]; ok {
			if known.statements != parsed.statements {
				return statements{}, xerrors.Wrap(errInvalidProfile, "inconsistent statements: "+line)
			}

			parsed.covered = parsed.covered || known.covered
		}

		blocks[parsed.at] = parsed
	}

	var measured statements

	for _, b := range blocks {
		measured.total += int64(b.statements)
		if b.covered {
			measured.covered += int64(b.statements)
		}
	}

	if measured.total == 0 {
		return statements{}, xerrors.Wrap(errInvalidProfile, "no statements")
	}

	// 比較と表示の乗算が int64 をあふれると、0% でも合格になる。
	if measured.total > math.MaxInt32 {
		return statements{}, xerrors.Wrap(errInvalidProfile, "too many statements")
	}

	return measured, nil
}

func parseBlock(line string) (block, error) {
	matched := blockPattern.FindStringSubmatch(line)
	if matched == nil {
		return block{}, xerrors.Wrap(errInvalidProfile, line)
	}

	last := len(matched) - 1

	var numbers [5]int

	for i, text := range matched[2:last] {
		number, err := strconv.ParseInt(text, 10, 32)
		if err != nil {
			return block{}, xerrors.Wrap(errInvalidProfile, line)
		}

		numbers[i] = int(number)
	}

	count, err := strconv.ParseInt(matched[last], 10, 64)
	if err != nil {
		return block{}, xerrors.Wrap(errInvalidProfile, line)
	}

	return block{
		at:         position{matched[1], numbers[0], numbers[1], numbers[2], numbers[3]},
		statements: numbers[4],
		covered:    count > 0,
	}, nil
}

// judge は、総カバレッジがしきい値以上かを判定し、表示する報告文と合否を返します。
// しきい値ちょうどは合格です。表示は切り捨てるので、不合格の値がしきい値と同じには見えません。
func judge(measured statements, threshold int) (string, bool) {
	hundredths := measured.covered * percentBase * decimalPlaces / measured.total
	percent := fmt.Sprintf("%d.%02d%%", hundredths/decimalPlaces, hundredths%decimalPlaces)

	if measured.covered*percentBase < int64(threshold)*measured.total {
		return fmt.Sprintf("❌ 総カバレッジ %s がしきい値 %d%% を下回っています", percent, threshold), false
	}

	return fmt.Sprintf("✅ 総カバレッジ %s (しきい値 %d%%)", percent, threshold), true
}
