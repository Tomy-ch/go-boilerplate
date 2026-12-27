package logging

import (
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// LogCore は、Logger に追加で Tee できるログ core の型です。
type LogCore = zapcore.Core

// levelGatedCore は、埋め込み core を最小レベル min で絞り込む zapcore.Core ラッパーです。
type levelGatedCore struct {
	zapcore.Core

	min zapcore.Level
}

// WithCore は、既存 Logger に追加のログ core を、元 Logger と同じ最小レベルでゲートして
// Tee した新しい Logger を返します。core が nil の場合、および l が本パッケージの具象型でない
// 場合（テスト用 fake 等）は Tee できないため、元の Logger をそのまま返します。
//
// 返す Logger は、各出力メソッドに渡された ctx を、そのログを書き込む core へ項目として渡します。
// JSON と console の出力には現れませんが、項目を直接読む core からは ctx の値が見えます。
func WithCore(l Logger, core LogCore) Logger {
	if core == nil {
		return l
	}
	base, ok := l.(*logger)
	if !ok {
		return l
	}
	gated := levelGatedCore{Core: core, min: base.log.Level()}

	return &logger{
		log: base.log.WithOptions(zap.WrapCore(func(c zapcore.Core) zapcore.Core {
			return zapcore.NewTee(c, gated)
		})),
		extract: base.extract,
		passCtx: true,
	}
}

// Enabled は、min 以上かつ埋め込み core が有効なレベルのみ true を返します。
func (c levelGatedCore) Enabled(level zapcore.Level) bool {
	return level >= c.min && c.Core.Enabled(level)
}

// Check は、レベルが有効なときのみ自身を CheckedEntry に追加します。
func (c levelGatedCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(ent.Level) {
		return ce.AddCore(ent, c)
	}
	return ce
}

// With は、フィールドを付与しつつゲートを維持した core を返します。
func (c levelGatedCore) With(fields []zapcore.Field) zapcore.Core {
	return levelGatedCore{Core: c.Core.With(fields), min: c.min}
}
