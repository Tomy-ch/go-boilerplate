package logging

import (
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type fieldKey string

// Field は、ログフィールドを表します。
type Field struct {
	// zf の Type が zapcore.UnknownType なのは Any とゼロ値で、そのまま zap へ渡すと panic する。
	zf zap.Field
}

// String は、文字列のログフィールドを作成します。
func String(key fieldKey, v string) *Field { return &Field{zf: zap.String(string(key), v)} }

// Int は、整数のログフィールドを作成します。
func Int(key fieldKey, v int) *Field { return &Field{zf: zap.Int(string(key), v)} }

// Strings は、文字列のスライスのログフィールドを作成します。
func Strings(key fieldKey, v []string) *Field { return &Field{zf: zap.Strings(string(key), v)} }

// Int64 は、64ビット整数のログフィールドを作成します。
func Int64(key fieldKey, v int64) *Field { return &Field{zf: zap.Int64(string(key), v)} }

// Float64 は、64ビット浮動小数点数のログフィールドを作成します。
func Float64(key fieldKey, v float64) *Field { return &Field{zf: zap.Float64(string(key), v)} }

// Bool は、真偽値のログフィールドを作成します。
func Bool(key fieldKey, v bool) *Field { return &Field{zf: zap.Bool(string(key), v)} }

// Time は、時間のログフィールドを作成します。
func Time(key fieldKey, v time.Time) *Field { return String(key, v.Format(time.RFC3339Nano)) }

// DurationMs は、時間間隔のログフィールドをミリ秒単位で作成します。
func DurationMs(key fieldKey, v time.Duration) *Field { return Float64(key, latencyMs(v)) }

// Error は、エラーのログフィールドを作成します。
func Error(key fieldKey, err error) *Field { return &Field{zf: zap.NamedError(string(key), err)} }

// Stacktrace は、エラースタックトレースのログフィールドを作成します。
// JSON ビューア（Grafana / Loki 等）で改行が可読に表示されるよう、
// 単一文字列ではなく行ごとに分割した []string を保持します。
func Stacktrace(key fieldKey, err error) *Field {
	return Strings(key, SplitStackLines(xerrors.StackTrace(err)))
}

// SplitStackLines は、スタックトレース文字列を改行で分割し行配列に変換します。
// 末尾の空行は除去し、空文字列または改行のみの入力では nil を返します。
// 配列化により行境界とネスト深さが構造として表現されるため、cockroachdb/errors の
// `%+v` が各行頭に付与するガター（`  | ` の空白・パイプや `\t<file>:<line>` の先頭タブ）は
// 冗長になる。各行頭の空白・`|`・タブをまとめて除去し、内容だけを残す。
func SplitStackLines(s string) []string {
	trimmed := strings.TrimRight(s, "\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimLeft(line, " |\t")
	}
	return lines
}

// Any は、任意の型のログフィールドを作成します。
// v が基本型へのポインタのとき、出力されるのはログを書く時点で指している値です。
func Any(key fieldKey, v any) *Field {
	return &Field{zf: zap.Field{Key: string(key), Type: zapcore.UnknownType, Interface: v}}
}

// latencyMs は、latency をミリ秒単位の float64 に変換します。
func latencyMs(latency time.Duration) float64 {
	return float64(latency) / float64(time.Millisecond)
}
