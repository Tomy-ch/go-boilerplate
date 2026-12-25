package txpoc

import (
	"context"
	"database/sql/driver"
	"net"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type safeToRetryError struct{}

func (safeToRetryError) Error() string     { return "not sent" }
func (safeToRetryError) SafeToRetry() bool { return true }

func TestClassifyCommitError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		cases := map[string]struct {
			err  error
			want Outcome
		}{
			"nil は成功": {nil, OutcomeSuccess},
			"Manager が送る前に止めた印は未送信":             {markNotSent(context.Canceled), OutcomeNotSent},
			"送信前に止まったと pgconn が示すエラーは未送信":       {safeToRetryError{}, OutcomeNotSent},
			"rollback の確定は ErrTxCommitRollback": {pgx.ErrTxCommitRollback, OutcomeRollbackConfirmed},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, tc.want, ClassifyCommitError(tc.err))
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		cases := map[string]error{
			"COMMIT への 40001":  &pgconn.PgError{Code: "40001"},
			"COMMIT への 23 クラス": &pgconn.PgError{Code: "23505"},
			"FATAL の PgError":  &pgconn.PgError{Severity: "FATAL", Code: "57P01"},
			"送信後の期限切れ":         context.DeadlineExceeded,
			"送信後の切断":           &net.OpError{Op: "read", Err: xerrors.New("reset")},
			"送信の有無が分からない database/sql の ErrBadConn": driver.ErrBadConn,
		}
		for name, err := range cases {
			t.Run(name+"は不明", func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, OutcomeUnknown, ClassifyCommitError(err))
			})
		}
	})
}

func Test_markNotSent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未送信の印と原因の両方をたどれる", func(t *testing.T) {
			t.Parallel()
			err := markNotSent(context.Canceled)
			require.ErrorIs(t, err, errNotSent)
			assert.ErrorIs(t, err, context.Canceled)
		})
	})
}

func Test_classifyCommit(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成功は nil のまま", func(t *testing.T) {
			t.Parallel()
			assert.NoError(t, classifyCommit(nil))
		})

		t.Run("rollback の確定は不明にしない", func(t *testing.T) {
			t.Parallel()
			assert.NotErrorIs(t, classifyCommit(pgx.ErrTxCommitRollback), apperror.ErrOutcomeUnknown)
		})

		t.Run("未送信は不明にしない", func(t *testing.T) {
			t.Parallel()
			assert.NotErrorIs(t, classifyCommit(markNotSent(context.Canceled)), apperror.ErrOutcomeUnknown)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不明は ErrOutcomeUnknown と原因を両方たどれる", func(t *testing.T) {
			t.Parallel()
			cause := &pgconn.PgError{Code: "40001"}
			err := classifyCommit(cause)
			require.ErrorIs(t, err, apperror.ErrOutcomeUnknown)
			assert.ErrorIs(t, err, cause)
		})
	})
}

func Test_isRetryable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for name, code := range map[string]string{"40001": "40001", "40P01": "40P01"} {
			t.Run("fn の中の "+name+" は再試行する", func(t *testing.T) {
				t.Parallel()
				assert.True(t, isRetryable(&pgconn.PgError{Code: code}))
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		cases := map[string]error{
			"55P03": &pgconn.PgError{Code: "55P03"},
			"57014": &pgconn.PgError{Code: "57014"},
			"23505": &pgconn.PgError{Code: "23505"},
			"不明と 40001 が同じ連鎖にあるエラー": xerrors.Join(apperror.ErrOutcomeUnknown, &pgconn.PgError{Code: "40001"}),
		}
		for name, err := range cases {
			t.Run(name+"は再試行しない", func(t *testing.T) {
				t.Parallel()
				assert.False(t, isRetryable(err))
			})
		}
	})
}

func Test_finalize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("nil は nil", func(t *testing.T) {
			t.Parallel()
			assert.NoError(t, finalize(nil))
		})

		t.Run("fn の業務エラーはそのまま返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, apperror.ErrNotFound, finalize(apperror.ErrNotFound))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不明は正規化に再投入しない", func(t *testing.T) {
			t.Parallel()
			got := finalize(xerrors.Join(apperror.ErrOutcomeUnknown, &pgconn.PgError{Code: "23505"}))
			require.ErrorIs(t, got, apperror.ErrOutcomeUnknown)
			assert.NotErrorIs(t, got, apperror.ErrConflict)
		})

		t.Run("不明でないものは既存の分類へ正規化する", func(t *testing.T) {
			t.Parallel()
			assert.ErrorIs(t, finalize(&pgconn.PgError{Code: "23505"}), apperror.ErrConflict)
		})
	})
}

func Test_normalize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("DB にも ctx にも由来しないエラーはそのまま返す", func(t *testing.T) {
			t.Parallel()
			err := xerrors.New("business")
			assert.Equal(t, err, normalize(err))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		cases := map[string]struct {
			err  error
			want error
		}{
			"PgError":  {&pgconn.PgError{Code: "23505"}, apperror.ErrConflict},
			"キャンセル":    {markNotSent(context.Canceled), apperror.ErrCanceled},
			"期限切れ":     {context.DeadlineExceeded, apperror.ErrUnavailable},
			"到達できない接続": {&net.OpError{Op: "dial", Err: xerrors.New("refused")}, apperror.ErrUnavailable},
		}
		for name, tc := range cases {
			t.Run(name+"は既存の分類へ正規化する", func(t *testing.T) {
				t.Parallel()
				assert.ErrorIs(t, normalize(tc.err), tc.want)
			})
		}
	})
}

func Test_isPgError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("包まれた PgError を見つける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, isPgError(xerrors.Wrap(&pgconn.PgError{Code: "40001"}, "commit")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("PgError を含まなければ偽", func(t *testing.T) {
			t.Parallel()
			assert.False(t, isPgError(xerrors.New("x")))
		})
	})
}
