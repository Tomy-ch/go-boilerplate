package di

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/cli/stopgrace"
	config "go-boilerplate/internal/config"
	domaincart "go-boilerplate/internal/domain/cart"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/repository/cart"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/job"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

func TestNewJobCore_RunsCartGC(t *testing.T) {
	config.EnsureRepoRootAndEnv(t, config.TestingEnvValue)

	ctx := t.Context()
	// 掃除は全カートを対象にするので、差し替えが効かない接続は、共有の DB へ届かずに失敗させる。
	t.Setenv("DB_NAME", "job_cart_gc_test_unreachable")
	appCfg := loadConfig(t)
	schema := testkit.NewIsolatedSchema(t, "carts", "cart_items")
	reader := schema.Open(t, logging.NewTestLogger(t), func(testkit.StatementRecord) {})
	repo := cart.New(reader, observability.NewNoopTracerFactory(t))

	now := time.Now()
	ownerExpired, ownerAlive := uuidtestkit.NewTestFromSalt(t, "owner_expired"), uuidtestkit.NewTestFromSalt(t, "owner_alive")
	guestExpired, guestAlive := newSessionTokenForGC(t, "e"), newSessionTokenForGC(t, "a")
	createOwnerCartForGC(t, repo, ownerExpired, now.Add(-time.Hour))
	createOwnerCartForGC(t, repo, ownerAlive, now.Add(time.Hour))
	createGuestCartForGC(t, repo, guestExpired, now.Add(-time.Hour))
	createGuestCartForGC(t, repo, guestAlive, now.Add(time.Hour))

	var deletes atomic.Int32
	isolated := schema.Open(t, logging.NewTestLogger(t), func(r testkit.StatementRecord) {
		if r.Name == "cart.delete_expired" {
			deletes.Add(1)
		}
	})
	grace := stopgrace.New(10 * time.Second)
	var (
		injected driver.DatabaseDriver
		state    job.State
		logger   logging.Logger
		osCfg    config.OperatingSystemConfig
	)
	app := fx.New(
		NewJobCore(appCfg, grace),
		fx.Replace(fx.Annotate(isolated, fx.As(new(driver.DatabaseDriver)))),
		fx.Populate(&injected, &state, &logger, &osCfg),
		fx.NopLogger,
	)
	require.NoError(t, app.Err())
	require.Same(t, isolated, injected)

	start, stop := newJobFuncs(app, grace, state, logger, osCfg)
	runCtx, cancelRun := context.WithTimeout(ctx, 30*time.Second)
	defer cancelRun()
	done := start(runCtx, "cart-gc", []string{"--batch-size=1"})
	var jobErr error
	select {
	case jobErr = <-done:
	case <-runCtx.Done():
		jobErr = runCtx.Err()
	}
	stopCtx, cancelStop := context.WithTimeout(ctx, 10*time.Second)
	defer cancelStop()
	require.NoError(t, stop(stopCtx))
	require.NoError(t, jobErr)

	assert.Equal(t, int32(3), deletes.Load())
	requireOwnerCartForGC(t, repo, ownerExpired, false)
	requireOwnerCartForGC(t, repo, ownerAlive, true)
	requireGuestCartForGC(t, repo, guestExpired, false)
	requireGuestCartForGC(t, repo, guestAlive, true)
}

func newSessionTokenForGC(t *testing.T, char string) domaincart.SessionToken {
	t.Helper()
	token, err := domaincart.NewSessionToken(strings.Repeat(char, 43))
	require.NoError(t, err)
	return token
}

func requireOwnerCartForGC(t *testing.T, repo domaincart.Repository, ownerID uuid.UUID, remains bool) {
	t.Helper()
	c, err := repo.FindByOwnerID(t.Context(), ownerID)
	requireCartForGC(t, c, err, remains)
}

func requireGuestCartForGC(t *testing.T, repo domaincart.Repository, token domaincart.SessionToken, remains bool) {
	t.Helper()
	c, err := repo.FindBySessionToken(t.Context(), token)
	requireCartForGC(t, c, err, remains)
}

func requireCartForGC(t *testing.T, c *domaincart.Cart, err error, remains bool) {
	t.Helper()
	if !remains {
		require.ErrorIs(t, err, apperror.ErrNotFound)
		return
	}
	require.NoError(t, err)
	assert.Len(t, c.Items(), 1)
}

func createOwnerCartForGC(t *testing.T, repo domaincart.Repository, ownerID uuid.UUID, expiresAt time.Time) {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	c, err := domaincart.NewForOwner(id, domaincart.Attributes{OwnerID: &ownerID, ExpiresAt: expiresAt})
	require.NoError(t, err)
	createCartWithItemForGC(t, repo, c)
}

func createGuestCartForGC(t *testing.T, repo domaincart.Repository, token domaincart.SessionToken, expiresAt time.Time) {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	c, err := domaincart.NewForGuest(id, token, expiresAt)
	require.NoError(t, err)
	createCartWithItemForGC(t, repo, c)
}

func createCartWithItemForGC(t *testing.T, repo domaincart.Repository, c *domaincart.Cart) {
	t.Helper()
	itemID, err := uuid.New()
	require.NoError(t, err)
	productID, err := uuid.New()
	require.NoError(t, err)
	require.NoError(t, c.SetItem(
		domaincart.SetItemAttributes{ItemID: itemID, ProductID: productID, Quantity: 1}, time.Now(),
	))
	require.NoError(t, repo.Create(t.Context(), c))
}
