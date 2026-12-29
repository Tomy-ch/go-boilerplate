// Package healthcheck は、システムの健全性チェックに関するシステムクエリを提供します。
package healthcheck

import (
	"context"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/healthcheck/query"
)

type systemQuery struct {
	db     driver.DatabaseDriver
	tracer observability.LayerTracer
}

// New は、DB ヘルスチェック用のシステムクエリ実装を生成して返します。
func New(
	provider driver.DatabaseDriver,
	tf observability.TracerFactory,
) query.DBSystemCqrs {
	return &systemQuery{
		db:     provider,
		tracer: tf.Infra(),
	}
}

// CheckDBHealth は、DB が応答すれば、Ready=true と、応答時刻・確認にかかった時間を返します。時間には、pool の接続を待つ時間も入ります。
// ctx のトランザクションは使わず、pool の別の接続で確かめます。
func (s *systemQuery) CheckDBHealth(ctx context.Context) (query.DBHealth, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	start := time.Now()
	if err := s.db.Ping(ctx); err != nil {
		return query.DBHealth{}, pgerror.NormalizeError(err)
	}
	respondedAt := time.Now()

	return query.DBHealth{
		Ready:       true,
		RespondedAt: respondedAt,
		Latency:     respondedAt.Sub(start),
	}, nil
}
