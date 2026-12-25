package txpoc

import (
	"go-boilerplate/internal/apperror"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Outcome は、COMMIT の結果の判定です。
type Outcome int

// COMMIT の結果の判定の値です。
const (
	OutcomeSuccess Outcome = iota + 1
	OutcomeNotSent
	OutcomeRollbackConfirmed
	OutcomeUnknown
)

var errNotSent = xerrors.New("commit not sent")

func markNotSent(err error) error {
	return xerrors.Join(errNotSent, err)
}

// ClassifyCommitError は、Commit が返したエラーを判定します。送信の前に止まった証拠があれば未送信、
// pgx.ErrTxCommitRollback だけを rollback の確定とし、それ以外のエラーはすべて不明とします。
func ClassifyCommitError(err error) Outcome {
	switch {
	case err == nil:
		return OutcomeSuccess
	case xerrors.Is(err, errNotSent) || pgconn.SafeToRetry(err):
		return OutcomeNotSent
	case xerrors.Is(err, pgx.ErrTxCommitRollback):
		return OutcomeRollbackConfirmed
	default:
		return OutcomeUnknown
	}
}

func classifyCommit(err error) error {
	if ClassifyCommitError(err) == OutcomeUnknown {
		return xerrors.Join(apperror.ErrOutcomeUnknown, err)
	}
	return err
}

func isPgError(err error) bool {
	var pgErr *pgconn.PgError
	return xerrors.As(err, &pgErr)
}
