package txpoc_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"flag"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	pkgfs "go-boilerplate/pkg/fs"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	pgObserverTap = "pgTap"

	// pgCommitTimeout は、確定の返事を待つ上限です。hangLimit より長くして、戻らない確定を、打ち切りで戻ったものと数えません。
	pgCommitTimeout = 5 * time.Second
)

var (
	pgEvidenceDir = flag.String("txpoc.pg-evidence-dir", "", "directory to write raw PostgreSQL feature evidence into")
	pgRecorder    = sync.OnceValue(func() *pgverify.Recorder {
		return pgverify.NewRecorder(pkgfs.OS{}, *pgEvidenceDir)
	})
	pgExpectations = sync.OnceValues(func() (pgverify.Expectations, error) {
		b, err := pkgfs.OS{}.ReadFile("testdata/pg_expectations.json")
		if err != nil {
			return pgverify.Expectations{}, err
		}
		return pgverify.LoadExpectations(b)
	})
)

type pgEnvOptions struct {
	ddl []string
	// tables は、実物の public から、索引ごと写す表の名前です。
	tables   []string
	maxConns int32
}

type pgEnv struct {
	admin    driver.DatabaseDriver
	schema   string
	tap      *txpoc.PGTap
	measured driver.DatabaseDriver
	sqlDB    *sql.DB
	mgr      *txpoc.Manager
}

func newPgEnv(t *testing.T, opts pgEnvOptions) *pgEnv {
	t.Helper()
	ctx := context.Background()

	schema, err := txpoc.NewSchemaName(rand.Reader)
	require.NoError(t, err)
	require.NoError(t, txpoc.CreateIsolatedSchema(ctx, admin(t), schema, opts.tables))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), copyWait)
		defer cancel()
		require.NoError(t, txpoc.DropIsolatedSchema(ctx, admin(t), schema))
	})
	applyPgDDL(t, schema, opts.ddl)

	dbCfg, osCfg, connCfg := testConfigs(t, func(in *config.Loader) {
		if opts.maxConns > 0 {
			in.DBConnection.MaxConns = opts.maxConns
			in.DBConnection.MinConns = 0
		}
	})
	tap, err := txpoc.StartPGTap(ctx, net.JoinHostPort(dbCfg.Host(), strconv.Itoa(dbCfg.Port())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tap.Close() })
	measured, err := driver.NewMeasuredDB(dbCfg, osCfg, connCfg, driver.MeasurementOptions{
		Schema: schema, ApplicationName: schema, RelayAddr: tap.Addr(),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		// 貸し出し中の接続が残っていても pool を閉じられるよう、先に通信を切る。
		_ = tap.Close()
		requireClosed(t, measured)
	})
	sqlDB, err := driver.OpenSharedSQLDB(measured)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	mgr := txpoc.NewManager(sqlDB, txpoc.Options{
		MaxAttempts: 1, Sleeper: sleeper{}, CommitTimeout: pgCommitTimeout, CleanupTimeout: testCleanupTimeout,
	})
	return &pgEnv{admin: admin(t), schema: schema, tap: tap, measured: measured, sqlDB: sqlDB, mgr: mgr}
}

// requireClosed は、pool を閉じます。貸した接続が返らないと閉じる処理は終わらないので、期限を過ぎたら待たずに失敗させます。
func requireClosed(t *testing.T, db driver.DatabaseDriver) {
	t.Helper()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = db.Close()
	}()
	select {
	case <-closed:
	case <-time.After(copyWait):
		assert.Fail(t, "貸した接続が返らず、pool を閉じられない")
	}
}

func (e *pgEnv) gorm(ctx context.Context, t *testing.T) *gorm.DB {
	t.Helper()
	db, err := txpoc.OpenGorm(e.sqlDB, txpoc.GormConfig())
	require.NoError(t, err)
	return db.WithContext(ctx)
}

func applyPgDDL(t *testing.T, schema string, files []string) {
	t.Helper()
	ctx := context.Background()
	tx, err := admin(t).Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SET LOCAL search_path TO "+pgx.Identifier{schema}.Sanitize())
	require.NoError(t, err)
	for _, name := range files {
		b, err := pkgfs.OS{}.ReadFile(filepath.Join("testdata", "pg", name))
		require.NoError(t, err)
		_, err = tx.Exec(ctx, string(b), pgx.QueryExecModeSimpleProtocol)
		require.NoError(t, err, name)
	}
	require.NoError(t, tx.Commit(ctx))
}

func recordPg(t *testing.T, id string, rec pgverify.Record) {
	t.Helper()
	rec.CaseID, rec.SubCaseID, _ = strings.Cut(id, "/")
	rec.TestName = t.Name()
	if *pgEvidenceDir != "" {
		require.NoError(t, pgRecorder().Write(rec))
	}

	exp, err := pgExpectations()
	require.NoError(t, err)
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	var stored pgverify.Record
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&stored))
	passed, err := json.Marshal(map[string]string{"Action": "pass", "Package": "txpoc", "Test": t.Name()})
	require.NoError(t, err)

	res := pgverify.Classify(findPgSubCase(t, exp, rec), &stored, pgverify.ParseTestLog(passed))
	require.Contains(t, []pgverify.Class{pgverify.ClassSatisfied, pgverify.ClassConditional}, res.Class, "%v", res.Reasons)
}

func findPgSubCase(t *testing.T, exp pgverify.Expectations, rec pgverify.Record) pgverify.SubCase {
	t.Helper()
	for _, c := range exp.Cases {
		for _, s := range c.SubCases {
			if c.ID == rec.CaseID && s.ID == rec.SubCaseID {
				return s
			}
		}
	}
	require.Fail(t, "no expectation: "+rec.ID())
	return pgverify.SubCase{}
}
