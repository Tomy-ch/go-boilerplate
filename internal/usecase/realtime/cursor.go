//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package realtime は、Realtime Delivery の機構側 usecase — cursor の失効判定、ticket の発行 / 検証、
// replay の読み取り — を提供します。feature の語彙は持たず、boundary/realtime にだけ依存します。
// replay をいつ行うかと lease の heartbeat / orphan cleanup の呼び出し側は、
// それぞれ connection registry と serve lifecycle が持ちます。
package realtime

import (
	"context"
	"time"

	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

// CursorValidator は、client が提示した cursor から replay を始められるかを判定します。
type CursorValidator interface {
	// Validate は、cursor より後ろを欠けなく replay できるなら nil を返します。replay floor（ADR-0076 —
	// 保存せず導出する）より前なら ErrCursorExpired、EventLog が読めなければ apperror.ErrUnavailable
	// （retry 可能）を返します。cursor 0 は初期位置（stream の先頭から）です。
	Validate(ctx context.Context, streamID rt.StreamID, cursor rt.Sequence) error
}

type cursorValidator struct {
	log    rt.EventLogStore
	clock  clock.Clock
	tracer observability.LayerTracer
}

// NewCursorValidator は、CursorValidator を生成します。
func NewCursorValidator(log rt.EventLogStore, clk clock.Clock, tf observability.TracerFactory) CursorValidator {
	return &cursorValidator{log: log, clock: clk, tracer: tf.Usecase()}
}

// Validate は、cursor より後ろを欠けなく replay できるかを判定します。読み取りの順序と回数の理由は README が持ちます。
//
// cursor 自身の item が残っているかは判定に使いません。最後の event を見た client は、その event が
// 保持期間で消えても何も失っておらず、そこで断ると正本を読み直しても同じ cursor が返り回復できません。
func (v *cursorValidator) Validate(ctx context.Context, streamID rt.StreamID, cursor rt.Sequence) error {
	ctx, endSpan := v.tracer.Start(ctx)
	defer endSpan()

	query := rt.ReadAfterQuery{StreamID: streamID, After: cursor, Limit: 1}

	res, err := v.log.ReadAfter(ctx, query)
	if err != nil {
		return err
	}

	if len(res.Events) > 0 {
		return checkNext(res.Events[0], cursor, v.clock.Now())
	}

	appended, err := v.log.AppendedThrough(ctx, streamID)
	if err != nil {
		return err
	}

	if cursor >= appended {
		return nil
	}

	res, err = v.log.ReadAfter(ctx, query)
	if err != nil {
		return err
	}

	if len(res.Events) == 0 {
		return xerrors.Wrap(ErrCursorExpired, "the events after the cursor are gone")
	}

	return checkNext(res.Events[0], cursor, v.clock.Now())
}

func checkNext(next rt.DeliveryEvent, cursor rt.Sequence, now time.Time) error {
	if next.Sequence != cursor+1 {
		return xerrors.Wrap(ErrCursorExpired, "the next event is gone while a later one exists")
	}

	if now.Sub(next.OccurredAt) > rt.EventLogRetention {
		return xerrors.Wrap(ErrCursorExpired, "the next event is older than the retention")
	}

	return nil
}
