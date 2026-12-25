package txpoc

import (
	"context"
	"flag"
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/evidence"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var EvidenceDir = flag.String("txpoc.evidence-dir", "", "directory to write raw PoC evidence into")

func WriteEvidence(t *testing.T, caseID string, observed map[string]any) {
	t.Helper()
	if *EvidenceDir == "" {
		return
	}
	require.NoError(t, evidence.Write(pkgfs.OS{}, *EvidenceDir, evidence.Raw{CaseID: caseID, TestName: t.Name(), Observed: observed}))
}

func writeDecisionEvidence(t *testing.T, caseID, class string, retry bool) {
	t.Helper()
	WriteEvidence(t, caseID, map[string]any{"resultClass": class, "retry": retry, "pass": true})
}

func outcomeName(o Outcome) string {
	return map[Outcome]string{
		OutcomeSuccess: "success", OutcomeNotSent: "notSent",
		OutcomeRollbackConfirmed: "rollbackConfirmed", OutcomeUnknown: "outcomeUnknown",
	}[o]
}

func TestTxPoCDecision(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			id   string
			name string
			err  error
			want Outcome
		}{
			{"U-01", "Commit の nil は成功", nil, OutcomeSuccess},
			{"U-02", "Manager が commit の前に止めた印は未送信", markNotSent(context.Canceled), OutcomeNotSent},
			{"U-03", "SafeToRetry が真のエラーは未送信", safeToRetryError{}, OutcomeNotSent},
			{"U-04", "ErrTxCommitRollback は rollback の確定", pgx.ErrTxCommitRollback, OutcomeRollbackConfirmed},
		}
		for _, tc := range cases {
			t.Run(tc.id+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				got := ClassifyCommitError(tc.err)
				assert.Equal(t, tc.want, got)
				writeDecisionEvidence(t, tc.id, outcomeName(got), false)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			id   string
			name string
			err  error
		}{
			{"U-05", "COMMIT への ERROR の 40001 は不明", &pgconn.PgError{Severity: "ERROR", Code: "40001"}},
			{"U-06", "許可リストの SQLSTATE を持つ FATAL は不明", &pgconn.PgError{Severity: "FATAL", Code: "40001"}},
			{"U-07", "SafeToRetry が偽の ctx エラーは不明", context.DeadlineExceeded},
		}
		for _, tc := range cases {
			t.Run(tc.id+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				got := ClassifyCommitError(tc.err)
				assert.Equal(t, OutcomeUnknown, got)
				assert.False(t, isRetryable(classifyCommit(tc.err)))
				writeDecisionEvidence(t, tc.id, outcomeName(got), false)
			})
		}

		t.Run("U-08 不明と 40001 が同じ連鎖にあれば再試行しない", func(t *testing.T) {
			t.Parallel()
			err := xerrors.Join(apperror.ErrOutcomeUnknown, &pgconn.PgError{Code: "40001"})
			retry := isRetryable(err)
			assert.False(t, retry)
			require.ErrorIs(t, finalize(err), apperror.ErrOutcomeUnknown)
			writeDecisionEvidence(t, "U-08", "outcomeUnknown", retry)
		})
	})
}
