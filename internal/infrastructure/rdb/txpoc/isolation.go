package txpoc

import (
	"context"
	"encoding/hex"
	"io"
	"regexp"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const schemaRandomBytes = 8

// 隔離のための値とエラーです。CoreTables は測定で複製するコアテーブルです。
var (
	CoreTables = []string{"idempotency_keys", "outbox"}

	ErrNotMeasurementSchema = xerrors.New("not a measurement schema")

	isolatedSchemaPattern = regexp.MustCompile(`^txpoc_[0-9a-f]{16}$`)
)

// Execer は、隔離の DDL を発行する接続です。
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// NewSchemaName は、txpoc_ と 16 桁の 16 進からなる専用スキーマ名を作ります。
func NewSchemaName(random io.Reader) (string, error) {
	b := make([]byte, schemaRandomBytes)
	if _, err := io.ReadFull(random, b); err != nil {
		return "", xerrors.Wrap(err, "failed to generate schema name")
	}
	return "txpoc_" + hex.EncodeToString(b), nil
}

// CreateIsolatedSchema は、専用スキーマを作り、public の tables を LIKE ... INCLUDING ALL で複製します。
// NewSchemaName の形でない名前には ErrNotMeasurementSchema を返し、何もしません。
func CreateIsolatedSchema(ctx context.Context, db Execer, schema string, tables []string) error {
	if !isolatedSchemaPattern.MatchString(schema) {
		return xerrors.Wrap(ErrNotMeasurementSchema, schema)
	}
	s := pgx.Identifier{schema}.Sanitize()
	if _, err := db.Exec(ctx, "CREATE SCHEMA "+s); err != nil {
		return xerrors.Wrap(err, "failed to create schema")
	}
	for _, t := range tables {
		stmt := "CREATE TABLE " + pgx.Identifier{schema, t}.Sanitize() +
			" (LIKE " + pgx.Identifier{"public", t}.Sanitize() + " INCLUDING ALL)"
		if _, err := db.Exec(ctx, stmt); err != nil {
			return xerrors.Wrap(err, "failed to copy table "+t)
		}
	}
	return nil
}

// DropIsolatedSchema は、名前が完全に一致する専用スキーマだけを消します。
// NewSchemaName の形でない名前には ErrNotMeasurementSchema を返し、何もしません。
func DropIsolatedSchema(ctx context.Context, db Execer, schema string) error {
	if !isolatedSchemaPattern.MatchString(schema) {
		return xerrors.Wrap(ErrNotMeasurementSchema, schema)
	}
	if _, err := db.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
		return xerrors.Wrap(err, "failed to drop schema")
	}
	return nil
}
