package inquiry

import (
	"context"
	"encoding/json"

	"go-boilerplate/internal/domain/inquiry"
	"go-boilerplate/internal/usecase/boundary/outbox"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/internal/usecase/inquiry/event"
	ucoutbox "go-boilerplate/internal/usecase/outbox"
	"go-boilerplate/pkg/xerrors"
)

// aggregateType は、outbox 行に載せる集約種別（観測・調査用）です。
const aggregateType = "inquiry"

// conversationStreamID は、1 つの問い合わせに対応する会話 stream の識別子を返します。
func conversationStreamID(inquiryID string) rt.StreamID { return rt.StreamID(inquiryID) }

// emitDelivery は、1 通の追加を会話 stream と feed stream の 2 つの event として出します。
//
// 2 つを 1 つの event にまとめてはなりません（docs/spec/usecase/inquiry.md の 2 つの destination）。
func (u *usecase) emitDelivery(
	ctx context.Context,
	i *inquiry.Inquiry,
	m *inquiry.Message,
	feedSequence int64,
) error {
	messagePayload, err := event.BuildMessageCreated(i, m)
	if err != nil {
		return err
	}

	message, err := deliveryEmitInput(i.ID().String(), rt.DeliveryEvent{
		StreamID:      conversationStreamID(i.ID().String()),
		Sequence:      rt.Sequence(m.Sequence()),
		Type:          event.TypeMessageCreated,
		OccurredAt:    m.CreatedAt(),
		SchemaVersion: event.SchemaVersionMessageCreated,
		Payload:       messagePayload,
	})
	if err != nil {
		return err
	}
	if _, eerr := u.emit.Emit(ctx, message); eerr != nil {
		return eerr
	}

	threadPayload, err := event.BuildThreadUpdated(i, m.Sequence())
	if err != nil {
		return err
	}

	// feed 側の位置は会話 stream と別に採番されます。payload に載る sequence は会話側の位置で、
	// 封筒の Sequence は feed の位置です。同じ値に見えても別の stream の位置なので混ぜません。
	thread, err := deliveryEmitInput(i.ID().String(), rt.DeliveryEvent{
		StreamID:      feedStreamID,
		Sequence:      rt.Sequence(feedSequence),
		Type:          event.TypeThreadUpdated,
		OccurredAt:    m.CreatedAt(),
		SchemaVersion: event.SchemaVersionThreadUpdated,
		Payload:       threadPayload,
	})
	if err != nil {
		return err
	}
	if _, eerr := u.emit.Emit(ctx, thread); eerr != nil {
		return eerr
	}

	return nil
}

// deliveryEmitInput は、feature の event を配送封筒へ直列化し、outbox の登録値にします。
// 封筒と登録値で種別・stream・位置が食い違わないよう、登録値は e から導きます（翻訳をこの package が
// 担う理由は docs/spec/usecase/inquiry.md Notes「realtime adapter の置き場所」）。
//
// EventID は空のままにします。値は outbox が採番する message_id と同じでなければならず、
// それが決まるのは Emit の後だからです。publish 側が message_id で埋めてから検証します。
func deliveryEmitInput(inquiryID string, e rt.DeliveryEvent) (ucoutbox.EmitInput, error) {
	envelope, err := json.Marshal(e)
	if err != nil {
		return ucoutbox.EmitInput{}, xerrors.Wrap(err, "failed to encode realtime delivery envelope")
	}

	return ucoutbox.EmitInput{
		AggregateType:    aggregateType,
		AggregateID:      inquiryID,
		EventType:        e.Type,
		Payload:          envelope,
		Channel:          outbox.ChannelRealtime,
		OrderingKey:      e.StreamID.String(),
		OrderingSequence: int64(e.Sequence),
	}, nil
}
