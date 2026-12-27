package hook

import (
	"context"
	"net"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/cli/stopgrace"
	cliworker "go-boilerplate/internal/cli/worker"
	"go-boilerplate/internal/config"
	workerengine "go-boilerplate/internal/controller/worker"
	mock_lifecycle "go-boilerplate/internal/di/lifecycle/mock"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	otelmetrics "go-boilerplate/internal/observability/metrics"
	workerboundary "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/internal/usecase/boundary/worker/testkit"
	"go-boilerplate/pkg/xerrors"
)

// drainFatalWorker は、1 件のメッセージを処理し、停止で受信が終わった後に Fatal を返す worker です。
type drainFatalWorker struct {
	*testkit.Fake

	receives  atomic.Int32
	handling  chan struct{} // Handle に入った
	receiving chan struct{} // 処理中のまま、次の Receive に入った
	drained   chan struct{} // 停止で Receive が終わった
	abort     chan struct{} // テストが失敗したときに Handle を戻す
}

func (*drainFatalWorker) Name() string { return "w" }

func (w *drainFatalWorker) Consumer() workerboundary.Consumer { return w }

func (w *drainFatalWorker) Handler() workerboundary.Handler { return w }

func (*drainFatalWorker) FailureHandler() workerboundary.FailureHandler { return nil }

func (w *drainFatalWorker) Receive(ctx context.Context, limit int) ([]workerboundary.Message, error) {
	if w.receives.Add(1) == 2 {
		select {
		case <-w.handling:
			close(w.receiving)
		case <-ctx.Done():
		}
	}
	msgs, err := w.Fake.Receive(ctx, limit)
	if err != nil {
		close(w.drained)
	}
	return msgs, err
}

func (w *drainFatalWorker) Handle(context.Context, workerboundary.Message) error {
	close(w.handling)
	select {
	case <-w.drained:
		return apperror.ErrFatal
	case <-w.abort:
		return nil
	}
}

// fakeGrace は、停止を求められたかを直接決め、受け取った失敗を残す [StopGrace] です。
type fakeGrace struct {
	requested error
	asked     int
	failures  []error
}

func (g *fakeGrace) Fail(err error) { g.failures = append(g.failures, err) }

func (g *fakeGrace) StopRequested() error {
	g.asked++

	return g.requested
}

// newTestEngine は、worker 未登録の Engine を生成する。engine.Run は未知 worker で
// 即時に ErrUnknownWorker を返すため、hook の Body 分岐検証に用いる。
func newTestEngine(t *testing.T, log logging.Logger) *workerengine.Engine {
	t.Helper()

	return newTestEngineWith(t, log, workerengine.Settings{})
}

func newTestEngineWith(
	t *testing.T, log logging.Logger, settings workerengine.Settings, workers ...workerboundary.Worker,
) *workerengine.Engine {
	t.Helper()
	eng, err := workerengine.New(
		workers, settings, observability.NewNoopTracerFactory(t), otelmetrics.NewNoopWorkerMetrics(t), log,
	)
	require.NoError(t, err)
	return eng
}

// releasedAddr は、いま空いている loopback のアドレスを返す。
func releasedAddr(t *testing.T) string {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, ln.Close())

	return ln.Addr().String()
}

// requireReleased は、addr の待ち受けが閉じられたことを確かめる。
func requireReleased(t *testing.T, addr string) {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", addr)
	require.NoError(t, err)
	require.NoError(t, ln.Close())
}

// captureWorkerHooks は、RegisterWorkerHooks が登録する start / stop 関数を mock 経由で捕捉する。
func captureWorkerHooks(
	t *testing.T,
	engine *workerengine.Engine,
	state workerboundary.State,
	wc *config.WorkerConfig,
	log logging.Logger,
	grace StopGrace,
) (func(context.Context) error, func(context.Context) error) {
	t.Helper()

	ctrl := gomock.NewController(t)
	reg := mock_lifecycle.NewMockRegistrar(ctrl)
	var start, stop func(context.Context) error
	reg.EXPECT().RegisterStart(gomock.AssignableToTypeOf(start)).
		Do(func(fn func(context.Context) error) { start = fn }).Times(1)
	reg.EXPECT().RegisterStop(gomock.AssignableToTypeOf(stop)).
		Do(func(fn func(context.Context) error) { stop = fn }).Times(1)

	RegisterWorkerHooks(reg, engine, state, wc, log, grace)
	require.NotNil(t, start)
	require.NotNil(t, stop)
	return start, stop
}

func TestRegisterWorkerHooks(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("起動対象がある場合_engineを実行しdoneへ結果を送って閉じる", func(t *testing.T) {
			t.Parallel()

			log := logging.NewTestLogger(t)
			engine := newTestEngine(t, log)
			state := workerengine.NewState()
			done := make(chan error, 1)
			state.Set("missing-worker", done)

			// 並列サブテスト間で health listener の既定ポート(:8081)が衝突するため空きポートを使う。
			wc := config.NewWorkerConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Worker.HealthListenAddr = "127.0.0.1:0"
			}))
			grace := &fakeGrace{}
			start, stop := captureWorkerHooks(t, engine, state, wc, log, grace)

			require.NoError(t, start(context.Background()))
			assert.Equal(t, 1, grace.asked)
			assert.Empty(t, grace.failures)

			err := <-done
			require.ErrorIs(t, err, workerengine.ErrUnknownWorker)
			_, ok := <-done
			assert.False(t, ok, "done は close される")

			require.NoError(t, stop(context.Background()))
		})

		t.Run("起動対象がない場合_engineを起動せずNoWorkerToRunをログ出力する", func(t *testing.T) {
			t.Parallel()

			log, observed := logging.NewObservedTestLogger(t)
			engine := newTestEngine(t, log)
			state := workerengine.NewState() // Set しない = done は nil

			// 並列サブテスト間で health listener の既定ポート(:8081)が衝突するため空きポートを使う。
			wc := config.NewWorkerConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Worker.HealthListenAddr = "127.0.0.1:0"
			}))
			start, stop := captureWorkerHooks(t, engine, state, wc, log, &fakeGrace{})

			require.NoError(t, start(context.Background()))
			require.NoError(t, stop(context.Background()))

			assert.Positive(t, observed.FilterMessage("No worker to run").Len())
		})

		t.Run("停止すると、待ち受けを閉じる", func(t *testing.T) {
			t.Parallel()

			log, addr := logging.NewTestLogger(t), releasedAddr(t)
			wc := config.NewWorkerConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Worker.HealthListenAddr = addr
			}))
			start, stop := captureWorkerHooks(t, newTestEngine(t, log), workerengine.NewState(), wc, log, &fakeGrace{})

			require.NoError(t, start(t.Context()))
			require.NoError(t, stop(t.Context()))

			requireReleased(t, addr)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ヘルス用のアドレスが使用中なら、受信を始めずに起動の失敗を返す", func(t *testing.T) {
			t.Parallel()

			occupied, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = occupied.Close() })

			log := logging.NewTestLogger(t)
			w := &drainFatalWorker{Fake: testkit.NewFake(), drained: make(chan struct{})}
			engine := newTestEngineWith(t, log, workerengine.Settings{MaxInFlight: 1}, w)
			state := workerengine.NewState()
			done := make(chan error, 1)
			state.Set(w.Name(), done)
			wc := config.NewWorkerConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Worker.HealthListenAddr = occupied.Addr().String()
			}))
			grace := &fakeGrace{}
			start, stop := captureWorkerHooks(t, engine, state, wc, log, grace)

			startErr := start(t.Context())
			require.ErrorIs(t, startErr, syscall.EADDRINUSE)
			assert.Equal(t, []error{startErr}, grace.failures)
			require.NoError(t, stop(t.Context()))

			assert.Zero(t, w.receives.Load())
			select {
			case <-done:
				assert.Fail(t, "engine が実行された")
			default:
			}
		})

		t.Run("待ち受けた後に停止を求められていれば、受信を始めずに待ち受けを閉じ、その理由を返す", func(t *testing.T) {
			t.Parallel()

			addr := releasedAddr(t)

			log := logging.NewTestLogger(t)
			w := &drainFatalWorker{Fake: testkit.NewFake(), drained: make(chan struct{})}
			engine := newTestEngineWith(t, log, workerengine.Settings{MaxInFlight: 1}, w)
			state := workerengine.NewState()
			state.Set(w.Name(), make(chan error, 1))
			wc := config.NewWorkerConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Worker.HealthListenAddr = addr
			}))
			grace := &fakeGrace{requested: xerrors.New("stop requested")}
			start, _ := captureWorkerHooks(t, engine, state, wc, log, grace)

			require.ErrorIs(t, start(t.Context()), grace.requested)
			requireReleased(t, addr)

			assert.Zero(t, w.receives.Load())
			assert.Equal(t, 1, grace.asked)
			assert.Empty(t, grace.failures)
		})

		t.Run("drain中のFatalが、CLIの戻り値まで届く", func(t *testing.T) {
			t.Parallel()

			log := logging.NewTestLogger(t)
			w := &drainFatalWorker{
				Fake:      testkit.NewFake(),
				handling:  make(chan struct{}),
				receiving: make(chan struct{}),
				drained:   make(chan struct{}),
				abort:     make(chan struct{}),
			}
			w.Enqueue(workerboundary.Message{ID: "a"})
			engine := newTestEngineWith(t, log, workerengine.Settings{MaxInFlight: 2}, w)
			state := workerengine.NewState()
			// 並列サブテスト間で health listener の既定ポート(:8081)が衝突するため空きポートを使う。
			wc := config.NewWorkerConfig(config.MockConfigForTest(t, func(in *config.Loader) {
				in.Worker.HealthListenAddr = "127.0.0.1:0"
			}))
			startHook, stopHook := captureWorkerHooks(t, engine, state, wc, log, &fakeGrace{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			provide := func() (cliworker.StartFunc, cliworker.StopFunc) {
				start := func(ctx context.Context, name string) <-chan error {
					done := make(chan error, 1)
					state.Set(name, done)
					require.NoError(t, startHook(ctx))
					select {
					case <-w.receiving:
					case <-time.After(10 * time.Second):
						assert.Fail(t, "処理中のまま次の Receive に入らなかった")
						close(w.abort)
					}
					cancel()
					return done
				}
				return start, stopHook
			}

			require.ErrorIs(t, cliworker.RunWorkerWith(ctx, w.Name(), stopgrace.New(time.Minute), provide), apperror.ErrFatal)
		})
	})
}
