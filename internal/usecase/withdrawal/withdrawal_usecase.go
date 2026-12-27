//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package withdrawal は、退会と、退会に伴う後始末を組み合わせる合成ユースケースを提供します。
//
// 退会（user）と購読の失効（inquiry）は独立した業務ユースケースで、互いを直接呼びません
// （internal/usecase/README.md の Forbidden dependencies 節）。
package withdrawal

import (
	"context"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/inquiry"
	"go-boilerplate/internal/usecase/user"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// immediateRevocationTimeout は、退会の応答を返す前に失効へ使う時間の上限です。
const immediateRevocationTimeout = 5 * time.Second

// ErrInvalidWithdrawal は、退会の後始末の入力が不正で、何度実行しても成立しないことを示すエラーです。
var ErrInvalidWithdrawal = xerrors.Wrap(apperror.ErrValidation, "invalid withdrawal")

// CompleteWithdrawalParams は、退会の後始末の入力です。
type CompleteWithdrawalParams struct {
	// UserID は、退会したユーザーの ID（UUID）です。
	UserID string
	// Payload は、退会証跡として保存する退会イベントの本文です。
	Payload []byte
}

// Usecase は、退会と後始末を組み合わせるユースケースを定義します。
type Usecase interface {
	// Withdraw は、ユーザーを退会させ、続けて購読の権利を失効させます。
	// 退会が拒否または失敗した場合は、そのエラーを返し、失効させません。
	// 失効の失敗は退会の成否を変えません。CompleteWithdrawal が失効をやり直します。
	Withdraw(ctx context.Context, authn *authbd.Authn, id uuid.UUID) error

	// CompleteWithdrawal は、退会したユーザーの購読の権利を失効させ、退会証跡を保存します。
	// 片方が失敗してももう片方を試し、失敗をまとめて返します。同じ入力で何度実行してもかまいません。
	// UserID が UUID でない場合、または Payload が空の場合は、どちらも行わず ErrInvalidWithdrawal を返します。
	CompleteWithdrawal(ctx context.Context, params CompleteWithdrawalParams) error
}

type usecase struct {
	users      user.Usecase
	archive    user.ArchiveUsecase
	revocation inquiry.RevocationUsecase
	logging    logging.Logger
	tracer     observability.LayerTracer
}

// New は、退会の合成ユースケースを生成します。
func New(
	users user.Usecase,
	archive user.ArchiveUsecase,
	revocation inquiry.RevocationUsecase,
	logger logging.Logger,
	tf observability.TracerFactory,
) Usecase {
	return &usecase{
		users:      users,
		archive:    archive,
		revocation: revocation,
		logging:    logger,
		tracer:     tf.Usecase(),
	}
}

func (u *usecase) Withdraw(ctx context.Context, authn *authbd.Authn, id uuid.UUID) error {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if err := u.users.DeleteUser(ctx, authn, id); err != nil {
		return err
	}

	// 退会は確定しているので、要求の取り消しや期限切れで失効を止めない。
	revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), immediateRevocationTimeout)
	defer cancel()

	if err := u.revocation.RevokeStreamAccess(revokeCtx, id); err != nil {
		u.logging.Error(ctx, "failed to revoke stream access right after withdrawal",
			logging.String(logging.UserIDKey, id.String()),
			logging.Error(logging.ErrorKey, err),
		)
	}

	return nil
}

func (u *usecase) CompleteWithdrawal(ctx context.Context, params CompleteWithdrawalParams) error {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	userID, err := uuid.Parse(params.UserID)
	if err != nil {
		return xerrors.Wrap(ErrInvalidWithdrawal, "user id must be a uuid")
	}
	if len(params.Payload) == 0 {
		return xerrors.Wrap(ErrInvalidWithdrawal, "payload must not be empty")
	}

	revokeErr := u.revocation.RevokeStreamAccess(ctx, userID)
	_, archiveErr := u.archive.ArchiveWithdrawal(ctx, user.ArchiveWithdrawalParams{
		UserID:  params.UserID,
		Payload: params.Payload,
	})

	return xerrors.Join(revokeErr, archiveErr)
}
