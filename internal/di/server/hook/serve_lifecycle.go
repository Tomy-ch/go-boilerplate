package hook

import (
	"context"
	"net/http"

	"go.uber.org/fx"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/di/lifecycle"
	"go-boilerplate/internal/di/server/extension"
	"go-boilerplate/internal/logging"
	"go-boilerplate/pkg/xerrors"
)

const serveLifecycleLoggerName = "server.Lifecycle"

// StopGrace は、プロセスの停止の猶予のうち、serve の起動が使う部分です。
// 巻き戻しは起動用の context で動き、独自の期限を持ちません。実装する側が、その context を猶予の期限で終わらせます。
type StopGrace interface {
	// Fail は、起動の失敗を、巻き戻しを始める前に受け取り、猶予がまだなら始めます。
	// 続く巻き戻しで失敗した参加者のエラーも、分かった順に 1 件ずつ受け取ります。
	Fail(err error)
	// StopRequested は、猶予が始まっていれば、HTTP を開かずに片付ける理由を返します。始まっていなければ nil です。
	StopRequested() error
	// Expired は、猶予の期限に達していれば、その理由を返します。
	Expired() error
}

// HTTPServerHooksIn は、serve instance のライフサイクル hook が受け取る依存です。
type HTTPServerHooksIn struct {
	fx.In

	Srv    *http.Server
	Reg    lifecycle.Registrar
	Log    logging.Logger
	AppCfg *config.ApplicationConfig
	SecCfg *config.SecurityConfig
	SrvCfg *config.ServerConfig
	OSCfg  *config.OperatingSystemConfig
	// Applied は、サーバー機能の拡張が適用されたことを示すトークンです。
	Applied *extension.AppliedServerExtends
	Grace   StopGrace

	Startup      []StartupProbe `group:"serve.startup"`
	Provisioners []Provisioner  `group:"serve.provisioners"`
	Runners      []Runner       `group:"serve.runners"`
	Drainers     []Drainer      `group:"serve.drainers"`
}

// boundRunner は、Bind 済みの常駐処理です。
type boundRunner struct {
	name  string
	start func(ctx context.Context) error
	stop  func(ctx context.Context) error
}

// serveLifecycle は、参加者と HTTP サーバーの起動・停止を順序どおりに実行します。
type serveLifecycle struct {
	log          logging.Logger
	startup      []StartupProbe
	provisioners []Provisioner
	runners      []boundRunner
	drainers     []Drainer
	httpStart    func(ctx context.Context) error
	httpStop     func(ctx context.Context) error

	grace StopGrace
}

// startProgress は、起動を終えた参加者の数です。
type startProgress struct {
	provisioned int
	runners     int
}

// RegisterHTTPServerHooks は、serve instance の起動・停止の順序を 1 箇所で決めて登録します。
//
//	Start: 依存の到達確認 → 受信 resource の作成 → 常駐処理の開始 → HTTP listen
//	Stop:  drain（新規接続の拒否を含む）→ 常駐処理の停止 → 受信 resource の片付け → HTTP shutdown
//
// fx の OnStop は登録の逆順で走るため、順序を hook の登録順に委ねず、start / stop 各 1 本の中で明示的に
// 呼びます（参加者が増減しても順序が変わらず、drain が HTTP shutdown より前に完了することを固定する）。
// Start は途中で失敗したら、そこまでに起動・作成したものを逆順に止めて片付けてから、
// 起動の失敗と片付けの失敗をまとめて返します。HTTP listen の直前に停止を求められていたときも、listen せずに同じ順で片付けます。
// Stop は参加者が失敗しても記録して次へ進み（途中で止めると resource が残る）、HTTP shutdown まで
// 終えてからすべての失敗をまとめて返します。
func RegisterHTTPServerHooks(in HTTPServerHooksIn) {
	lc := newServeLifecycle(in)
	in.Reg.RegisterStart(lc.start)
	in.Reg.RegisterStop(lc.stop)
}

func newServeLifecycle(in HTTPServerHooksIn) *serveLifecycle {
	runners := make([]boundRunner, 0, len(in.Runners))
	for _, r := range in.Runners {
		start, stop := r.Runner.Bind()
		runners = append(runners, boundRunner{name: r.Name, start: start, stop: stop})
	}

	return &serveLifecycle{
		log:          in.Log.Named(serveLifecycleLoggerName).CallerSkip(serverCallerSkip),
		startup:      in.Startup,
		provisioners: in.Provisioners,
		runners:      runners,
		drainers:     in.Drainers,
		httpStart:    newStartServerFunc(in.Srv, in.Log, in.AppCfg, in.SecCfg, in.SrvCfg, in.OSCfg),
		httpStop:     newStopServerFunc(in.Srv, in.Log, in.OSCfg),

		grace: in.Grace,
	}
}

// start は、[RegisterHTTPServerHooks] が定める Start 順で起動し、失敗したら通知してから逆順に巻き戻します。
// 停止を求められてやめたときは、その理由は通知しません（片付けの失敗は通知します）。
// 片付けがすべて成功すれば [StopGrace] の StopRequested の理由をそのまま返します。
func (l *serveLifecycle) start(ctx context.Context) error {
	progress, err := l.startInOrder(ctx)
	if err == nil {
		if stopped := l.grace.StopRequested(); stopped != nil {
			return l.rollback(ctx, progress, stopped)
		}

		err = l.startHTTP(ctx)
	}

	if err == nil {
		return nil
	}

	l.grace.Fail(err)

	return l.rollback(ctx, progress, err)
}

// startInOrder は、参加者を順に起動します。最初の失敗で止まり、そこまでに起動を終えた数を返します。
func (l *serveLifecycle) startInOrder(ctx context.Context) (startProgress, error) {
	var progress startProgress

	for _, p := range l.startup {
		if err := l.callUnlessDone(ctx, p.Probe); err != nil {
			return progress, xerrors.Wrap(err, "serve startup probe "+p.Name+" failed")
		}
	}

	for _, p := range l.provisioners {
		if err := l.callUnlessDone(ctx, p.Provision); err != nil {
			return progress, xerrors.Wrap(err, "serve provisioner "+p.Name+" failed")
		}

		progress.provisioned++
	}

	for _, r := range l.runners {
		if err := l.callUnlessDone(ctx, r.start); err != nil {
			return progress, xerrors.Wrap(err, "serve runner "+r.name+" failed to start")
		}

		progress.runners++
	}

	return progress, nil
}

func (l *serveLifecycle) startHTTP(ctx context.Context) error {
	if err := l.callUnlessDone(ctx, l.httpStart); err != nil {
		return xerrors.Wrap(err, "serve http failed to start")
	}

	return nil
}

// callUnlessDone は、ctx が終わっているか猶予の期限に達していれば、fn を呼ばずにその理由を返します。
// 期限に達しても ctx が終わるのは少し遅れることがあるので、両方を見ます。その後に起動したものは、巻き戻す時間が残っていません。
func (l *serveLifecycle) callUnlessDone(ctx context.Context, fn func(ctx context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := l.grace.Expired(); err != nil {
		return err
	}

	return fn(ctx)
}

// rollback は、起動を終えた参加者を逆順に片付け、cause と片付けの失敗をまとめて返します。失敗が無ければ cause をそのまま返します。
func (l *serveLifecycle) rollback(ctx context.Context, progress startProgress, cause error) error {
	errs := []error{cause}
	report := func(err error) {
		l.grace.Fail(err)

		errs = append(errs, err)
	}

	l.stopRunners(ctx, progress.runners, report)
	l.teardown(ctx, progress.provisioned, report)

	if len(errs) == 1 {
		return cause
	}

	return xerrors.Join(errs...)
}

// stop は、[RegisterHTTPServerHooks] が定める Stop 順で停止し、失敗をまとめて返します。
func (l *serveLifecycle) stop(ctx context.Context) error {
	var errs []error

	for _, d := range l.drainers {
		if err := d.Drain(ctx); err != nil {
			l.log.Error(
				ctx,
				"serve drainer failed",
				logging.String("participant", d.Name),
				logging.Error(logging.ErrorKey, err),
			)
			errs = append(errs, err)
		}
	}

	report := func(err error) { errs = append(errs, err) }
	l.stopRunners(ctx, len(l.runners), report)
	l.teardown(ctx, len(l.provisioners), report)

	if err := l.httpStop(ctx); err != nil {
		errs = append(errs, err)
	}

	return xerrors.Join(errs...)
}

// stopRunners は、先頭から n 個の常駐処理を逆順に止め、失敗を report へ渡してログに残します。
func (l *serveLifecycle) stopRunners(ctx context.Context, n int, report func(error)) {
	for i := n - 1; i >= 0; i-- {
		if err := l.runners[i].stop(ctx); err != nil {
			report(xerrors.Wrap(err, "serve runner "+l.runners[i].name+" failed to stop"))
			l.log.Error(
				ctx,
				"serve runner failed to stop",
				logging.String("participant", l.runners[i].name),
				logging.Error(logging.ErrorKey, err),
			)
		}
	}
}

// teardown は、先頭から n 個の参加者の resource を逆順に片付け、失敗を report へ渡してログに残します。
func (l *serveLifecycle) teardown(ctx context.Context, n int, report func(error)) {
	for i := n - 1; i >= 0; i-- {
		p := l.provisioners[i]
		if err := p.Teardown(ctx); err != nil {
			report(xerrors.Wrap(err, "serve provisioner "+p.Name+" failed to tear down"))
			l.log.Error(
				ctx,
				"serve provisioner failed to tear down",
				logging.String("participant", p.Name),
				logging.Error(logging.ErrorKey, err),
			)
		}
	}
}
