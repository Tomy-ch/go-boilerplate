package driver

import (
	"context"
	"database/sql"
	"runtime"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/backoff"
	"go-boilerplate/pkg/retry"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// defaultCommitTimeout / defaultCleanupTimeout は、COMMIT / ROLLBACK を始めてから応答を待つ上限です。
	defaultCommitTimeout  = 5 * time.Second
	defaultCleanupTimeout = 5 * time.Second

	// defaultTxMaxAttempts は、tx リトライの最大試行回数の既定値です。
	defaultTxMaxAttempts = 3
	// defaultTxBackoffInitial / defaultTxBackoffMax は、tx リトライ backoff の既定値です。
	defaultTxBackoffInitial = 5 * time.Millisecond
	defaultTxBackoffMax     = 100 * time.Millisecond
	// txBackoffMultiplier は、tx リトライ backoff の倍率です。
	txBackoffMultiplier = 2
)

// errTxTimeout は、期限切れで tx を取り消した印です。context.WithCancelCause の ctx は、理由が期限切れでも
// Canceled を返すので、この印が無いと、期限切れが取り消しとして記録されます。
var errTxTimeout error = txTimeoutError{}

// txTimeoutError は、errTxTimeout の型です。xerrors.Is は型と文が同じなら別の値でも一致とみなすので、専用の型にします。
type txTimeoutError struct{}

type txManager struct {
	db          DatabaseDriver
	logger      logging.Logger
	sleeper     clock.Sleeper
	maxAttempts int
	backoff     backoff.Exponential

	commitTimeout  time.Duration
	cleanupTimeout time.Duration
}

type txEnder interface {
	Commit() error
	Rollback() error
}

// NewTransactionManager は、リトライ上限と backoff を config から読んで組み立てます。
// 0 以下の値は既定値へ倒します（リトライ方針そのものは ADR-0035）。
func NewTransactionManager(
	db DatabaseDriver, dbCfg config.DatabaseConfig, logger logging.Logger, sleeper clock.Sleeper,
) tx.Manager {
	maxAttempts := dbCfg.TxMaxRetries()
	if maxAttempts <= 0 {
		maxAttempts = defaultTxMaxAttempts
	}
	initialBackoff := dbCfg.TxRetryBaseBackoff()
	if initialBackoff <= 0 {
		initialBackoff = defaultTxBackoffInitial
	}
	maxBackoff := dbCfg.TxRetryMaxBackoff()
	if maxBackoff <= 0 {
		maxBackoff = defaultTxBackoffMax
	}

	return &txManager{
		db:          db,
		logger:      logger,
		sleeper:     sleeper,
		maxAttempts: maxAttempts,
		backoff: backoff.Exponential{
			Initial:    initialBackoff,
			Max:        maxBackoff,
			Multiplier: txBackoffMultiplier,
		},
		commitTimeout:  defaultCommitTimeout,
		cleanupTimeout: defaultCleanupTimeout,
	}
}

// Do は、pkg/retry で tx 全体を包み、指数 backoff + full jitter で有限回まで再試行します。
// 何を再試行の対象とするか、fn に課される冪等性契約、nested が 1 回だけであることは
// tx.Manager（internal/usecase/boundary/tx）の doc が述べています。
func (t *txManager) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return fn(ctx) // nested: 外側の tx をそのまま使い 1 回だけ実行する（ADR-0035）
	}

	err := retry.Do(ctx, t.sleeper,
		retry.Policy{MaxAttempts: t.maxAttempts, Backoff: t.backoff.Duration},
		isRetryableAttempt,
		func(c context.Context) error { return t.doOnce(c, fn) },
	)
	return normalizeTxResult(err)
}

func isRetryableAttempt(err error) bool {
	return !xerrors.Is(err, apperror.ErrOutcomeUnknown) && pgerror.IsRetryableTxError(err)
}

// normalizeTxResult は、リトライ後の最終エラーのうち、DB・接続・context のエラーを apperror へ正規化します。
// それ以外のエラーと、apperror.ErrOutcomeUnknown を含むエラーは、呼出側の判定に使えるようそのまま返します。
func normalizeTxResult(err error) error {
	if err == nil || xerrors.Is(err, apperror.ErrOutcomeUnknown) {
		return err
	}
	var pgErr *pgconn.PgError
	if xerrors.As(err, &pgErr) || pgerror.IsUnavailable(err) {
		return pgerror.NormalizeError(err)
	}
	if xerrors.Is(err, context.Canceled) || xerrors.Is(err, context.DeadlineExceeded) {
		return pgerror.NormalizeError(err)
	}
	return err
}

// doOnce は、1 回分のトランザクション（begin → fn → commit / rollback）を実行します。
//
// エラーは、SQLSTATE を残したまま返します。IsRetryableTxError が生 SQLSTATE を errors.As で
// 参照できる必要があるためで、apperror への写像は呼出元 Do がリトライ後に 1 度だけ行います
// （chain に PgError が残る理由は ADR-0035）。COMMIT のエラーの扱いは、commit が決めます。
//
// ctx の確認は、fn と bridge.End の後、COMMIT の直前に置きます（README の Cancellation and COMMIT）。
func (t *txManager) doOnce(ctx context.Context, fn func(ctx context.Context) error) error {
	conn, err := t.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	txCtx, cancelTx := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancelTx(nil)

	sqlTx, err := beginTx(ctx, txCtx, cancelTx, conn)
	if err != nil {
		return err
	}
	bridge := NewBridge(conn, func() { cancelTx(nil) })

	completed := false
	defer func() {
		if completed {
			return
		}
		bridge.End()
		if p := recover(); p != nil {
			t.rollback(txCtx, cancelTx, sqlTx, panicField(p))
			panic(p)
		}
		// fn が runtime.Goexit（testify の FailNow 等）で中断した場合の後始末。
		t.rollback(txCtx, cancelTx, sqlTx)
	}()

	err = fn(WithBridge(withTx(ctx, sqlTx), bridge))
	bridge.End()
	completed = true

	if err != nil {
		t.rollback(txCtx, cancelTx, sqlTx, logging.Error(logging.OriginalErrorKey, pgerror.SafeError(err)))
		return err
	}
	if err := ctx.Err(); err != nil {
		t.rollback(txCtx, cancelTx, sqlTx, logging.Error(logging.OriginalErrorKey, pgerror.SafeError(err)))
		return err
	}
	if txCtx.Err() != nil {
		t.rollback(txCtx, cancelTx, sqlTx)
		return sql.ErrTxDone
	}
	return t.commit(txCtx, cancelTx, sqlTx)
}

func (txTimeoutError) Error() string { return "transaction control statement timed out" }

// txCancelCause は、要求の ctx のエラーを、tx を取り消す理由に直します。
func txCancelCause(ctxErr error) error {
	if xerrors.Is(ctxErr, context.DeadlineExceeded) {
		return errTxTimeout
	}
	return ctxErr
}

// beginTx は、txCtx で tx を開きます。BEGIN の後の ctx の確認までに ctx が終わったら、tx を取り消し、BEGIN のエラーではなく
// ctx のエラーを返します。その後は、ctx が終わっても tx を取り消しません。
func beginTx(ctx, txCtx context.Context, cancelTx context.CancelCauseFunc, conn *sql.Conn) (*sql.Tx, error) {
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		cancelTx(txCancelCause(ctx.Err()))
		close(canceled)
	})

	sqlTx, err := conn.BeginTx(txCtx, nil)
	if !stop() {
		<-canceled
	}
	// ctx が終わってから AfterFunc が動くまでには間があるので、stop の結果だけでは決めない。
	if ctxErr := ctx.Err(); ctxErr != nil {
		cancelTx(txCancelCause(ctxErr))
		if sqlTx != nil {
			_ = sqlTx.Rollback()
		}
		return nil, ctxErr
	}
	return sqlTx, err
}

// commit は、確定したかを判定できなければ、原因に apperror.ErrOutcomeUnknown を重ねて返します。
// 送っていないと分かる期限切れは context.DeadlineExceeded に直します。
// serialization_failure と deadlock_detected は、PostgreSQL が確定を記録する前に返すので、確定していません。
func (t *txManager) commit(txCtx context.Context, cancelTx context.CancelCauseFunc, tx txEnder) error {
	timer := time.AfterFunc(t.commitTimeout, func() { cancelTx(errTxTimeout) })
	defer timer.Stop()

	err := tx.Commit()
	if err == nil || xerrors.Is(err, pgx.ErrTxCommitRollback) {
		return err
	}
	if pgconn.SafeToRetry(err) {
		return timeoutCause(txCtx, err)
	}
	if pgerror.IsRetryableTxError(err) {
		return err
	}
	// 期限切れには直さない。HTTP の timeout ミドルウェアが、期限切れを含むエラーに ErrUnavailable を足すため。
	return xerrors.Join(apperror.ErrOutcomeUnknown, pgerror.SafeError(err))
}

// rollback はロールバックし、失敗時に fields を併記してログを残します。
// 呼ぶ前に txCtx が取り消されていれば、tx は database/sql が取り消すので、エラーを失敗として記録しません。
func (t *txManager) rollback(
	txCtx context.Context, cancelTx context.CancelCauseFunc, tx txEnder, fields ...*logging.Field,
) {
	alreadyCanceled := txCtx.Err() != nil
	timer := time.AfterFunc(t.cleanupTimeout, func() { cancelTx(errTxTimeout) })
	defer timer.Stop()

	if err := tx.Rollback(); err != nil && !alreadyCanceled {
		logFields := append([]*logging.Field{logging.Error(logging.ErrorKey, pgerror.SafeError(timeoutCause(txCtx, err)))}, fields...)
		t.logger.Named("TransactionManager").Error(
			txCtx, "Failed to rollback transaction", logFields...,
		)
	}
}

// panicField は、panic の値のログの項目を作ります。値がエラーなら、実行時エラーを除き、文を pgerror.SafeError の文に替えます。
func panicField(p any) *logging.Field {
	if _, ok := p.(runtime.Error); ok {
		return logging.Any("panic", p)
	}
	if err, ok := p.(error); ok {
		return logging.Any("panic", pgerror.SafeError(err))
	}
	return logging.Any("panic", p)
}

func withTx(ctx context.Context, tx *sql.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}
