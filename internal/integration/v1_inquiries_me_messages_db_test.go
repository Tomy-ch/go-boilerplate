package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	"go-boilerplate/internal/usecase/idempotency"
	inquiryuc "go-boilerplate/internal/usecase/inquiry"
	ucoutbox "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// testQueryPrefix で始まる名前の文は、テストが送った文です。
const testQueryPrefix = "test."

const injectedFault = "injected fault"

const failFirstThreadUpdatedSQL = `
CREATE SEQUENCE thread_updated_inserts;
CREATE FUNCTION fail_first_thread_updated() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF nextval('thread_updated_inserts') = 1 THEN
        RAISE EXCEPTION 'injected fault' USING ERRCODE = '40001';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER fail_first_thread_updated AFTER INSERT ON outbox
FOR EACH ROW WHEN (NEW.event_type = 'inquiry.thread.updated.v1')
EXECUTE FUNCTION fail_first_thread_updated();`

type postingEnv struct {
	server  *Server
	headers http.Header
	userID  uuid.UUID
	key     string
	body    string
	// reader は、投稿の処理とは別の接続です。
	reader     driver.DatabaseDriver
	logs       func() string
	statements *[]rdbtestkit.StatementRecord
	emit       *faultyEmit
	store      *faultyStore
}

// faultyEmit は、failAt 回目の Emit を、記録の前に失敗させます。0 なら失敗させません。
type faultyEmit struct {
	ucoutbox.EmitUsecase

	failAt int
	calls  int
}

// faultyStore は、failComplete が真の間、Complete を保存の前に失敗させます。
// attempts は、Claim を呼んだ tx の ID です。
type faultyStore struct {
	idempotencybndry.Store

	db           driver.DatabaseDriver
	failComplete bool
	completes    int
	attempts     []string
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

type storedOutbox struct {
	EventType        string
	OrderingKey      string
	OrderingSequence int64
	Status           string
	EnvelopeSequence int64
	PayloadSequence  int64
}

func (f *faultyEmit) Emit(ctx context.Context, in ucoutbox.EmitInput) (uuid.UUID, error) {
	f.calls++
	if f.calls == f.failAt {
		return uuid.UUID{}, xerrors.New(injectedFault)
	}
	return f.EmitUsecase.Emit(ctx, in)
}

func (f *faultyStore) Claim(ctx context.Context, p idempotencybndry.ClaimParams) (bool, error) {
	var id string
	if err := driver.Gorm(driver.WithQueryName(ctx, testQueryPrefix+"tx_id"), f.db).
		Raw("SELECT pg_current_xact_id()::text").Take(&id).Error; err != nil {
		return false, err
	}
	f.attempts = append(f.attempts, id)
	return f.Store.Claim(ctx, p)
}

func (f *faultyStore) Complete(ctx context.Context, p idempotencybndry.CompleteParams) error {
	f.completes++
	if f.failComplete {
		return xerrors.New(injectedFault)
	}
	return f.Store.Complete(ctx, p)
}

func newPostingEnv(t *testing.T) *postingEnv {
	t.Helper()

	schema := rdbtestkit.NewIsolatedSchema(t,
		"idempotency_keys", "inquiries", "inquiry_messages", "realtime_stream_sequences", "outbox")
	logger, logs := logging.NewJSONTestLogger(t, logging.LevelDebug(), logging.LevelError(), nil, time.Now())
	var statements []rdbtestkit.StatementRecord
	db := schema.Open(t, logger, func(r rdbtestkit.StatementRecord) { statements = append(statements, r) },
		func(l *config.Loader) { l.DBConnection.MaxConns, l.DBConnection.MinConns = 2, 1 })
	reader := schema.Open(t, logging.NewTestLogger(t), func(rdbtestkit.StatementRecord) {},
		func(l *config.Loader) { l.DBConnection.MaxConns, l.DBConnection.MinConns = 1, 1 })

	tf := observability.NewNoopTracerFactory(t)
	txm := driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logger, clocktestkit.NewNoopSleeper(t),
	)
	emit := &faultyEmit{EmitUsecase: ucoutbox.NewEmit(outboxsq.New(db, tf), tf)}
	store := &faultyStore{Store: idempotencysq.New(db, tf), db: db}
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
	key, err := uuid.New()
	require.NoError(t, err)
	headers := MakeAvailableUserID(t, e, userID)
	headers.Set("Idempotency-Key", key.String())
	messages.BindHandler(e, tf, uc, idempotency.NewDeps(txm, store, system.NewClock(), nil))

	return &postingEnv{
		server: StartServer(t, e), headers: headers, userID: userID, key: key.String(),
		body: "届きません " + userID.String(), reader: reader, logs: logs, statements: &statements,
		emit: emit, store: store,
	}
}

func (e *postingEnv) post(t *testing.T) (int, string) {
	t.Helper()
	res := e.server.DoJSON(http.MethodPost, meInquiryMessagesPath, map[string]string{"body": e.body}, e.headers)
	raw, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, string(raw)
}

func (e *postingEnv) queryRow(t *testing.T, dest []any, sql string, args ...any) {
	t.Helper()
	require.NoError(t, e.reader.QueryRow(context.Background(), sql, args...).Scan(dest...))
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

// assertWrittenBy は、確定した行が、すべて txID の tx の書いたものであることを確かめます。
func (e *postingEnv) assertWrittenBy(t *testing.T, txID string) {
	t.Helper()
	var writers []string
	var want string
	e.queryRow(t, []any{&writers, &want}, `
		SELECT array_agg(DISTINCT x::text), $1::text::xid8::xid::text FROM (
			SELECT xmin AS x FROM inquiries UNION ALL SELECT xmin FROM inquiry_messages
			UNION ALL SELECT xmin FROM realtime_stream_sequences UNION ALL SELECT xmin FROM outbox
			UNION ALL SELECT xmin FROM idempotency_keys
		) AS writers`, txID)
	assert.Equal(t, []string{want}, writers)
}

func (e *postingEnv) assertAttempts(t *testing.T, want ...string) {
	t.Helper()
	got := make([]string, 0, len(e.store.attempts))
	for _, id := range e.store.attempts {
		var status string
		e.queryRow(t, []any{&status}, "SELECT pg_xact_status($1::text::xid8)", id)
		got = append(got, status)
	}
	assert.Equal(t, want, got)
	assert.Len(t, slices.Compact(slices.Sorted(slices.Values(e.store.attempts))), len(want), "試行ごとに別の tx")
}

// takeStatements は、前に呼んだ後に送った文の名前を、tx ごとに返します。
// tx の外の文と、tx の途中で接続が変わることを許しません。失敗した文には「!」を付けます。
func (e *postingEnv) takeStatements(t *testing.T) [][]string {
	t.Helper()
	var txs [][]string
	var pid uint32
	open := false
	for _, r := range *e.statements {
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
	*e.statements = nil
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

// untilFirstEmit は、最初の投稿が 1 件目の Outbox を書くまでの文です。
func untilFirstEmit(rest ...string) []string {
	return append([]string{
		"begin", "SetClaimLockTimeout", "ClaimIdempotencyKey", "ResetClaimLockTimeout",
		"GetInquiryByUserID", "CreateInquiryIfAbsent", "AllocateStreamSequence", "CreateInquiryMessage",
		"TouchInquiry", "AllocateStreamSequence", "ListInquiryMessages", "InsertOutbox",
	}, rest...)
}

// assertNoSecrets は、投稿の本文と冪等性キーが、ログに出ていないことを確かめます。
func (e *postingEnv) assertNoSecrets(t *testing.T) {
	t.Helper()
	// ログを書く側が終わってから読む。
	e.server.ts.Close()
	out := e.logs()
	require.Contains(t, out, "DB query completed")
	assert.NotContains(t, out, e.body)
	assert.NotContains(t, out, e.key)
}

func (e *postingEnv) assertFailedWithoutRows(t *testing.T) {
	t.Helper()
	status, raw := e.post(t)
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.NotContains(t, raw, injectedFault)
	assert.NotContains(t, raw, e.body)
	assert.NotContains(t, raw, e.key)
	assert.Equal(t, postedRows{}, e.rows(t))
}

// assertPostedOnce は、投稿 1 回分の行が、応答と同じ内容で確定していることを確かめます。
func (e *postingEnv) assertPostedOnce(t *testing.T, raw string, feedSequence int64) {
	t.Helper()
	assert.Equal(t, postedRows{inquiries: 1, messages: 1, sequences: 2, outbox: 2, keys: 1}, e.rows(t))

	var res gen.InquiryMessageResponse
	require.NoError(t, json.Unmarshal([]byte(raw), &res))
	assert.Equal(t, e.body, res.Message.Body)
	assert.Equal(t, int64(1), res.Message.Sequence)

	var id, inquiryID, body, ownerID string
	var sequence int64
	e.queryRow(t, []any{&id, &inquiryID, &body, &sequence, &ownerID}, `
		SELECT m.id::text, i.id::text, m.body, m.stream_sequence, i.user_id::text
		FROM inquiry_messages m JOIN inquiries i ON i.id = m.inquiry_id`)
	assert.Equal(t, res.Message.Id.String(), id)
	assert.Equal(t, res.Message.InquiryId.String(), inquiryID)
	assert.Equal(t, e.body, body)
	assert.Equal(t, int64(1), sequence)
	assert.Equal(t, e.userID.String(), ownerID)

	e.assertOutbox(t, inquiryID, feedSequence)
	e.assertCompletedKey(t, res)
}

func (e *postingEnv) assertOutbox(t *testing.T, inquiryID string, feedSequence int64) {
	t.Helper()
	got := make([]storedOutbox, 2)
	dest := func(o *storedOutbox) []any {
		return []any{
			&o.EventType, &o.OrderingKey, &o.OrderingSequence, &o.Status, &o.EnvelopeSequence, &o.PayloadSequence,
		}
	}
	const query = `
		SELECT o.event_type, o.ordering_key, o.ordering_sequence, o.status,
		       (o.payload->>'sequence')::bigint, (o.payload->'payload'->>'sequence')::bigint
		FROM outbox o JOIN realtime_stream_sequences s
		  ON s.stream_id = o.ordering_key AND s.last_sequence = o.ordering_sequence
		ORDER BY o.id LIMIT 1 OFFSET $1`
	e.queryRow(t, dest(&got[0]), query, 0)
	e.queryRow(t, dest(&got[1]), query, 1)

	assert.Contains(t, got[0].OrderingKey, inquiryID)
	got[0].OrderingKey = ""
	assert.Equal(t, []storedOutbox{
		{EventType: "inquiry.message.created.v1", OrderingSequence: 1, Status: "pending", EnvelopeSequence: 1, PayloadSequence: 1},
		{
			EventType: "inquiry.thread.updated.v1", OrderingKey: "inquiry-feed", OrderingSequence: feedSequence,
			Status: "pending", EnvelopeSequence: feedSequence, PayloadSequence: 1,
		},
	}, got)
}

func (e *postingEnv) assertCompletedKey(t *testing.T, res gen.InquiryMessageResponse) {
	t.Helper()
	var key, status string
	var responseStatus int
	var payload []byte
	e.queryRow(t, []any{&key, &status, &responseStatus, &payload},
		"SELECT idempotency_key, status, response_status, response_payload FROM idempotency_keys")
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
			_, err := env.reader.Exec(context.Background(),
				"INSERT INTO realtime_stream_sequences (stream_id, last_sequence) VALUES ('inquiry-feed', 7)")
			require.NoError(t, err)

			status, first := env.post(t)

			require.Equal(t, http.StatusCreated, status, first)
			assert.Equal(t, [][]string{untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit")},
				env.takeStatements(t))
			env.assertPostedOnce(t, first, 8)
			env.assertWrittenBy(t, env.store.attempts[0])
			before := env.snapshot(t)

			status, second := env.post(t)

			require.Equal(t, http.StatusCreated, status, second)
			assert.JSONEq(t, first, second)
			assert.Equal(t, [][]string{{
				"begin", "SetClaimLockTimeout", "ClaimIdempotencyKey", "ResetClaimLockTimeout", "GetIdempotencyKey", "commit",
			}}, env.takeStatements(t))
			assert.Equal(t, before, env.snapshot(t))
			assert.Equal(t, 2, env.emit.calls)
			env.assertAttempts(t, "committed", "committed")
			env.assertNoSecrets(t)
		})

		t.Run("書き込みの後に直列化の失敗が起きると、最初からやり直し、成功した分だけが残る", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			_, err := env.reader.Exec(context.Background(), failFirstThreadUpdatedSQL)
			require.NoError(t, err)

			status, raw := env.post(t)

			require.Equal(t, http.StatusCreated, status, raw)
			assert.Equal(t, [][]string{
				untilFirstEmit("InsertOutbox!", "rollback"),
				untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit"),
			}, env.takeStatements(t))
			env.assertAttempts(t, "aborted", "committed")
			env.assertPostedOnce(t, raw, 1)
			env.assertWrittenBy(t, env.store.attempts[1])
			env.assertNoSecrets(t)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("2件目のイベントの前で失敗すると、500を返し、行は残らない", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.emit.failAt = 2

			env.assertFailedWithoutRows(t)

			assert.Equal(t, 2, env.emit.calls)
			assert.Equal(t, [][]string{untilFirstEmit("rollback")}, env.takeStatements(t))
			env.assertAttempts(t, "aborted")
			env.assertNoSecrets(t)
		})

		t.Run("結果の保存の前で失敗すると、行は残らず、同じキーの再送は1回だけ成功する", func(t *testing.T) {
			t.Parallel()
			env := newPostingEnv(t)
			env.store.failComplete = true

			env.assertFailedWithoutRows(t)

			assert.Equal(t, 1, env.store.completes)
			assert.Equal(t, [][]string{untilFirstEmit("InsertOutbox", "rollback")}, env.takeStatements(t))

			env.store.failComplete = false
			status, raw := env.post(t)

			require.Equal(t, http.StatusCreated, status, raw)
			assert.Equal(t, [][]string{untilFirstEmit("InsertOutbox", "CompleteIdempotencyKey", "commit")},
				env.takeStatements(t))
			env.assertAttempts(t, "aborted", "committed")
			env.assertPostedOnce(t, raw, 1)
			env.assertWrittenBy(t, env.store.attempts[1])
			env.assertNoSecrets(t)
		})
	})
}
