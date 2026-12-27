package txpoc_test

import (
	"context"
	"database/sql/driver"
	"io"
	"maps"
	"math"
	"net"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	formCopy = "copy"

	stageSeed     = "seed"
	stageGenFirst = "gen-first"
	stageRaw      = "raw"
	stageCopy     = "copy"
	stageGenLast  = "gen-last"

	outcomeOther = "other"
)

var (
	errCopyInjected = xerrors.New("injected in the COPY callback")
	errRowsNotReady = xerrors.New("no row to leave unread")
)

// pipelineResult は、Gen・Raw・COPY・Gen の順に書いた 4 段を、同じ tx の中から見た結果です。
type pipelineResult struct {
	copied            int64
	genReadByBorrowed bool
	copyReadByGen     bool
	rows, stages      int
	samePID, sameXact bool
}

// copyRun は、COPY を含む 1 つの tx の終わり方です。
type copyRun struct {
	reached  bool
	returned bool
	err      error
	outcome  any
	window   txpoc.PGWindow
	observed map[string]any
	checkErr error
}

type copyEnd struct {
	at          time.Time
	err         error
	outcome     any
	seedVisible bool
}

// copyNotice は、注入か終わりの知らせです。end があれば終わりです。注入は終わりより先に届きます。
type copyNotice struct {
	injected time.Time
	end      *copyEnd
}

type besideCopy struct {
	rows int
	err  error
}

func newCopyEnv(t *testing.T) *pgEnv {
	t.Helper()
	return newPgEnv(t, pgEnvOptions{ddl: []string{"schema.sql"}, maxConns: 1})
}

func copyRows() []txpoc.PGCopyRow {
	return []txpoc.PGCopyRow{{ID: 11, Stage: stageCopy}, {ID: 12, Stage: stageCopy}}
}

func writePipeline(ctx context.Context, db *gorm.DB) (pipelineResult, error) {
	var res pipelineResult
	if err := createCopySample(ctx, db, 1, stageGenFirst); err != nil {
		return res, err
	}
	stage, err := txpoc.ReadPGStage(ctx, 1)
	if err != nil {
		return res, err
	}
	res.genReadByBorrowed = stage == stageGenFirst
	if err := db.Exec("INSERT INTO copy_samples (id, stage) VALUES (?, ?)", 2, stageRaw).Error; err != nil {
		return res, err
	}
	if res.copied, err = txpoc.CopyPGRows(ctx, copyRows(), nil); err != nil {
		return res, err
	}
	copied, err := listCopySamples(ctx, db, stageCopy)
	if err != nil {
		return res, err
	}
	res.copyReadByGen = len(copied) == 2 && copied[0].ID == 11 && copied[1].ID == 12
	if err := createCopySample(ctx, db, 3, stageGenLast); err != nil {
		return res, err
	}
	tx, err := ctxTx(ctx)
	if err != nil {
		return res, err
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT stage), bool_and(backend_pid = pg_backend_pid()),
bool_and(xact_id = pg_current_xact_id()::text) FROM copy_samples`).Scan(&res.rows, &res.stages, &res.samePID, &res.sameXact)
	return res, err
}

func (e *pgEnv) visibleStages(ctx context.Context) (int, error) {
	var n int
	err := e.admin.QueryRow(ctx, "SELECT count(DISTINCT stage) FROM "+e.table("copy_samples")).Scan(&n)
	return n, err
}

func (e *pgEnv) countStage(ctx context.Context, stage string) (int, error) {
	var n int
	err := e.admin.QueryRow(ctx, "SELECT count(*) FROM "+e.table("copy_samples")+" WHERE stage = $1", stage).Scan(&n)
	return n, err
}

func (e *pgEnv) backendPID(ctx context.Context) (int, error) {
	var pid int
	err := e.mgr.Do(ctx, func(ctx context.Context) error {
		tx, err := ctxTx(ctx)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid)
	})
	return pid, err
}

// settled は、cond が hangLimit のうちに成り立つかを返します。
func settled(cond func() bool) bool {
	for deadline := time.Now().Add(hangLimit); ; time.Sleep(copyPoll) {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// runCopy は、種の 1 行を書いた tx の中で body を実行し、終わり方と、その後の接続・行・次の tx を調べます。
// body は、確かめる場所に届いたら injected を 1 回だけ呼びます。戻る期限の hangLimit は、呼んだ時刻から終わった時刻までで見ます。
// copyWait を過ぎても戻らなければ、後の項目は調べません。
func (e *pgEnv) runCopy(ctx context.Context, t *testing.T, body func(ctx context.Context, injected func()) error) copyRun {
	t.Helper()
	// 測る tx を取り消しても、前後の確認は続ける。
	checkCtx := context.WithoutCancel(ctx)
	pid, err := e.backendPID(checkCtx)
	require.NoError(t, err)
	opened := e.measured.Stats().NewConnsCount()
	mark := e.tap.Mark()

	notices := make(chan copyNotice, 2)
	go e.runSeeded(ctx, func(ctx context.Context) error {
		return body(ctx, func() { notices <- copyNotice{injected: time.Now()} })
	}, notices)
	run, end, within := awaitCopyEnd(notices)
	run.window = e.tap.Since(mark)
	if !run.returned {
		run.observed = map[string]any{"returnedWithinLimit": false}
		return run
	}
	run.err, run.outcome = end.err, end.outcome
	run.observed, run.checkErr = e.afterCopy(checkCtx, pid, opened)
	run.observed["returnedWithinLimit"] = within
	run.observed["outcome"] = end.outcome
	run.observed["seedVisibleBeforeInjection"] = end.seedVisible
	return run
}

// awaitCopyEnd は、注入を copyWait まで待ち、注入の後は、終わりを改めて copyWait まで待ちます。
// 3 つ目の戻り値は、注入から hangLimit のうちに終わったかです。知らせを読む側が遅れても変わらないよう、知らせに書かれた時刻で決めます。
func awaitCopyEnd(notices <-chan copyNotice) (copyRun, copyEnd, bool) {
	var (
		run      copyRun
		injected time.Time
	)
	for {
		n, ok := nextNotice(notices)
		switch {
		case !ok:
			return run, copyEnd{}, false
		case n.end != nil:
			run.returned = true
			return run, *n.end, run.reached && n.end.at.Sub(injected) <= hangLimit
		}
		run.reached, injected = true, n.injected
	}
}

// nextNotice は、次の知らせを copyWait まで待ちます。期限と同時に届いていた知らせも受け取ります。
func nextNotice(notices <-chan copyNotice) (copyNotice, bool) {
	select {
	case n := <-notices:
		return n, true
	case <-time.After(copyWait):
	}
	select {
	case n := <-notices:
		return n, true
	default:
		return copyNotice{}, false
	}
}

// runSeeded は、種の行を書いてから body を実行し、panic と Goexit も含めた終わり方を notices へ送ります。
func (e *pgEnv) runSeeded(ctx context.Context, body func(context.Context) error, notices chan<- copyNotice) {
	end := copyEnd{outcome: "goexit"}
	defer func() {
		if r := recover(); r != nil {
			end.outcome = outcomeOther
			if r == any(errCopyInjected) {
				end.outcome = "panic"
			}
		}
		end.at = time.Now()
		notices <- copyNotice{end: &end}
	}()
	err := e.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
		if err := createCopySample(ctx, db, 1, stageSeed); err != nil {
			return err
		}
		seeds, err := listCopySamples(ctx, db, stageSeed)
		if err != nil {
			return err
		}
		end.seedVisible = len(seeds) == 1
		return body(ctx)
	})
	end.err, end.outcome = err, copyOutcome(err)
}

// afterCopy は、接続が返るのを hangLimit まで待ってから、残った行と次の tx を調べます。
// 捨てる接続は、Do が戻った後に別の goroutine が閉じるので、戻った直後の数では決められません。返らなければ、次の tx は始めません。
// 調べられなかった項目は結果に入れず、その理由をエラーで返します。
func (e *pgEnv) afterCopy(ctx context.Context, oldPID int, opened int64) (map[string]any, error) {
	idle := settled(func() bool { return e.measured.Stats().AcquiredConns() == 0 && e.sqlDB.Stats().InUse == 0 })
	acquired, inUse := e.measured.Stats().AcquiredConns(), e.sqlDB.Stats().InUse
	if !idle {
		return map[string]any{"acquiredConns": acquired, "sqlInUse": inUse, "nextTxSucceeded": false}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, copyWait)
	defer cancel()
	pid, err := e.backendPID(ctx)
	samePID := err == nil && pid == oldPID
	observed := map[string]any{
		"acquiredConns": acquired, "sqlInUse": inUse, "nextTxSucceeded": err == nil, "samePid": samePID,
		"newConns": e.measured.Stats().NewConnsCount() - opened,
	}
	seeds, seedErr := e.countStage(ctx, stageSeed)
	if seedErr == nil {
		observed["seedRowsAfter"] = seeds
	}
	copied, copiedErr := e.countStage(ctx, stageCopy)
	if copiedErr == nil {
		observed["copyRowsAfter"] = copied
	}
	var (
		gone    bool
		goneErr error
	)
	if !samePID {
		gone, goneErr = e.backendGone(ctx, oldPID)
	}
	if goneErr == nil {
		observed["oldBackendGone"] = gone
	}
	return observed, xerrors.Join(seedErr, copiedErr, goneErr)
}

// backendGone は、pid の接続が DB の側で終わったかを、hangLimit まで待って返します。
func (e *pgEnv) backendGone(ctx context.Context, pid int) (bool, error) {
	var (
		n   int
		err error
	)
	gone := settled(func() bool {
		err = e.admin.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid = $1", pid).Scan(&n)
		return err != nil || n == 0
	})
	return gone && err == nil, err
}

// copyOutcome は、エラーの区分です。成功は nil です。期限切れは、接続が切れたこととは分けます。
func copyOutcome(err error) any {
	var (
		pgErr *pgconn.PgError
		opErr *net.OpError
	)
	switch {
	case err == nil:
		return nil
	case xerrors.Is(err, driver.ErrBadConn):
		return "ErrBadConn"
	case xerrors.Is(err, context.Canceled):
		return "canceled"
	case xerrors.As(err, &pgErr) && pgErr.Code == "57P01",
		xerrors.Is(err, io.EOF), xerrors.Is(err, io.ErrUnexpectedEOF), xerrors.As(err, &opErr) && !opErr.Timeout():
		return "connectionLost"
	}
	return outcomeOther
}

// copyFailure は、COPY が返したエラーの出どころと SQLSTATE です。無いものは nil です。
func copyFailure(err error) map[string]any {
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return map[string]any{"copyError": nil, "sqlState": nil}
	case xerrors.As(err, &pgErr):
		return map[string]any{"copyError": "postgres", "sqlState": pgErr.Code}
	case strings.Contains(err.Error(), "conn busy"):
		return map[string]any{"copyError": "busy", "sqlState": nil}
	case strings.Contains(err.Error(), "maximum value for int4"):
		return map[string]any{"copyError": "encode", "sqlState": nil}
	}
	return map[string]any{"copyError": outcomeOther, "sqlState": nil}
}

func recordCopy(t *testing.T, id string, run copyRun, extra map[string]any) {
	t.Helper()
	observed := maps.Clone(run.observed)
	maps.Copy(observed, extra)
	rec := pgRecord(formCopy, run.window, observed)
	rec.Reached = rec.Reached && run.reached
	recordPg(t, id, rec)
	require.NoError(t, run.checkErr, "COPY の後の状態を調べられない")
}

func (e *pgEnv) recordCopyFailure(t *testing.T, id string, rows []txpoc.PGCopyRow) {
	t.Helper()
	var copyErr error
	run := e.runCopy(context.Background(), t, func(ctx context.Context, injected func()) error {
		injected()
		_, copyErr = txpoc.CopyPGRows(ctx, rows, nil)
		return copyErr
	})
	var failure map[string]any
	if run.returned {
		failure = copyFailure(copyErr)
	}
	recordCopy(t, id, run, failure)
}

// besideRows は、1 行だけ読んだ結果を開いたまま、または閉じてから use を呼びます。用意できなければ use を呼びません。
func besideRows(ctx context.Context, closeFirst bool, use func() error) error {
	tx, err := ctxTx(ctx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT generate_series(1, 3)")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return xerrors.Join(errRowsNotReady, rows.Err())
	}
	if closeFirst {
		if err := rows.Close(); err != nil {
			return err
		}
	}
	return xerrors.Join(use(), rows.Err())
}

func (e *pgEnv) recordCopyBesideRows(t *testing.T, id string, closeFirst bool) {
	t.Helper()
	var (
		copied  int64
		copyErr error
	)
	run := e.runCopy(context.Background(), t, func(ctx context.Context, injected func()) error {
		return besideRows(ctx, closeFirst, func() error {
			injected()
			copied, copyErr = txpoc.CopyPGRows(ctx, copyRows(), nil)
			return copyErr
		})
	})
	extra := map[string]any{}
	if run.returned {
		extra = copyFailure(copyErr)
		extra["copiedRows"] = copied
	}
	recordCopy(t, id, run, extra)
}

func (e *pgEnv) recordCopyFault(t *testing.T, id string, fault func() error) {
	t.Helper()
	run := e.runCopy(context.Background(), t, func(ctx context.Context, injected func()) error {
		_, err := txpoc.CopyPGRows(ctx, copyRows(), func(copied int64) error {
			if copied == 2 {
				injected()
			}
			return fault()
		})
		return err
	})
	run.reached = run.reached && slices.Contains(eventKinds(run.window), "copyDone")
	recordCopy(t, id, run, nil)
}

// copyHeld は、COPY の最初のデータが DB へ送られた所で止め、during を呼んでから続けます。
func (e *pgEnv) copyHeld(ctx context.Context, during func()) (int64, error) {
	gate, err := e.tap.HoldCopy()
	if err != nil {
		return 0, err
	}
	returned, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-gate.Forwarded:
			during()
			close(gate.Release)
		case <-returned:
		}
	}()
	defer func() {
		close(returned)
		<-finished
	}()
	return txpoc.CopyPGRows(ctx, copyRows(), nil)
}

// recordCopyInterrupt は、COPY を止めている間に interrupt を呼びます。通信は、両側の接続が切れてから続けます。
// 先に続けると、残りのデータと完了の知らせが DB に届くことがあります。interrupt には、COPY をしている接続の PID を渡します。
func (e *pgEnv) recordCopyInterrupt(ctx context.Context, t *testing.T, id string, interrupt func(pid int), extra func() map[string]any) {
	t.Helper()
	var (
		cut     bool
		copyErr error
	)
	run := e.runCopy(ctx, t, func(ctx context.Context, injected func()) error {
		tx, err := ctxTx(ctx)
		if err != nil {
			return err
		}
		var pid int
		if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			return err
		}
		_, copyErr = e.copyHeld(ctx, func() {
			injected()
			interrupt(pid)
			cut = settled(func() bool { return e.tap.Conns() == 0 })
		})
		return copyErr
	})
	var added map[string]any
	if run.returned {
		added = extra()
		// データの終わりの知らせが DB へ送られていれば、COPY の途中での異常ではない。
		run.reached = run.reached && cut && run.window.CopyEnds == 0
	}
	recordCopy(t, id, run, added)
	require.True(t, run.returned)
	assert.Equal(t, run.outcome, copyOutcome(copyErr), "COPY のエラーと Do のエラーの区分が違う")
	require.ErrorIs(t, run.err, interruptedError(copyErr), "Do が、COPY のエラーに合う分類を付けていない")
}

// interruptedError は、途中で切れた COPY のエラー raw に対して、Do が返すエラーに含まれるべきものです。
// 応答が無いまま切れたときの EOF は、分類を付けずにそのまま返ります。
func interruptedError(raw error) error {
	var (
		pgErr *pgconn.PgError
		opErr *net.OpError
	)
	switch {
	case xerrors.Is(raw, context.Canceled):
		return apperror.ErrCanceled
	case xerrors.As(raw, &pgErr):
		return apperror.ErrInternal
	case xerrors.As(raw, &opErr):
		return apperror.ErrUnavailable
	}
	return raw
}

// selectBesideCopy は、COPY と同じ tx で、COPY した行を数えます。
//
//go:noinline
func selectBesideCopy(ctx context.Context) (int, error) {
	tx, err := ctxTx(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = tx.QueryRowContext(ctx, "SELECT count(*) AS beside_copy FROM copy_samples WHERE stage = $1", stageCopy).Scan(&n)
	return n, err
}

// waitsForCopy は、stack が、selectBesideCopy から呼んだ database/sql が接続のロックを取る所で待っているかを返します。
func waitsForCopy(stack string) bool {
	if !strings.Contains(stack, "txpoc_test.selectBesideCopy(") {
		return false
	}
	for line := range strings.SplitSeq(stack, "\n") {
		if strings.HasPrefix(line, "goroutine ") || strings.HasPrefix(line, "\t") ||
			strings.HasPrefix(line, "sync.") || strings.HasPrefix(line, "internal/sync.") || strings.HasPrefix(line, "runtime.") {
			continue
		}
		return strings.HasPrefix(line, "database/sql.withLock(")
	}
	return false
}

func (e *pgEnv) recordCopyConcurrent(t *testing.T, id string) {
	t.Helper()
	var (
		copied  int64
		blocked bool
		beside  besideCopy
	)
	run := e.runCopy(context.Background(), t, func(ctx context.Context, injected func()) error {
		selected := make(chan besideCopy, 1)
		var err error
		copied, err = e.copyHeld(ctx, func() {
			injected()
			go func() {
				n, err := selectBesideCopy(ctx)
				selected <- besideCopy{rows: n, err: err}
			}()
			blocked = settled(func() bool { return blockedStack(waitsForCopy) })
		})
		if err != nil {
			return err
		}
		beside = <-selected
		return beside.err
	})
	extra := map[string]any{}
	if run.returned {
		done := slices.IndexFunc(run.window.Events, func(e pgverify.Event) bool { return e.Kind == "copyDone" })
		sent := slices.IndexFunc(run.window.Events, func(e pgverify.Event) bool {
			return e.Kind == "sent" && strings.Contains(e.SQLShape, "beside_copy")
		})
		extra["waitedForCopy"] = blocked && done >= 0 && sent > done &&
			run.window.Events[sent].ConnSeq == run.window.Events[done].ConnSeq && run.window.Events[sent].TxSeq == run.window.Events[done].TxSeq
		extra["otherSucceeded"] = beside.err == nil && beside.rows == 2
		extra["copiedRows"] = copied
	}
	recordCopy(t, id, run, extra)
}

func TestPgPoCCopyPipeline(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Gen・Raw・COPY・Gen の 4 段が、同じ接続の同じ tx で書かれ、互いの行を読める", func(t *testing.T) {
			t.Parallel()
			env := newCopyEnv(t)
			var res pipelineResult
			mark := env.tap.Mark()
			require.NoError(t, env.inTx(context.Background(), func(ctx context.Context, db *gorm.DB) error {
				var err error
				res, err = writePipeline(ctx, db)
				return err
			}))
			recordPg(t, "PG-C01/pipeline", pgRecord(formCopy, env.tap.Since(mark), map[string]any{
				"stages": res.stages, "samePid": res.samePID, "sameXact": res.sameXact, "copiedRows": res.copied,
				"copyReadByGen": res.copyReadByGen, "genReadByBorrowedConn": res.genReadByBorrowed,
			}))
			assert.Equal(t, 5, res.rows)
		})
	})
}

// recordCopyOutcome は、4 段を書いた tx を fail で終わらせます。見える行は、段の数で数えます。
func (e *pgEnv) recordCopyOutcome(t *testing.T, id string, fail error) {
	t.Helper()
	ctx := context.Background()
	var (
		res     pipelineResult
		outside int
	)
	mark := e.tap.Mark()
	err := e.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
		var err error
		if res, err = writePipeline(ctx, db); err != nil {
			return err
		}
		if outside, err = e.visibleStages(ctx); err != nil {
			return err
		}
		return fail
	})
	if fail == nil {
		require.NoError(t, err)
	} else {
		require.ErrorIs(t, err, fail)
	}
	w := e.tap.Since(mark)
	after, err := e.visibleStages(ctx)
	require.NoError(t, err)
	recordPg(t, id, pgRecord(formCopy, w, map[string]any{
		"visibleInTx": res.stages, "visibleBeforeCommit": outside, "visibleAfterEnd": after,
	}))
}

func TestPgPoCCopyOutcome(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("確定すると、4 段の行が外から見える", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyOutcome(t, "PG-C02/commit", nil)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーを返すと、4 段の行がすべて消える", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyOutcome(t, "PG-C02/rollback", errPgRollback)
		})
	})
}

func TestPgPoCCopyError(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列の範囲を超える整数は、書かずに接続を再利用する", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyFailure(t, "PG-C03/out-of-range",
				[]txpoc.PGCopyRow{{ID: 11, Stage: stageCopy}, {ID: math.MaxInt32 + 1, Stage: stageCopy}})
		})

		t.Run("一意制約に当たると、書かずに接続を再利用する", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyFailure(t, "PG-C03/unique-violation",
				[]txpoc.PGCopyRow{{ID: 11, Stage: stageCopy}, {ID: 11, Stage: stageCopy}})
		})
	})
}

func TestPgPoCCopyOpenRows(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読みかけの結果を閉じてからの COPY は成功する", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyBesideRows(t, "PG-C04/closed-rows", true)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読みかけの結果を残した COPY は、待たずにエラーを返す", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyBesideRows(t, "PG-C04/open-rows", false)
		})
	})
}

func TestPgPoCCopyFault(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("panic は伝わり、接続を捨てる", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyFault(t, "PG-R01/panic", func() error { panic(errCopyInjected) })
		})

		t.Run("Goexit は伝わり、接続を捨てる", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyFault(t, "PG-R01/goexit", func() error {
				runtime.Goexit()
				return nil
			})
		})

		t.Run("ErrBadConn は伝わり、接続を捨てる", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyFault(t, "PG-R01/bad-conn", func() error { return driver.ErrBadConn })
		})

		t.Run("包んだ ErrBadConn は伝わり、接続を捨てる", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyFault(t, "PG-R01/wrapped-bad-conn", func() error {
				return xerrors.Wrap(driver.ErrBadConn, "wrapped")
			})
		})
	})
}

func TestPgPoCCopyInterrupt(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で要求を取り消すと、書かずに接続を捨てる", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			newCopyEnv(t).recordCopyInterrupt(ctx, t, "PG-R02/cancel", func(int) { cancel() }, func() map[string]any { return nil })
		})

		t.Run("途中で DB の側から切られると、書かずに接続を捨てる", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newCopyEnv(t)
			terminations := 0
			env.recordCopyInterrupt(ctx, t, "PG-R02/terminate", func(pid int) {
				ctx, cancel := context.WithTimeout(ctx, hangLimit)
				defer cancel()
				var terminated bool
				if err := env.admin.QueryRow(ctx, "SELECT pg_terminate_backend($1)", pid).Scan(&terminated); err == nil && terminated {
					terminations++
				}
			}, func() map[string]any { return map[string]any{"terminations": terminations} })
		})
	})
}

func TestPgPoCCopyConcurrent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別の goroutine が同じ tx で送る文は、COPY の後まで待って成功する", func(t *testing.T) {
			t.Parallel()
			newCopyEnv(t).recordCopyConcurrent(t, "PG-R03/goroutine")
		})
	})
}
