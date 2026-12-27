package outbox

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	outboxuc "go-boilerplate/internal/usecase/outbox"
	mock_relay "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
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

	messageID, err := s.Insert(ctx, params)
	require.NoError(t, err)

	var id int64
	require.NoError(t, driver.New(ctx, s.db).QueryRow(
		ctx, "UPDATE outbox SET created_at = $2 WHERE message_id = $1 RETURNING id", messageID.String(), createdAt,
	).Scan(&id))
	return id
}

// canceledContext は、キャンセル済みの context を返すテストヘルパーです。
func canceledContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.Insert(canceledContext(t), emitParams())
			require.ErrorIs(t, err, apperror.ErrCanceled)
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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.ClaimPending(canceledContext(t), outboxbndry.ChannelHTTP, 10)
			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

// Test_store_ClaimPending_concurrentSkipLocked は、ADR-0056 (skip-locked-outbox-relay) の核である多インスタンス排他
// （FOR UPDATE SKIP LOCKED により別々の並行 tx が同一 pending 行を二重 claim しない）を、
// 2 コネクション（= 2 tx）を並行させて DB レベルで検証します。
//
// testkit の WithinTx は txLock で全 tx を直列化するため、この並行排他は構造的に再現できません。
// そこで idempotency 側の並行テストと同様に driver.NewTransactionManager を直接使い 2 tx を並行走行させます。
// SKIP LOCKED は両 tx から見える committed 行を必要とするため、本テストのみ非並列にし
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
		_ = txm.Do(context.Background(), func(ctx context.Context) error {
			_, err := driver.New(ctx, testDB).Exec(ctx, "DELETE FROM outbox WHERE aggregate_id = $1", aggregateID)
			return err
		})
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
	assertSkipLockedContention(t, txm.Do, s, 10, 2, 0)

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

	// 部分 skip: 保持側が 1 行だけロックし、競合側は残り 1 行を取得できる（ロック済のみ skip）。
	assertSkipLockedContention(t, txm.Do, s, 1, 1, 1)
}

// assertSkipLockedContention は、保持側 tx が holderLimit 件をロックして保持する間に競合側 tx を走らせ、
// 保持側が wantHolder 件・競合側が wantContender 件を claim することを検証します（SKIP LOCKED の排他/部分 skip）。
// 保持側は行を残さないよう最後に rollback します。do は TransactionManager.Do を渡します。
func assertSkipLockedContention(
	t *testing.T,
	do func(context.Context, func(context.Context) error) error,
	s *store,
	holderLimit int32,
	wantHolder, wantContender int,
) {
	t.Helper()

	holderClaimed := make(chan struct{})
	release := make(chan struct{})
	holderDone := make(chan error, 1)

	var once sync.Once
	rel := func() { once.Do(func() { close(release) }) }
	t.Cleanup(rel) // 失敗時も保持側 goroutine をリークさせない

	go func() {
		holderDone <- do(context.Background(), func(ctx context.Context) error {
			claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, holderLimit)
			if err != nil {
				return err
			}
			if len(claimed) != wantHolder {
				return xerrors.New(fmt.Sprintf("holder: expected to claim %d rows, got %d", wantHolder, len(claimed)))
			}
			close(holderClaimed)
			<-release
			return errRollbackForTest
		})
	}()

	select {
	case <-holderClaimed:
	case err := <-holderDone:
		require.NoError(t, err, "保持側 tx が claim 前に失敗した")
		return
	}

	contenderErr := do(context.Background(), func(ctx context.Context) error {
		claimed, err := s.ClaimPending(ctx, outboxbndry.ChannelHTTP, 10)
		if err != nil {
			return err
		}
		assert.Len(t, claimed, wantContender, "SKIP LOCKED: ロック済行は skip し、未ロック行のみ取得する")
		return nil
	})
	require.NoError(t, contenderErr)

	rel()
	require.ErrorIs(t, <-holderDone, errRollbackForTest)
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
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			_, err := s.DeletePublished(canceledContext(t), time.Now(), 1)
			require.ErrorIs(t, err, apperror.ErrCanceled)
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
	const (
		aggregateID = "reversed-insert-order-test"
		insertSQL   = `INSERT INTO outbox (aggregate_type, aggregate_id, event_type, payload, delivery_channel)
			VALUES ('Resource', $1, 'resource.created.v1', '{}', $2) RETURNING id, created_at`
	)
	ctx := context.Background()
	testDB := testkit.NewTestDB(t)
	testkit.HoldSuiteSerialization(t, testDB)
	s := &store{tracer: observability.NewMockInfraLayerTracer(t), db: testDB}
	autoCommit := driver.New(ctx, testDB)
	t.Cleanup(func() {
		_, err := autoCommit.Exec(ctx, "DELETE FROM outbox WHERE aggregate_id = $1", aggregateID)
		require.NoError(t, err)
	})

	early, err := testDB.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = early.Rollback(ctx) })

	var (
		earlyID, lateID int64
		earlyAt, lateAt time.Time
	)
	channel := outboxbndry.ChannelHTTP.String()
	require.NoError(t, autoCommit.QueryRow(ctx, insertSQL, aggregateID, channel).Scan(&lateID, &lateAt))
	require.NoError(t, early.QueryRow(ctx, insertSQL, aggregateID, channel).Scan(&earlyID, &earlyAt))
	require.NoError(t, early.Commit(ctx))
	require.Greater(t, earlyID, lateID)
	require.True(t, earlyAt.Before(lateAt))

	metrics := mock_relay.NewMockMetrics(gomock.NewController(t))
	metrics.EXPECT().SetLagSeconds(gomock.Any(), channel, int64(60)).Times(1)
	relay := outboxuc.NewRelay(outboxuc.RelayDeps{
		Store:   s,
		Metrics: metrics,
		Clock:   clocktestkit.NewMockClock(t, earlyAt.Add(time.Minute)),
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
