package di

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-boilerplate/internal/cli/stopgrace"
	config "go-boilerplate/internal/config"
	domaincart "go-boilerplate/internal/domain/cart"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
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
	create := func(salt string, c *domaincart.Cart, err error) uuid.UUID {
		require.NoError(t, err)
		require.NoError(t, c.SetItem(domaincart.SetItemAttributes{
			ItemID:    uuidtestkit.NewTestFromSalt(t, salt+"_item"),
			ProductID: uuidtestkit.NewTestFromSalt(t, salt+"_product"),
			Quantity:  1,
		}, now))
		require.NoError(t, repo.Create(ctx, c))
		return c.ID()
	}
	owner := func(salt string, expiresAt time.Time) uuid.UUID {
		userID := uuidtestkit.NewTestFromSalt(t, salt+"_user")
		c, err := domaincart.NewForOwner(
			uuidtestkit.NewTestFromSalt(t, salt), domaincart.Attributes{OwnerID: &userID, ExpiresAt: expiresAt},
		)
		return create(salt, c, err)
	}
	guest := func(salt, rawToken string, expiresAt time.Time) uuid.UUID {
		token, err := domaincart.NewSessionToken(rawToken)
		require.NoError(t, err)
		c, err := domaincart.NewForGuest(uuidtestkit.NewTestFromSalt(t, salt), token, expiresAt)
		return create(salt, c, err)
	}
	owner("cart_gc_owner_expired", now.Add(-time.Hour))
	guest("cart_gc_guest_expired", strings.Repeat("e", 43), now.Add(-time.Hour))
	alive := []uuid.UUID{
		owner("cart_gc_owner_alive", now.Add(time.Hour)),
		guest("cart_gc_guest_alive", strings.Repeat("a", 43), now.Add(time.Hour)),
	}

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
	q := query.Use(driver.Gorm(ctx, reader))
	var carts, itemCarts []uuid.UUID
	require.NoError(t, q.Cart.WithContext(driver.WithQueryName(ctx, "cart_gc_test.list_carts")).Pluck(q.Cart.ID, &carts))
	require.NoError(t, q.CartItem.WithContext(driver.WithQueryName(ctx, "cart_gc_test.list_cart_items")).
		Pluck(q.CartItem.CartID, &itemCarts))
	assert.ElementsMatch(t, alive, carts)
	assert.ElementsMatch(t, alive, itemCarts)
}
