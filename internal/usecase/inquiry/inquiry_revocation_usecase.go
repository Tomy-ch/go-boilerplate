//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

package inquiry

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/observability"
	authbd "go-boilerplate/internal/usecase/boundary/auth"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// RevocationUsecase は、利用者が持つ問い合わせの購読の権利を取り下げるユースケースです。
type RevocationUsecase interface {
	// RevokeStreamAccess は、利用者の会話 stream と運営 feed について、発行済みの ticket を無効にし、
	// 開いている接続を閉じるよう伝えます。権利や接続を持たない利用者でもエラーになりません。
	// subject を引けなければ何も失効させずに返します。それ以降の失敗では残りを試し、失敗をまとめて返します。
	// 同じ利用者で何度呼んでもかまいません。
	RevokeStreamAccess(ctx context.Context, userID uuid.UUID) error
}

type revocationUsecase struct {
	repo     inquiry.Repository
	subjects authbd.SubjectFinder
	revoker  ucrealtime.AccessRevoker
	tracer   observability.LayerTracer
}

// NewRevocation は、RevocationUsecase を生成します。
func NewRevocation(
	repo inquiry.Repository,
	subjects authbd.SubjectFinder,
	revoker ucrealtime.AccessRevoker,
	tf observability.TracerFactory,
) RevocationUsecase {
	return &revocationUsecase{repo: repo, subjects: subjects, revoker: revoker, tracer: tf.Usecase()}
}

func (u *revocationUsecase) RevokeStreamAccess(ctx context.Context, userID uuid.UUID) error {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	subjects, err := u.subjects.FindSubjectsByUserID(ctx, userID)
	if err != nil {
		return err
	}

	var errs []error
	destinations := []rt.StreamID{feedStreamID}

	i, err := u.repo.FindActiveByUserID(ctx, userID)
	switch {
	case err == nil:
		destinations = append(destinations, conversationStreamID(i.ID().String()))
	case !xerrors.Is(err, apperror.ErrNotFound):
		errs = append(errs, err)
	}

	for _, subject := range subjects {
		for _, destination := range destinations {
			if err := u.revoker.Revoke(ctx, subject, destination); err != nil {
				errs = append(errs, err)
			}
		}
	}

	return xerrors.Join(errs...)
}
