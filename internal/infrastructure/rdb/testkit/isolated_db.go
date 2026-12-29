package testkit

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

const (
	isolatedSchemaPrefix  = "isolated_"
	isolatedSchemaTimeout = 2 * time.Minute
	searchPathCheckSQL    = "SELECT current_schemas(false)"
)

const renamedConstraintsSQL = `
SELECT copied.conname, original.conname
FROM pg_constraint AS original
JOIN pg_constraint AS copied
  ON copied.contype = original.contype
 AND pg_get_constraintdef(copied.oid) = pg_get_constraintdef(original.oid)
WHERE original.conrelid = $1::regclass
  AND copied.conrelid = $2::regclass
  AND original.contype IN ('p', 'u', 'x')
  AND copied.conname <> original.conname`

const foreignKeysSQL = `
SELECT conrelid::regclass::text, conname, pg_get_constraintdef(oid)
FROM pg_constraint
WHERE contype = 'f'
  AND conrelid = ANY($1::text[]::regclass[])
  AND confrelid = ANY($1::text[]::regclass[])
ORDER BY conname`

// IsolatedSchema は、1 つのテストだけが使うスキーマです。
type IsolatedSchema struct {
	name string
}

// StatementRecord は、専用スキーマの接続で実行した文の記録です。PID は、実行した接続のバックエンドの番号です。
type StatementRecord struct {
	ObservedQuery

	Operation string
	PID       uint32
}

type statementObserver func(StatementRecord)

type backendPIDKey struct{}

type untracedKey struct{}

type backendPIDTracer struct {
	inner pgx.QueryTracer
}

type constraintRename struct {
	Copied   string
	Original string
}

type foreignKey struct {
	Table      string
	Name       string
	Definition string
}

// NewIsolatedSchema は、public の tables を空のまま複製した専用スキーマを作り、テストの終わりに消します。
//
// 制約は元の名前で複製します。外部キーは tables どうしのものだけで、一覧に無い表への参照は検査されません。
// 作るときも消すときも、スイートの直列化のロックを取ります。WithinTx の中や、このテストか親のテストが
// 直列化を占有している間は、そのロックを待って期限切れになります。
func NewIsolatedSchema(t *testing.T, tables ...string) IsolatedSchema {
	t.Helper()

	id, err := uuid.New()
	require.NoError(t, err)
	name := isolatedSchemaPrefix + strings.ReplaceAll(id.String(), "-", "")
	db := getTestDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), isolatedSchemaTimeout)
	defer cancel()
	// commit の結果が分からないまま失敗しても残さないよう、作る前に登録する。
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), isolatedSchemaTimeout)
		defer cancel()
		require.NoError(t, dropIsolatedSchema(ctx, db, name))
	})
	require.NoError(t, createIsolatedSchema(ctx, db, name, tables))

	return IsolatedSchema{name: name}
}

// Name は、スキーマの名前です。Open を使わずに接続を作るときと、スキーマに表を足すときに使います。
func (s IsolatedSchema) Name() string { return s.name }

// Open は、このスキーマだけを検索経路に持つ、専用の接続の DB を作ります。
// observe は、BEGIN・COMMIT・ROLLBACK も含む文が終わるたびに、文を実行した goroutine で呼ばれます。
// 接続を作るときの検査と同じ文（SELECT current_schemas(false)）だけは渡しません。
func (s IsolatedSchema) Open(
	t *testing.T, logger logging.Logger, observe func(StatementRecord), edits ...func(*config.Loader),
) driver.DatabaseDriver {
	t.Helper()

	cfg := config.MockConfigForTest(t, edits...)
	dbCfg := config.NewDatabaseConfig(cfg)
	tracer := backendPIDTracer{inner: driver.NewQueryTracer(
		dbCfg, config.NewObservabilityConfig(cfg), otelpgx.NewTracer(), statementObserver(observe),
		logger, logging.NewTestLogFieldBuilder(t),
	)}
	db, err := driver.NewMeasuredDB(
		dbCfg, config.NewOperatingSystemConfig(cfg), config.NewDBConnectionConfig(cfg),
		driver.MeasurementOptions{Schema: s.name, Tracer: tracer},
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	return db
}

func (o statementObserver) Observe(ctx context.Context, attrs driver.QueryAttrs) {
	pid, _ := ctx.Value(backendPIDKey{}).(uint32)
	o(StatementRecord{
		Name: attrs.QueryName, Status: attrs.Status, ErrorClass: attrs.ErrorClass,
		Operation: attrs.Operation,
		PID:       pid,
	})
}

func (r backendPIDTracer) TraceQueryStart(
	ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData,
) context.Context {
	if data.SQL == searchPathCheckSQL {
		return context.WithValue(ctx, untracedKey{}, true)
	}
	return r.inner.TraceQueryStart(context.WithValue(ctx, backendPIDKey{}, conn.PgConn().PID()), conn, data)
}

func (r backendPIDTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	if untraced, _ := ctx.Value(untracedKey{}).(bool); untraced {
		return
	}
	r.inner.TraceQueryEnd(ctx, conn, data)
}

// beginSchemaChange は、スイートの直列化を占有したトランザクションを始めます。
// 複製は元の表をロックするので、ほかのパッケージの CASCADE TRUNCATE と直列にします。
func beginSchemaChange(ctx context.Context, db driver.DatabaseDriver) (pgx.Tx, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if err := lockSuiteSerialization(ctx, execOf(tx)); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	// 待つ長さは ctx の期限だけで決める。lockSuiteSerialization は接続の statement_timeout を戻すので、その後で外す。
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = 0"); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	return tx, nil
}

func createIsolatedSchema(ctx context.Context, db driver.DatabaseDriver, name string, tables []string) error {
	tx, err := beginSchemaChange(ctx, db)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := tx.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{name}.Sanitize()); err != nil {
		return xerrors.Wrap(err, "failed to create schema")
	}
	for _, table := range tables {
		if err := copyTable(ctx, tx, name, table); err != nil {
			return xerrors.Wrap(err, "failed to copy table "+table)
		}
	}
	if err := copyForeignKeys(ctx, tx, name, tables); err != nil {
		return xerrors.Wrap(err, "failed to copy foreign keys")
	}
	return tx.Commit(ctx)
}

// dropIsolatedSchema は、作成と同じロックを取り、まだ終わっていない作成の commit を待ってから消します。
func dropIsolatedSchema(ctx context.Context, db driver.DatabaseDriver, name string) error {
	tx, err := beginSchemaChange(ctx, db)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := tx.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{name}.Sanitize()+" CASCADE"); err != nil {
		return xerrors.Wrap(err, "failed to drop schema")
	}
	return tx.Commit(ctx)
}

// copyTable は、LIKE が付け直す主キー・一意・排他の制約の名前を、元の名前へ戻します。
func copyTable(ctx context.Context, tx pgx.Tx, schema, table string) error {
	original := pgx.Identifier{"public", table}.Sanitize()
	copied := pgx.Identifier{schema, table}.Sanitize()
	if _, err := tx.Exec(ctx, "CREATE TABLE "+copied+" (LIKE "+original+" INCLUDING ALL)"); err != nil {
		return err
	}

	rows, err := tx.Query(ctx, renamedConstraintsSQL, original, copied)
	if err != nil {
		return err
	}
	renames, err := pgx.CollectRows(rows, pgx.RowToStructByPos[constraintRename])
	if err != nil {
		return err
	}
	// 付け直された名前と元の名前が入れ替わっていることがあるので、いったん、ほかと重ならない名前にする。
	for i, r := range renames {
		if err := renameConstraint(ctx, tx, copied, r.Copied, schema+"_"+strconv.Itoa(i)); err != nil {
			return err
		}
	}
	for i, r := range renames {
		if err := renameConstraint(ctx, tx, copied, schema+"_"+strconv.Itoa(i), r.Original); err != nil {
			return err
		}
	}
	return nil
}

func renameConstraint(ctx context.Context, tx pgx.Tx, table, from, to string) error {
	_, err := tx.Exec(ctx, "ALTER TABLE "+table+
		" RENAME CONSTRAINT "+pgx.Identifier{from}.Sanitize()+" TO "+pgx.Identifier{to}.Sanitize())
	return err
}

func copyForeignKeys(ctx context.Context, tx pgx.Tx, schema string, tables []string) error {
	// 定義の参照先は、検索経路にある表なら修飾されない。public で読み、専用スキーマで実行すれば、複製どうしの参照になる。
	if err := setSearchPath(ctx, tx, "public"); err != nil {
		return err
	}
	names := slices.Clone(tables)
	for i, table := range names {
		names[i] = pgx.Identifier{table}.Sanitize()
	}
	rows, err := tx.Query(ctx, foreignKeysSQL, names)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowToStructByPos[foreignKey])
	if err != nil {
		return err
	}

	if err := setSearchPath(ctx, tx, schema); err != nil {
		return err
	}
	for _, k := range keys {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+k.Table+
			" ADD CONSTRAINT "+pgx.Identifier{k.Name}.Sanitize()+" "+k.Definition); err != nil {
			return err
		}
	}
	return nil
}

func setSearchPath(ctx context.Context, tx pgx.Tx, schema string) error {
	_, err := tx.Exec(ctx, "SET LOCAL search_path TO "+pgx.Identifier{schema}.Sanitize())
	return err
}
