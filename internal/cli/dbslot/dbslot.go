package dbslot

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/pkg/xerrors"
)

// stopTimeout は、台帳のロックを保持したまま app コンテナの停止を待つ上限です。
const stopTimeout = 2 * time.Minute

var (
	// errNoFreeSlot は、空きスロットが無くリースできなかった場合のエラーです。
	errNoFreeSlot = xerrors.New("no free slot; release one or raise GOBP_DB_POOL_MAX")
	// errDeployEnvRefused は、deploy 系 env で DB スロット操作を拒否した場合のエラーです。
	errDeployEnvRefused = xerrors.New("db-slot refuses to run outside a local/ci/test environment")
	// errSlotChanged は、ロックを待つ間に .gobp-db-slot の指すスロットか、その保持者が変わった場合のエラーです。
	errSlotChanged = xerrors.New("the recorded slot changed while waiting for the lock; nothing was stopped or released")
	// errStopTimeout は、app コンテナの停止が上限までに終わらなかった場合のエラーです。
	errStopTimeout = xerrors.New("stopping the containers did not finish in time; run the same command again")
	// errOwnLeaseInUse は、.gobp-db-slot に記録の無い自分のリースが使用中の場合のエラーです。
	errOwnLeaseInUse = xerrors.New("this checkout already leases a slot that is in use but not recorded in .gobp-db-slot")
	// errNoOwner は、リースの記録に持ち主が書かれていない場合のエラーです。
	errNoOwner = xerrors.New("the lease record names no owner")

	errLeaseUnreadable = xerrors.New("the lease record does not tell its owner and heartbeat")
	// errSlotFileBroken は、.gobp-db-slot からスロット番号を読み取れない場合のエラーです。
	errSlotFileBroken = xerrors.New(".gobp-db-slot carries no readable slot number")
	// errUnleasedServeRunning は、リースの記録が無いスロットで app コンテナが動いている場合のエラーです。
	errUnleasedServeRunning = xerrors.New("containers are running for a slot with no lease on record; not stopping them")
)

// Config は、Pool の振る舞いを決めるパラメータです。
type Config struct {
	Root          string // 自 worktree の絶対パス（.gobp-db-slot の出力先・owner）
	SharedProject string // 共有インフラの固定 compose プロジェクト（例: gobp-shared）
	APIBasePort   int    // API_HOST_PORT のベース（スロット N = base+N）
	MockAuthBase  int    // MOCK_AUTH_HOST_PORT のベース
	DlvBase       int    // DLV_HOST_PORT のベース
	PprofBase     int    // PPROF_HOST_PORT のベース
	APPEnv        string // 実行環境ラベル（deploy 系ガードに使用）

	// DefaultRegistries は、GOBP_DB_POOL_DIR を設定しない checkout が使い得る台帳の置き場所です。
	DefaultRegistries []string

	Realtime RealtimeBase // Realtime Delivery の資源名の基底（LoadRealtimeBase が埋め込み env から読む）
}

// PoolLocks は、Pool がスロットを取るか手放す前に確かめるロックです。
type PoolLocks struct {
	SchemaGen *SchemaGenLocks
	SlotUse   *SlotUseLocks
}

// Pool は、リース・DB 管理・compose 起動を統合するオーケストレータです。
type Pool struct {
	reg   *Registry
	gen   *SchemaGenLocks
	use   *SlotUseLocks
	admin DBAdmin
	comp  Compose
	cfg   Config
	out   io.Writer // 標準出力（.gobp-db-slot の内容・status 表）
	logw  io.Writer // 進捗ログ（stderr）

	stopTimeout time.Duration
}

type leaseStep struct {
	verb string // ログに出す取り方
	want func(slot int) bool
	take func(slot int) (bool, error)
}

// slotLease は、リースしたスロットです。
type slotLease struct {
	hold slotHold // 台帳の書き換えが終わるまで持ち続ける
	verb string   // ログに出す取り方
	slot int
}

// slotHold は、スロットを取るか手放す間、そのスロットを使う生成とターゲットを始めさせないロックです。
type slotHold struct {
	gen *heldLock
	use *heldLock
}

// NewPool は Pool を生成します。
func NewPool(reg *Registry, locks PoolLocks, admin DBAdmin, comp Compose, cfg Config, out, logw io.Writer) *Pool {
	return &Pool{
		reg: reg, gen: locks.SchemaGen, use: locks.SlotUse, admin: admin, comp: comp, cfg: cfg, out: out, logw: logw, stopTimeout: stopTimeout,
	}
}

// Close は、両方のロックを放します。
func (h slotHold) Close() error { return xerrors.Join(h.use.Close(), h.gen.Close()) }

// Acquire は、スロットを取得または再利用し、共有 DB 上に自 worktree の DB を用意して .gobp-db-slot を書き出します。
// PostgreSQL に別の台帳が記録されていれば、リースせずにエラーを返します。
func (p *Pool) Acquire(ctx context.Context) error {
	if err := p.ensureLocalEnv(); err != nil {
		return err
	}
	if err := p.pinRegistry(); err != nil {
		return err
	}
	if err := p.comp.UpSharedDB(ctx, p.cfg.SharedProject); err != nil {
		return err
	}

	// 所有の確認から meta の書き込みまでを flock で直列化し、二重リースと、回収後の持ち主の上書きを防ぐ。
	p.logf("leasing a slot (waits while another checkout uses the pool)")
	unlock, err := p.reg.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	if err := p.requireRegistry(ctx); err != nil {
		return err
	}

	lease, err := p.leaseSlot(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = lease.hold.Close() }()

	return p.finishAcquire(ctx, lease.slot, lease.verb)
}

// Release は、自 worktree が保持するスロットの serve コンテナを停止し、リースと .gobp-db-slot を消します（DB は warm 保持）。
// 他の worktree が保持しているか、リースの記録も稼働中のコンテナも無ければ、.gobp-db-slot だけを消します。
// 保持者を確かめられないとき、スロットを生成かターゲットが使っているとき、記録の無いスロットでコンテナが稼働中のとき、停止に失敗したときは、
// リースと .gobp-db-slot を残してエラーを返します。
// removeImages なら、停止と同時に、そのスロットの app がビルドしたイメージも消します。
func (p *Pool) Release(ctx context.Context, removeImages bool) error {
	requested, ok, err := p.recordedSlot()
	if err != nil {
		return err
	}
	if !ok {
		p.logf("no slot held by this worktree")
		return nil
	}
	if err := p.reg.EnsureDir(); err != nil {
		return err
	}
	p.logf("releasing slot %d (waits while another checkout uses the pool)", requested)
	unlock, err := p.reg.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	// ロックを待つ間に別の番号へ取り直されていれば、解放の対象はもう無い。
	return p.releaseRecorded(ctx, requested, removeImages)
}

// Stop は、解決済みの値 v が指すこの checkout の app コンテナを停止します。スロットは解放しません。
// この checkout が app のプロジェクトを所有しなければ、何も停止せず成功します。
func (p *Pool) Stop(ctx context.Context, v Values) error {
	if v.AppProject == "" {
		p.logf("this worktree holds no slot, so it owns no app containers; nothing to stop")
		return nil
	}
	if !v.SlotHeld {
		return p.stopApp(ctx, v.AppProject, false)
	}

	if err := p.reg.EnsureDir(); err != nil {
		return err
	}
	p.logf("stopping %s (waits while another checkout uses the pool)", v.AppProject)
	unlock, err := p.reg.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	slot, ok, err := p.recordedSlot()
	if err != nil {
		return err
	}
	if !ok || serveProject(slot) != v.AppProject {
		return xerrors.Wrap(errSlotChanged, v.AppProject)
	}
	owned, err := p.reg.OwnedBySelf(slot)
	if err != nil {
		return err
	}
	if !owned {
		return xerrors.Wrap(errSlotChanged, v.AppProject)
	}

	return p.stopLeased(ctx, slot, false)
}

// Heartbeat は、自 worktree の保持スロットの heartbeat を更新します。
func (p *Pool) Heartbeat() error {
	slot, ok, err := p.recordedSlot()
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if owned, err := p.reg.OwnedBySelf(slot); err != nil || !owned {
		return err
	}

	p.logf("refreshing the heartbeat of slot %d (waits while another checkout uses the pool)", slot)
	unlock, err := p.reg.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	return p.beat(slot)
}

// Status は、スロットの占有状況を表示します。
func (p *Pool) Status() error {
	if err := p.ensureLocalEnv(); err != nil {
		return err
	}
	if err := p.reg.EnsureDir(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(p.out, "%-5s %-14s %-14s %-6s %-9s %-9s %s\n",
		"SLOT", "DB_LOCAL", "DB_TEST", "API", "STATE", "AGE", "OWNER")
	for slot := 1; slot <= p.reg.MaxSlots(); slot++ {
		state, age, owner := "free", "-", "-"
		if p.reg.Exists(slot) {
			m, _ := p.reg.ReadMeta(slot)
			owner = m.Owner
			age = strconv.FormatInt(p.reg.AgeSeconds(slot), 10)
			if p.reg.IsStale(slot) {
				state = "stale"
			} else {
				state = "in-use"
			}
		}
		_, _ = fmt.Fprintf(p.out, "%-5d %-14s %-14s %-6d %-9s %-9s %s\n",
			slot, dbLocal(slot), dbTest(slot), p.cfg.APIBasePort+slot, state, age, owner)
	}
	return nil
}

// releaseRecorded は、.gobp-db-slot が requested を指したままかを確かめ、保持者に応じて解放か後片付けをします。
// Lock を保持して呼びます。
func (p *Pool) releaseRecorded(ctx context.Context, requested int, removeImages bool) error {
	slot, ok, err := p.recordedSlot()
	if err != nil {
		return err
	}
	if !ok || slot != requested {
		return xerrors.Wrap(errSlotChanged, fmt.Sprintf("slot %d", requested))
	}

	holder, err := p.reg.LeaseHolder(slot)
	if err != nil {
		return err
	}
	switch holder {
	case HolderSelf:
		return p.releaseOwned(ctx, slot, removeImages)
	case HolderOther:
		hold, err := p.holdSlot(slot)
		if err != nil {
			return err
		}
		defer func() { _ = hold.Close() }()

		// app コンテナは現保持者のものなので、compose には触れない。
		if err := p.removeSlotFile(); err != nil {
			return err
		}
		p.logf("slot %d is held by another worktree; dropped the stale slot file only", slot)

		return nil
	default:
		return p.releaseUnrecorded(ctx, slot)
	}
}

// beat は、slot が自 worktree の保持のままなら heartbeat を更新します。Lock を保持して呼びます。
func (p *Pool) beat(slot int) error {
	// ロックを待つ間に回収されていれば、書くと新しい保持者を上書きする。
	if owned, err := p.reg.OwnedBySelf(slot); err != nil || !owned {
		return err
	}

	return p.reg.WriteMeta(slot)
}

func (p *Pool) logf(format string, a ...any) {
	_, _ = fmt.Fprintf(p.logw, "[db-slot] "+format+"\n", a...)
}

func (p *Pool) slotFilePath() string { return filepath.Join(p.cfg.Root, slotFileName) }

// ensureLocalEnv は、deploy 系 env（dev/stg/prd）での実行を拒否します
// （理由は README.md「Env guard」。APP_ENV 未設定はローカル開発とみなし許可）。
func (p *Pool) ensureLocalEnv() error {
	if p.cfg.APPEnv != "" && !config.IsLocalClassEnv(p.cfg.APPEnv) {
		return xerrors.Wrap(errDeployEnvRefused, fmt.Sprintf("APP_ENV=%q", p.cfg.APPEnv))
	}
	return nil
}

// leaseSlot は、使うスロットを選んでリースします。Lock を保持して呼び、返す hold は、呼び出し側が閉じます。
// 記録済みの自分のスロット、記録を失った自分のリース、空き、期限切れの順に選びます。
// 自分のスロットを生成かターゲットが使っていれば、別の番号は取らずにエラーを返します。
func (p *Pool) leaseSlot(ctx context.Context) (slotLease, error) {
	if slot, ok, err := p.recordedSlot(); err == nil && ok && p.leasedToSelf(slot) {
		return p.reuseSlot(slot)
	}

	if slot, ok, err := p.unrecordedLease(ctx); err != nil {
		return slotLease{}, err
	} else if ok {
		return p.reuseSlot(slot)
	}

	for _, step := range []leaseStep{
		{
			verb: "acquired",
			want: func(slot int) bool { return !p.reg.Exists(slot) },
			take: p.reg.TryAcquireFresh,
		},
		{
			verb: "reclaimed stale",
			want: p.reg.IsStale,
			take: p.reg.TryReclaim,
		},
	} {
		for slot := 1; slot <= p.reg.MaxSlots(); slot++ {
			hold, taken, err := p.takeIdle(ctx, slot, step)
			if err != nil {
				return slotLease{}, err
			}
			if taken {
				return slotLease{slot: slot, verb: step.verb, hold: hold}, nil
			}
		}
	}

	return slotLease{}, p.noFreeSlot()
}

// reuseSlot は、自 worktree が保持する slot を、取り直しの対象として返します。
func (p *Pool) reuseSlot(slot int) (slotLease, error) {
	hold, err := p.holdSlot(slot)
	if err != nil {
		return slotLease{}, err
	}

	return slotLease{slot: slot, verb: "reuse", hold: hold}, nil
}

// holdSlot は、slot を使う生成とターゲットを始めさせないロックを、待たずに取ります。
// 使っていれば errSchemaGenRunning か errSlotInUse を返します。
// Lock を保持したまま待つと、ほかの checkout もスロットを扱えなくなるため、待ちません。
func (p *Pool) holdSlot(slot int) (slotHold, error) {
	gen, ok, err := p.gen.TryLock(schemaGenDB(slot))
	if err != nil {
		return slotHold{}, err
	}
	if !ok {
		return slotHold{}, xerrors.Wrap(errSchemaGenRunning, fmt.Sprintf("slot %d", slot))
	}

	use, ok, err := p.use.TryExclusive(slot)
	if err == nil && !ok {
		err = xerrors.Wrap(errSlotInUse, fmt.Sprintf("slot %d", slot))
	}
	if err != nil {
		_ = gen.Close()

		return slotHold{}, err
	}

	return slotHold{gen: gen, use: use}, nil
}

// unrecordedLease は、台帳にある自分のリースの番号を返します（無ければ ok=false）。
// 使用中なら、作り直しも別の番号の取得もせずエラーを返します。別の番号を取ると、このリースを解放する手段が失われます。
func (p *Pool) unrecordedLease(ctx context.Context) (int, bool, error) {
	for slot := 1; slot <= p.reg.MaxSlots(); slot++ {
		if !p.leasedToSelf(slot) {
			continue
		}
		busy, err := p.slotInUse(ctx, slot)
		if err != nil {
			return 0, false, err
		}
		if busy {
			return 0, false, xerrors.Wrap(errOwnLeaseInUse, fmt.Sprintf(
				"slot %d; close its database connections, or stop its containers with `%s`, and retry (retrying rebuilds its databases)",
				slot, downCommand(slot),
			))
		}

		return slot, true, nil
	}

	return 0, false, nil
}

// noFreeSlot は、取れる番号が無かったことを表すエラーを返します。
// 保持者を読み取れなかった番号があれば、使用中と区別できるよう、番号と原因を添えます。
func (p *Pool) noFreeSlot() error {
	var msg strings.Builder
	_, _ = fmt.Fprintf(&msg, "none of the %d slots can be leased", p.reg.MaxSlots())
	for slot := 1; slot <= p.reg.MaxSlots(); slot++ {
		if _, err := p.reg.LeaseHolder(slot); err != nil {
			_, _ = fmt.Fprintf(&msg, "; %v", err)
		}
	}

	return xerrors.Wrap(errNoFreeSlot, msg.String())
}

// takeIdle は、step の対象で、かつ誰も使っていないスロットをリースします（取れたら true）。
// 取れたときに返す slotHold は、呼び出し側が閉じます。
func (p *Pool) takeIdle(ctx context.Context, slot int, step leaseStep) (slotHold, bool, error) {
	if !step.want(slot) {
		return slotHold{}, false, nil
	}

	hold, err := p.holdSlot(slot)
	if xerrors.Is(err, errSchemaGenRunning) || xerrors.Is(err, errSlotInUse) {
		p.logf("slot %d is not leasable: a schema generation or a database target is using it, skip", slot)

		return slotHold{}, false, nil
	}
	if err != nil {
		return slotHold{}, false, err
	}

	taken, err := p.takeUnused(ctx, slot, step)
	if err != nil || !taken {
		_ = hold.Close()

		return slotHold{}, false, err
	}

	return hold, true, nil
}

// takeUnused は、slot が実際に使われていなければリースします（取れたら true）。
func (p *Pool) takeUnused(ctx context.Context, slot int, step leaseStep) (bool, error) {
	// リースが無くても使われ得る理由は docs/maintenance/db-worktree-pool.md。
	busy, err := p.slotInUse(ctx, slot)
	if err != nil || busy {
		return false, err
	}

	return step.take(slot)
}

func (p *Pool) leasedToSelf(slot int) bool {
	owned, err := p.reg.OwnedBySelf(slot)

	return err == nil && owned
}

// stopLeased は、自 worktree が保持する slot の app コンテナを停止します。Lock を保持して呼びます。
func (p *Pool) stopLeased(ctx context.Context, slot int, removeImages bool) error {
	// 待つのを打ち切っても docker 側の停止は続き得る。その間に期限切れとして回収されないよう、先に期限を延ばす。
	if err := p.reg.WriteMeta(slot); err != nil {
		return err
	}

	err := p.stopApp(ctx, serveProject(slot), removeImages)
	if err == nil {
		return nil
	}

	// 停止を待った分だけ期限が減っているので、Lock を放す前に延ばし直す。
	return xerrors.Join(err, p.reg.WriteMeta(slot))
}

func (p *Pool) stopApp(ctx context.Context, project string, removeImages bool) error {
	ctx, cancel := context.WithTimeoutCause(ctx, p.stopTimeout, errStopTimeout)
	defer cancel()

	if err := p.comp.DownServe(ctx, project, removeImages); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return xerrors.Wrap(cause, err.Error())
		}

		return err
	}

	return nil
}

func (p *Pool) releaseOwned(ctx context.Context, slot int, removeImages bool) error {
	hold, err := p.holdSlot(slot)
	if err != nil {
		return err
	}
	defer func() { _ = hold.Close() }()

	if err := p.stopLeased(ctx, slot, removeImages); err != nil {
		return xerrors.Wrap(err, fmt.Sprintf("failed to stop serve containers; slot %d is still leased", slot))
	}
	leftover, err := p.reg.Release(slot)
	if err != nil {
		return err
	}
	if leftover != "" {
		p.logf("slot %d lease is released, but %s could not be deleted", slot, leftover)
	}
	if err := p.removeSlotFile(); err != nil {
		return err
	}
	p.logf("released slot %d (databases left warm for reuse)", slot)

	return nil
}

// releaseUnrecorded は、リースの記録が無いスロットの .gobp-db-slot を片付けます。
// 動いている app コンテナは誰のものか確かめられないため、停止せずエラーを返します。
// リースの記録が無くても、使用中かは確かめる。台帳の置き場所を替えると、使用中のスロットも記録が無いように見えるため。
func (p *Pool) releaseUnrecorded(ctx context.Context, slot int) error {
	hold, err := p.holdSlot(slot)
	if err != nil {
		return err
	}
	defer func() { _ = hold.Close() }()

	running, err := p.comp.RunningContainers(ctx, serveProject(slot))
	if err != nil {
		return err
	}
	if running > 0 {
		return xerrors.Wrap(errUnleasedServeRunning, fmt.Sprintf(
			"slot %d; if they are yours, stop them with `%s` and retry", slot, downCommand(slot),
		))
	}
	if err := p.removeSlotFile(); err != nil {
		return err
	}
	p.logf("slot %d has no lease on record; dropped the slot file only", slot)

	return nil
}

func (p *Pool) removeSlotFile() error {
	if err := os.Remove(p.slotFilePath()); err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return xerrors.Wrap(err, "failed to delete "+slotFileName)
	}

	return nil
}

// slotInUse は、リースの状態にかかわらず、スロットが実際に使われているかを返します
// （稼働と接続の両方を見る理由は README.md「In-use detection」）。
func (p *Pool) slotInUse(ctx context.Context, slot int) (bool, error) {
	running, err := p.comp.RunningContainers(ctx, serveProject(slot))
	if err != nil {
		return false, err
	}
	if running > 0 {
		p.logf("slot %d is not leasable: %s has running containers, skip", slot, serveProject(slot))
		return true, nil
	}

	conns, err := p.admin.ActiveConnections(ctx, dbLocal(slot), dbTest(slot))
	if err != nil {
		return false, err
	}
	if conns > 0 {
		p.logf("slot %d is not leasable: it has active DB connections, skip", slot)
		return true, nil
	}

	return false, nil
}

// finishAcquire は、取得済みスロットに meta / DB / .gobp-db-slot を確定させます。
func (p *Pool) finishAcquire(ctx context.Context, slot int, verb string) error {
	if err := p.reg.WriteMeta(slot); err != nil {
		return err
	}
	if err := p.ensureSlotDBs(ctx, slot); err != nil {
		return err
	}
	if err := p.writeSlotFile(slot); err != nil {
		return err
	}
	p.logf("%s slot %d (db %s / %s)", verb, slot, dbLocal(slot), dbTest(slot))
	return p.printSlotFile()
}

// ensureSlotDBs は、wt<N>_local / wt<N>_test を作成し拡張を設定します。
func (p *Pool) ensureSlotDBs(ctx context.Context, slot int) error {
	for _, name := range []string{dbLocal(slot), dbTest(slot)} {
		if err := p.admin.EnsureDatabase(ctx, name); err != nil {
			return err
		}
		if err := p.admin.SetupDatabase(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// writeSlotFile は、.gobp-db-slot（make が -include で読む KEY=VALUE）を書き出します。
func (p *Pool) writeSlotFile(slot int) error {
	content := fmt.Sprintf(
		"SLOT=%d\nDB_NAME_LOCAL=%s\nDB_NAME_TEST=%s\n"+
			"API_HOST_PORT=%d\nMOCK_AUTH_HOST_PORT=%d\nDLV_HOST_PORT=%d\nPPROF_HOST_PORT=%d\n"+
			"COMPOSE_PROJECT_NAME=%s\nSERVE_PROJECT=%s\n",
		slot, dbLocal(slot), dbTest(slot),
		p.cfg.APIBasePort+slot, p.cfg.MockAuthBase+slot, p.cfg.DlvBase+slot, p.cfg.PprofBase+slot,
		p.cfg.SharedProject, serveProject(slot),
	)
	if err := replaceFile(p.slotFilePath(), []byte(content)); err != nil {
		return xerrors.Wrap(err, "failed to write .gobp-db-slot")
	}
	return nil
}

func (p *Pool) printSlotFile() error {
	b, err := os.ReadFile(p.slotFilePath())
	if err != nil {
		return xerrors.Wrap(err, "failed to read .gobp-db-slot")
	}
	_, _ = p.out.Write(b)
	return nil
}

// recordedSlot は、.gobp-db-slot に記録されたスロット番号を返します（ファイルが無ければ ok=false）。
// 所有権は確かめません（README.md「Slot file」）。
func (p *Pool) recordedSlot() (int, bool, error) {
	values, err := readSlotFile(p.slotFilePath())
	if err != nil {
		return 0, false, err
	}
	if len(values) == 0 {
		if _, err := os.Lstat(p.slotFilePath()); xerrors.Is(err, fs.ErrNotExist) {
			return 0, false, nil
		}
	}

	slot, ok := slotNumber(values)
	if !ok {
		return 0, false, xerrors.Wrap(errSlotFileBroken, p.slotFilePath())
	}

	return slot, true, nil
}

func dbLocal(slot int) string      { return fmt.Sprintf("wt%d_local", slot) }
func dbTest(slot int) string       { return fmt.Sprintf("wt%d_test", slot) }
func schemaGenDB(slot int) string  { return fmt.Sprintf("%s_wt%d", defaultSchemaGenDB, slot) }
func serveProject(slot int) string { return fmt.Sprintf("gobp-wt-%d", slot) }

// downCommand は、スロットの app コンテナを手で止めるコマンドを返します。
func downCommand(slot int) string {
	return fmt.Sprintf("COMPOSE_PROJECT_NAME=%s docker compose --profile %s -f docker-compose.yaml down", serveProject(slot), appProfile)
}
