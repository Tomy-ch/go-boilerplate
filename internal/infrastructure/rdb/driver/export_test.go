package driver

import (
	"context"
	"database/sql"
)

// WithTx は、Do が外側の tx とみなす tx を持つ ctx を返します。
func WithTx(ctx context.Context, tx *sql.Tx) context.Context {
	return withTx(ctx, tx)
}

// TxFromContext は、Do が fn に渡した ctx から、その試行の *sql.Tx を取り出します。
func TxFromContext(ctx context.Context) (*sql.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(*sql.Tx)
	return tx, ok
}

// FailCommitWith は、ctx の tx の COMMIT を、SQLSTATE が code のエラーで失敗させます。
// 作るものはその tx の一時オブジェクトだけなので、COMMIT が失敗すると残りません。
func FailCommitWith(ctx context.Context, db DatabaseDriver, code string) error {
	return Gorm(ctx, db).Exec(`DO $do$ BEGIN
		CREATE TEMP TABLE commit_probe (id int);
		CREATE FUNCTION pg_temp.fail_commit() RETURNS trigger LANGUAGE plpgsql AS
			$fn$ BEGIN RAISE EXCEPTION 'commit probe' USING ERRCODE = TG_ARGV[0]; END $fn$;
		EXECUTE format('CREATE CONSTRAINT TRIGGER commit_probe AFTER INSERT ON commit_probe
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION pg_temp.fail_commit(%L)', '` + code + `');
		INSERT INTO commit_probe VALUES (1);
	END $do$`).Error
}
