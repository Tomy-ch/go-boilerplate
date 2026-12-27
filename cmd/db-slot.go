package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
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
		newDBSlotSubCommand("acquire", "空きスロットをリースし共有 DB に自 worktree の DB を用意します。",
			func(ctx context.Context, p *dbslot.Pool) error { return p.Acquire(ctx) }),
		newDBSlotReleaseCommand(),
		newDBSlotStopCommand(),
		newDBSlotSubCommand("heartbeat", "保持中スロットの heartbeat を更新します。",
			func(_ context.Context, p *dbslot.Pool) error { return p.Heartbeat() }),
		newDBSlotStatusCommand(),
		// make が eval するため、env の標準出力には KEY=VALUE だけを出す。
		newDBSlotResolverCommand("env", "スロットから導かれる値を KEY=VALUE で出力します（make が eval します）。",
			os.Stdout, func(ctx context.Context, r *dbslot.Resolver) error { return r.PrintEnv(ctx) }),
		newDBSlotRequireOwnerCommand(),
	)
	return cmd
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
	const dbFlag = "db"

	var (
		database string
		check    dbslot.OwnerCheck
	)

	cmd := newDBSlotResolverCommand("require-owner", "自分が所有するデータベースがあることを検証します。",
		os.Stderr, func(ctx context.Context, r *dbslot.Resolver) error { return r.RequireOwner(ctx, check) })
	cmd.PreRun = func(c *cobra.Command, _ []string) {
		if c.Flags().Changed(dbFlag) {
			check.Database = &database
		}
	}
	cmd.Flags().StringVar(&database, dbFlag, "", "所有しているべきデータベースの名前（空は拒否します）")
	cmd.Flags().StringVar(&check.Role, "role", "", "--db の役割（local / test）。省略時は、所有するどれでもよい")
	cmd.Flags().BoolVar(&check.AllowNoGit, "allow-no-git", false, "git の無いコンテナの中では、確かめずに通します")

	return cmd
}

// newDBSlotStatusCommand は、スロットの占有状況に続けて自 checkout の解決済みの値を表示します。
func newDBSlotStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "スロットの占有状況と、自 checkout の解決済みの値を表示します。",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			pool, err := newSlotPool(cmd.Context())
			if err != nil {
				return err
			}
			if err := pool.Status(); err != nil {
				return err
			}
			resolver, err := newSlotResolver(cmd.Context(), os.Stdout)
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
			resolver, err := newSlotResolver(cmd.Context(), out)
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
			pool, err := newSlotPool(cmd.Context())
			if err != nil {
				return err
			}
			return run(c.Context(), pool)
		},
	}
}

// newSlotPool は、実依存（ホスト実行の registry / pgx admin / docker compose）を配線して Pool を生成します。
func newSlotPool(ctx context.Context) (*dbslot.Pool, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}

	admin := dbslot.NewPgxAdmin(
		envStr("GOBP_DB_POOL_PGHOST", "localhost"),
		envInt("GOBP_DB_POOL_PGPORT", defaultPoolPGPort),
		envStr("GOBP_DB_POOL_PGUSER", "postgres"),
		envStr("GOBP_DB_POOL_PGPASSWORD", "postgres-password"),
		envStr("GOBP_DB_POOL_PGMAINTDB", "postgres"),
	)
	cfg, err := slotConfig(root)
	if err != nil {
		return nil, err
	}

	return dbslot.NewPool(newSlotRegistry(ctx, root), admin, dbslot.ExecCompose{}, cfg, os.Stdout, os.Stderr), nil
}

// newSlotRegistry は、ホスト上のリースレジストリを配線して生成します。
func newSlotRegistry(ctx context.Context, root string) *dbslot.Registry {
	return dbslot.NewRegistry(
		poolDir(),
		root,
		gitBranch(ctx),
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
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, _ := os.UserHomeDir()
		cache = home + "/.cache"
	}
	return cache + "/gobp-db-pool"
}

func gitBranch(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "-"
	}
	return strings.TrimSpace(string(out))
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
