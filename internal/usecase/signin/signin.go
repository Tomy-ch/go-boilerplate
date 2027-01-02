//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package signin は、BFF を介した認証試行の開始と継続を管理します。
package signin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/idempotency"
	boundary "go-boilerplate/internal/usecase/boundary/signin"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/xerrors"
)

const (
	attemptTTL = 3 * time.Minute
	claimTTL   = 24 * time.Hour
)

// StartParams は、検証済みの BFF、試行 ID、資格情報を指定します。
type StartParams struct {
	Caller      boundary.Caller
	AttemptID   string
	Credentials boundary.Credentials
}

// ContinueParams は、開始時の BFF と試行に対する継続値と追加入力を指定します。
type ContinueParams struct {
	Caller       boundary.Caller
	AttemptID    string
	Continuation string
	Kind         string
	Code         string
}

// Challenge は、単回使用の継続値と失効時刻です。
type Challenge struct {
	Continuation string
	ExpiresAt    time.Time
}

// Result は、認証完了の Token または追加入力の Challenge のいずれかを持ちます。
type Result struct {
	Token     *boundary.Token
	Challenge *Challenge
}

// Usecase は、認証試行の開始と追加入力の継続を受け付けます。
type Usecase interface {
	Start(ctx context.Context, in StartParams) (Result, error)
	Continue(ctx context.Context, in ContinueParams) (Result, error)
}

// Service は、BFF ごとの試行を予約し、追加入力の継続を管理します。
type Service struct {
	provider         boundary.Provider
	clock            clock.Clock
	txm              tx.Manager
	claims           idempotency.Store
	pending          pendingChallenges
	nextContinuation func() string
}

// New は、試行の予約に claims、継続値の発行に nextContinuation を使うサービスを返します。
func New(provider boundary.Provider, clock clock.Clock, txm tx.Manager, claims idempotency.Store, nextContinuation func() string) *Service {
	return &Service{
		provider:         provider,
		clock:            clock,
		txm:              txm,
		claims:           claims,
		pending:          pendingChallenges{entries: make(map[[sha256.Size]byte]pendingChallenge)},
		nextContinuation: nextContinuation,
	}
}

// Start は、BFF ごとに試行 ID を予約してから認証を開始します。予約済みなら ErrExpired を返します。
func (s *Service) Start(ctx context.Context, in StartParams) (Result, error) {
	if s.provider == nil {
		return Result{}, apperror.ErrUnavailable
	}
	now := s.clock.Now()
	if err := s.claim(ctx, in, now); err != nil {
		return Result{}, err
	}

	step, err := s.provider.Start(ctx, in.Credentials)
	if err != nil {
		return Result{}, err
	}

	return s.finishStep(ctx, step, pendingChallenge{
		caller:    in.Caller,
		attemptID: in.AttemptID,
		deadline:  now.Add(attemptTTL),
	})
}

// Continue は、有効な継続値を消費して追加入力に回答します。継続値を利用できなければ ErrExpired を返します。
func (s *Service) Continue(ctx context.Context, in ContinueParams) (Result, error) {
	if s.provider == nil {
		return Result{}, apperror.ErrUnavailable
	}

	pending, ok := s.pending.take(s.clock.Now(), in)
	if !ok {
		return Result{}, boundary.ErrExpired
	}
	step, err := s.provider.Continue(ctx, pending.ticket, in.Code)
	if err != nil {
		return Result{}, err
	}
	return s.finishStep(ctx, step, pending)
}

func (s *Service) claim(ctx context.Context, in StartParams, now time.Time) error {
	caller := sha256.Sum256([]byte(in.Caller.Issuer + "\x00" + in.Caller.Subject))
	key := sha256.Sum256([]byte(in.AttemptID))
	fingerprint := sha256.Sum256([]byte("sign-in start"))
	claimed, err := tx.DoWithResult(ctx, s.txm, func(txCtx context.Context) (bool, error) {
		return s.claims.Claim(txCtx, idempotency.ClaimParams{
			Scope:       "sign-in:" + hex.EncodeToString(caller[:]),
			Key:         hex.EncodeToString(key[:]),
			Method:      "POST",
			Path:        "/v1/sign-ins",
			Fingerprint: fingerprint[:],
			ExpiresAt:   now.Add(claimTTL),
		})
	})
	if xerrors.Is(err, idempotency.ErrLockTimeout) {
		return xerrors.Join(apperror.ErrUnavailable, err)
	}
	if err != nil {
		return err
	}
	if !claimed {
		return boundary.ErrExpired
	}
	return nil
}

func (s *Service) finishStep(ctx context.Context, step boundary.Step, pending pendingChallenge) (Result, error) {
	if err := ctx.Err(); err != nil {
		kind := apperror.ErrUnavailable
		if xerrors.Is(err, context.Canceled) {
			kind = apperror.ErrCanceled
		}
		return Result{}, xerrors.Join(kind, err)
	}
	now := s.clock.Now()
	if !now.Before(pending.deadline) {
		return Result{}, boundary.ErrExpired
	}
	if step.Token != nil && step.Ticket == nil {
		return Result{Token: step.Token}, nil
	}
	if step.Token != nil || step.Ticket == nil || step.Ticket.Kind != boundary.TOTP || step.Ticket.State == "" {
		return Result{}, boundary.ErrUnsupported
	}
	if !step.Ticket.ExpiresAt.IsZero() && step.Ticket.ExpiresAt.Before(pending.deadline) {
		pending.deadline = step.Ticket.ExpiresAt
	}
	if !now.Before(pending.deadline) {
		return Result{}, boundary.ErrExpired
	}
	pending.ticket = *step.Ticket
	continuation := s.nextContinuation()
	if !s.pending.put(now, continuation, pending) {
		return Result{}, xerrors.Wrap(apperror.ErrUnavailable, "sign-in continuation capacity unavailable")
	}
	return Result{Challenge: &Challenge{Continuation: continuation, ExpiresAt: pending.deadline}}, nil
}
