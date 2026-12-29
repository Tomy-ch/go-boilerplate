package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/config"
	messages "go-boilerplate/internal/controller/handler/v1/inquiries/me/messages"
	"go-boilerplate/internal/controller/handler/v1/inquiries/me/messages/gen"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	inquiryrepo "go-boilerplate/internal/infrastructure/rdb/repository/inquiry"
	idempotencysq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/idempotency"
	outboxsq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/outbox"
	realtimesq "go-boilerplate/internal/infrastructure/rdb/system_cqrs/realtime"
	rdbtestkit "go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	mock_idempotency "go-boilerplate/internal/usecase/boundary/idempotency/mock"
	"go-boilerplate/internal/usecase/idempotency"
	inquiryuc "go-boilerplate/internal/usecase/inquiry"
	ucoutbox "go-boilerplate/internal/usecase/outbox"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// testQueryPrefix で始まる名前の文は、テストが送った文です。
const testQueryPrefix = "test."

const currentTxIDSQL = "SELECT pg_current_xact_id()::text"

const injectedFault = "injected fault"

// failOnceSQL は、最初に動いたときだけ直列化の失敗を起こす関数を作ります。シーケンスは、取り消しても戻りません。
const failOnceSQL = `
CREATE SEQUENCE fail_once_calls;
CREATE FUNCTION fail_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nextval('fail_once_calls') = 1 THEN
        RAISE EXCEPTION 'injected fault' USING ERRCODE = '40001';
    END IF;
    RETURN NEW;
END $$;`

const failOnceOnThreadUpdatedSQL = failOnceSQL + `
CREATE TRIGGER fail_once AFTER INSERT ON outbox
FOR EACH ROW WHEN (NEW.event_type = 'inquiry.thread.updated.v1') EXECUTE FUNCTION fail_once();`

const failOnceOnCompleteSQL = failOnceSQL + `
CREATE TRIGGER fail_once AFTER UPDATE ON idempotency_keys
FOR EACH ROW WHEN (NEW.status = 'completed') EXECUTE FUNCTION fail_once();`

const failOnceOnCommitSQL = failOnceSQL + `
CREATE CONSTRAINT TRIGGER fail_once AFTER UPDATE ON idempotency_keys DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW WHEN (NEW.status = 'completed') EXECUTE FUNCTION fail_once();`

const dbTestTimeout = 30 * time.Second

type postingEnv struct {
	server  *Server
	headers http.Header
	userID  uuid.UUID
	key     string
	// usedKeys は、使ったすべてのキーです。
	usedKeys []string
	body     string
	// reader は、投稿の処理とは別の接続です。
	reader driver.DatabaseDriver
	logs   func() string
	trace  *postingTrace
}

// postingTrace は、投稿の処理の記録と、起こす失敗です。サーバーとテストの両方の goroutine が使います。
type postingTrace struct {
	mu         sync.Mutex
	statements []rdbtestkit.StatementRecord
	attempts   []string

	emits, completes atomic.Int32
	failEmitAt       atomic.Int32
	failComplete     atomic.Bool
	hold             atomic.Pointer[heldPost]
}

// heldPost は、先の投稿の COMMIT の前に、後の投稿がそのロックを待つことを確かめるための通知です。
type heldPost struct {
	saved     chan struct{}
	saveOnce  sync.Once
	waiterPID chan int
	waiterEnd chan struct{}
}

type postResult struct {
	status int
	body   string
	err    error
}

type postedRows struct {
	inquiries, messages, sequences, outbox, keys int
}

type storedView struct {
	ID        string    `json:"id"`
	InquiryID string    `json:"inquiryId"`
	Body      string    `json:"body"`
	Sequence  int64     `json:"sequence"`
	CreatedAt time.Time `json:"createdAt"`
}

type storedMessage struct {
	ID         string
	InquiryID  string
	AuthorKind string
	AuthorID   string
	Body       string
	Sequence   int64
	CreatedAt  time.Time
}

type storedOutbox struct {
	Channel          string
	EventType        string
	AggregateID      string
	OrderingKey      string
	OrderingSequence int64
	Status           string
}

func (r *postingTrace) addStatement(s rdbtestkit.StatementRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statements = append(r.statements, s)
}

func (r *postingTrace) addAttempt(txID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts = append(r.attempts, txID)
}

func (r *postingTrace) takeStatements() []rdbtestkit.StatementRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	taken := r.statements
	r.statements = nil
	return taken
}

func (r *postingTrace) attemptIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.attempts)
}

// newEmit は、failEmitAt 回目の Emit を記録の前に失敗させ、ほかは inner に渡します。
func (r *postingTrace) newEmit(t *testing.T, inner ucoutbox.EmitUsecase) ucoutbox.EmitUsecase {
	t.Helper()
	m := mock_outbox.NewMockEmitUsecase(gomock.NewController(t))
	m.EXPECT().Emit(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, in ucoutbox.EmitInput) (uuid.UUID, error) {
			if r.emits.Add(1) == r.failEmitAt.Load() {
				return uuid.UUID{}, xerrors.New(injectedFault)
			}
			return inner.Emit(ctx, in)
		},
	)
	return m
}

// newStore は、Claim を呼んだ tx の ID を記録し、failComplete が真の間は Complete を保存の前に失敗させます。
func (r *postingTrace) newStore(
	t *testing.T, inner idempotencybndry.Store, db driver.DatabaseDriver,
) idempotencybndry.Store {
	t.Helper()
	m := mock_idempotency.NewMockStore(gomock.NewController(t))
	m.EXPECT().Claim(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, p idempotencybndry.ClaimParams) (bool, error) {
			var id string
			if err := driver.Gorm(driver.WithQueryName(ctx, testQueryPrefix+"tx_id"), db).
				Raw(currentTxIDSQL).Take(&id).Error; err != nil {
				return false, err
			}
			r.addAttempt(id)
			if h := r.hold.Load(); h != nil && h.isSaved() {
				if err := rdbtestkit.SendBackendPID(driver.WithQueryName(ctx, testQueryPrefix+"pid"), db, h.waiterPID); err != nil {
					return false, err
				}
			}
			return inner.Claim(ctx, p)
		},
	)
	m.EXPECT().Get(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(inner.Get)
	m.EXPECT().Complete(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, p idempotencybndry.CompleteParams) error {
			r.completes.Add(1)
			if r.failComplete.Load() {
				return xerrors.New(injectedFault)
			}
			if err := inner.Complete(ctx, p); err != nil {
				return err
			}
			h := r.hold.Load()
			if h == nil {
				return nil
			}
			h.saveOnce.Do(func() { close(h.saved) })
			return rdbtestkit.WaitUntilBlocked(
				driver.WithQueryName(ctx, testQueryPrefix+"wait_until_blocked"), db, h.waiterPID, h.waiterEnd,
			)
		},
	)
	return m
}

func (h *heldPost) isSaved() bool {
	select {
	case <-h.saved:
		return true
	default:
		return false
	}
}

func newPostingEnv(t *testing.T) *postingEnv {
	t.Helper()

	schema := rdbtestkit.NewIsolatedSchema(t,
		"idempotency_keys", "inquiries", "inquiry_messages", "realtime_stream_sequences", "outbox")
	logger, logs := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), nil, time.Now())
	trace := &postingTrace{}
	db := schema.Open(t, logger, trace.addStatement,
		func(l *config.Loader) { l.DBConnection.MaxConns, l.DBConnection.MinConns = 2, 1 })
	reader := schema.Open(t, logging.NewTestLogger(t), func(rdbtestkit.StatementRecord) {},
		func(l *config.Loader) { l.DBConnection.MaxConns, l.DBConnection.MinConns = 1, 1 })

	tf := observability.NewNoopTracerFactory(t)
	txm := driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logger, clocktestkit.NewNoopSleeper(t),
	)
	emit := trace.newEmit(t, ucoutbox.NewEmit(outboxsq.New(db, tf), tf))
	store := trace.newStore(t, idempotencysq.New(db, tf), db)
	uc := inquiryuc.New(inquiryuc.Deps{
		Txm:       txm,
		Clock:     system.NewClock(),
		Repo:      inquiryrepo.New(db, tf),
		Sequences: realtimesq.NewSequenceAllocator(db, tf),
		Emit:      emit,
		Tracer:    tf,
	})

	e := echo.New()
	UseAppErrorHandlerWithLogger(t, e, logger)
	userID, err := uuid.New()
	require.NoError(t, err)
	headers := MakeAvailableUserID(t, e, userID)
	messages.BindHandler(e, tf, uc, idempotency.NewDeps(txm, store, system.NewClock(), nil))

	server := StartServer(t, e)
	server.client.Timeout = dbTestTimeout
	env := &postingEnv{
		server: server, headers: headers, userID: userID,
		body: "届きません " + userID.String(), reader: reader, logs: logs, trace: trace,
	}
	env.useNewKey(t)
	return env
}

func (e *postingEnv) post(t *testing.T) (int, string) {
	t.Helper()
	res := e.server.DoJSON(http.MethodPost, meInquiryMessagesPath, map[string]string{"body": e.body}, e.headers)
	raw, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, string(raw)
}

// postOverlapping は、同じキーで重ねた、先の投稿と後の投稿の結果を、その順に返します。
func (e *postingEnv) postOverlapping(t *testing.T) (postResult, postResult) {
	t.Helper()
	h := &heldPost{saved: make(chan struct{}), waiterPID: make(chan int, 1), waiterEnd: make(chan struct{})}
	e.trace.hold.Store(h)
	defer e.trace.hold.Store(nil)

	body, err := json.Marshal(map[string]string{"body": e.body})
	require.NoError(t, err)
	first := make(chan postResult, 1)
	go func() { first <- e.send(t.Context(), body) }()
	select {
	case <-h.saved:
	case res := <-first:
		require.FailNow(t, "結果を保存する前に、先の投稿が終わった", "%+v", res)
	}
	second := e.send(t.Context(), body)
	close(h.waiterEnd)
	return <-first, second
}

// send は、別の goroutine からも呼べるように、失敗をエラーで返します。
func (e *postingEnv) send(ctx context.Context, body []byte) postResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.server.baseURL+meInquiryMessagesPath, bytes.NewReader(body))
	if err != nil {
		return postResult{err: err}
	}
	req.Header = e.headers.Clone()
	req.Header.Set("Content-Type", "application/json")
	res, err := e.server.client.Do(req)
	if err != nil {
		return postResult{err: err}
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	return postResult{status: res.StatusCode, body: string(raw), err: err}
}

func (e *postingEnv) queryRow(t *testing.T, dest []any, sql string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), dbTestTimeout)
	defer cancel()
	require.NoError(t, e.reader.QueryRow(ctx, sql, args...).Scan(dest...))
}

func (e *postingEnv) exec(t *testing.T, sql string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), dbTestTimeout)
	defer cancel()
	_, err := e.reader.Exec(ctx, sql)
	require.NoError(t, err)
}

// useNewKey は、次の投稿から使うキーを変えます。
func (e *postingEnv) useNewKey(t *testing.T) {
	t.Helper()
	key, err := uuid.New()
	require.NoError(t, err)
	e.key = key.String()
	e.headers.Set("Idempotency-Key", e.key)
	e.usedKeys = append(e.usedKeys, e.key)
}

func (e *postingEnv) rows(t *testing.T) postedRows {
	t.Helper()
	var r postedRows
	e.queryRow(t, []any{&r.inquiries, &r.messages, &r.sequences, &r.outbox, &r.keys}, `
		SELECT (SELECT count(*) FROM inquiries), (SELECT count(*) FROM inquiry_messages),
		       (SELECT count(*) FROM realtime_stream_sequences), (SELECT count(*) FROM outbox),
		       (SELECT count(*) FROM idempotency_keys)`)
	return r
}

func (e *postingEnv) snapshot(t *testing.T) string {
	t.Helper()
	var s string
	e.queryRow(t, []any{&s}, `
		SELECT jsonb_agg(r ORDER BY r::text)::text FROM (
			SELECT to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text) AS r FROM inquiries t
			UNION ALL SELECT to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text) FROM inquiry_messages t
			UNION ALL SELECT to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text) FROM realtime_stream_sequences t
			UNION ALL SELECT to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text) FROM outbox t
			UNION ALL SELECT to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text) FROM idempotency_keys t
		) AS all_rows`)
	return s
}

// firstPost は、1 通目の投稿の行です。次の投稿で変わってよいのは、問い合わせの更新日時だけです。
func (e *postingEnv) firstPost(t *testing.T, key string) string {
	t.Helper()
	var s string
	e.queryRow(t, []any{&s}, `
		SELECT jsonb_build_array(
			(SELECT jsonb_agg(to_jsonb(t) - 'updated_at') FROM inquiries t),
			(SELECT jsonb_agg(to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text))
			 FROM inquiry_messages t WHERE t.stream_sequence = 1),
			(SELECT jsonb_agg(to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text) ORDER BY t.id)
			 FROM outbox t WHERE t.id IN (SELECT id FROM outbox ORDER BY id LIMIT 2)),
			(SELECT jsonb_agg(to_jsonb(t) || jsonb_build_object('xmin', t.xmin::text))
			 FROM idempotency_keys t WHERE t.idempotency_key = $1)
		)::text`, key)
	return s
}

func (e *postingEnv) assertWrittenBy(t *testing.T, txIDs ...string) {
	t.Helper()
	var writers, want []string
	e.queryRow(t, []any{&writers, &want}, `
		SELECT array_agg(DISTINCT x::text), ARRAY(SELECT id::xid8::xid::text FROM unnest($1::text[]) AS id) FROM (
			SELECT xmin AS x FROM inquiries UNION ALL SELECT xmin FROM inquiry_messages
			UNION ALL SELECT xmin FROM realtime_stream_sequences UNION ALL SELECT xmin FROM outbox
			UNION ALL SELECT xmin FROM idempotency_keys
		) AS writers`, txIDs)
	assert.ElementsMatch(t, want, writers)
}

// requireAttempts は、試行ごとの tx の結果を確かめ、最後の試行の tx の ID を返します。
func (e *postingEnv) requireAttempts(t *testing.T, want ...string) string {
	t.Helper()
	ids := e.trace.attemptIDs()
	require.Len(t, ids, len(want))
	got := make([]string, 0, len(ids))
	for _, id := range ids {
		var status string
		e.queryRow(t, []any{&status}, "SELECT pg_xact_status($1::text::xid8)", id)
		got = append(got, status)
	}
	require.Equal(t, want, got)
	require.Len(t, slices.Compact(slices.Sorted(slices.Values(ids))), len(want), "試行ごとに別の tx")
	return ids[len(ids)-1]
}

// takeStatements は、前に呼んだ後の文を、tx ごとに返します。
// テストが送った文は除き、tx の制御の文は操作の名前で表します。失敗した文には「!」を付けます。
func (e *postingEnv) takeStatements(t *testing.T) [][]string {
	t.Helper()
	var txs [][]string
	var pid uint32
	open := false
	for _, r := range e.trace.takeStatements() {
		if r.Operation == "begin" {
			require.False(t, open, "前の tx が終わる前に、次の tx が始まっている")
			txs, pid, open = append(txs, nil), r.PID, true
		}
		require.True(t, open, "tx の外で文を送っている: %+v", r)
		require.Equal(t, pid, r.PID, "tx と違う接続で文を送っている: %+v", r)
		if name := statementLabel(r); name != "" {
			txs[len(txs)-1] = append(txs[len(txs)-1], name)
		}
		if r.Operation == "commit" || r.Operation == "rollback" {
			open = false
		}
	}
	require.False(t, open, "tx が終わっていない")
	return txs
}

func statementLabel(r rdbtestkit.StatementRecord) string {
	if strings.HasPrefix(r.Name, testQueryPrefix) {
		return ""
	}
	name := r.Name
	if r.Operation == "begin" || r.Operation == "commit" || r.Operation == "rollback" {
		name = r.Operation
	}
	if r.Status != "success" {
		name += "!"
	}
	return name
}

// untilFirstEmit は、最初の投稿が 1 件目の Outbox を書くまでの文に、rest を続けたものです。
func untilFirstEmit(rest ...string) []string {
	return untilFirstEmitWith("inquiry.create_if_absent", rest...)
}

func untilFirstEmitWith(inquiryStatement string, rest ...string) []string {
	return append([]string{
		"begin", "SetClaimLockTimeout", "ClaimIdempotencyKey", "ResetClaimLockTimeout",
		"inquiry.find_active_by_user_id", inquiryStatement, "AllocateStreamSequence", "inquiry.create_message",
		"inquiry.update", "AllocateStreamSequence", "inquiry.list_messages", "InsertOutbox",
	}, rest...)
}

func (e *postingEnv) assertNoSecrets(t *testing.T) {
	t.Helper()
	// ログを書く側が終わってから読む。
	e.server.ts.Close()
	out := e.logs()
	require.Contains(t, out, "DB query completed")
	assert.NotContains(t, out, e.body)
	for _, key := range e.usedKeys {
		assert.NotContains(t, out, key)
	}
}

func (e *postingEnv) assertFails(t *testing.T) {
	t.Helper()
	res := e.server.DoJSON(http.MethodPost, meInquiryMessagesPath, map[string]string{"body": e.body}, e.headers)
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	raw := string(body)
	res.Body = io.NopCloser(strings.NewReader(raw))
	AssertErrorResponse(t, res, http.StatusInternalServerError)
	assert.NotContains(t, raw, injectedFault)
	assert.NotContains(t, raw, e.body)
	assert.NotContains(t, raw, e.key)
}

// assertPosted は、n 通目の投稿の行が、応答と同じ内容で確定し、その後に何も増えていないことを確かめます。
func (e *postingEnv) assertPosted(t *testing.T, raw string, n int, feedSequence int64) {
	t.Helper()
	assert.Equal(t, postedRows{inquiries: 1, messages: n, sequences: 2, outbox: 2 * n, keys: n}, e.rows(t))

	var res gen.InquiryMessageResponse
	require.NoError(t, json.Unmarshal([]byte(raw), &res))
	assert.Equal(t, e.body, res.Message.Body)
	assert.Equal(t, int64(n), res.Message.Sequence)

	var row storedMessage
	var ownerID string
	var updatedAt time.Time
	e.queryRow(t, []any{
		&row.ID, &row.InquiryID, &row.AuthorKind, &row.AuthorID, &row.Body, &row.Sequence, &row.CreatedAt,
		&ownerID, &updatedAt,
	}, `
		SELECT m.id::text, m.inquiry_id::text, m.author_kind, m.author_subject_id::text, m.body, m.stream_sequence,
		       m.created_at, i.user_id::text, i.updated_at
		FROM inquiry_messages m JOIN inquiries i ON i.id = m.inquiry_id WHERE m.stream_sequence = $1`, n)
	assert.Equal(t, e.userID.String(), ownerID)
	assert.True(t, res.Message.CreatedAt.Equal(row.CreatedAt), "%s と %s", res.Message.CreatedAt, row.CreatedAt)
	createdAt := row.CreatedAt.UTC().Format(time.RFC3339Nano)
	row.CreatedAt = time.Time{}
	assert.Equal(t, storedMessage{
		ID: res.Message.Id.String(), InquiryID: res.Message.InquiryId.String(),
		AuthorKind: string(res.Message.AuthorKind), AuthorID: e.userID.String(), Body: e.body, Sequence: int64(n),
	}, row)
	assert.Equal(t, "user", row.AuthorKind)

	e.assertOutbox(t, 2*n-2, storedOutbox{
		Channel: "realtime", EventType: "inquiry.message.created.v1", AggregateID: row.InquiryID,
		OrderingKey: row.InquiryID, OrderingSequence: int64(n), Status: "pending",
	}, createdAt, map[string]any{
		"messageId": row.ID, "inquiryId": row.InquiryID, "author": map[string]any{"kind": "user"},
		"body": e.body, "sequence": n, "createdAt": createdAt,
	})
	e.assertOutbox(t, 2*n-1, storedOutbox{
		Channel: "realtime", EventType: "inquiry.thread.updated.v1", AggregateID: row.InquiryID,
		OrderingKey: "inquiry-feed", OrderingSequence: feedSequence, Status: "pending",
	}, createdAt, map[string]any{
		"inquiryId": row.InquiryID, "userId": e.userID.String(), "sequence": n,
		"updatedAt": updatedAt.UTC().Format(time.RFC3339Nano),
	})
	e.assertCompletedKey(t, res)
}

// assertOutbox は、offset 件を飛ばした次のイベントの列と封筒を確かめます。位置は、採番の行の最後の値とも比べます。
func (e *postingEnv) assertOutbox(t *testing.T, offset int, want storedOutbox, occurredAt string, payload map[string]any) {
	t.Helper()
	var got storedOutbox
	var envelope string
	var last int64
	e.queryRow(t, []any{
		&last, &got.Channel, &got.EventType, &got.AggregateID, &got.OrderingKey, &got.OrderingSequence, &got.Status, &envelope,
	}, `
		SELECT s.last_sequence, o.delivery_channel, o.event_type, o.aggregate_id, o.ordering_key, o.ordering_sequence, o.status,
		       o.payload::text
		FROM outbox o JOIN realtime_stream_sequences s
		  ON s.stream_id = o.ordering_key
		ORDER BY o.id LIMIT 1 OFFSET $1`, offset)
	assert.Equal(t, want, got)
	assert.Equal(t, want.OrderingSequence, last)

	wantEnvelope, err := json.Marshal(map[string]any{
		"type": want.EventType, "eventId": "", "streamId": want.OrderingKey,
		"sequence": strconv.FormatInt(want.OrderingSequence, 10), "occurredAt": occurredAt,
		"schemaVersion": 1, "payload": payload,
	})
	require.NoError(t, err)
	assert.JSONEq(t, string(wantEnvelope), envelope)
}

func (e *postingEnv) assertCompletedKey(t *testing.T, res gen.InquiryMessageResponse) {
	t.Helper()
	var key, status string
	var responseStatus int
	var payload []byte
	e.queryRow(t, []any{&key, &status, &responseStatus, &payload},
		"SELECT idempotency_key, status, response_status, response_payload FROM idempotency_keys WHERE idempotency_key = $1", e.key)
	assert.Equal(t, e.key, key)
	assert.Equal(t, "completed", status)
	assert.Equal(t, http.StatusCreated, responseStatus)

	var view storedView
	require.NoError(t, json.Unmarshal(payload, &view))
	assert.Equal(t, res.Message.Id.String(), view.ID)
	assert.Equal(t, res.Message.InquiryId.String(), view.InquiryID)
	assert.Equal(t, res.Message.Body, view.Body)
	assert.Equal(t, res.Message.Sequence, view.Sequence)
	assert.True(t, res.Message.CreatedAt.Equal(view.CreatedAt))
}

func TestV1InquiriesMeMessagesDB_Integration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じキーで再送すると、同じ201を返し、行は1回分のまま変わらない", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.exec(t, "INSERT INTO realtime_stream_sequences (stream_id, last_sequence) VALUES ('inquiry-feed', 7)")

			status, first := env.post(t)

			require.Equal(t, http.StatusCreated, status, first)
			assert.Equal(t, [][]string{untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit")},
				env.takeStatements(t))
			env.assertPosted(t, first, 1, 8)
			env.assertWrittenBy(t, env.requireAttempts(t, "committed"))
			before := env.snapshot(t)

			status, second := env.post(t)

			require.Equal(t, http.StatusCreated, status, second)
			assert.JSONEq(t, first, second)
			assert.Equal(t, [][]string{{
				"begin", "SetClaimLockTimeout", "ClaimIdempotencyKey", "ResetClaimLockTimeout", "GetIdempotencyKey", "commit",
			}}, env.takeStatements(t))
			assert.Equal(t, before, env.snapshot(t))
			assert.Equal(t, int32(2), env.trace.emits.Load())
			env.requireAttempts(t, "committed", "committed")
			env.assertNoSecrets(t)
		})

		t.Run("同じキーの投稿が重なると、後の投稿は先の確定を待って同じ201を返し、行は1回分だけになる", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)

			first, second := env.postOverlapping(t)

			require.NoError(t, first.err)
			require.NoError(t, second.err)
			require.Equal(t, http.StatusCreated, first.status, first.body)
			require.Equal(t, http.StatusCreated, second.status, second.body)
			assert.JSONEq(t, first.body, second.body)
			env.assertPosted(t, first.body, 1, 1)
			env.requireAttempts(t, "committed", "committed")
			env.assertWrittenBy(t, env.trace.attemptIDs()[0])
			assert.Equal(t, int32(2), env.trace.emits.Load())
			assert.Equal(t, int32(1), env.trace.completes.Load())
			env.assertNoSecrets(t)
		})

		t.Run("書き込みの後に直列化の失敗が起きると、最初からやり直し、成功した分だけが残る", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.exec(t, failOnceOnThreadUpdatedSQL)

			status, raw := env.post(t)

			require.Equal(t, http.StatusCreated, status, raw)
			assert.Equal(t, [][]string{
				untilFirstEmit("InsertOutbox!", "rollback"),
				untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit"),
			}, env.takeStatements(t))
			env.assertPosted(t, raw, 1, 1)
			env.assertWrittenBy(t, env.requireAttempts(t, "aborted", "committed"))
			env.assertNoSecrets(t)
		})

		t.Run("結果の保存で直列化の失敗が起きても、最初からやり直し、成功した分だけが残る", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.exec(t, failOnceOnCompleteSQL)

			status, raw := env.post(t)

			require.Equal(t, http.StatusCreated, status, raw)
			assert.Equal(t, [][]string{
				untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey!", "rollback"),
				untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit"),
			}, env.takeStatements(t))
			env.assertWrittenBy(t, env.requireAttempts(t, "aborted", "committed"))
			env.assertPosted(t, raw, 1, 1)
			env.assertNoSecrets(t)
		})

		t.Run("COMMITで直列化の失敗が起きると、最初からやり直し、確定した試行の結果を返す", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.exec(t, failOnceOnCommitSQL)

			status, first := env.post(t)

			require.Equal(t, http.StatusCreated, status, first)
			assert.Equal(t, [][]string{
				untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit!"),
				untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit"),
			}, env.takeStatements(t))
			env.assertPosted(t, first, 1, 1)
			env.assertWrittenBy(t, env.requireAttempts(t, "aborted", "committed"))
			before := env.snapshot(t)

			status, second := env.post(t)

			require.Equal(t, http.StatusCreated, status, second)
			assert.JSONEq(t, first, second)
			assert.Equal(t, before, env.snapshot(t))
			env.assertNoSecrets(t)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既にある問い合わせへの投稿が失敗しても、前の行は変わらず、再送は次の番号に1回だけ足される", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			status, first := env.post(t)
			require.Equal(t, http.StatusCreated, status, first)
			before := env.snapshot(t)
			firstKey := env.key
			firstPost := env.firstPost(t, firstKey)
			env.trace.takeStatements()
			env.useNewKey(t)
			env.trace.failComplete.Store(true)

			env.assertFails(t)

			assert.Equal(t, before, env.snapshot(t))
			assert.Equal(t, [][]string{untilFirstEmitWith("inquiry.lock_by_id", "InsertOutbox", "rollback")}, env.takeStatements(t))

			env.trace.failComplete.Store(false)
			status, second := env.post(t)

			require.Equal(t, http.StatusCreated, status, second)
			assert.Equal(t, [][]string{
				untilFirstEmitWith("inquiry.lock_by_id", "InsertOutbox", "CompleteIdempotencyKey", "commit"),
			}, env.takeStatements(t))
			last := env.requireAttempts(t, "committed", "aborted", "committed")
			env.assertWrittenBy(t, env.trace.attemptIDs()[0], last)
			assert.Equal(t, firstPost, env.firstPost(t, firstKey))
			env.assertPosted(t, second, 2, 2)
			env.assertNoSecrets(t)
		})

		t.Run("2件目のイベントの前で失敗すると、500を返し、行は残らない", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.trace.failEmitAt.Store(2)

			env.assertFails(t)
			assert.Equal(t, postedRows{}, env.rows(t))

			assert.Equal(t, int32(2), env.trace.emits.Load())
			assert.Equal(t, [][]string{untilFirstEmit("rollback")}, env.takeStatements(t))
			env.requireAttempts(t, "aborted")
			env.assertNoSecrets(t)
		})

		t.Run("結果の保存の前で失敗すると、行は残らず、同じキーの再送は1回だけ成功する", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.trace.failComplete.Store(true)

			env.assertFails(t)
			assert.Equal(t, postedRows{}, env.rows(t))

			assert.Equal(t, int32(1), env.trace.completes.Load())
			assert.Equal(t, [][]string{untilFirstEmit("InsertOutbox", "rollback")}, env.takeStatements(t))

			env.trace.failComplete.Store(false)
			status, raw := env.post(t)

			require.Equal(t, http.StatusCreated, status, raw)
			assert.Equal(t, [][]string{untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit")},
				env.takeStatements(t))
			env.assertPosted(t, raw, 1, 1)
			env.assertWrittenBy(t, env.requireAttempts(t, "aborted", "committed"))
			env.assertNoSecrets(t)
		})
	})
}
