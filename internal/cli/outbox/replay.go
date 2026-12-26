package outbox

import (
	"context"

	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// ErrEmptyMessageID は、message_id に空文字が指定されたことを表します。
var ErrEmptyMessageID = xerrors.New("message-id must not be empty; omit the flag to replay all dead rows")

// ReplayFunc は、messageID（任意）を対象に dead→pending 復帰を実行し戻した件数を返す関数の型です。
type ReplayFunc func(ctx context.Context, messageID *uuid.UUID) (int64, error)

// RunReplayWith は、rawMessageID を解釈して replay を実行し、戻した件数を返します。
// rawMessageID が nil なら全 dead 行、指定時は当該 message_id のみを対象とします。
// 空文字と不正な形式は、replay を実行せずにエラーを返します。
func RunReplayWith(ctx context.Context, rawMessageID *string, replay ReplayFunc) (int64, error) {
	if rawMessageID == nil {
		return replay(ctx, nil)
	}
	if *rawMessageID == "" {
		return 0, ErrEmptyMessageID
	}

	id, err := uuid.Parse(*rawMessageID)
	if err != nil {
		return 0, err
	}
	return replay(ctx, &id)
}
