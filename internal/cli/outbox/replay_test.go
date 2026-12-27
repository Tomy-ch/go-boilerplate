package outbox_test

import (
	"context"
	"testing"

	outboxcli "go-boilerplate/internal/cli/outbox"
	"go-boilerplate/pkg/ptr"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunReplayWith(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("messageID が未指定なら nil を渡して全 dead を対象にする", func(t *testing.T) {
			t.Parallel()

			var got *uuid.UUID
			gotCalled := false
			replay := func(_ context.Context, id *uuid.UUID) (int64, error) {
				got, gotCalled = id, true
				return 3, nil
			}

			count, err := outboxcli.RunReplayWith(context.Background(), nil, replay)
			require.NoError(t, err)
			assert.Equal(t, int64(3), count)
			assert.True(t, gotCalled)
			assert.Nil(t, got)
		})

		t.Run("messageID 指定時は parse して渡す", func(t *testing.T) {
			t.Parallel()

			want := uuidtestkit.NewTestFromSalt(t, "dead")
			var got *uuid.UUID
			replay := func(_ context.Context, id *uuid.UUID) (int64, error) {
				got = id
				return 1, nil
			}

			count, err := outboxcli.RunReplayWith(context.Background(), ptr.To(want.String()), replay)
			require.NoError(t, err)
			assert.Equal(t, int64(1), count)
			require.NotNil(t, got)
			assert.Equal(t, want, *got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の messageID は、全 dead の指定とみなさず、replay を呼ばずにエラーを返す", func(t *testing.T) {
			t.Parallel()

			called := false
			replay := func(context.Context, *uuid.UUID) (int64, error) {
				called = true
				return 0, nil
			}

			_, err := outboxcli.RunReplayWith(context.Background(), ptr.To(""), replay)
			require.ErrorIs(t, err, outboxcli.ErrEmptyMessageID)
			assert.False(t, called)
		})

		t.Run("不正な messageID は replay を呼ばずエラーを返す", func(t *testing.T) {
			t.Parallel()

			called := false
			replay := func(context.Context, *uuid.UUID) (int64, error) {
				called = true
				return 0, nil
			}

			_, err := outboxcli.RunReplayWith(context.Background(), ptr.To("not-a-uuid"), replay)
			require.ErrorContains(t, err, "invalid UUID")
			assert.False(t, called)
		})

		t.Run("messageID を指定した replay が失敗するとそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("replay failed")
			replay := func(context.Context, *uuid.UUID) (int64, error) {
				return 0, wantErr
			}

			id := uuidtestkit.NewTestFromSalt(t, "dead")
			_, err := outboxcli.RunReplayWith(context.Background(), ptr.To(id.String()), replay)
			require.ErrorIs(t, err, wantErr)
		})

		t.Run("replayが失敗するとそのエラーを返す", func(t *testing.T) {
			t.Parallel()

			wantErr := xerrors.New("replay failed")
			replay := func(context.Context, *uuid.UUID) (int64, error) {
				return 0, wantErr
			}

			_, err := outboxcli.RunReplayWith(context.Background(), nil, replay)
			require.ErrorIs(t, err, wantErr)
		})
	})
}
