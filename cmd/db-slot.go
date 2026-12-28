package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"go-boilerplate/internal/cli/dbslot"

	"github.com/spf13/cobra"
)

const (
	defaultPoolMaxSlots      = 12
	defaultPoolTTLSeconds    = 1800
	defaultPoolAPIBasePort   = 8080
	defaultPoolMockBasePort  = 2010
	defaultPoolDlvBasePort   = 2345
	defaultPoolPprofBasePort = 6060
	defaultPoolPGPort        = 5432
)

// newDBSlotCommand は、worktree 並列開発用の DB スロットプールを操作するコマンドを生成します。
// 詳細は docs/maintenance/db-worktree-pool.md。
func newDBSlotCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "db-slot",
		Short: "worktree 並列開発用の DB スロットプールを操作します（acquire/release/stop/heartbeat/status）。",
	}
	cmd.AddCommand(
		newDBSlotAcquireCommand(),
		newDBSlotReleaseCommand(),
		newDBSlotStopCommand(),
		newDBSlotSubCommand("heartbeat", "保持中スロットの heartbeat を更新します。",
			func(_ context.Context, p *dbslot.Pool) error { return p.Heartbeat() }),
		newDBSlotStatusCommand(),
		// make が eval するため、env の標準出力には KEY=VALUE だけを出す。
		newDBSlotResolverCommand("env", "スロットから導かれる値を KEY=VALUE で出力します（make が eval します）。",
			os.Stdout, func(ctx context.Context, r *dbslot.Resolver) error { return r.PrintEnv(ctx) }),
		newDBSlotRequireOwnerCommand(),
		newDBSlotHoldSlotCommand(),
		newDBSlotInfraFlagCommand(),
		newDBSlotWithSchemaGenCommand(),
		newDBSlotRequireSchemaGenCommand(),
		newDBSlotSubCommand("move-registry", "共有 DB が受け付けるリースレジストリを、この checkout のものに替えます。",
			func(ctx context.Context, p *dbslot.Pool) error { return p.MoveRegistry(ctx) }),
	)
	return cmd
}

func newDBSlotAcquireCommand() *cobra.Command {
	return newDBSlotSubCommand("acquire", "空きスロットをリースし共有 DB に自 worktree の DB を用意します。",
		func(ctx context.Context, p *dbslot.Pool) error {
			gen, err := newSlotSchemaGen(ctx)
			if err != nil {
				return err
			}

			use, err := newSlotUse(ctx)
			if err != nil {
				return err
			}

			return gen.SwitchSlot(ctx, func(ctx context.Context) error { return use.SwitchSlot(ctx, p.Acquire) })
		})
}

func newDBSlotReleaseCommand() *cobra.Command {
	var removeImages bool

	cmd := newDBSlotSubCommand("release", "保持中のスロットを解放します（serve コンテナ停止・DB は warm 保持）。",
		func(ctx context.Context, p *dbslot.Pool) error { return p.Release(ctx, removeImages) })
	cmd.Flags().BoolVar(&removeImages, "remove-images", false, "停止した app がビルドしたイメージも消します")

	return cmd
}

func newDBSlotStopCommand() *cobra.Command {
	return newDBSlotSubCommand("stop", "この checkout の app コンテナを停止します（スロットは保持したまま）。",
		func(ctx context.Context, p *dbslot.Pool) error {
			resolver, err := newSlotResolver(ctx, os.Stderr)
			if err != nil {
				return err
			}
			values, err := resolver.Resolve(ctx)
			if err != nil {
				return err
			}

			return p.Stop(ctx, values)
		})
}

func newDBSlotRequireOwnerCommand() *cobra.Command {
	var check dbslot.OwnerCheck

	cmd := newDBSlotResolverCommand("require-owner", "自分が所有するデータベースがあることを検証します。",
		os.Stderr, func(ctx context.Context, r *dbslot.Resolver) error { return r.RequireOwner(ctx, check) })
	bindOwnerCheck(cmd, &check)

	return cmd
}

func newDBSlotHoldSlotCommand() *cobra.Command {
	const fdFlag = "fd"

	var (
		fd    int
		check dbslot.OwnerCheck
	)

	cmd := &cobra.Command{
		Use:   "hold-slot",
		Short: "レシピの開いたファイル記述子に、スロットの使用中のロックを付けてから、所有を検証します。",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			use, err := newSlotUse(c.Context())
			if err != nil {
				return err
			}

			return use.Hold(c.Context(), fd, check)
		},
	}
	cmd.Flags().IntVar(&fd, fdFlag, 0, "ロックのファイルを指す、開いたままのファイル記述子の番号")
	cobra.CheckErr(cmd.MarkFlagRequired(fdFlag))
	bindOwnerCheck(cmd, &check)

	return cmd
}

// bindOwnerCheck は、check を決めるフラグを cmd に足します。cmd.PreRun も設定します。
func bindOwnerCheck(cmd *cobra.Command, check *dbslot.OwnerCheck) {
	const dbFlag = "db"

	var database string

	cmd.PreRun = func(c *cobra.Command, _ []string) {
		if c.Flags().Changed(dbFlag) {
			check.Database = &database
		}
	}
	cmd.Flags().StringVar(&database, dbFlag, "", "所有しているべきデータベースの名前（空は拒否します）")
	cmd.Flags().StringVar(&check.Role, "role", "", "--db の役割（local / test）。省略時は、所有するどれでもよい")
	cmd.Flags().BoolVar(&check.AllowNoGit, "allow-no-git", false, "git の無いコンテナの中では、確かめずに通します")
}

func newDBSlotInfraFlagCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "infra-flag",
		Short: "共有インフラの up へ渡すフラグを出力します（ほかの checkout が使用中なら --no-recreate）。",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			resolver, err := newSlotResolver(c.Context(), os.Stderr)
			if err != nil {
				return err
			}
			values, err := resolver.Resolve(c.Context())
			if err != nil {
				return err
			}
			guard, err := newSlotInfraGuard(c.Context())
			if err != nil {
				return err
			}

			return guard.PrintFlag(c.Context(), values)
		},
	}
}

func newDBSlotWithSchemaGenCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "with-schema-gen -- <command> [args...]",
		Short: "この checkout の生成用データベースを排他したまま、コマンドを実行します。",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			gen, err := newSlotSchemaGen(c.Context())
			if err != nil {
				return err
			}

			return gen.Run(c.Context(), args)
		},
	}
}

func newDBSlotRequireSchemaGenCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "require-schema-gen",
		Short: "with-schema-gen の中で動いていることを検証します。",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			gen, err := newSlotSchemaGen(c.Context())
			if err != nil {
				return err
			}

			return gen.RequireLock(os.Getenv(dbslot.SchemaGenDBEnv), os.Getenv(dbslot.SchemaGenLockEnv))
		},
	}
}

// newDBSlotStatusCommand は、スロットの占有状況に続けて自 checkout の解決済みの値を表示します。
func newDBSlotStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "スロットの占有状況と、自 checkout の解決済みの値を表示します。",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			pool, err := newSlotPool(c.Context())
			if err != nil {
				return err
			}
			if err := pool.Status(); err != nil {
				return err
			}
			resolver, err := newSlotResolver(c.Context(), os.Stdout)
			if err != nil {
				return err
			}
			return resolver.PrintValues(c.Context())
		},
	}
}

func newDBSlotResolverCommand(use, short string, out io.Writer, run func(context.Context, *dbslot.Resolver) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			resolver, err := newSlotResolver(c.Context(), out)
			if err != nil {
				return err
			}
			return run(c.Context(), resolver)
		},
	}
}

func newDBSlotSubCommand(use, short string, run func(context.Context, *dbslot.Pool) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			pool, err := newSlotPool(c.Context())
			if err != nil {
				return err
			}
			return run(c.Context(), pool)
		},
	}
}

func newSlotPool(ctx context.Context) (*dbslot.Pool, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}

	cfg, err := slotConfig(root)
	if err != nil {
		return nil, err
	}

	locks, err := newSlotSchemaGenLocks()
	if err != nil {
		return nil, err
	}

	use, err := newSlotUseLocks()
	if err != nil {
		return nil, err
	}

	return dbslot.NewPool(
		newSlotRegistry(ctx, root), dbslot.PoolLocks{SchemaGen: locks, SlotUse: use}, newSlotAdmin(), dbslot.ExecCompose{}, cfg, os.Stdout, os.Stderr,
	), nil
}

func newSlotSchemaGen(ctx context.Context) (*dbslot.SchemaGen, error) {
	resolver, err := newSlotResolver(ctx, os.Stderr)
	if err != nil {
		return nil, err
	}
	locks, err := newSlotSchemaGenLocks()
	if err != nil {
		return nil, err
	}

	return dbslot.NewSchemaGen(resolver, locks, nil, os.Stderr), nil
}

// newSlotSchemaGenLocks は、生成用データベースのロックを、利用者ごとに 1 つの場所へ配線して生成します。
// GOBP_DB_POOL_DIR を見ないのは、台帳を分けた checkout どうしも、同じデータベースを使うためです。
func newSlotSchemaGenLocks() (*dbslot.SchemaGenLocks, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	return dbslot.NewSchemaGenLocks(filepath.Join(home, ".cache", "gobp-schema-gen")), nil
}

func newSlotUse(ctx context.Context) (*dbslot.SlotUse, error) {
	resolver, err := newSlotResolver(ctx, os.Stderr)
	if err != nil {
		return nil, err
	}
	locks, err := newSlotUseLocks()
	if err != nil {
		// git の無いコンテナはロックを使わないので、ここでは止めない。使うときは、空の置き場所を開けずに失敗する。
		locks = dbslot.NewSlotUseLocks("")
	}

	return dbslot.NewSlotUse(resolver, locks), nil
}

// newSlotUseLocks は、スロットの使用中のロックを、利用者ごとに 1 つの場所へ配線して生成します。
// 場所は、.makefiles/database/pool.mk の hold_slot と揃えます。GOBP_DB_POOL_DIR を見ない理由は newSlotSchemaGenLocks と同じです。
func newSlotUseLocks() (*dbslot.SlotUseLocks, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	return dbslot.NewSlotUseLocks(filepath.Join(home, ".cache", "gobp-slot-use")), nil
}

func newSlotInfraGuard(ctx context.Context) (*dbslot.InfraGuard, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	cfg, err := slotConfig(root)
	if err != nil {
		return nil, err
	}

	return dbslot.NewInfraGuard(cfg, newSlotRegistry(ctx, root), dbslot.ExecCompose{}, newSlotAdmin(), os.Stdout, os.Stderr), nil
}

func newSlotAdmin() *dbslot.PgxAdmin {
	return dbslot.NewPgxAdmin(
		envStr("GOBP_DB_POOL_PGHOST", "localhost"),
		envInt("GOBP_DB_POOL_PGPORT", defaultPoolPGPort),
		envStr("GOBP_DB_POOL_PGUSER", "postgres"),
		envStr("GOBP_DB_POOL_PGPASSWORD", "postgres-password"),
		envStr("GOBP_DB_POOL_PGMAINTDB", "postgres"),
	)
}

// newSlotRegistry は、ホスト上のリースレジストリを配線して生成します。
func newSlotRegistry(ctx context.Context, root string) *dbslot.Registry {
	return dbslot.NewRegistry(
		poolDir(),
		root,
		dbslot.GitBranch(ctx, root),
		time.Duration(envInt("GOBP_DB_POOL_TTL", defaultPoolTTLSeconds))*time.Second,
		envInt("GOBP_DB_POOL_MAX", defaultPoolMaxSlots),
		nil,
	)
}

// newSlotResolver は、スロットから導かれる値の解決器を実依存（ホストの git / リースレジストリ）で配線して生成します。
func newSlotResolver(ctx context.Context, out io.Writer) (*dbslot.Resolver, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	cfg, err := slotConfig(root)
	if err != nil {
		return nil, err
	}

	// 判定基準は dbslot.LeaseProbe のドキュメントを参照。
	lease := &dbslot.LeaseProbe{OwnedBySelf: newSlotRegistry(ctx, root).OwnedBySelf}

	return dbslot.NewResolver(cfg, nil, lease, out), nil
}

func slotConfig(root string) (dbslot.Config, error) {
	cfg := dbslot.Config{
		Root:          root,
		SharedProject: envStr("GOBP_DB_SHARED_PROJECT", "gobp-shared"),
		APIBasePort:   envInt("GOBP_API_POOL_BASE", defaultPoolAPIBasePort),
		MockAuthBase:  envInt("GOBP_MOCK_AUTH_POOL_BASE", defaultPoolMockBasePort),
		DlvBase:       envInt("GOBP_DLV_POOL_BASE", defaultPoolDlvBasePort),
		PprofBase:     envInt("GOBP_PPROF_POOL_BASE", defaultPoolPprofBasePort),
		APPEnv:        os.Getenv("APP_ENV"),

		DefaultRegistries: defaultPoolDirs(),
	}

	base, err := dbslot.LoadRealtimeBase()
	if err != nil {
		return dbslot.Config{}, err
	}

	cfg.Realtime = base

	return cfg, nil
}

func poolDir() string {
	if v := os.Getenv("GOBP_DB_POOL_DIR"); v != "" {
		return v
	}

	return defaultPoolDirs()[0]
}

// defaultPoolDirs は、GOBP_DB_POOL_DIR を設定しないときの置き場所を、いまの環境で使うものから順に返します。
// XDG_CACHE_HOME の有無は端末ごとに違い得るので、使わない側も返します。
func defaultPoolDirs() []string {
	home, _ := os.UserHomeDir()
	fallback := home + "/.cache/gobp-db-pool"
	if cache := os.Getenv("XDG_CACHE_HOME"); cache != "" {
		return []string{cache + "/gobp-db-pool", fallback}
	}

	return []string{fallback}
}

func envStr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
