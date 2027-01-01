package outbox

import (
	"context"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/system_cqrs/realtime"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	"go-boilerplate/internal/usecase/boundary/publisher"
	mock_publisher "go-boilerplate/internal/usecase/boundary/publisher/mock"
	"go-boilerplate/internal/usecase/boundary/tx"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	mock_relay "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	// 同じ名前の一時テーブルが先に見つかるので、共有のテーブルには触れない。
	shadowOutboxSQL     = "CREATE TEMP TABLE outbox (LIKE public.outbox INCLUDING ALL) ON COMMIT DROP"
	discardOutboxRowSQL = "CREATE RULE discard_row AS ON INSERT TO pg_temp.outbox DO INSTEAD DELETE FROM pg_temp.outbox WHERE false RETURNING *"

	rowsWrittenInTxSQL = `SELECT
		(SELECT count(*) FROM outbox WHERE ordering_key = $1 AND xmin = pg_current_xact_id()::xid)
		+ (SELECT count(*) FROM realtime_stream_sequences WHERE stream_id = $1 AND xmin = pg_current_xact_id()::xid)`
)

// errRollbackForTest は、SKIP LOCKED 並行テストで保持側 tx を行を残さず終えるための sentinel です。
var errRollbackForTest = xerrors.New("rollback tx for test")

func emitParams() outboxbndry.EmitParams {
	return outboxbndry.EmitParams{
		AggregateType: "Resource",
		AggregateID:   "p-1",
		EventType:     "resource.created.v1",
		Payload:       []byte(`{"v":1}`),
		Channel:       outboxbndry.ChannelHTTP,
	}
}

// orderedEmitParams は、順序保証を持つチャネル（realtime）の行を作る入力を返します。
func orderedEmitParams(orderingKey string, sequence int64) outboxbndry.EmitParams {
	p := emitParams()
	p.Channel = outboxbndry.ChannelRealtime
	p.OrderingKey = orderingKey
	p.OrderingSequence = sequence
	return p
}

// newTestStore は、共有テストDB上の store と tx 直列化ランナーを組み立てるテストヘルパーです。
func newTestStore(t *testing.T) (*store, testkit.TransactionRunner) {
	t.Helper()

	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	txm := testkit.NewTestTransactionRunner(t)
	return &store{tracer: lt, db: testDB}, txm
}

func insertAt(ctx context.Context, t *testing.T, s *store, params outboxbndry.EmitParams, createdAt time.Time) int64 {
	t.Helper()

	row := insertRow(ctx, t, s, params)
	q := query.Use(driver.Gorm(ctx, s.db))
	res, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.set_created_at")).
		Where(q.Outbox.ID.Eq(row.ID)).
		UpdateSimple(q.Outbox.CreatedAt.Value(createdAt))
	require.NoError(t, err)
	require.Equal(t, int64(1), res.RowsAffected)
	return row.ID
}

func setStatus(ctx context.Context, t *testing.T, s *store, messageID uuid.UUID, status string) {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, s.db))
	res, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.set_status")).
		Where(q.Outbox.MessageID.Eq(messageID)).
		UpdateSimple(q.Outbox.Status.Value(status))
	require.NoError(t, err)
	require.Equal(t, int64(1), res.RowsAffected)
}

func deleteByAggregateID(ctx context.Context, t *testing.T, s *store, aggregateID string) {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, s.db))
	_, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.delete_outbox")).
		Where(q.Outbox.AggregateID.Eq(aggregateID)).
		Delete()
	require.NoError(t, err)
}

// canceledContext は、キャンセル済みの context を返すテストヘルパーです。
func canceledContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func pendingMessage(r *model.Outbox) outboxbndry.PendingMessage {
	return outboxbndry.PendingMessage{
		ID: r.ID, MessageID: r.MessageID, EventType: r.EventType,
		Payload: []byte(r.Payload), Headers: []byte(r.Headers), Attempts: r.Attempts, CreatedAt: r.CreatedAt,
	}
}

func readRow(ctx context.Context, t *testing.T, s *store, messageID uuid.UUID) *model.Outbox {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, s.db))
	row, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.read_outbox")).
		Where(q.Outbox.MessageID.Eq(messageID)).
		Take()
	require.NoError(t, err)
	return row
}

func insertRow(ctx context.Context, t *testing.T, s *store, p outboxbndry.EmitParams) *model.Outbox {
	t.Helper()

	messageID, err := s.Insert(ctx, p)
	require.NoError(t, err)
	return readRow(ctx, t, s, messageID)
}

// insertPublished は、publishedAt に published になった行を作り、message_id を返します。
func insertPublished(ctx context.Context, t *testing.T, s *store, publishedAt time.Time) uuid.UUID {
	t.Helper()

	messageID := insertRow(ctx, t, s, emitParams()).MessageID
	q := query.Use(driver.Gorm(ctx, s.db))
	res, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.set_published")).
		Where(q.Outbox.MessageID.Eq(messageID)).
		UpdateSimple(q.Outbox.Status.Value(statusPublished), q.Outbox.PublishedAt.Value(publishedAt))
	require.NoError(t, err)
	require.Equal(t, int64(1), res.RowsAffected)
	return messageID
}

func remaining(ctx context.Context, t *testing.T, s *store, messageIDs []uuid.UUID) []uuid.UUID {
	t.Helper()

	q := query.Use(driver.Gorm(ctx, s.db))
	rows, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.list_remaining")).Find()
	require.NoError(t, err)
	var left []uuid.UUID
	for _, row := range rows {
		if slices.Contains(messageIDs, row.MessageID) {
			left = append(left, row.MessageID)
		}
	}
	return left
}

// assertUnchangedBy は、status の行に mark を当てても、エラーにならず、どの列も変わらないことを確かめます。
func assertUnchangedBy(ctx context.Context, t *testing.T, s *store, status string, mark func(id int64) error) {
	t.Helper()

	row := insertRow(ctx, t, s, emitParams())
	setStatus(ctx, t, s, row.MessageID, status)
	before := readRow(ctx, t, s, row.MessageID)

	require.NoError(t, mark(row.ID))
	assert.Equal(t, before, readRow(ctx, t, s, row.MessageID))
}

// insertFailed は、publish に 1 度失敗した pending の行を作ります。
func insertFailed(ctx context.Context, t *testing.T, s *store) *model.Outbox {
	t.Helper()

	row := insertRow(ctx, t, s, emitParams())
	require.NoError(t, s.MarkFailed(ctx, row.ID, "boom", time.Now().Add(-time.Hour)))
	return readRow(ctx, t, s, row.MessageID)
}

// txNow は、トランザクションの開始時刻（DB の NOW()）を返します。
func txNow(ctx context.Context, t *testing.T, s *store) time.Time {
	t.Helper()

	now, err := testkit.TransactionTime(ctx, s.db)
	require.NoError(t, err)
	return now
}

// observeStore は、専用の接続の、取り消す tx の中で call を呼び、クエリの計測の記録を返します。
// 接続は 1 本だけなので、tx の外で文を送る退行は、共有の表に行を残さず、接続の待ちの期限切れになります。
func observeStore(t *testing.T, call func(context.Context, *store) error) []testkit.ObservedQuery {
	t.Helper()

	var queries []testkit.ObservedQuery
	db := testkit.NewObservedTestDB(t, func(q testkit.ObservedQuery) { queries = append(queries, q) }, func(l *config.Loader) {
		l.DBConnection.MaxConns, l.DBConnection.MinConns = 1, 1
	})
	base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(db, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	err := txm.Do(base, func(ctx context.Context) error {
		require.NoError(t, call(ctx, &store{tracer: observability.NewMockInfraLayerTracer(t), db: db}))
		return errRollbackForTest
	})
	require.ErrorIs(t, err, errRollbackForTest)
	return queries
}

func TestNew(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	tf := observability.NewNoopTracerFactory(t)
	expected := &store{
		tracer: tf.Infra(),
		db:     testDB,
	}

	assert.Equal(t, expected, New(testDB, tf))
}

func Test_store_Insert(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("非nilのmessage_idを返しpending行を作成する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				msgID, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				assert.False(t, msgID.IsNil())

				// 挿入行は pending として claim できる。
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)
				assert.Equal(t, msgID, msgs[0].MessageID)
			})
		})

		t.Run("渡した値をすべて書き、残りの列は DB の既定値になる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				p := orderedEmitParams("stream-insert-columns", 7)
				p.Headers = []byte(`{"traceparent":"00-x"}`)
				row := insertRow(ctx, t, s, p)

				assert.Equal(t, &model.Outbox{
					ID: row.ID, MessageID: row.MessageID,
					AggregateType: "Resource", AggregateID: "p-1", EventType: "resource.created.v1",
					Payload: `{"v": 1}`, Headers: `{"traceparent": "00-x"}`,
					Status: "pending", CreatedAt: txNow(ctx, t, s), NextAttemptAt: txNow(ctx, t, s),
					DeliveryChannel: "realtime", OrderingKey: &p.OrderingKey, OrderingSequence: &p.OrderingSequence,
				}, row)
			})
		})
		t.Run("ヘッダと順序キーが空なら、空の JSON と NULL を書く", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				p := emitParams()
				p.OrderingSequence = 9
				row := insertRow(ctx, t, s, p)

				assert.Equal(t, "{}", row.Headers)
				assert.Nil(t, row.OrderingKey)
				assert.Nil(t, row.OrderingSequence)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				_, err := s.Insert(ctx, emitParams())
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "InsertOutbox", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.Insert(canceledContext(t), emitParams())
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("JSON でない payload は ErrInvalidArgument を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				p := emitParams()
				p.Payload = []byte(`{`)
				_, err := s.Insert(ctx, p)
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})
		t.Run("payload が nil なら ErrInvalidArgument を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				p := emitParams()
				p.Payload = nil
				_, err := s.Insert(ctx, p)
				require.ErrorIs(t, err, apperror.ErrInvalidArgument)
			})
		})
		t.Run("同じ順序キーと位置の行があれば ErrConflict を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertRow(ctx, t, s, orderedEmitParams("stream-insert-conflict", 1))
				_, err := s.Insert(ctx, orderedEmitParams("stream-insert-conflict", 1))
				require.ErrorIs(t, err, apperror.ErrConflict)
			})
		})
		t.Run("行が書かれず message_id が返らなければ ErrInternal を返す", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.shadow_outbox"), s.db).Exec(shadowOutboxSQL).Error)
				require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.discard_outbox_row"), s.db).Exec(discardOutboxRowSQL).Error)

				id, err := s.Insert(ctx, emitParams())
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.True(t, id.IsNil())
				return nil
			})
			assert.Equal(t, testkit.ObservedQuery{Name: "InsertOutbox", Status: "success"}, queries[len(queries)-1])
		})
	})
}

func Test_store_ClaimPending(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pending行を挿入内容とともに返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				msgID, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)

				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)
				assert.Equal(t, msgID, msgs[0].MessageID)
				assert.Equal(t, "resource.created.v1", msgs[0].EventType)
				assert.JSONEq(t, `{"v":1}`, string(msgs[0].Payload))
				assert.Equal(t, int32(0), msgs[0].Attempts)
			})
		})

		t.Run("created_atが逆順でもid順に返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
				first := insertAt(ctx, t, s, emitParams(), base)
				second := insertAt(ctx, t, s, emitParams(), base.Add(-time.Minute))

				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 2)
				assert.Equal(t, []int64{first, second}, []int64{msgs[0].ID, msgs[1].ID})
			})
		})

		t.Run("limitを超えるpending行があってもlimit件までしか返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				for range 3 {
					_, err := s.Insert(ctx, emitParams())
					require.NoError(t, err)
				}

				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 2)
				require.NoError(t, err)
				require.Len(t, msgs, 2)
			})
		})

		t.Run("pending行が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Empty(t, msgs)
			})
		})

		t.Run("id の昇順に、保存した値をそのまま返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				p := emitParams()
				p.Headers = []byte(`{"traceparent":"00-x"}`)
				first := insertRow(ctx, t, s, p)
				second := insertRow(ctx, t, s, emitParams())
				q := query.Use(driver.Gorm(ctx, s.db))
				_, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.set_created_at_and_attempts")).
					Where(q.Outbox.ID.Eq(second.ID)).
					UpdateSimple(q.Outbox.CreatedAt.Value(time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC)), q.Outbox.Attempts.Value(3))
				require.NoError(t, err)
				second = readRow(ctx, t, s, second.MessageID)

				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Equal(t, []outboxbndry.PendingMessage{pendingMessage(first), pendingMessage(second)}, msgs)
			})
		})
		t.Run("limit が 0 なら、nil でない空の並びを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertRow(ctx, t, s, emitParams())

				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 0)
				require.NoError(t, err)
				assert.Equal(t, []outboxbndry.PendingMessage{}, msgs)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				_, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 0)
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "ClaimPendingOutbox", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.ClaimPending(canceledContext(t), outboxbndry.ChannelHTTP, 10)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("limit が負なら、SQL を送らずにエラーにする", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, -1)
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Nil(t, msgs)
				return nil
			})
			assert.Empty(t, queries)
		})
	})
}

// Test_store_Insert_withSequence は、採番と outbox 行が 1 つの tx に入り、一緒に確定・取り消しされることを確かめます。
//
//nolint:paralleltest // committed fixture が並列テストの全体空アサートと衝突するため非並列
func Test_store_Insert_withSequence(t *testing.T) {
	const streamID = "stream-insert-with-sequence"
	testDB := testkit.NewTestDB(t)
	s := &store{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	allocator := realtime.NewSequenceAllocator(testDB, observability.NewNoopTracerFactory(t))
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(testDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	t.Cleanup(func() {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, testDB))
		_, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.delete_outbox")).
			Where(q.Outbox.OrderingKey.Eq(streamID)).
			Delete()
		require.NoError(t, err)
		_, err = q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "test.delete_sequence")).
			Where(q.RealtimeStreamSequence.StreamID.Eq(streamID)).
			Delete()
		require.NoError(t, err)
	})
	count := func() int64 {
		ctx := context.Background()
		q := query.Use(driver.Gorm(ctx, testDB))
		rows, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.count_outbox")).
			Where(q.Outbox.OrderingKey.Eq(streamID)).
			Count()
		require.NoError(t, err)
		sequences, err := q.RealtimeStreamSequence.WithContext(driver.WithQueryName(ctx, "test.count_sequences")).
			Where(q.RealtimeStreamSequence.StreamID.Eq(streamID)).
			Count()
		require.NoError(t, err)
		return rows + sequences
	}
	write := func(outcome error) error {
		return txm.Do(context.Background(), func(ctx context.Context) error {
			sequence, err := allocator.Allocate(ctx, streamID)
			if err != nil {
				return err
			}
			if _, err := s.Insert(ctx, orderedEmitParams(streamID, int64(sequence))); err != nil {
				return err
			}
			// savepoint の中で書いた行の xmin は、tx の番号と一致しない。
			var inTx int
			require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "test.count_rows_written_in_tx"), testDB).
				Raw(rowsWrittenInTxSQL, streamID).Scan(&inTx).Error)
			assert.Equal(t, 2, inTx)
			return outcome
		})
	}

	t.Run("正常系", func(t *testing.T) {
		t.Run("取り消すとどちらも残らず、確定するとどちらも残る", func(t *testing.T) {
			require.ErrorIs(t, write(errRollbackForTest), errRollbackForTest)
			assert.Zero(t, count())

			require.NoError(t, write(nil))
			assert.Equal(t, int64(2), count())
		})
	})
}

// Test_store_ClaimPending_concurrentSkipLocked は、ADR-0060 (skip-locked-outbox-relay) の核である多インスタンス排他
// （FOR UPDATE SKIP LOCKED により別々の並行 tx が同一 pending 行を二重 claim しない）を、
// 2 コネクション（= 2 tx）を並行させて DB レベルで検証します。
//
// testkit の WithinTx は txLock で全 tx を直列化するため、この並行排他は構造的に再現できません。
// そこで idempotency 側の並行テストと同様に driver.NewTransactionManager を直接使い 2 tx を並行走行させます。
// SKIP LOCKED は両 tx から見える committed 行を必要とするため、本テストは非並列にし
// （他テストの「pending が空」アサートと committed 行が衝突しないよう sequential フェーズで完結させる）、
// 専用 aggregate_id の行を投入・後始末します。
//
//nolint:paralleltest // committed fixture が並列テストの全体空アサートと衝突するため非並列
func Test_store_ClaimPending_concurrentSkipLocked(t *testing.T) {
	testDB := testkit.NewTestDB(t)
	lt := observability.NewMockInfraLayerTracer(t)
	s := &store{tracer: lt, db: testDB}

	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(testDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())

	const aggregateID = "skiplocked-concurrency-test"

	// 後始末: 本テストが commit した専用行を必ず削除する（sequential フェーズ内で完結させる）。
	t.Cleanup(func() {
		deleteByAggregateID(context.Background(), t, s, aggregateID)
	})

	// 2 件の pending 行を commit し、両 tx から見えるようにする。
	params := emitParams()
	params.AggregateID = aggregateID
	require.NoError(t, txm.Do(context.Background(), func(ctx context.Context) error {
		for range 2 {
			if _, err := s.Insert(ctx, params); err != nil {
				return err
			}
		}
		return nil
	}))

	// 全 skip: 保持側が 2 行すべてをロックする間、競合側は 0 行（すべて skip される）。
	assertSkipLockedContention(t, txm.Do, s, 10, 2, 10, 0)

	// release 後は行が pending へ戻り、新規 tx から再 claim できる（ロック解放後は取得可能）。
	// SELECT のみのため rollback で pending のまま残し、次の部分 skip フェーズで再利用する。
	reclaimErr := txm.Do(context.Background(), func(ctx context.Context) error {
		claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
		if err != nil {
			return err
		}
		assert.Len(t, claimed, 2, "release 後は保持されていた行を再 claim できる")
		return errRollbackForTest
	})
	require.ErrorIs(t, reclaimErr, errRollbackForTest)

	// 部分 skip: 保持側が 1 行だけロックし、競合側は上限が 1 でも残り 1 行を取得できる
	// （ロック済の行は、競合側の上限に数えない）。
	assertSkipLockedContention(t, txm.Do, s, 1, 1, 1, 1)

	// 順序の先頭がロック中: 競合側は、skip した先頭の後続を追い越して取得しない。
	require.NoError(t, txm.Do(context.Background(), func(ctx context.Context) error {
		for sequence := range int64(2) {
			ordered := orderedEmitParams(aggregateID, sequence)
			ordered.AggregateID, ordered.Channel = aggregateID, outboxbndry.ChannelHTTP
			if _, err := s.Insert(ctx, ordered); err != nil {
				return err
			}
		}
		return nil
	}))
	assertSkipLockedContention(t, txm.Do, s, 10, 3, 10, 0)
}

// assertSkipLockedContention は、保持側 tx が holderLimit 件をロックしている間に別の tx で contenderLimit 件まで claim し、
// 保持側が wantHolder 件・競合側が保持側と重ならない wantContender 件を得ることを検証します（SKIP LOCKED の排他/部分 skip）。
// 競合側は、保持側の claim の直後と、保持側が published へ更新した後の 2 度走らせます。
// 保持側は最後に rollback するので、行は pending のまま残ります。do は TransactionManager.Do を渡します。
func assertSkipLockedContention(
	t *testing.T,
	do func(context.Context, func(context.Context) error) error,
	s *store,
	holderLimit int32,
	wantHolder int,
	contenderLimit int32,
	wantContender int,
) {
	t.Helper()

	base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	contend := func(held []outboxbndry.PendingMessage) error {
		return do(base, func(ctx context.Context) error {
			claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, contenderLimit)
			if err != nil {
				return err
			}
			assert.Len(t, claimed, wantContender, "SKIP LOCKED: ロック済行は skip し、未ロック行のみ取得する")
			for _, m := range claimed {
				assert.NotContains(t, held, m)
			}
			return nil
		})
	}

	err := do(base, func(ctx context.Context) error {
		held, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, holderLimit)
		require.NoError(t, err)
		require.Len(t, held, wantHolder)
		require.NoError(t, contend(held))

		for _, m := range held {
			require.NoError(t, s.MarkPublished(ctx, m.ID))
		}
		require.NoError(t, contend(held))
		return errRollbackForTest
	})
	require.ErrorIs(t, err, errRollbackForTest)
}

func Test_store_MarkPublished(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("publishedへ遷移し再claimでは返らない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)

				require.NoError(t, s.MarkPublished(ctx, msgs[0].ID))

				after, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Empty(t, after)
			})
		})

		t.Run("対象の行の status と published_at だけを変える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := insertFailed(ctx, t, s)
				other := insertRow(ctx, t, s, emitParams())

				require.NoError(t, s.MarkPublished(ctx, want.ID))

				now := txNow(ctx, t, s)
				want.Status, want.PublishedAt = "published", &now
				assert.Equal(t, want, readRow(ctx, t, s, want.MessageID))
				assert.Equal(t, other, readRow(ctx, t, s, other.MessageID))
			})
		})
		t.Run("published の行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				assertUnchangedBy(ctx, t, s, "published", func(id int64) error { return s.MarkPublished(ctx, id) })
			})
		})

		t.Run("dead の行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				assertUnchangedBy(ctx, t, s, "dead", func(id int64) error { return s.MarkPublished(ctx, id) })
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				return s.MarkPublished(ctx, 1<<60)
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "MarkOutboxPublished", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, s.MarkPublished(canceledContext(t), 1), apperror.ErrCanceled)
		})
	})
}

func Test_store_MarkFailed(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("次回試行時刻まで進めた行はその時刻までclaimされない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)

				require.NoError(t, s.MarkFailed(ctx, msgs[0].ID, "boom", time.Now().Add(time.Hour)))

				backedOff, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Empty(t, backedOff)
			})
		})

		t.Run("次回試行時刻が過ぎていれば再びclaimできる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)

				require.NoError(t, s.MarkFailed(ctx, msgs[0].ID, "boom", time.Now().Add(-time.Hour)))

				again, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, again, 1)
				assert.Equal(t, int32(1), again[0].Attempts)
			})
		})

		t.Run("pendingでないidに対しては何もしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, s.MarkFailed(ctx, 1<<60, "boom", time.Now()))
			})
		})

		t.Run("対象の行の attempts・last_error・next_attempt_at だけを変える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := insertRow(ctx, t, s, emitParams())
				other := insertRow(ctx, t, s, emitParams())
				lastErr, nextAttemptAt := "boom", time.Date(2030, time.January, 2, 3, 4, 5, 678000, time.UTC)

				require.NoError(t, s.MarkFailed(ctx, want.ID, "first", nextAttemptAt))
				require.NoError(t, s.MarkFailed(ctx, want.ID, lastErr, nextAttemptAt))

				got := readRow(ctx, t, s, want.MessageID)
				assert.True(t, nextAttemptAt.Equal(got.NextAttemptAt))
				want.Attempts, want.LastError, want.NextAttemptAt = 2, &lastErr, got.NextAttemptAt
				assert.Equal(t, want, got)
				assert.Equal(t, other, readRow(ctx, t, s, other.MessageID))
			})
		})
		t.Run("published の行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				assertUnchangedBy(ctx, t, s, "published", func(id int64) error { return s.MarkFailed(ctx, id, "boom", time.Now()) })
			})
		})

		t.Run("dead の行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				assertUnchangedBy(ctx, t, s, "dead", func(id int64) error { return s.MarkFailed(ctx, id, "boom", time.Now()) })
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				return s.MarkFailed(ctx, 1<<60, "boom", time.Now())
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "MarkOutboxFailed", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			err := s.MarkFailed(canceledContext(t), 1, "boom", time.Now())
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_store_MarkDead(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("deadへ遷移しclaimされなくなる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)

				require.NoError(t, s.MarkDead(ctx, msgs[0].ID))

				none, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Empty(t, none)
			})
		})

		t.Run("対象の行の status だけを変える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := insertFailed(ctx, t, s)
				other := insertRow(ctx, t, s, emitParams())

				require.NoError(t, s.MarkDead(ctx, want.ID))

				want.Status = "dead"
				assert.Equal(t, want, readRow(ctx, t, s, want.MessageID))
				assert.Equal(t, other, readRow(ctx, t, s, other.MessageID))
			})
		})
		t.Run("published の行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				assertUnchangedBy(ctx, t, s, "published", func(id int64) error { return s.MarkDead(ctx, id) })
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				return s.MarkDead(ctx, 1<<60)
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "MarkOutboxDead", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, s.MarkDead(canceledContext(t), 1), apperror.ErrCanceled)
		})
	})
}

func Test_store_ReplayDead(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dead行がpendingへ戻り再びclaimされる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)
				require.NoError(t, s.MarkDead(ctx, msgs[0].ID))

				replayed, err := s.ReplayDead(ctx, nil)
				require.NoError(t, err)
				assert.GreaterOrEqual(t, replayed, int64(1))

				back, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Len(t, back, 1)
			})
		})

		t.Run("バックオフ済みの行でも戻した直後にclaimできる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)

				// dead 化の前に次回試行時刻を遠い未来へ進めておく。戻すときに現在時刻へ引き直さないと、
				// pending に戻っても claim されないまま止まる。
				require.NoError(t, s.MarkFailed(ctx, msgs[0].ID, "boom", time.Now().Add(24*time.Hour)))
				require.NoError(t, s.MarkDead(ctx, msgs[0].ID))

				_, err = s.ReplayDead(ctx, nil)
				require.NoError(t, err)

				back, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Len(t, back, 1)
			})
		})

		t.Run("message_idを指定すると当該1件のみpendingへ戻る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 2 行 insert し、両方を dead にする。
				targetMsgID, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				otherMsgID, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, claimed, 2)
				for _, m := range claimed {
					require.NoError(t, s.MarkDead(ctx, m.ID))
				}

				// 指定 message_id の 1 件のみが戻る。
				replayed, err := s.ReplayDead(ctx, &targetMsgID)
				require.NoError(t, err)
				assert.Equal(t, int64(1), replayed)

				// 戻ったのは指定行のみ（再 claim で targetMsgID だけが返る）。
				back, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, back, 1)
				assert.Equal(t, targetMsgID, back[0].MessageID)
				assert.NotEqual(t, otherMsgID, back[0].MessageID)
			})
		})

		t.Run("message_id が nil なら、チャネルを問わず dead の行をすべて戻し、ほかの状態の行は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				httpDead := insertRow(ctx, t, s, emitParams())
				realtimeDead := insertRow(ctx, t, s, orderedEmitParams("stream-replay-all", 1))
				for _, row := range []*model.Outbox{httpDead, realtimeDead} {
					require.NoError(t, s.MarkFailed(ctx, row.ID, "boom", time.Now().Add(time.Hour)))
					require.NoError(t, s.MarkDead(ctx, row.ID))
					dead := readRow(ctx, t, s, row.MessageID)
					require.Equal(t, statusDead, dead.Status)
					require.Equal(t, int32(1), dead.Attempts)
					require.NotNil(t, dead.LastError)
					require.False(t, row.NextAttemptAt.Equal(dead.NextAttemptAt))
				}
				published := insertPublished(ctx, t, s, time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC))
				publishedBefore := readRow(ctx, t, s, published)
				failed := insertFailed(ctx, t, s)

				affected, err := s.ReplayDead(ctx, nil)
				require.NoError(t, err)
				assert.Equal(t, int64(2), affected)
				assert.Equal(t, httpDead, readRow(ctx, t, s, httpDead.MessageID))
				assert.Equal(t, realtimeDead, readRow(ctx, t, s, realtimeDead.MessageID))
				assert.Equal(t, publishedBefore, readRow(ctx, t, s, published))
				assert.Equal(t, failed, readRow(ctx, t, s, failed.MessageID))
			})
		})

		t.Run("attempts と last_error を初めに戻し、message_id は変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := insertRow(ctx, t, s, emitParams())
				require.NoError(t, s.MarkFailed(ctx, want.ID, "boom", time.Now().Add(time.Hour)))
				require.NoError(t, s.MarkDead(ctx, want.ID))

				affected, err := s.ReplayDead(ctx, &want.MessageID)
				require.NoError(t, err)
				assert.Equal(t, int64(1), affected)
				assert.Equal(t, want, readRow(ctx, t, s, want.MessageID))
			})
		})
		t.Run("dead でない行を指定しても変えず、0 件を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				pending := insertRow(ctx, t, s, emitParams())
				require.NoError(t, s.MarkFailed(ctx, pending.ID, "boom", time.Now()))
				before := readRow(ctx, t, s, pending.MessageID)

				affected, err := s.ReplayDead(ctx, &pending.MessageID)
				require.NoError(t, err)
				assert.Zero(t, affected)
				assert.Equal(t, before, readRow(ctx, t, s, pending.MessageID))
			})
		})
		t.Run("ゼロ値の message_id を、全件の指定として扱わない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				row := insertRow(ctx, t, s, emitParams())
				require.NoError(t, s.MarkDead(ctx, row.ID))

				affected, err := s.ReplayDead(ctx, &uuid.UUID{})
				require.NoError(t, err)
				assert.Zero(t, affected)
				assert.Equal(t, "dead", readRow(ctx, t, s, row.MessageID).Status)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				_, err := s.ReplayDead(ctx, &uuid.UUID{})
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "ReplayDeadOutbox", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.ReplayDead(canceledContext(t), nil)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_store_DeletePublished(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("cutoffより古いpublished行を削除する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)
				require.NoError(t, s.MarkPublished(ctx, msgs[0].ID))

				deleted, err := s.DeletePublished(ctx, time.Now().Add(time.Hour), 100)
				require.NoError(t, err)
				assert.GreaterOrEqual(t, deleted, int64(1))
			})
		})

		t.Run("cutoffより新しいpublished行が残る場合は0件", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, msgs, 1)
				require.NoError(t, s.MarkPublished(ctx, msgs[0].ID))

				// cutoff(1時間前)より後に published にした行は削除対象外なので 0 件。
				deleted, err := s.DeletePublished(ctx, time.Now().Add(-time.Hour), 100)
				require.NoError(t, err)
				assert.Equal(t, int64(0), deleted)
			})
		})

		t.Run("published_at の古い順に limit 件まで消し、期限と同じ時刻の行は残す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				cutoff := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
				newer := insertPublished(ctx, t, s, cutoff.Add(-time.Hour))
				older := insertPublished(ctx, t, s, cutoff.Add(-2*time.Hour))
				atCutoff := insertPublished(ctx, t, s, cutoff)
				ids := []uuid.UUID{newer, older, atCutoff}

				deleted, err := s.DeletePublished(ctx, cutoff, 0)
				require.NoError(t, err)
				assert.Zero(t, deleted)

				deleted, err = s.DeletePublished(ctx, cutoff, 1)
				require.NoError(t, err)
				assert.Equal(t, int64(1), deleted)
				assert.ElementsMatch(t, []uuid.UUID{newer, atCutoff}, remaining(ctx, t, s, ids))

				deleted, err = s.DeletePublished(ctx, cutoff, 10)
				require.NoError(t, err)
				assert.Equal(t, int64(1), deleted)
				assert.Equal(t, []uuid.UUID{atCutoff}, remaining(ctx, t, s, ids))
			})
		})
		t.Run("published でない行は、published_at が古くても消さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				cutoff := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
				pending := insertPublished(ctx, t, s, cutoff.Add(-time.Hour))
				dead := insertPublished(ctx, t, s, cutoff.Add(-time.Hour))
				setStatus(ctx, t, s, pending, statusPending)
				setStatus(ctx, t, s, dead, statusDead)

				deleted, err := s.DeletePublished(ctx, cutoff, 10)
				require.NoError(t, err)
				assert.Zero(t, deleted)
				assert.ElementsMatch(t, []uuid.UUID{pending, dead}, remaining(ctx, t, s, []uuid.UUID{pending, dead}))
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				_, err := s.DeletePublished(ctx, time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC), 1)
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "DeletePublishedOutbox", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.DeletePublished(canceledContext(t), time.Now(), 1)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})

		t.Run("limit が負なら、SQL を送らずにエラーにする", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				deleted, err := s.DeletePublished(ctx, time.Now(), -1)
				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Zero(t, deleted)
				return nil
			})
			assert.Empty(t, queries)
		})
	})
}

func Test_store_OldestPendingCreatedAt(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pending有無でokを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				createdAt, ok, err := s.OldestPendingCreatedAt(ctx, outboxbndry.ChannelHTTP)
				require.NoError(t, err)
				assert.False(t, ok)
				assert.True(t, createdAt.IsZero())

				_, err = s.Insert(ctx, emitParams())
				require.NoError(t, err)

				createdAt, ok, err = s.OldestPendingCreatedAt(ctx, outboxbndry.ChannelHTTP)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.False(t, createdAt.IsZero())
			})
		})

		t.Run("idが大きくても最も古いcreated_atを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				newer := insertAt(ctx, t, s, emitParams(), base)
				older := insertAt(ctx, t, s, emitParams(), base.Add(-time.Minute))
				require.Greater(t, older, newer)

				createdAt, ok, err := s.OldestPendingCreatedAt(ctx, outboxbndry.ChannelHTTP)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.True(t, createdAt.Equal(base.Add(-time.Minute)), createdAt)
			})
		})

		t.Run("最も古い行がバックオフ中でもそのcreated_atを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertAt(ctx, t, s, emitParams(), base)
				older := insertAt(ctx, t, s, emitParams(), base.Add(-time.Minute))
				require.NoError(t, s.MarkFailed(ctx, older, "retry", time.Now().Add(time.Hour)))

				createdAt, ok, err := s.OldestPendingCreatedAt(ctx, outboxbndry.ChannelHTTP)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.True(t, createdAt.Equal(base.Add(-time.Minute)), createdAt)
			})
		})

		t.Run("先頭がdeadで止まったストリームの後続もpendingとして数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				head := insertAt(ctx, t, s, orderedEmitParams("lag-blocked", 1), base.Add(-time.Hour))
				insertAt(ctx, t, s, orderedEmitParams("lag-blocked", 2), base)
				require.NoError(t, s.MarkDead(ctx, head))

				createdAt, ok, err := s.OldestPendingCreatedAt(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.True(t, createdAt.Equal(base), createdAt)
			})
		})

		t.Run("より古い別チャネル・published・deadの行は選ばない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertAt(ctx, t, s, emitParams(), base)
				insertAt(ctx, t, s, orderedEmitParams("lag-other-channel", 1), base.Add(-time.Hour))
				require.NoError(t, s.MarkPublished(ctx, insertAt(ctx, t, s, emitParams(), base.Add(-2*time.Hour))))
				require.NoError(t, s.MarkDead(ctx, insertAt(ctx, t, s, emitParams(), base.Add(-3*time.Hour))))

				createdAt, ok, err := s.OldestPendingCreatedAt(ctx, outboxbndry.ChannelHTTP)
				require.NoError(t, err)
				assert.True(t, ok)
				assert.True(t, createdAt.Equal(base), createdAt)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				_, _, err := s.OldestPendingCreatedAt(ctx, outboxbndry.ChannelHTTP)
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "OldestPendingOutbox", Status: "success"}}, queries)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, _, err := s.OldestPendingCreatedAt(canceledContext(t), outboxbndry.ChannelHTTP)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

//nolint:paralleltest // committed fixture が並列テストの全体空アサートと衝突するため非並列
func Test_store_OldestPendingCreatedAt_recordLagOnReversedInsertOrder(t *testing.T) {
	const aggregateID = "reversed-insert-order-test"
	ctx := context.Background()
	testDB := testkit.NewTestDB(t)
	testkit.HoldSuiteSerialization(t, testDB)
	s := &store{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	dbCfg := config.NewDatabaseConfig(config.MockConfigForTest(t))
	txm := driver.NewTransactionManager(testDB, dbCfg, logging.NewTestLogger(t), system.NewSleeper())
	t.Cleanup(func() { deleteByAggregateID(ctx, t, s, aggregateID) })

	params := emitParams()
	params.AggregateID = aggregateID
	var early, late *model.Outbox
	require.NoError(t, txm.Do(ctx, func(earlyCtx context.Context) error {
		late = insertRow(ctx, t, s, params)
		early = insertRow(earlyCtx, t, s, params)
		return nil
	}))
	require.Greater(t, early.ID, late.ID)
	require.True(t, early.CreatedAt.Before(late.CreatedAt))

	metrics := mock_relay.NewMockMetrics(gomock.NewController(t))
	metrics.EXPECT().SetLagSeconds(gomock.Any(), outboxbndry.ChannelHTTP.String(), int64(60)).Times(1)
	relay := outboxuc.NewRelay(outboxuc.RelayDeps{
		Store:   s,
		Metrics: metrics,
		Clock:   clocktestkit.NewMockClock(t, early.CreatedAt.Add(time.Minute)),
		Tracer:  observability.NewNoopTracerFactory(t),
	}, outboxbndry.ChannelHTTP)
	require.NoError(t, relay.RecordLag(ctx))
}

func Test_store_ClaimPending_headOfLine(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先行sequenceが未publishの間は後続sequenceをclaimしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				key := "stream-hol-pending"
				first, err := s.Insert(ctx, orderedEmitParams(key, 1))
				require.NoError(t, err)
				second, err := s.Insert(ctx, orderedEmitParams(key, 2))
				require.NoError(t, err)

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				require.Len(t, claimed, 1)
				assert.Equal(t, first, claimed[0].MessageID)

				require.NoError(t, s.MarkPublished(ctx, claimed[0].ID))

				next, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				require.Len(t, next, 1)
				assert.Equal(t, second, next[0].MessageID)
			})
		})

		t.Run("後から作られた行でも、ordering_sequence が小さければ先に claim する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				key := "stream-hol-reversed"
				second := insertRow(ctx, t, s, orderedEmitParams(key, 2))
				first := insertRow(ctx, t, s, orderedEmitParams(key, 1))
				require.Greater(t, first.ID, second.ID)

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				require.Equal(t, []outboxbndry.PendingMessage{pendingMessage(first)}, claimed)

				require.NoError(t, s.MarkPublished(ctx, first.ID))

				next, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				assert.Equal(t, []outboxbndry.PendingMessage{pendingMessage(second)}, next)
			})
		})

		t.Run("間の行が published でも、先頭が未 publish の間は後続を claim しない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				key := "stream-hol-gap"
				first := insertRow(ctx, t, s, orderedEmitParams(key, 1))
				second := insertRow(ctx, t, s, orderedEmitParams(key, 2))
				insertRow(ctx, t, s, orderedEmitParams(key, 3))
				require.NoError(t, s.MarkPublished(ctx, second.ID))

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				assert.Equal(t, []outboxbndry.PendingMessage{pendingMessage(first)}, claimed)
			})
		})

		t.Run("先頭がdeadのストリームは後続をclaimしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				key := "stream-hol-dead"
				_, err := s.Insert(ctx, orderedEmitParams(key, 1))
				require.NoError(t, err)
				_, err = s.Insert(ctx, orderedEmitParams(key, 2))
				require.NoError(t, err)

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				require.Len(t, claimed, 1)
				require.NoError(t, s.MarkDead(ctx, claimed[0].ID))

				blocked, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				assert.Empty(t, blocked)
			})
		})

		t.Run("先行sequenceが別チャネルにあっても後続をclaimしない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first := orderedEmitParams("stream-hol-other-channel", 1)
				first.Channel = outboxbndry.ChannelHTTP
				insertRow(ctx, t, s, first)
				insertRow(ctx, t, s, orderedEmitParams("stream-hol-other-channel", 2))

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				assert.Empty(t, claimed)
			})
		})

		t.Run("順序キーを持たない行は同一チャネルの停止ストリームにも互いにも塞がれない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 停止したストリームと順序を持たない行を同一チャネルに置く。チャネル違いで
				// 分けると外側の絞り込みで先に落ちてしまい、順序キーが NULL の行同士が
				// 互いを先行行と見なさないことを確かめられない。
				blocked := orderedEmitParams("stream-hol-unordered", 1)
				blocked.Channel = outboxbndry.ChannelHTTP
				_, err := s.Insert(ctx, blocked)
				require.NoError(t, err)
				next := orderedEmitParams("stream-hol-unordered", 2)
				next.Channel = outboxbndry.ChannelHTTP
				_, err = s.Insert(ctx, next)
				require.NoError(t, err)

				first, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				second, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)

				got := make([]uuid.UUID, 0, len(claimed))
				for _, m := range claimed {
					got = append(got, m.MessageID)
				}
				// 停止ストリームの先頭 1 件と、順序を持たない 2 件。後続 sequence だけが外れる。
				require.Len(t, got, 3)
				assert.Contains(t, got, first)
				assert.Contains(t, got, second)
			})
		})
	})
}

func Test_store_ClaimPending_channelIsolation(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止しているチャネルの行は別チャネルのclaimを妨げない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// realtime 側は先頭を dead にして停止させる。
				_, err := s.Insert(ctx, orderedEmitParams("stream-isolated", 1))
				require.NoError(t, err)
				realtime, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				require.Len(t, realtime, 1)
				require.NoError(t, s.MarkDead(ctx, realtime[0].ID))

				httpMsg, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, claimed, 1)
				assert.Equal(t, httpMsg, claimed[0].MessageID)
			})
		})

		t.Run("両方のチャネルに pending の行があっても、指定したチャネルの行だけを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				realtimeRow := insertRow(ctx, t, s, orderedEmitParams("stream-both-pending", 1))
				httpRow := insertRow(ctx, t, s, emitParams())

				msgs, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				assert.Equal(t, []outboxbndry.PendingMessage{pendingMessage(httpRow)}, msgs)

				msgs, err = s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				assert.Equal(t, []outboxbndry.PendingMessage{pendingMessage(realtimeRow)}, msgs)
			})
		})
	})
}

func Test_store_CountBlockedStreams(t *testing.T) {
	t.Parallel()

	s, txm := newTestStore(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭がdeadのストリームだけを数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 先頭が pending のストリームは停止していない。
				_, err := s.Insert(ctx, orderedEmitParams("stream-count-alive", 1))
				require.NoError(t, err)

				_, err = s.Insert(ctx, orderedEmitParams("stream-count-dead", 1))
				require.NoError(t, err)
				_, err = s.Insert(ctx, orderedEmitParams("stream-count-dead", 2))
				require.NoError(t, err)

				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
				require.NoError(t, err)
				require.Len(t, claimed, 2)
				// claim は id 昇順なので、2 件目が stream-count-dead の先頭にあたる。
				require.NoError(t, s.MarkDead(ctx, claimed[1].ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})

		t.Run("順序を持たないチャネルは常に0を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := s.Insert(ctx, emitParams())
				require.NoError(t, err)
				claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
				require.NoError(t, err)
				require.Len(t, claimed, 1)
				require.NoError(t, s.MarkDead(ctx, claimed[0].ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelHTTP)
				require.NoError(t, err)
				assert.Equal(t, int64(0), count)
			})
		})

		t.Run("先頭が pending なら、後ろの行が dead でも数えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertRow(ctx, t, s, orderedEmitParams("stream-count-tail-dead", 1))
				tail := insertRow(ctx, t, s, orderedEmitParams("stream-count-tail-dead", 2))
				require.NoError(t, s.MarkDead(ctx, tail.ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Zero(t, count)
			})
		})

		t.Run("1 つの文を決まった名前で送る", func(t *testing.T) {
			t.Parallel()

			queries := observeStore(t, func(ctx context.Context, s *store) error {
				_, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				return err
			})
			assert.Equal(t, []testkit.ObservedQuery{{Name: "CountBlockedStreamsOutbox", Status: "success"}}, queries)
		})

		t.Run("published の行を飛ばして、次の dead を先頭とみなす", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				published := insertRow(ctx, t, s, orderedEmitParams("stream-count-published", 1))
				dead := insertRow(ctx, t, s, orderedEmitParams("stream-count-published", 2))
				require.NoError(t, s.MarkPublished(ctx, published.ID))
				require.NoError(t, s.MarkDead(ctx, dead.ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})
		t.Run("先頭は、id ではなく ordering_sequence の順で決める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				dead := insertRow(ctx, t, s, orderedEmitParams("stream-count-order", 2))
				insertRow(ctx, t, s, orderedEmitParams("stream-count-order", 1))
				require.NoError(t, s.MarkDead(ctx, dead.ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(0), count)
			})
		})
		t.Run("先行の行が別チャネルにあるときは、指定したチャネルの中だけで先頭を決める", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				first := orderedEmitParams("stream-count-split-channel", 1)
				first.Channel = outboxbndry.ChannelHTTP
				insertRow(ctx, t, s, first)
				dead := insertRow(ctx, t, s, orderedEmitParams("stream-count-split-channel", 2))
				require.NoError(t, s.MarkDead(ctx, dead.ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})
		t.Run("先頭から dead が続くストリームは、1 つと数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				for sequence := range int64(3) {
					row := insertRow(ctx, t, s, orderedEmitParams("stream-count-all-dead", sequence+1))
					require.NoError(t, s.MarkDead(ctx, row.ID))
				}

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})
		t.Run("指定したチャネルの、止まったストリームをすべて数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				for _, key := range []string{"stream-count-first", "stream-count-second"} {
					require.NoError(t, s.MarkDead(ctx, insertRow(ctx, t, s, orderedEmitParams(key, 1)).ID))
				}
				other := orderedEmitParams("stream-count-other-channel", 1)
				other.Channel = outboxbndry.ChannelHTTP
				require.NoError(t, s.MarkDead(ctx, insertRow(ctx, t, s, other).ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(2), count)
			})
		})
		t.Run("別のストリームに小さい ordering_sequence の未 publish の行があっても、止まったストリームを数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertRow(ctx, t, s, orderedEmitParams("stream-count-other-alive", 1))
				dead := insertRow(ctx, t, s, orderedEmitParams("stream-count-later-dead", 2))
				require.NoError(t, s.MarkDead(ctx, dead.ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})
		t.Run("http を指定すると、http の行だけで先頭を決めて数える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertRow(ctx, t, s, orderedEmitParams("stream-count-http", 1))
				params := orderedEmitParams("stream-count-http", 2)
				params.Channel = outboxbndry.ChannelHTTP
				require.NoError(t, s.MarkDead(ctx, insertRow(ctx, t, s, params).ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelHTTP)
				require.NoError(t, err)
				assert.Equal(t, int64(1), count)
			})
		})
		t.Run("直前の行が published でも、その前に pending があれば数えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				insertRow(ctx, t, s, orderedEmitParams("stream-count-gap", 1))
				published := insertRow(ctx, t, s, orderedEmitParams("stream-count-gap", 2))
				dead := insertRow(ctx, t, s, orderedEmitParams("stream-count-gap", 3))
				require.NoError(t, s.MarkPublished(ctx, published.ID))
				require.NoError(t, s.MarkDead(ctx, dead.ID))

				count, err := s.CountBlockedStreams(ctx, outboxbndry.ChannelRealtime)
				require.NoError(t, err)
				assert.Equal(t, int64(0), count)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.CountBlockedStreams(canceledContext(t), outboxbndry.ChannelRealtime)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

// newIsolatedStore は、専用スキーマの outbox だけを使う store と、その tx の管理を作ります。
func newIsolatedStore(t *testing.T) (*store, tx.Manager) {
	t.Helper()

	db := testkit.NewIsolatedSchema(t, "outbox").
		Open(t, logging.NewTestLogger(t), func(r testkit.StatementRecord) { assert.Equal(t, "success", r.Status, r.Name) },
			func(l *config.Loader) { l.Database.LockTimeout = 100 * time.Millisecond })
	txm := driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), system.NewSleeper(),
	)
	return &store{tracer: observability.NewMockInfraLayerTracer(t), db: db}, txm
}

// insertStreams は、順序の先頭、同じ順序キーの後続、別の順序キーの行を、この順に作り、先頭と、別の順序キーの行を返します。
func insertStreams(ctx context.Context, t *testing.T, s *store) (*model.Outbox, *model.Outbox) {
	t.Helper()

	head := insertRow(ctx, t, s, orderedEmitParams("stream-a", 1))
	insertRow(ctx, t, s, orderedEmitParams("stream-a", 2))
	return head, insertRow(ctx, t, s, orderedEmitParams("stream-b", 1))
}

// claimInTx は、realtime の行を 1 つの tx で claim し、その message_id を返します。
func claimInTx(ctx context.Context, t *testing.T, s *store, txm tx.Manager) []uuid.UUID {
	t.Helper()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var claimed []outboxbndry.PendingMessage
	require.NoError(t, txm.Do(ctx, func(ctx context.Context) error {
		var err error
		claimed, err = s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 10)
		return err
	}))

	ids := make([]uuid.UUID, len(claimed))
	for i, m := range claimed {
		ids[i] = m.MessageID
	}
	return ids
}

func Test_store_ClaimPending_otherStreams(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭を別の tx がロックしている間は、待たずに、別の順序キーの行だけを取る", func(t *testing.T) {
			t.Parallel()

			s, txm := newIsolatedStore(t)
			head, other := insertStreams(t.Context(), t, s)

			outside := t.Context()
			err := txm.Do(outside, func(ctx context.Context) error {
				held, err := s.ClaimPending(ctx, outboxbndry.ChannelRealtime, 1)
				require.NoError(t, err)
				require.Equal(t, []outboxbndry.PendingMessage{pendingMessage(head)}, held)

				assert.Equal(t, []uuid.UUID{other.MessageID}, claimInTx(outside, t, s, txm))
				return errRollbackForTest
			})
			require.ErrorIs(t, err, errRollbackForTest)
		})

		t.Run("先頭が dead なら、別の順序キーの行だけを取る", func(t *testing.T) {
			t.Parallel()

			s, txm := newIsolatedStore(t)
			head, other := insertStreams(t.Context(), t, s)
			require.NoError(t, s.MarkDead(t.Context(), head.ID))

			assert.Equal(t, []uuid.UUID{other.MessageID}, claimInTx(t.Context(), t, s, txm))
		})

		t.Run("先頭が次の試行を待っていれば、別の順序キーの行だけを取る", func(t *testing.T) {
			t.Parallel()

			s, txm := newIsolatedStore(t)
			head, other := insertStreams(t.Context(), t, s)
			require.NoError(t, s.MarkFailed(t.Context(), head.ID, "boom", time.Now().Add(time.Hour)))

			assert.Equal(t, []uuid.UUID{other.MessageID}, claimInTx(t.Context(), t, s, txm))
		})

		t.Run("順序キーの無い行は、前の行が次の試行を待っていても取る", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			s, txm := newIsolatedStore(t)
			unordered := orderedEmitParams("", 0)
			waiting, next := insertRow(ctx, t, s, unordered), insertRow(ctx, t, s, unordered)
			require.NoError(t, s.MarkFailed(ctx, waiting.ID, "boom", time.Now().Add(time.Hour)))

			assert.Equal(t, []uuid.UUID{next.MessageID}, claimInTx(t.Context(), t, s, txm))
		})
	})
}

func TestRelayOrder(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の送信が一時的に失敗したら、先頭が送れるまで後続を送らない", func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			s, txm := newIsolatedStore(t)
			head := insertRow(ctx, t, s, orderedEmitParams("stream-relay", 1))
			nextParams := orderedEmitParams("stream-relay", 2)
			nextParams.Payload = []byte(`{"order":2}`)
			next := insertRow(ctx, t, s, nextParams)
			payloads := map[uuid.UUID]string{head.MessageID: head.Payload, next.MessageID: next.Payload}
			later := txNow(ctx, t, s).Add(time.Hour)

			var sent, claimedWhileSending []uuid.UUID
			pub := mock_publisher.NewMockPublisher(gomock.NewController(t))
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
				func(_ context.Context, m publisher.Message) error {
					sent = append(sent, m.MessageID)
					assert.JSONEq(t, payloads[m.MessageID], string(m.Payload))
					claimedWhileSending = append(claimedWhileSending, claimInTx(ctx, t, s, txm)...)
					if len(sent) == 1 {
						return xerrors.New("temporarily unavailable")
					}
					return nil
				},
			)
			relay := outboxuc.NewRelay(outboxuc.RelayDeps{
				Txm:       txm,
				Store:     s,
				Publisher: pub,
				Metrics:   mock_relay.NewMockMetrics(gomock.NewController(t)),
				Clock:     clocktestkit.NewMockClock(t, later),
				Logging:   logging.NewTestLogger(t),
				Tracer:    observability.NewNoopTracerFactory(t),
			}, outboxbndry.ChannelRealtime)
			relayBatch := func() outboxuc.RelayResult {
				res, err := relay.RelayBatch(ctx, 10)
				require.NoError(t, err)
				return res
			}

			assert.Equal(t, outboxuc.RelayResult{Claimed: 1}, relayBatch())
			failed := readRow(ctx, t, s, head.MessageID)
			assert.Equal(t, statusPending, failed.Status)
			assert.Equal(t, int32(1), failed.Attempts)
			assert.WithinRange(t, failed.NextAttemptAt, later, later.Add(time.Second))

			assert.Equal(t, outboxuc.RelayResult{}, relayBatch())
			assert.Equal(t, failed, readRow(ctx, t, s, head.MessageID))
			assert.Equal(t, next, readRow(ctx, t, s, next.MessageID))

			q := query.Use(driver.Gorm(ctx, s.db))
			res, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "test.set_next_attempt_at")).
				Where(q.Outbox.ID.Eq(head.ID)).
				UpdateSimple(q.Outbox.NextAttemptAt.Value(later.Add(-2 * time.Hour)))
			require.NoError(t, err)
			require.Equal(t, int64(1), res.RowsAffected)

			assert.Equal(t, outboxuc.RelayResult{Claimed: 1, Published: 1}, relayBatch())
			assert.Equal(t, statusPublished, readRow(ctx, t, s, head.MessageID).Status)
			assert.Equal(t, next, readRow(ctx, t, s, next.MessageID))

			assert.Equal(t, outboxuc.RelayResult{Claimed: 1, Published: 1}, relayBatch())
			assert.Equal(t, statusPublished, readRow(ctx, t, s, next.MessageID).Status)
			assert.Equal(t, []uuid.UUID{head.MessageID, head.MessageID, next.MessageID}, sent)
			assert.Empty(t, claimedWhileSending)
		})
	})
}

func Test_checkLimit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkLimit(context.Background(), 0))
			require.NoError(t, checkLimit(context.Background(), 1))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(context.Background(), -1), apperror.ErrInternal)
		})

		t.Run("負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkLimit(canceledContext(t), -1), apperror.ErrCanceled)
		})
	})
}
