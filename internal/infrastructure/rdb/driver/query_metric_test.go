package driver

import (
	"context"
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

func TestWithQueryName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定した query_name を取り出せる", func(t *testing.T) {
			t.Parallel()

			ctx := WithQueryName(context.Background(), "user.find_by_id")
			assert.Equal(t, "user.find_by_id", queryNameFromContext(ctx))
		})

		t.Run("重ねて設定した場合は後の query_name を取り出せる", func(t *testing.T) {
			t.Parallel()

			ctx := WithQueryName(WithQueryName(context.Background(), "user.find_by_id"), "user.find_by_email")
			assert.Equal(t, "user.find_by_email", queryNameFromContext(ctx))
		})
	})
}

func Test_classifyOperation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("select", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationSelect, classifyOperation("SELECT * FROM users")) //nolint:unqueryvet // 分類器のテスト入力であり実行クエリではない
		})

		t.Run("小文字 select", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationSelect, classifyOperation("select 1"))
		})

		t.Run("WITH句はselectに丸める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationSelect, classifyOperation("WITH t AS (SELECT 1) SELECT * FROM t")) //nolint:unqueryvet // 分類器のテスト入力であり実行クエリではない
		})

		t.Run("insert", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationInsert, classifyOperation("INSERT INTO users (id) VALUES ($1)"))
		})

		t.Run("update", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationUpdate, classifyOperation("UPDATE users SET name = $1"))
		})

		t.Run("delete", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationDelete, classifyOperation("DELETE FROM users WHERE id = $1"))
		})

		t.Run("begin", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationBegin, classifyOperation("BEGIN"))
		})

		t.Run("start transaction", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationBegin, classifyOperation("START TRANSACTION"))
		})

		t.Run("commit", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationCommit, classifyOperation("COMMIT"))
		})

		t.Run("rollback", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationRollback, classifyOperation("ROLLBACK"))
		})

		t.Run("copy", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationCopy, classifyOperation("COPY users FROM STDIN"))
		})

		t.Run("先頭行コメントを無視する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationSelect, classifyOperation("-- name: FindUser\nSELECT 1"))
		})

		t.Run("先頭ブロックコメントを無視する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationUpdate, classifyOperation("/* hint */ UPDATE users SET x = 1"))
		})

		t.Run("前後空白と括弧を無視する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationSelect, classifyOperation("  ( SELECT 1 )"))
		})

		t.Run("不明な先頭トークンはotherに丸める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationOther, classifyOperation("EXPLAIN ANALYZE SELECT 1"))
		})

		t.Run("ロックを待つ時間の上限を設定する文はotherにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationOther, classifyOperation(setLockTimeoutSQL))
		})

		t.Run("ロックを待つ時間の上限を戻す文はotherにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationOther, classifyOperation(resetLockTimeoutSQL))
		})

		t.Run("空文字はotherに丸める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationOther, classifyOperation(""))
		})

		t.Run("閉じないブロックコメントはotherに丸める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationOther, classifyOperation("/* unterminated"))
		})

		t.Run("改行なし行コメントはotherに丸める", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, operationOther, classifyOperation("-- only a comment"))
		})
	})
}

func Test_classifyErrorClass(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nilは空文字", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, classifyErrorClass(nil))
		})

		t.Run("SQLSTATE23xxxはconstraint", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassConstraint, classifyErrorClass(&pgconn.PgError{Code: "23505"}))
		})

		t.Run("lock_timeoutはtimeout", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassTimeout, classifyErrorClass(&pgconn.PgError{Code: "55P03"}))
		})

		t.Run("statement_timeoutはtimeout", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassTimeout, classifyErrorClass(&pgconn.PgError{Code: "57014"}))
		})

		t.Run("DeadlineExceededはtimeout", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassTimeout, classifyErrorClass(context.DeadlineExceeded))
		})

		t.Run("接続例外08xxxはconnection", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassConnection, classifyErrorClass(&pgconn.PgError{Code: "08006"}))
		})

		t.Run("serialization_failure(40001)はretryable", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassRetryable, classifyErrorClass(&pgconn.PgError{Code: "40001"}))
		})

		t.Run("deadlock_detected(40P01)はretryable", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassRetryable, classifyErrorClass(&pgconn.PgError{Code: "40P01"}))
		})

		t.Run("分類不能はunknown", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errorClassUnknown, classifyErrorClass(xerrors.New("boom")))
		})
	})
}

func Test_buildQueryAttrs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功時はstatus=successでerror_classは空", func(t *testing.T) {
			t.Parallel()

			ctx := WithQueryName(context.Background(), "user.find_by_id")
			got := buildQueryAttrs(ctx, "SELECT 1", 5*time.Millisecond, nil)

			assert.Equal(t, "user.find_by_id", got.QueryName)
			assert.Equal(t, operationSelect, got.Operation)
			assert.Equal(t, statusSuccess, got.Status)
			assert.Empty(t, got.ErrorClass)
			assert.Equal(t, 5*time.Millisecond, got.Duration)
		})

		t.Run("ErrNoRowsはsuccess扱いでerrorに数えない", func(t *testing.T) {
			t.Parallel()

			got := buildQueryAttrs(context.Background(), "SELECT 1", time.Millisecond, pgx.ErrNoRows)

			assert.Equal(t, queryNameUnknown, got.QueryName)
			assert.Equal(t, statusSuccess, got.Status)
			assert.Empty(t, got.ErrorClass)
		})

		t.Run("明示名が無い場合はsqlcの生成SQLの名前になる", func(t *testing.T) {
			t.Parallel()

			got := buildQueryAttrs(context.Background(), "-- name: GetUser :one\nSELECT 1", time.Millisecond, nil)

			assert.Equal(t, "GetUser", got.QueryName)
			assert.Equal(t, operationSelect, got.Operation)
		})

		t.Run("明示名はsqlcの生成SQLの名前より優先される", func(t *testing.T) {
			t.Parallel()

			ctx := WithQueryName(context.Background(), "user.find_by_id")
			got := buildQueryAttrs(ctx, "-- name: GetUser :one\nSELECT 1", time.Millisecond, nil)

			assert.Equal(t, "user.find_by_id", got.QueryName)
		})

		t.Run("明示名が空文字の場合はsqlcの生成SQLの名前になる", func(t *testing.T) {
			t.Parallel()

			ctx := WithQueryName(context.Background(), "")
			got := buildQueryAttrs(ctx, "-- name: GetUser :one\nSELECT 1", time.Millisecond, nil)

			assert.Equal(t, "GetUser", got.QueryName)
		})

		t.Run("ラベルにSQL本文やbind値を含めない", func(t *testing.T) {
			t.Parallel()

			sql := "SELECT id FROM users WHERE email = $1"
			got := buildQueryAttrs(context.Background(), sql, time.Millisecond, nil)

			assert.NotContains(t, got.Operation, "users")
			assert.NotContains(t, got.Operation, "email")
			assert.Equal(t, queryNameUnknown, got.QueryName)
			assert.Equal(t, operationSelect, got.Operation)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗時はstatus=errorでerror_classが入る", func(t *testing.T) {
			t.Parallel()

			got := buildQueryAttrs(context.Background(), "INSERT INTO users", time.Millisecond, &pgconn.PgError{Code: "23505"})

			assert.Equal(t, operationInsert, got.Operation)
			assert.Equal(t, statusError, got.Status)
			assert.Equal(t, errorClassConstraint, got.ErrorClass)
		})
	})
}

func Test_queryNameFromContext(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("設定済みの query_name をそのまま返す", func(t *testing.T) {
			t.Parallel()

			ctx := WithQueryName(context.Background(), "user.find_by_id")
			assert.Equal(t, "user.find_by_id", queryNameFromContext(ctx))
		})

		t.Run("未設定の場合は空文字を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, queryNameFromContext(context.Background()))
		})
	})
}

func Test_queryNameFromSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("sqlcの形の1行目から名前を取り出す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "ListActiveUsers", queryNameFromSQL("-- name: ListActiveUsers :many\nSELECT 1"))
		})

		t.Run("数字とアンダースコアを含む名前を取り出す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "Get_User2", queryNameFromSQL("-- name: Get_User2 :execrows\nSELECT 1"))
		})

		t.Run("長さが上限ちょうどの名前を取り出す", func(t *testing.T) {
			t.Parallel()

			name := strings.Repeat("a", 64)
			assert.Equal(t, name, queryNameFromSQL("-- name: "+name+" :one\nSELECT 1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("長さが上限を超える名前は採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL("-- name: "+strings.Repeat("a", 65)+" :one\nSELECT 1"))
		})

		t.Run("名前の行が無いSQLからは採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL("SELECT id FROM users"))
		})

		t.Run("2行目以降の名前の行は採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL("SELECT 1\n-- name: GetUser :one"))
		})

		t.Run("1行目の途中にある名前は採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL("SELECT 1 -- name: GetUser :one"))
		})

		t.Run("種類が無い行は採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL("-- name: GetUser\nSELECT 1"))
		})

		t.Run("種類の後に余分な文字がある行は採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL("-- name: GetUser :one user@example.com\nSELECT 1"))
		})

		t.Run("英数字とアンダースコア以外を含む名前は採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL("-- name: user@example.com :one\nSELECT 1"))
		})

		t.Run("空文字からは採らない", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, queryNameFromSQL(""))
		})
	})
}

func Test_firstSQLToken(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭トークンを小文字で返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "select", firstSQLToken("SELECT 1"))
		})

		t.Run("先頭コメントと空白と括弧を取り除いた最初のトークンを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "update", firstSQLToken("-- name: X\n  ( UPDATE users SET x = 1"))
		})

		t.Run("セミコロンを区切りとみなす", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "begin", firstSQLToken("BEGIN;"))
		})

		t.Run("空文字は空文字を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, firstSQLToken(""))
		})
	})
}

func Test_stripLeadingSQLComments(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先頭の行コメントを取り除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "SELECT 1", stripLeadingSQLComments("-- name: X\nSELECT 1"))
		})

		t.Run("先頭のブロックコメントを取り除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "UPDATE users", stripLeadingSQLComments("/* hint */ UPDATE users"))
		})

		t.Run("複数の先頭コメントを連続して取り除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "SELECT 1", stripLeadingSQLComments("-- a\n/* b */ SELECT 1"))
		})

		t.Run("コメントが無い場合はそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "SELECT 1", stripLeadingSQLComments("SELECT 1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("閉じない行コメント(改行なし)は空文字を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, stripLeadingSQLComments("-- only a comment"))
		})

		t.Run("閉じないブロックコメントは空文字を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, stripLeadingSQLComments("/* unterminated"))
		})
	})
}

func Test_isConstraintViolation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("整合性制約違反(23xxx)はtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isConstraintViolation(&pgconn.PgError{Code: "23505"}))
		})

		t.Run("ラップされていても連鎖を辿ってtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isConstraintViolation(xerrors.Wrap(&pgconn.PgError{Code: "23503"}, "insert failed")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("23xxx以外のSQLSTATEはfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isConstraintViolation(&pgconn.PgError{Code: "57014"}))
		})

		t.Run("PostgreSQL由来でないエラーはfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isConstraintViolation(xerrors.New("boom")))
		})

		t.Run("nilはfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isConstraintViolation(nil))
		})
	})
}

func Test_isStatementTimeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("query_canceled(57014)はtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isStatementTimeout(&pgconn.PgError{Code: "57014"}))
		})

		t.Run("ラップされていても連鎖を辿ってtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isStatementTimeout(xerrors.Wrap(&pgconn.PgError{Code: "57014"}, "query failed")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("lock_timeout失効(55P03)はfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isStatementTimeout(&pgconn.PgError{Code: "55P03"}))
		})

		t.Run("PostgreSQL由来でないエラーはfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isStatementTimeout(context.DeadlineExceeded))
		})

		t.Run("nilはfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isStatementTimeout(nil))
		})
	})
}

func Test_isTimeout(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("contextの期限切れはtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isTimeout(context.DeadlineExceeded))
		})

		t.Run("lock_timeout失効(55P03)はtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isTimeout(&pgconn.PgError{Code: "55P03"}))
		})

		t.Run("statement_timeout失効(57014)はtrueを返す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isTimeout(&pgconn.PgError{Code: "57014"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("contextのキャンセルはtrueを返さない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isTimeout(context.Canceled))
		})

		t.Run("タイムアウト以外のSQLSTATEはfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isTimeout(&pgconn.PgError{Code: "23505"}))
		})

		t.Run("nilはfalseを返す", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isTimeout(nil))
		})
	})
}
