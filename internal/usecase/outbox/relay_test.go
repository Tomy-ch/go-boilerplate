package outbox_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	"go-boilerplate/internal/usecase/boundary/clock/testkit"
	outboxbndry "go-boilerplate/internal/usecase/boundary/outbox"
	mock_outbox "go-boilerplate/internal/usecase/boundary/outbox/mock"
	"go-boilerplate/internal/usecase/boundary/publisher"
	mock_publisher "go-boilerplate/internal/usecase/boundary/publisher/mock"
	"go-boilerplate/internal/usecase/boundary/tx"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/outbox"
	mock_relay "go-boilerplate/internal/usecase/outbox/mock"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const deadWarning = "outbox message marked dead by permanent publish failure"

// deadRecord は、dead の警告に載った内容です。
type deadRecord struct {
	messageID, eventType, cause string
}

// passthroughManager は、fn をそのまま実行する tx.Manager mock を返します。
func passthroughManager(t *testing.T, ctrl *gomock.Controller) tx.Manager {
	t.Helper()
	m := mock_tx.NewMockManager(ctrl)
	m.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	).Times(1)
	return m
}

// retryingManager は、fn が失敗したら 1 回だけ再実行する tx.Manager mock を返します（自動再試行の模擬）。
func retryingManager(t *testing.T, ctrl *gomock.Controller) tx.Manager {
	t.Helper()
	m := mock_tx.NewMockManager(ctrl)
	m.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error {
			if err := fn(ctx); err == nil {
				return nil
			}
			return fn(ctx)
		},
	).Times(1)
	return m
}

// commitRetryingManager は、fn の成功後の 1 回目のコミットだけが失敗し、fn を再実行する tx.Manager mock を返します。
func commitRetryingManager(t *testing.T, ctrl *gomock.Controller) tx.Manager {
	t.Helper()
	m := mock_tx.NewMockManager(ctrl)
	m.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error {
			require.NoError(t, fn(ctx))
			return fn(ctx)
		},
	).Times(1)
	return m
}

// observedManager は、fn が成功した時点で afterFn を呼び、その戻り値を返す tx.Manager mock を返します。
func observedManager(t *testing.T, ctrl *gomock.Controller, afterFn func() error) tx.Manager {
	t.Helper()
	m := mock_tx.NewMockManager(ctrl)
	m.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, fn func(context.Context) error) error {
			if err := fn(ctx); err != nil {
				return err
			}
			return afterFn()
		},
	).Times(1)
	return m
}

// newObservedRelay は、dead の警告を捕捉できる RelayUsecase と、警告の内容を出力順に返す関数を返します。
func newObservedRelay(
	t *testing.T, txm func(warned func() []deadRecord) tx.Manager,
	store outboxbndry.Store, pub publisher.Publisher, metrics outbox.Metrics,
) (outbox.RelayUsecase, func() []deadRecord) {
	t.Helper()
	logger, observed := logging.NewObservedTestLogger(t)
	warned := func() []deadRecord {
		entries := observed.FilterMessage(deadWarning).All()
		records := make([]deadRecord, 0, len(entries))
		for _, e := range entries {
			fields := e.ContextMap()
			records = append(records, deadRecord{
				messageID: fmt.Sprint(fields[logging.MessageIDKey]),
				eventType: fmt.Sprint(fields[logging.EventTypeKey]),
				cause:     fmt.Sprint(fields[logging.JobErrorKey]),
			})
		}
		return records
	}
	deps := relayDeps(t, txm(warned), store, pub, metrics, time.Time{})
	deps.Logging = logger
	return outbox.NewRelay(deps, outboxbndry.ChannelHTTP), warned
}

// rejection は、m の dead が警告に載るときの内容と、その原因になる恒久失敗を返します。
func rejection(m outboxbndry.PendingMessage) (deadRecord, error) {
	err := xerrors.Join(apperror.ErrPermanent, xerrors.New("rejected "+m.EventType))
	return deadRecord{messageID: m.MessageID.String(), eventType: m.EventType, cause: err.Error()}, err
}

// saltedMessage は、salt ごとに異なる message_id と種別を持つ pending エントリを返します。
func saltedMessage(t *testing.T, id int64, salt string) outboxbndry.PendingMessage {
	t.Helper()
	m := pendingMessage(t)
	m.ID = id
	m.MessageID = uuidtestkit.NewTestFromSalt(t, salt)
	m.EventType = salt + ".v1"
	return m
}

func newRelayWithMetrics(
	t *testing.T, txm tx.Manager, store outboxbndry.Store, pub publisher.Publisher, metrics outbox.Metrics,
) outbox.RelayUsecase {
	t.Helper()
	return newRelayForChannel(t, txm, store, pub, metrics, outboxbndry.ChannelHTTP)
}

// newRelayForChannel は、担当チャネルを差し替えた RelayUsecase を組み立てます。
// 既定チャネル固定のヘルパーだけで検証すると、実装が u.channel を参照せず定数へ退行しても
// mock の期待値と実引数が同じ定数で一致し続けるため、退行が検出できません。
func newRelayForChannel(
	t *testing.T, txm tx.Manager, store outboxbndry.Store, pub publisher.Publisher,
	metrics outbox.Metrics, channel outboxbndry.Channel,
) outbox.RelayUsecase {
	t.Helper()
	return outbox.NewRelay(relayDeps(t, txm, store, pub, metrics, time.Time{}), channel)
}

// relayDeps は、テスト用の RelayDeps を組み立てます。
func relayDeps(
	t *testing.T, txm tx.Manager, store outboxbndry.Store, pub publisher.Publisher,
	metrics outbox.Metrics, now time.Time,
) outbox.RelayDeps {
	t.Helper()
	return outbox.RelayDeps{
		Txm:       txm,
		Store:     store,
		Publisher: pub,
		Metrics:   metrics,
		Clock:     testkit.NewMockClock(t, now),
		Logging:   logging.NewTestLogger(t),
		Tracer:    observability.NewNoopTracerFactory(t),
	}
}

func newRelay(t *testing.T, txm tx.Manager, store outboxbndry.Store, pub publisher.Publisher) outbox.RelayUsecase {
	t.Helper()
	return newRelayWithMetrics(t, txm, store, pub, otelmetrics.NewNoopOutboxMetrics(t))
}

func pendingMessage(t *testing.T) outboxbndry.PendingMessage {
	t.Helper()
	return outboxbndry.PendingMessage{
		ID:        1,
		MessageID: uuidtestkit.NewTestFromSalt(t, "msg"),
		EventType: "e.v1",
		Payload:   []byte(`{"v":1}`),
	}
}

func TestNewRelay(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("全依存を渡すと非nilのRelayUsecaseを生成する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			got := newRelay(t, mock_tx.NewMockManager(ctrl), mock_outbox.NewMockStore(ctrl),
				mock_publisher.NewMockPublisher(ctrl))

			assert.NotNil(t, got)
		})
	})
}

func Test_relayUsecase_RelayBatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pending が無い場合は publish せず 0 を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return(nil, nil)

			got, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, 0, got.Claimed)
			assert.Equal(t, 0, got.Published)
		})

		t.Run("publish 成功で MarkPublished し claim 件数を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, m publisher.Message) error {
					assert.Equal(t, msg.MessageID, m.MessageID)
					assert.Equal(t, msg.EventType, m.EventType)
					assert.Equal(t, msg.Payload, m.Payload)
					return nil
				},
			)
			store.EXPECT().MarkPublished(gomock.Any(), msg.ID).Return(nil)

			got, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, 1, got.Claimed)
			assert.Equal(t, 1, got.Published)
		})

		t.Run("batchSize が 0 以下なら既定値で claim する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, outbox.DefaultBatchSize).Return(nil, nil)

			_, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 0)

			require.NoError(t, err)
		})

		t.Run("publish が一時失敗なら MarkFailed のみ行い dead 化しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(xerrors.New("publish failed"))
			store.EXPECT().MarkFailed(gomock.Any(), msg.ID, gomock.Any(), gomock.Any()).Return(nil)

			got, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, 1, got.Claimed)
			assert.Equal(t, 0, got.Published)
		})

		t.Run("非致命な publish 失敗と成功が混在しても tx は巻き戻さず成功分のみ Published に数える", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg1 := pendingMessage(t)
			msg2 := pendingMessage(t)
			msg2.ID = 2

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
				Return([]outboxbndry.PendingMessage{msg1, msg2}, nil)
			gomock.InOrder(
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(xerrors.New("publish failed")),
				store.EXPECT().MarkFailed(gomock.Any(), msg1.ID, gomock.Any(), gomock.Any()).Return(nil),
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil),
				store.EXPECT().MarkPublished(gomock.Any(), msg2.ID).Return(nil),
			)

			got, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, 2, got.Claimed)
			assert.Equal(t, 1, got.Published)
		})

		t.Run("realtime チャネルで構築すると claim も lag もそのチャネルで行う", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			metrics := mock_relay.NewMockMetrics(ctrl)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelRealtime, int32(100)).Return(nil, nil)

			got, err := newRelayForChannel(t, passthroughManager(t, ctrl), store, pub, metrics,
				outboxbndry.ChannelRealtime).
				RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, 0, got.Claimed)
		})

		t.Run("保存済みヘッダ JSON を復元して publish へ渡す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)
			msg.Headers = []byte(`{"traceparent":"00-x"}`)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, m publisher.Message) error {
					assert.Equal(t, map[string]string{"traceparent": "00-x"}, m.Headers)
					return nil
				},
			)
			store.EXPECT().MarkPublished(gomock.Any(), msg.ID).Return(nil)

			_, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.NoError(t, err)
		})

		t.Run("ヘッダ JSON が壊れていてもヘッダ無しで publish を継続する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)
			msg.Headers = []byte(`not json`)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, m publisher.Message) error {
					assert.Nil(t, m.Headers)
					return nil
				},
			)
			store.EXPECT().MarkPublished(gomock.Any(), msg.ID).Return(nil)

			_, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.NoError(t, err)
		})

		t.Run("publish が恒久失敗なら MarkDead し担当チャネルの dead として計上する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelRealtime, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).
				Return(xerrors.Join(apperror.ErrPermanent, xerrors.New("rejected")))
			store.EXPECT().MarkFailed(gomock.Any(), msg.ID, gomock.Any(), gomock.Any()).Return(nil)
			store.EXPECT().MarkDead(gomock.Any(), msg.ID).Return(nil)
			metrics := mock_relay.NewMockMetrics(ctrl)
			metrics.EXPECT().IncDead(gomock.Any(), outboxbndry.ChannelRealtime.String()).Times(1)

			got, err := newRelayForChannel(
				t, passthroughManager(t, ctrl), store, pub, metrics, outboxbndry.ChannelRealtime,
			).RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, 1, got.Claimed)
			assert.Equal(t, 0, got.Published)
		})

		t.Run("複数の dead はトランザクションの確定後にだけ 1 件 1 回ずつ計上と警告をする", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			metrics := mock_relay.NewMockMetrics(ctrl)
			first, sent, last := saltedMessage(t, 1, "first"), saltedMessage(t, 2, "sent"), saltedMessage(t, 3, "last")
			firstRecord, firstErr := rejection(first)
			lastRecord, lastErr := rejection(last)

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
				Return([]outboxbndry.PendingMessage{first, sent, last}, nil)
			gomock.InOrder(
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(firstErr),
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil),
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(lastErr),
			)
			store.EXPECT().MarkFailed(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			store.EXPECT().MarkDead(gomock.Any(), first.ID).Return(nil)
			store.EXPECT().MarkDead(gomock.Any(), last.ID).Return(nil)
			store.EXPECT().MarkPublished(gomock.Any(), sent.ID).Return(nil)

			counted := 0
			metrics.EXPECT().IncDead(gomock.Any(), outboxbndry.ChannelHTTP.String()).
				Do(func(context.Context, string) { counted++ }).Times(2)

			relay, warned := newObservedRelay(t, func(warned func() []deadRecord) tx.Manager {
				return observedManager(t, ctrl, func() error {
					assert.Zero(t, counted)
					assert.Empty(t, warned())
					return nil
				})
			}, store, pub, metrics)
			got, err := relay.RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, outbox.RelayResult{Claimed: 3, Published: 1}, got)
			assert.Equal(t, []deadRecord{firstRecord, lastRecord}, warned())
		})

		t.Run("自動再試行で成功したら最後の試行で dead にした分だけを計上し警告する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			metrics := mock_relay.NewMockMetrics(ctrl)
			rolledBack, failing := saltedMessage(t, 1, "rolled-back"), saltedMessage(t, 2, "failing")
			committed := saltedMessage(t, 3, "committed")
			_, rolledBackErr := rejection(rolledBack)
			committedRecord, committedErr := rejection(committed)

			gomock.InOrder(
				store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
					Return([]outboxbndry.PendingMessage{rolledBack, failing}, nil),
				store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
					Return([]outboxbndry.PendingMessage{committed}, nil),
			)
			gomock.InOrder(
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(rolledBackErr),
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil),
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(committedErr),
			)
			store.EXPECT().MarkFailed(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			store.EXPECT().MarkDead(gomock.Any(), rolledBack.ID).Return(nil)
			store.EXPECT().MarkDead(gomock.Any(), committed.ID).Return(nil)
			store.EXPECT().MarkPublished(gomock.Any(), failing.ID).Return(xerrors.New("mark failed"))
			metrics.EXPECT().IncDead(gomock.Any(), outboxbndry.ChannelHTTP.String()).Times(1)

			relay, warned := newObservedRelay(t, func(func() []deadRecord) tx.Manager {
				return retryingManager(t, ctrl)
			}, store, pub, metrics)
			got, err := relay.RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, outbox.RelayResult{Claimed: 1}, got)
			assert.Equal(t, []deadRecord{committedRecord}, warned())
		})

		t.Run("コミットの失敗で自動再試行したら最後の試行で dead にした分だけを計上し警告する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			metrics := mock_relay.NewMockMetrics(ctrl)
			rolledBack, committed := saltedMessage(t, 1, "rolled-back"), saltedMessage(t, 2, "committed")
			_, rolledBackErr := rejection(rolledBack)
			committedRecord, committedErr := rejection(committed)

			gomock.InOrder(
				store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
					Return([]outboxbndry.PendingMessage{rolledBack}, nil),
				store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
					Return([]outboxbndry.PendingMessage{committed}, nil),
			)
			gomock.InOrder(
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(rolledBackErr),
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(committedErr),
			)
			store.EXPECT().MarkFailed(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
			store.EXPECT().MarkDead(gomock.Any(), rolledBack.ID).Return(nil)
			store.EXPECT().MarkDead(gomock.Any(), committed.ID).Return(nil)
			metrics.EXPECT().IncDead(gomock.Any(), outboxbndry.ChannelHTTP.String()).Times(1)

			relay, warned := newObservedRelay(t, func(func() []deadRecord) tx.Manager {
				return commitRetryingManager(t, ctrl)
			}, store, pub, metrics)
			got, err := relay.RelayBatch(context.Background(), 100)

			require.NoError(t, err)
			assert.Equal(t, outbox.RelayResult{Claimed: 1}, got)
			assert.Equal(t, []deadRecord{committedRecord}, warned())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("dead にした後の行の更新が失敗したら計上も警告もしない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			dead, failing := saltedMessage(t, 1, "dead"), saltedMessage(t, 2, "failing")
			wantErr := xerrors.New("mark failed")

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
				Return([]outboxbndry.PendingMessage{dead, failing}, nil)
			gomock.InOrder(
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).
					Return(xerrors.Join(apperror.ErrPermanent, xerrors.New("rejected"))),
				pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil),
			)
			store.EXPECT().MarkFailed(gomock.Any(), dead.ID, gomock.Any(), gomock.Any()).Return(nil)
			store.EXPECT().MarkDead(gomock.Any(), dead.ID).Return(nil)
			store.EXPECT().MarkPublished(gomock.Any(), failing.ID).Return(wantErr)

			relay, warned := newObservedRelay(t, func(func() []deadRecord) tx.Manager {
				return passthroughManager(t, ctrl)
			}, store, pub, mock_relay.NewMockMetrics(ctrl))
			got, err := relay.RelayBatch(context.Background(), 100)

			require.ErrorIs(t, err, wantErr)
			assert.Zero(t, got)
			assert.Empty(t, warned())
		})

		t.Run("dead にした後のコミットが失敗したら計上も警告もしない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			dead := saltedMessage(t, 1, "dead")
			wantErr := xerrors.New("commit failed")

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
				Return([]outboxbndry.PendingMessage{dead}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).
				Return(xerrors.Join(apperror.ErrPermanent, xerrors.New("rejected")))
			store.EXPECT().MarkFailed(gomock.Any(), dead.ID, gomock.Any(), gomock.Any()).Return(nil)
			store.EXPECT().MarkDead(gomock.Any(), dead.ID).Return(nil)

			relay, warned := newObservedRelay(t, func(func() []deadRecord) tx.Manager {
				return observedManager(t, ctrl, func() error { return wantErr })
			}, store, pub, mock_relay.NewMockMetrics(ctrl))
			got, err := relay.RelayBatch(context.Background(), 100)

			require.ErrorIs(t, err, wantErr)
			assert.Zero(t, got)
			assert.Empty(t, warned())
		})

		t.Run("ClaimPending のエラーは 0 件とエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			wantErr := xerrors.New("claim failed")

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return(nil, wantErr)

			got, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.ErrorIs(t, err, wantErr)
			assert.Equal(t, 0, got.Claimed)
			assert.Equal(t, 0, got.Published)
		})

		t.Run("MarkPublished のエラーは tx を巻き戻すエラーとして返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)
			wantErr := xerrors.New("mark failed")

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil)
			store.EXPECT().MarkPublished(gomock.Any(), msg.ID).Return(wantErr)

			_, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("MarkDead のエラーは tx を巻き戻すエラーとして返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)
			wantErr := xerrors.New("dead failed")

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).
				Return(xerrors.Join(apperror.ErrPermanent, xerrors.New("rejected")))
			store.EXPECT().MarkFailed(gomock.Any(), msg.ID, gomock.Any(), gomock.Any()).Return(nil)
			store.EXPECT().MarkDead(gomock.Any(), msg.ID).Return(wantErr)

			_, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.ErrorIs(t, err, wantErr)
		})

		t.Run("複数メッセージ混在で2件目の DB マーク失敗時は DoWithResult が零値 RelayResult とエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			wantErr := xerrors.New("mark failed")

			msg1 := pendingMessage(t)
			msg2 := pendingMessage(t)
			msg2.ID = 2

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).
				Return([]outboxbndry.PendingMessage{msg1, msg2}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil).Times(2)
			store.EXPECT().MarkPublished(gomock.Any(), msg1.ID).Return(nil)
			store.EXPECT().MarkPublished(gomock.Any(), msg2.ID).Return(wantErr)

			got, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.ErrorIs(t, err, wantErr)
			assert.Equal(t, 0, got.Claimed)
			assert.Equal(t, 0, got.Published)
		})

		t.Run("MarkFailed のエラーは tx を巻き戻すエラーとして返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			pub := mock_publisher.NewMockPublisher(ctrl)
			msg := pendingMessage(t)
			wantErr := xerrors.New("mark failed")

			store.EXPECT().ClaimPending(gomock.Any(), outboxbndry.ChannelHTTP, int32(100)).Return([]outboxbndry.PendingMessage{msg}, nil)
			pub.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(xerrors.New("publish failed"))
			store.EXPECT().MarkFailed(gomock.Any(), msg.ID, gomock.Any(), gomock.Any()).Return(wantErr)

			_, err := newRelay(t, passthroughManager(t, ctrl), store, pub).
				RelayBatch(context.Background(), 100)

			require.ErrorIs(t, err, wantErr)
		})
	})
}

func Test_relayUsecase_RecordLag(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

	build := func(t *testing.T, store outboxbndry.Store, metrics outbox.Metrics) outbox.RelayUsecase {
		t.Helper()
		ctrl := gomock.NewController(t)
		return outbox.NewRelay(
			relayDeps(t, mock_tx.NewMockManager(ctrl), store, mock_publisher.NewMockPublisher(ctrl), metrics, now),
			outboxbndry.ChannelHTTP,
		)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("pending 行があれば経過秒数を lag として記録し nil を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			store.EXPECT().OldestPendingCreatedAt(gomock.Any(), outboxbndry.ChannelHTTP).Return(now.Add(-time.Minute), true, nil)
			metrics := mock_relay.NewMockMetrics(ctrl)
			metrics.EXPECT().SetLagSeconds(gomock.Any(), outboxbndry.ChannelHTTP.String(), int64(60)).Times(1)

			require.NoError(t, build(t, store, metrics).RecordLag(context.Background()))
		})

		t.Run("pending 行が無ければ 0 を記録して nil を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			store.EXPECT().OldestPendingCreatedAt(gomock.Any(), outboxbndry.ChannelHTTP).Return(time.Time{}, false, nil)
			metrics := mock_relay.NewMockMetrics(ctrl)
			metrics.EXPECT().SetLagSeconds(gomock.Any(), outboxbndry.ChannelHTTP.String(), int64(0)).Times(1)

			require.NoError(t, build(t, store, metrics).RecordLag(context.Background()))
		})

		t.Run("now より未来の created_at は負の lag を 0 にクランプする", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			store.EXPECT().OldestPendingCreatedAt(gomock.Any(), outboxbndry.ChannelHTTP).Return(now.Add(time.Minute), true, nil)
			metrics := mock_relay.NewMockMetrics(ctrl)
			metrics.EXPECT().SetLagSeconds(gomock.Any(), outboxbndry.ChannelHTTP.String(), int64(0)).Times(1)

			require.NoError(t, build(t, store, metrics).RecordLag(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("OldestPendingCreatedAt のエラーを伝播し lag は記録しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			wantErr := xerrors.New("lag query failed")
			store.EXPECT().OldestPendingCreatedAt(gomock.Any(), outboxbndry.ChannelHTTP).Return(time.Time{}, false, wantErr)
			// エラー時は SetLagSeconds を呼ばない。
			metrics := mock_relay.NewMockMetrics(ctrl)

			require.ErrorIs(t, build(t, store, metrics).RecordLag(context.Background()), wantErr)
		})
	})
}

func Test_relayUsecase_RecordBlockedStreams(t *testing.T) {
	t.Parallel()

	build := func(t *testing.T, store outboxbndry.Store, metrics outbox.Metrics) outbox.RelayUsecase {
		t.Helper()
		ctrl := gomock.NewController(t)
		return outbox.NewRelay(
			relayDeps(t, mock_tx.NewMockManager(ctrl), store, mock_publisher.NewMockPublisher(ctrl), metrics, time.Time{}),
			outboxbndry.ChannelHTTP,
		)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止中ストリーム数を自チャネルの属性付きで記録し nil を返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			metrics := mock_relay.NewMockMetrics(ctrl)

			store.EXPECT().CountBlockedStreams(gomock.Any(), outboxbndry.ChannelHTTP).Return(int64(3), nil)
			metrics.EXPECT().SetBlockedStreams(gomock.Any(), outboxbndry.ChannelHTTP.String(), int64(3)).Times(1)

			require.NoError(t, build(t, store, metrics).RecordBlockedStreams(context.Background()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("CountBlockedStreams のエラーを伝播し記録しない", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mock_outbox.NewMockStore(ctrl)
			metrics := mock_relay.NewMockMetrics(ctrl)
			wantErr := xerrors.New("count failed")

			store.EXPECT().CountBlockedStreams(gomock.Any(), outboxbndry.ChannelHTTP).Return(int64(0), wantErr)

			require.ErrorIs(t, build(t, store, metrics).RecordBlockedStreams(context.Background()), wantErr)
		})
	})
}
