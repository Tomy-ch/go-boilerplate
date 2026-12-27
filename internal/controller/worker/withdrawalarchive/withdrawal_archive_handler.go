package withdrawalarchive

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	workerbd "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/internal/usecase/user/event"
	"go-boilerplate/internal/usecase/withdrawal"
	"go-boilerplate/pkg/xerrors"
)

// skippedMessage は、処理対象外のイベントを読み飛ばしたときのログメッセージです。
const skippedMessage = "skipped a message of another event type"

var _ workerbd.Handler = (*handler)(nil)

// handler は、退会イベントを退会の後始末へ写す worker.Handler です。
type handler struct {
	withdrawal withdrawal.Usecase
	tracer     observability.LayerTracer
	logging    logging.Logger
}

// newHandler は、退会イベントの Handler を初期化します。
func newHandler(wd withdrawal.Usecase, tf observability.TracerFactory, logger logging.Logger) *handler {
	return &handler{
		withdrawal: wd,
		tracer:     tf.Controller(),
		logging:    logger,
	}
}

// Handle は、user.withdrawn.v1 のユーザーの購読の権利を失効させ、payload を退会証跡として保存します。
// 種別が一致しないメッセージと種別属性を持たないメッセージは、どちらも行わず成功を返します。
// 復元できない payload と不正な入力は Permanent、失効と保存の失敗は分類せずそのまま返します。
// これらの選別・分類の根拠は README（Message selection / Error classification）を参照。
func (h *handler) Handle(ctx context.Context, m workerbd.Message) error {
	ctx, endSpan := h.tracer.Start(ctx)
	defer endSpan()

	if m.Attributes[workerbd.AttrEventType] != event.TypeWithdrawn {
		h.logging.Named(Name).Debug(ctx, skippedMessage,
			logging.String(logging.MessageIDKey, m.ID),
			logging.String(logging.EventTypeKey, m.Attributes[workerbd.AttrEventType]),
		)
		return nil
	}

	withdrawn, err := event.ParseWithdrawn(m.Body)
	if err != nil {
		return xerrors.Wrap(apperror.ErrPermanent, err.Error())
	}

	if err := h.withdrawal.CompleteWithdrawal(ctx, withdrawal.CompleteWithdrawalParams{
		UserID:  withdrawn.UserID,
		Payload: m.Body,
	}); err != nil {
		// 入力が不正なメッセージは、何度配送されても同じ結果になるため退避側へ回す。
		if xerrors.Is(err, withdrawal.ErrInvalidWithdrawal) {
			return xerrors.Wrap(apperror.ErrPermanent, err.Error())
		}
		return err
	}

	return nil
}
