package idempotencygc

import (
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	idempotencybndry "go-boilerplate/internal/usecase/boundary/idempotency"
	mock_idempotency "go-boilerplate/internal/usecase/idempotency/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestNew(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	tf := observability.NewNoopTracerFactory(t)
	log := logging.NewTestLogger(t)
	gc := mock_idempotency.NewMockGCUsecase(ctrl)

	job := New(log, tf, gc)
	require.NotNil(t, job)
}

func Test_jobImpl_Name(t *testing.T) {
	t.Parallel()
	job := &jobImpl{}
	assert.Equal(t, jobName, job.Name())
}

func Test_jobImpl_Execute(t *testing.T) {
	t.Parallel()

	tf := observability.NewNoopTracerFactory(t)
	log := logging.NewTestLogger(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フラグ無しは既定バッチサイズ(0)で usecase へ委譲する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			gc := mock_idempotency.NewMockGCUsecase(ctrl)
			gc.EXPECT().SweepExpired(gomock.Any(), int32(0)).Return(int64(0), nil)

			job := &jobImpl{logging: log, tracer: tf.Controller(), gc: gc}
			require.NoError(t, job.Execute(t.Context(), nil))
		})

		t.Run("--batch-size 指定はそのバッチサイズで usecase へ委譲する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			gc := mock_idempotency.NewMockGCUsecase(ctrl)
			gc.EXPECT().SweepExpired(gomock.Any(), int32(100)).Return(int64(3), nil)

			job := &jobImpl{logging: log, tracer: tf.Controller(), gc: gc}
			require.NoError(t, job.Execute(t.Context(), []string{"--batch-size=100"}))
		})

		t.Run("削除件数を結果ログのキーへ出力する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			gc := mock_idempotency.NewMockGCUsecase(ctrl)
			gc.EXPECT().SweepExpired(gomock.Any(), int32(0)).Return(int64(7), nil)

			observedLog, logs := logging.NewObservedTestLogger(t)
			job := &jobImpl{logging: observedLog, tracer: tf.Controller(), gc: gc}
			require.NoError(t, job.Execute(t.Context(), nil))

			entries := logs.All()
			require.Len(t, entries, 1)
			assert.Equal(t, "info", entries[0].Level.String())
			assert.Equal(t, resultMessage, entries[0].Message)
			assert.Equal(t, int64(7), entries[0].ContextMap()[logging.JobResultKey])
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("不正フラグは掃除せずエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			gc := mock_idempotency.NewMockGCUsecase(ctrl)

			job := &jobImpl{logging: log, tracer: tf.Controller(), gc: gc}
			require.EqualError(t, job.Execute(t.Context(), []string{"--bad"}), "--bad: unknown flag")
		})

		t.Run("フラグの重複は掃除せずエラーを返す", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			gc := mock_idempotency.NewMockGCUsecase(ctrl)

			job := &jobImpl{logging: log, tracer: tf.Controller(), gc: gc}
			err := job.Execute(t.Context(), []string{"--batch-size=1", "--batch-size=2"})
			require.EqualError(t, err, "--batch-size=: duplicate flag")
		})

		t.Run("掃除の失敗はエラーを伝播する", func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			gc := mock_idempotency.NewMockGCUsecase(ctrl)
			gc.EXPECT().
				SweepExpired(gomock.Any(), int32(0)).
				Return(int64(0), idempotencybndry.ErrLockTimeout)

			job := &jobImpl{logging: log, tracer: tf.Controller(), gc: gc}
			require.ErrorIs(t, job.Execute(t.Context(), nil), idempotencybndry.ErrLockTimeout)
		})

		t.Run("掃除が失敗しても中断までに確定した件数はログへ出力する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			gc := mock_idempotency.NewMockGCUsecase(ctrl)
			gc.EXPECT().
				SweepExpired(gomock.Any(), int32(0)).
				Return(int64(5), apperror.ErrCanceled)

			observedLog, logs := logging.NewObservedTestLogger(t)
			job := &jobImpl{logging: observedLog, tracer: tf.Controller(), gc: gc}
			require.ErrorIs(t, job.Execute(t.Context(), nil), apperror.ErrCanceled)

			entries := logs.All()
			require.Len(t, entries, 1)
			assert.Equal(t, "warn", entries[0].Level.String())
			assert.Equal(t, abortedMessage, entries[0].Message)
			assert.Equal(t, int64(5), entries[0].ContextMap()[logging.JobResultKey])
		})
	})
}
