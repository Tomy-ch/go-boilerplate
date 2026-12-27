package txpoc_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	claimSetSQL   = "SET LOCAL lock_timeout = '200ms'"
	claimResetSQL = "SET LOCAL lock_timeout TO DEFAULT"
	claimSQL      = `INSERT INTO idempotency_keys
		   (scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)
		 VALUES ('txpoc', $1, 'POST', '/txpoc', '\x00', 'claimed', now() + interval '1 hour')
		 ON CONFLICT (scope, idempotency_key) DO NOTHING RETURNING id`
)

type claimObservation struct {
	initial string
	during  string
	after   string
	created bool
}

func showLockTimeout(ctx context.Context, tx *sql.Tx, dst *string) error {
	return tx.QueryRowContext(ctx, "SELECT current_setting('lock_timeout')").Scan(dst)
}

func claimLikeStore(ctx context.Context, key string, obs *claimObservation) error {
	tx, err := ctxTx(ctx)
	if err != nil {
		return err
	}
	if err := showLockTimeout(ctx, tx, &obs.initial); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, claimSetSQL); err != nil {
		return err
	}
	if err := showLockTimeout(ctx, tx, &obs.during); err != nil {
		return err
	}
	var id any
	err = tx.QueryRowContext(ctx, claimSQL, key).Scan(&id)
	if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
		return err
	}
	obs.created = err == nil
	if _, err := tx.ExecContext(ctx, claimResetSQL); err != nil {
		return err
	}
	return showLockTimeout(ctx, tx, &obs.after)
}

func (e *pocEnv) sentStatements(fragment string) int {
	n := 0
	for _, ev := range e.relay.Events() {
		if strings.Contains(ev.SQL, fragment) {
			n++
		}
	}
	return n
}

func TestTxPoCClaim(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("B-14 新しいキーの Claim の後は同じ tx の中で lock_timeout が既定値に戻る", measureClaimB14)
		t.Run("B-15 既存キーを検出した後も同じ tx の中で lock_timeout が既定値に戻る", measureClaimB15)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("B-16 ロック競合で abort した Claim は戻す文を送らず、同じ接続の次の利用に設定が残らない", measureClaimB16)
	})
}

func measureClaimB14(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)
	var obs claimObservation

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		return claimLikeStore(ctx, key, &obs)
	}))

	assert.True(t, obs.created)
	assert.Equal(t, "200ms", obs.during)
	assert.NotEqual(t, obs.during, obs.initial)
	assert.Equal(t, obs.initial, obs.after)
	assert.Equal(t, 1, env.idempotencyRows(t, key))
	recordEvidence(t, "B-14", map[string]any{
		"claimed": obs.created, "resetToDefault": obs.initial == obs.after, "counts": env.relay.Counts(),
	})
}

func measureClaimB15(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{})
	key := uniqueKey(t)
	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		return insertIdempotencyKey(ctx, txOf(t, ctx), key)
	}))
	obs := claimObservation{created: true}

	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		return claimLikeStore(ctx, key, &obs)
	}))

	assert.False(t, obs.created)
	assert.Equal(t, "200ms", obs.during)
	assert.NotEqual(t, obs.during, obs.initial)
	assert.Equal(t, obs.initial, obs.after)
	assert.Equal(t, 1, env.idempotencyRows(t, key))
	recordEvidence(t, "B-15", map[string]any{
		"claimed": obs.created, "resetToDefault": obs.initial == obs.after, "counts": env.relay.Counts(),
	})
}

func measureClaimB16(t *testing.T) {
	t.Parallel()
	env := newPocEnv(t, envOptions{maxConns: 1})
	key := uniqueKey(t)

	blocker, err := env.admin.Begin(context.Background())
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback(context.Background()) }()
	_, err = blocker.Exec(context.Background(),
		`INSERT INTO `+env.table("idempotency_keys")+`
		   (scope, idempotency_key, request_method, request_path, request_fingerprint, status, expires_at)
		 VALUES ('txpoc', $1, 'POST', '/txpoc', '\x00', 'claimed', now() + interval '1 hour')`, key)
	require.NoError(t, err)

	var obs claimObservation
	var first, second int32
	lockNotAvailable := false
	err = env.mgr.Do(context.Background(), func(ctx context.Context) error {
		if err := backendPID(ctx, &first); err != nil {
			return err
		}
		err := claimLikeStore(ctx, key, &obs)
		lockNotAvailable = pgerror.IsLockNotAvailable(err)
		return err
	})

	require.ErrorIs(t, err, apperror.ErrUnavailable)
	assert.True(t, lockNotAvailable)
	assert.Equal(t, int64(1), env.mgr.Counters().Attempts)
	require.Positive(t, env.sentStatements(claimSetSQL))
	resets := env.sentStatements(claimResetSQL)
	assert.Zero(t, resets)
	counts := env.relay.Counts()
	assert.Equal(t, 1, counts.Rollback)
	assert.Equal(t, 0, counts.Commit)

	var next string
	require.NoError(t, env.mgr.Do(context.Background(), func(ctx context.Context) error {
		if err := backendPID(ctx, &second); err != nil {
			return err
		}
		return showLockTimeout(ctx, txOf(t, ctx), &next)
	}))
	require.Equal(t, first, second)
	assert.Equal(t, obs.initial, next)
	recordEvidence(t, "B-16", map[string]any{
		"resetStatementSent": resets > 0, "carriedOver": next != obs.initial, "counts": counts,
	})
}
