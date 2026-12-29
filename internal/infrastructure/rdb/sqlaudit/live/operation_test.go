package live_test

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/sqlaudit"
	idempotencysq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/idempotency"
	outboxsq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/outbox"
	realtimesq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/realtime"
	"go-boilerplate/internal/observability"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	realtimebndry "go-boilerplate/internal/usecase/boundary/realtime"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/require"
)

const fingerprintSize = 32

var errClaimed = xerrors.New("unexpected number of claimed messages")

type productOperation struct {
	subCaseID string
	tables    []string
	noTx      bool
	run       func(ctx context.Context) (map[string]any, error)
}

func TestSQLAuditSystemOperation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Q11 outbox への追加と配送の印、重なった順序の番号の拒否を記録する", auditOutbox)
		t.Run("Q12 冪等性キーの確保と完了、ストリームの採番を記録する", auditIdempotencyAndSequence)
	})
}

func (e *auditEnv) tracerFactory() observability.TracerFactory {
	return observability.NewTracerFactory(e.spans.TracerProvider())
}

func (e *auditEnv) operate(t *testing.T, operations ...productOperation) {
	t.Helper()
	records := make([]func() sqlaudit.Record, 0, len(operations))
	for _, o := range operations {
		ctx, sec := e.section(context.Background(), t, o.subCaseID)
		facts, err := o.run(ctx)
		decision := decisionOf(err)
		if o.noTx {
			require.NoError(t, err)
			decision = decisionNone
		}
		rows := e.countRows(t, o.tables)
		records = append(records, func() sqlaudit.Record { return sec.Record(decision, rows, facts) })
	}
	e.shutdown(t)
	closed := make([]sqlaudit.Record, 0, len(records))
	for _, record := range records {
		closed = append(closed, record())
	}
	e.verify(t, closed...)
}

func (e *auditEnv) countRows(t *testing.T, tables []string) map[string]int {
	t.Helper()
	names := map[string]string{
		"cart_items": "cartItems", "idempotency_keys": "idempotencyKeys", "inquiry_messages": "inquiryMessages",
		"purchase_details": "purchaseDetails", "realtime_stream_sequences": "streamSequences",
	}
	rows := map[string]int{}
	for _, table := range tables {
		name, ok := names[table]
		if !ok {
			name = table
		}
		var n int
		require.NoError(t, e.admin.QueryRow(context.Background(), "SELECT count(*) FROM "+e.table(table)).Scan(&n))
		rows[name] = n
	}
	return rows
}

func countOf(happened bool) int {
	if happened {
		return 1
	}
	return 0
}

func auditOutbox(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q11", envOptions{})
	store := outboxsq.New(env.measured, env.tracerFactory())
	insert := func(ctx context.Context, orderingKey string) error {
		_, err := store.Insert(ctx, outboxbndry.EmitParams{
			AggregateType: "sqlaudit", AggregateID: "aggregate", EventType: "sqlaudit.v1", Payload: []byte("{}"), Headers: []byte("{}"),
			Channel: outboxbndry.ChannelRealtime, OrderingKey: orderingKey, OrderingSequence: 1,
		})
		return err
	}
	tables := []string{"outbox"}

	env.operate(
		t,
		productOperation{subCaseID: "insert", tables: tables, run: func(ctx context.Context) (map[string]any, error) {
			return nil, env.mgr.Do(ctx, func(ctx context.Context) error {
				if err := insert(ctx, "first"); err != nil {
					return err
				}
				return insert(ctx, "second")
			})
		}},
		productOperation{subCaseID: "deliver", tables: tables, run: func(ctx context.Context) (map[string]any, error) {
			received := 0
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				claimed, err := store.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				if err != nil {
					return err
				}
				if received = len(claimed); received != 2 {
					return errClaimed
				}
				if err := store.MarkPublished(ctx, claimed[0].ID); err != nil {
					return err
				}
				return store.MarkFailed(ctx, claimed[1].ID, "sqlaudit", time.Now().Add(time.Hour))
			})
			return map[string]any{"received": received}, err
		}},
		productOperation{subCaseID: "duplicated", tables: tables, run: func(ctx context.Context) (map[string]any, error) {
			return nil, env.mgr.Do(ctx, func(ctx context.Context) error { return insert(ctx, "first") })
		}},
	)
}

func auditIdempotencyAndSequence(t *testing.T) {
	t.Parallel()
	env := newAuditEnv(t, "Q12", envOptions{tables: []string{"idempotency_keys", "realtime_stream_sequences"}})
	store := idempotencysq.New(env.measured, env.tracerFactory())
	sequences := realtimesq.NewSequenceAllocator(env.measured, env.tracerFactory())
	claim := func(ctx context.Context) (bool, error) {
		return store.Claim(ctx, idempotencybndry.ClaimParams{
			Scope: "sqlaudit", Key: "key", Method: "POST", Path: "/sqlaudit", Fingerprint: make([]byte, fingerprintSize),
			ExpiresAt: time.Now().Add(time.Hour),
		})
	}
	keys := []string{"idempotency_keys"}

	env.operate(
		t,
		productOperation{subCaseID: "claimed", tables: keys, run: func(ctx context.Context) (map[string]any, error) {
			var claimed bool
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				var err error
				if claimed, err = claim(ctx); err != nil {
					return err
				}
				return store.Complete(ctx, idempotencybndry.CompleteParams{
					Scope: "sqlaudit", Key: "key", ResponseStatus: 201, ResponsePayload: []byte("{}"),
				})
			})
			return map[string]any{"business": countOf(claimed)}, err
		}},
		productOperation{subCaseID: "existing", tables: keys, run: func(ctx context.Context) (map[string]any, error) {
			var claimed bool
			err := env.mgr.Do(ctx, func(ctx context.Context) error {
				var err error
				claimed, err = claim(ctx)
				return err
			})
			return map[string]any{"business": countOf(claimed)}, err
		}},
		productOperation{
			subCaseID: "sequence", tables: []string{"realtime_stream_sequences"},
			run: func(ctx context.Context) (map[string]any, error) {
				var last realtimebndry.Sequence
				err := env.mgr.Do(ctx, func(ctx context.Context) error {
					for range 2 {
						var err error
						if last, err = sequences.Allocate(ctx, "sqlaudit"); err != nil {
							return err
						}
					}
					return nil
				})
				return map[string]any{"received": int64(last)}, err
			},
		},
	)
}
