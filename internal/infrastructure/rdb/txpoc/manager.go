// Package txpoc は、DB トランザクションの所有権を測る PoC の Manager と測定の道具です。本番の配線からは使いません。
package txpoc

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/backoff"
	"go-boilerplate/pkg/retry"
	"go-boilerplate/pkg/xerrors"

	"gorm.io/gorm"
)

// ErrManagerClosed は、Close の後に Do が呼ばれたことを示します。
var ErrManagerClosed = xerrors.New("transaction manager is closed")

var _ tx.Manager = (*Manager)(nil)

type (
	txKey   struct{}
	connKey struct{}
)

// txConn は、1 回の試行が借りた接続と、その tx を取り消す関数です。
type txConn struct {
	conn   *sql.Conn
	cancel context.CancelFunc
}

// Options は、Manager の再試行と期限の構成です。CommitTimeout は COMMIT を送ってから、CleanupTimeout は
// ROLLBACK を送ってから、Manager が応答を待つ上限です。
type Options struct {
	MaxAttempts    int
	Backoff        backoff.Exponential
	Sleeper        clock.Sleeper
	CommitTimeout  time.Duration
	CleanupTimeout time.Duration
	BeginTxOptions *sql.TxOptions
}

// Counters は、Manager の試行回数と DB.Conn の呼び出し回数です。
type Counters struct {
	Attempts  int64
	ConnCalls int64
}

// Manager は、*sql.DB から接続を専有して tx を開く tx.Manager の実装です。
// COMMIT の結果を判定できないときは apperror.ErrOutcomeUnknown を含むエラーを返し、再試行しません。
type Manager struct {
	db       *sql.DB
	opts     Options
	openGorm func(gorm.ConnPool, *gorm.Config) (*gorm.DB, error)

	attempts  atomic.Int64
	connCalls atomic.Int64

	mu      sync.Mutex
	closed  bool
	running sync.WaitGroup
}

// NewManager は、試行ごとに db から接続を 1 本借りる Manager を作ります。db は閉じません。
func NewManager(db *sql.DB, opts Options) *Manager {
	return &Manager{db: db, opts: opts, openGorm: OpenGorm}
}

// TxFromContext は、Do が fn に渡す ctx から tx を取り出します。
func TxFromContext(ctx context.Context) (*sql.Tx, bool) {
	t, ok := ctx.Value(txKey{}).(*sql.Tx)
	return t, ok
}

// Counters は、これまでの計数を返します。
func (m *Manager) Counters() Counters {
	return Counters{Attempts: m.attempts.Load(), ConnCalls: m.connCalls.Load()}
}

// Do は、fn を 1 つの tx の中で実行します。入れ子の呼び出しは外側の tx で 1 回だけ実行します。
// fn の中の文が返した 40001 / 40P01 では tx 全体を上限まで再試行します。fn の後に ctx が終わっていれば
// COMMIT を送らずに rollback します。
func (m *Manager) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := TxFromContext(ctx); ok {
		return fn(ctx)
	}

	if !m.enter() {
		return ErrManagerClosed
	}
	defer m.running.Done()

	err := retry.Do(ctx, m.opts.Sleeper,
		retry.Policy{MaxAttempts: m.opts.MaxAttempts, Backoff: m.opts.Backoff.Duration},
		isRetryable,
		func(c context.Context) error { return m.doOnce(c, fn) },
	)
	return finalize(err)
}

// Close は、新しい Do を受け付けなくし、実行中の Do が終わるか ctx が終わるまで待ちます。
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.running.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return xerrors.Wrap(ctx.Err(), "transactions still running at close")
	}
}

func (m *Manager) enter() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.running.Add(1)
	return true
}

func (m *Manager) doOnce(ctx context.Context, fn func(ctx context.Context) error) error {
	m.attempts.Add(1)

	m.connCalls.Add(1)
	conn, err := m.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	mctx, mcancel := context.WithCancel(context.WithoutCancel(ctx))
	defer mcancel()

	sqlTx, err := m.begin(ctx, mctx, mcancel, conn)
	if err != nil {
		return err
	}

	completed := false
	defer func() {
		if completed {
			return
		}
		m.rollback(mcancel, sqlTx)
	}()

	gormDB, err := m.openGorm(sqlTx, GormConfig())
	if err != nil {
		return err
	}
	fnCtx := context.WithValue(context.WithValue(ctx, txKey{}, sqlTx), gormKey{}, gormDB)
	fnCtx = context.WithValue(fnCtx, connKey{}, txConn{conn: conn, cancel: mcancel})

	if err := fn(fnCtx); err != nil {
		completed = true
		m.rollback(mcancel, sqlTx)
		return err
	}

	if err := ctx.Err(); err != nil {
		completed = true
		m.rollback(mcancel, sqlTx)
		return markNotSent(err)
	}

	completed = true
	return m.commit(mcancel, sqlTx)
}

func (m *Manager) begin(
	ctx, mctx context.Context, mcancel context.CancelFunc, conn *sql.Conn,
) (*sql.Tx, error) {
	propagated := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		mcancel()
		close(propagated)
	})

	sqlTx, err := conn.BeginTx(mctx, m.opts.BeginTxOptions)

	if !stop() {
		<-propagated
		if sqlTx != nil {
			_ = sqlTx.Rollback()
		}
		return nil, markNotSent(xerrors.Join(ctx.Err(), err))
	}
	if err != nil {
		return nil, err
	}
	return sqlTx, nil
}

func (m *Manager) commit(mcancel context.CancelFunc, sqlTx *sql.Tx) error {
	timer := time.AfterFunc(m.opts.CommitTimeout, mcancel)
	err := sqlTx.Commit()
	timer.Stop()
	return classifyCommit(err)
}

func (m *Manager) rollback(mcancel context.CancelFunc, sqlTx *sql.Tx) {
	timer := time.AfterFunc(m.opts.CleanupTimeout, mcancel)
	_ = sqlTx.Rollback()
	timer.Stop()
}

func isRetryable(err error) bool {
	if xerrors.Is(err, apperror.ErrOutcomeUnknown) {
		return false
	}
	return pgerror.IsRetryableTxError(err)
}

func finalize(err error) error {
	if err == nil || xerrors.Is(err, apperror.ErrOutcomeUnknown) {
		return err
	}
	return normalize(err)
}

func normalize(err error) error {
	if pgerror.IsUnavailable(err) || isPgError(err) ||
		xerrors.Is(err, context.Canceled) || xerrors.Is(err, context.DeadlineExceeded) {
		return pgerror.NormalizeError(err)
	}
	return err
}
