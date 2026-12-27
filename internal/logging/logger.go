//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package logging は、zap を基盤とする構造化ロギングの抽象を提供します。呼び出し側は zap へ直接
// 依存せず Logger 経由でログを出力し、ctx からの trace_id / span_id の自動注入と、HTTP / SQL の
// ログフィールド生成（LogFieldBuilder）を利用できます。
package logging

import (
	"context"
	"slices"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// contextFieldCount は、ctx から足す項目（trace_id、span_id、ctx）の最大の数。
const contextFieldCount = 3

// ownCallerSkip は、出力メソッド自身のフレーム数。出力メソッドと zap の Check の間に関数を挟むと、この数もずれる。
const ownCallerSkip = 1

// TraceExtractor は、ctx から trace_id / span_id を抽出する関数です。ok=false のとき
// trace 情報を注入しません（logging を trace 実装から独立させ、循環参照を避けるための抽象）。
type TraceExtractor func(ctx context.Context) (traceID, spanID string, ok bool)

// Logger は、アプリ全体が使うロガーのインターフェースです。
// 各出力メソッドは ctx を受け取り、TraceExtractor が設定されていれば ctx 上の span から
// trace_id / span_id を注入します（未設定・span 無効時は注入しません）。
type Logger interface {
	// Debug はデバッグレベルのログを出力する。
	Debug(ctx context.Context, msg string, fields ...*Field)
	// Info は情報レベルのログを出力する。
	Info(ctx context.Context, msg string, fields ...*Field)
	// Warn は警告レベルのログを出力する。
	Warn(ctx context.Context, msg string, fields ...*Field)
	// Error はエラーレベルのログを出力する。
	Error(ctx context.Context, msg string, fields ...*Field)
	// Named は、新しい名前付きの Logger を返す。
	Named(name string) Logger
	// CallerSkip は、既存のスキップ数へ skip を加算した新しい Logger を返す。
	// 既定の caller は出力メソッドを呼んだ行であり、skip には利用側の包みの段数だけを渡す。
	// 自動の stacktrace も同じ段数だけ先頭を飛ばす。
	// 絶対値の設定ではないため、CallerSkip 済みの Logger へ重ねて呼ぶと積み上がる。
	CallerSkip(skip int) Logger
}

type logger struct {
	log     *zap.Logger
	extract TraceExtractor
	passCtx bool
}

func newLogger(log *zap.Logger, extract TraceExtractor) *logger {
	return &logger{log: log.WithOptions(zap.AddCallerSkip(ownCallerSkip)), extract: extract}
}

func (l *logger) Named(name string) Logger {
	return &logger{
		log:     l.log.Named(name),
		extract: l.extract,
		passCtx: l.passCtx,
	}
}

func (l *logger) CallerSkip(skip int) Logger {
	return &logger{
		log:     l.log.WithOptions(zap.AddCallerSkip(skip)),
		extract: l.extract,
		passCtx: l.passCtx,
	}
}

func (l *logger) Debug(ctx context.Context, msg string, fields ...*Field) {
	if ce := l.log.Check(zapcore.DebugLevel, msg); ce != nil {
		ce.Write(l.fieldsForWrite(ctx, fields)...)
	}
}

func (l *logger) Info(ctx context.Context, msg string, fields ...*Field) {
	if ce := l.log.Check(zapcore.InfoLevel, msg); ce != nil {
		ce.Write(l.fieldsForWrite(ctx, fields)...)
	}
}

func (l *logger) Warn(ctx context.Context, msg string, fields ...*Field) {
	if ce := l.log.Check(zapcore.WarnLevel, msg); ce != nil {
		ce.Write(l.fieldsForWrite(ctx, fields)...)
	}
}

func (l *logger) Error(ctx context.Context, msg string, fields ...*Field) {
	if ce := l.log.Check(zapcore.ErrorLevel, msg); ce != nil {
		ce.Write(l.fieldsForWrite(ctx, fields)...)
	}
}

// fieldsForWrite は、core へ渡す項目を組み立てる。
// otelzap は項目の値のうち最後の context.Context を使うため、呼び出しの ctx は fields より後ろに置く。
func (l *logger) fieldsForWrite(ctx context.Context, fields []*Field) []zap.Field {
	zfs := make([]zap.Field, 0, len(fields)+contextFieldCount)
	if l.extract != nil {
		if traceID, spanID, ok := l.extract(ctx); ok {
			zfs = append(zfs, zap.String(TraceIDKey, traceID), zap.String(SpanIDKey, spanID))
		}
	}
	for _, f := range fields {
		zf := f.zf
		if zf.Type == zapcore.UnknownType {
			zf = zap.Any(zf.Key, zf.Interface)
		}
		zfs = append(zfs, zf)
	}
	if l.passCtx {
		zfs = append(zfs, zap.Field{Type: zapcore.SkipType, Interface: ctx})
	}

	// 項目を足す core があるため、余りの容量を core の間で共有させない。
	return slices.Clip(zfs)
}
