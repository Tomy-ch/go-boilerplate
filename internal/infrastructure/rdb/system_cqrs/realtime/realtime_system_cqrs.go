// Package realtime は、Realtime Delivery の採番境界（boundary realtime.SequenceAllocator）の
// RDB 実装を提供します。
package realtime

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	realtimebndry "go-boilerplate/internal/usecase/boundary/realtime"

	"gorm.io/gorm/clause"
)

type allocator struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// NewSequenceAllocator は、realtime.SequenceAllocator の RDB 実装を生成して返します。
func NewSequenceAllocator(
	provider driver.DatabaseDriver,
	tf observability.TracerFactory,
) realtimebndry.SequenceAllocator {
	return &allocator{
		db:     provider,
		tracer: tf.Infra(),
	}
}

// Allocate は、ストリームの次の位置を採番して返します。
// 採番行のロックは呼び出し側 tx の commit まで保持されるため、同一ストリームの採番は直列化されます。
func (a *allocator) Allocate(ctx context.Context, streamID realtimebndry.StreamID) (realtimebndry.Sequence, error) {
	ctx, endSpan := a.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, a.db))
	row := &model.RealtimeStreamSequence{StreamID: streamID.String(), LastSequence: 1}
	err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "AllocateStreamSequence")).
		Clauses(
			clause.OnConflict{
				Columns: []clause.Column{{Name: "stream_id"}},
				DoUpdates: clause.Assignments(map[string]any{
					"last_sequence": q.RealtimeStreamSequence.LastSequence.Add(1),
				}),
			},
			clause.Returning{Columns: []clause.Column{{Name: "last_sequence"}}},
		).
		Create(row)
	if err != nil {
		return 0, pgerror.NormalizeError(err)
	}
	return realtimebndry.Sequence(row.LastSequence), nil
}

// Current は、ストリームの現在位置を返します。まだ採番されていなければ ok=false を返します。
func (a *allocator) Current(ctx context.Context, streamID realtimebndry.StreamID) (realtimebndry.Sequence, bool, error) {
	ctx, endSpan := a.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, a.db))
	row, err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "CurrentStreamSequence")).
		Select(q.RealtimeStreamSequence.LastSequence).
		Where(q.RealtimeStreamSequence.StreamID.Eq(streamID.String())).
		Take()
	if err != nil {
		if pgerror.IsNoRows(err) {
			return 0, false, nil
		}
		return 0, false, pgerror.NormalizeError(err)
	}
	return realtimebndry.Sequence(row.LastSequence), true, nil
}
