// Package dbslot は、複数の git worktree が単一共有 Postgres を per-worktree のデータベース
// （wt<N>_local / wt<N>_test）として貸し借りする DB スロットプールのコアロジックを提供します。
// リース（ロックディレクトリ）管理・stale 回収・DB 作成・compose 起動を担い、cmd/db-slot.go から
// 実依存を配線して呼び出します。詳細は docs/maintenance/db-worktree-pool.md。
package dbslot

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	// HolderNone は、リースの記録が無い状態です。
	HolderNone LeaseHolder = iota
	// HolderSelf は、自 worktree が保持している状態です。
	HolderSelf
	// HolderOther は、他 worktree が保持している状態です。
	HolderOther
)

const (
	dirPerm  = 0o700 // レジストリ / ロックディレクトリ（ユーザー専有）
	filePerm = 0o600 // meta / lock ファイル（ユーザー専有）
)

// errPoolDirSymlink は、レジストリのプールディレクトリが symlink だった場合のエラーです。
var errPoolDirSymlink = xerrors.New("pool dir is a symlink; set GOBP_DB_POOL_DIR to a safe path")

// slotLockPattern は、スロットのロックディレクトリの名前です。退避先（.aside）には一致しません。
var slotLockPattern = regexp.MustCompile(`^slot-([0-9]+)\.lock$`)

var asideSeq atomic.Int64

// LeaseHolder は、スロットのリースを誰が保持しているかを表します。
type LeaseHolder int

// Meta は、スロットのリース保持者情報です。
type Meta struct {
	Owner     string // リース保持 worktree の絶対パス
	Heartbeat time.Time
	Branch    string
	Slot      int
}

// Registry は、ホスト上のロックディレクトリでスロットのリースを管理します。
type Registry struct {
	dir      string
	owner    string // 自 worktree の絶対パス
	branch   string
	ttl      time.Duration // heartbeat 失効までの猶予
	maxSlots int
	now      func() time.Time // テストで差し替え可能
}

// NewRegistry は Registry を生成します。now が nil の場合は time.Now を使います。
func NewRegistry(dir, owner, branch string, ttl time.Duration, maxSlots int, now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{dir: dir, owner: owner, branch: branch, ttl: ttl, maxSlots: maxSlots, now: now}
}

// Lock は、持ち主の確認から書き込みまでを全プロセス・goroutine 横断で直列化する排他ロックを取得します（戻り値で解放）。
// ほかの保持者が放すまで待ちます。EnsureDir 後に呼ぶこと。
func (r *Registry) Lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(r.dir, ".scan.lock"), os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to open scan lock")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, xerrors.Wrap(err, "failed to acquire scan lock")
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// EnsureDir は、レジストリを用意します。symlink は先読み攻撃対策として拒否します。
func (r *Registry) EnsureDir() error {
	if fi, err := os.Lstat(r.dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return xerrors.Wrap(errPoolDirSymlink, fmt.Sprintf("%q", r.dir))
	}
	if err := os.MkdirAll(r.dir, dirPerm); err != nil {
		return xerrors.Wrap(err, "failed to create pool dir")
	}
	_ = os.Chmod(r.dir, dirPerm) //nolint:gosec // ディレクトリに入るには実行の権限が要る
	return nil
}

// Location は、台帳の置き場所を、リンクを解いた絶対パスで返します。EnsureDir 後に呼ぶこと。
func (r *Registry) Location() (string, error) {
	dir, err := filepath.Abs(r.dir)
	if err != nil {
		return "", xerrors.Wrap(err, "failed to locate the pool dir")
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", xerrors.Wrap(err, "failed to locate the pool dir")
	}

	return dir, nil
}

// MaxSlots は、スロット数を返します。
func (r *Registry) MaxSlots() int { return r.maxSlots }

// TryAcquireFresh は、ロックの無いスロットの取得を試みます（成功で true）。
// 取得済みなら false と nil を返し、それ以外の理由で作れなければエラーを返します。
func (r *Registry) TryAcquireFresh(slot int) (bool, error) {
	err := os.Mkdir(r.lockDir(slot), dirPerm)
	if xerrors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, xerrors.Wrap(err, "failed to create slot lock")
	}

	return true, nil
}

// TryReclaim は、既存のロックを退避し、ロックを作り直せたときに true を返します。
// 対象が既に無ければ false と nil を返し、それ以外の理由で退避か作り直しに失敗すればエラーを返します。
// 呼び出し側は、Lock を保持したまま stale を確かめてから呼びます。
func (r *Registry) TryReclaim(slot int) (bool, error) {
	d := r.lockDir(slot)
	tmp := r.asideDir(slot)
	err := os.Rename(d, tmp)
	if xerrors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, xerrors.Wrap(err, fmt.Sprintf("failed to reclaim stale slot %d", slot))
	}
	_ = os.RemoveAll(tmp)
	if err := os.Mkdir(d, dirPerm); err != nil {
		return false, xerrors.Wrap(err, fmt.Sprintf("dropped stale slot %d but failed to lease it", slot))
	}

	return true, nil
}

// Exists は、スロットのロックが存在するかを返します。
func (r *Registry) Exists(slot int) bool {
	fi, err := os.Stat(r.lockDir(slot))
	return err == nil && fi.IsDir()
}

// WriteMeta は、スロットの meta を書き出します。
func (r *Registry) WriteMeta(slot int) error {
	m := fmt.Sprintf("owner=%s\nheartbeat=%d\nbranch=%s\nslot=%d\n",
		r.owner, r.now().Unix(), r.branch, slot)
	if err := replaceFile(r.metaPath(slot), []byte(m)); err != nil {
		return xerrors.Wrap(err, "failed to write slot meta")
	}
	return nil
}

// ReadMeta は、スロットの meta を読み取ります（存在しないか、読み取れなければ ok=false）。
func (r *Registry) ReadMeta(slot int) (Meta, bool) {
	m, err := r.readMeta(slot)

	return m, err == nil
}

// OwnedBySelf は、スロットが自 worktree の保持かを返します。
// 記録を読み取れなければ、保持していないとはみなさずエラーを返します。
func (r *Registry) OwnedBySelf(slot int) (bool, error) {
	holder, err := r.LeaseHolder(slot)

	return holder == HolderSelf, err
}

// LeaseHolder は、スロットのリースを誰が保持しているかを返します。
// 記録を読み取れなければ判定できないため、エラーを返します。
func (r *Registry) LeaseHolder(slot int) (LeaseHolder, error) {
	m, err := r.readMeta(slot)
	switch {
	case xerrors.Is(err, fs.ErrNotExist):
		return HolderNone, nil
	case err != nil:
		return HolderNone, xerrors.Wrap(err, fmt.Sprintf("cannot tell who holds slot %d", slot))
	case m.Owner == "":
		return HolderNone, xerrors.Wrap(errNoOwner, fmt.Sprintf("cannot tell who holds slot %d", slot))
	case m.Owner == r.owner:
		return HolderSelf, nil
	default:
		return HolderOther, nil
	}
}

// IsStale は、他 worktree のリースに heartbeat が無いか、TTL を超過しているかを返します（自分の保持は常に非 stale）。
// 記録が無ければ stale、存在するのに読み取れなければ期限内かもしれないため非 stale とします。
func (r *Registry) IsStale(slot int) bool {
	m, err := r.readMeta(slot)
	if err != nil {
		return xerrors.Is(err, fs.ErrNotExist)
	}
	if m.Owner == r.owner {
		return false
	}
	if m.Heartbeat.IsZero() {
		return true
	}
	return r.now().Sub(m.Heartbeat) > r.ttl
}

// LiveOthers は、他 worktree が保持する期限内のリースを返します。
// 台帳に在るスロットをすべて見ます（スロット数の上限が違う checkout のリースも拾うため）。
// 台帳が無ければ空です。読み取れない記録があれば、読めた分と一緒にエラーを返します。
func (r *Registry) LiveOthers() ([]Meta, error) {
	slots, err := r.leasedSlots()
	errs := []error{err}

	var leases []Meta
	for _, slot := range slots {
		m, err := r.readLease(slot)
		if err != nil {
			errs = append(errs, err)

			continue
		}
		if m.Owner != r.owner && r.now().Sub(m.Heartbeat) <= r.ttl {
			leases = append(leases, m)
		}
	}

	return leases, xerrors.Join(errs...)
}

// Leases は、台帳に在るリースを、期限切れのものも含めてすべて返します。
// 記録を読み取れないリースは、持ち主を空にして返します。台帳が無ければ空です。
func (r *Registry) Leases() ([]Meta, error) {
	slots, err := r.leasedSlots()
	if err != nil {
		return nil, err
	}

	leases := make([]Meta, 0, len(slots))
	for _, slot := range slots {
		m, err := r.readLease(slot)
		if err != nil {
			m = Meta{Slot: slot}
		}
		leases = append(leases, m)
	}

	return leases, nil
}

// Release は、スロットのロックを解放します。保持者の確認は呼び出し側が Lock の中で済ませます。
// エラーのときリースは元のまま残ります。戻り値の文字列は、解放後に消し残した退避先です（無ければ空）。
func (r *Registry) Release(slot int) (string, error) {
	aside := r.asideDir(slot)
	if err := os.Rename(r.lockDir(slot), aside); err != nil {
		return "", xerrors.Wrap(err, "failed to remove slot lock")
	}
	_ = os.RemoveAll(aside)
	if _, err := os.Lstat(aside); xerrors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	return aside, nil
}

// AgeSeconds は、スロットの heartbeat からの経過秒数を返します（meta 無しは -1）。
func (r *Registry) AgeSeconds(slot int) int64 {
	m, ok := r.ReadMeta(slot)
	if !ok || m.Heartbeat.IsZero() {
		return -1
	}
	return int64(r.now().Sub(m.Heartbeat).Seconds())
}

// at は、台帳の置き場所だけを dir に替えた Registry を返します。
func (r *Registry) at(dir string) *Registry {
	moved := *r
	moved.dir = dir

	return &moved
}

// leasedSlots は、台帳に在るスロットの番号を返します。台帳が無ければ空です。
// 番号を読み取れない名前があれば、読めた分と一緒にエラーを返します。
func (r *Registry) leasedSlots() ([]int, error) {
	entries, err := os.ReadDir(r.dir)
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read pool dir")
	}

	var (
		slots []int
		errs  []error
	)
	for _, entry := range entries {
		match := slotLockPattern.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		slot, err := strconv.Atoi(match[1])
		if err != nil {
			errs = append(errs, xerrors.Wrap(err, "unexpected slot lock "+entry.Name()))

			continue
		}
		slots = append(slots, slot)
	}

	return slots, xerrors.Join(errs...)
}

// readLease は、スロットの meta を読み取り、保持者と heartbeat のどちらかが分からなければエラーを返します。
// 取得の途中のスロットには meta がまだ無く、これもエラーです。
func (r *Registry) readLease(slot int) (Meta, error) {
	// 名前付きパイプなどを開くと、書き手を待って戻らない。
	info, err := os.Lstat(r.metaPath(slot))
	if err != nil {
		return Meta{}, xerrors.Wrap(err, fmt.Sprintf("failed to find the lease record of slot %d", slot))
	}
	if !info.Mode().IsRegular() {
		return Meta{}, xerrors.Wrap(errLeaseUnreadable, fmt.Sprintf("slot %d", slot))
	}

	m, err := r.readMeta(slot)
	if err != nil {
		return Meta{}, xerrors.Wrap(err, fmt.Sprintf("slot %d", slot))
	}
	if m.Owner == "" || m.Heartbeat.IsZero() {
		return Meta{}, xerrors.Wrap(errLeaseUnreadable, fmt.Sprintf("slot %d", slot))
	}

	return m, nil
}

// readMeta は、スロットの meta を読み取ります。存在しなければ fs.ErrNotExist を、
// 存在するのに読み取れなければそれ以外のエラーを返します。
func (r *Registry) readMeta(slot int) (Meta, error) {
	f, err := os.Open(r.metaPath(slot))
	if err != nil {
		return Meta{}, xerrors.Wrap(err, "failed to open slot meta")
	}
	defer func() { _ = f.Close() }()

	m := Meta{Slot: slot}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "owner":
			m.Owner = v
		case "branch":
			m.Branch = v
		case "heartbeat":
			if sec, err := strconv.ParseInt(v, 10, 64); err == nil {
				m.Heartbeat = time.Unix(sec, 0)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return Meta{}, xerrors.Wrap(err, "failed to read slot meta")
	}
	return m, nil
}

func (r *Registry) lockDir(slot int) string {
	return filepath.Join(r.dir, fmt.Sprintf("slot-%d.lock", slot))
}

func (r *Registry) metaPath(slot int) string {
	return filepath.Join(r.lockDir(slot), "meta")
}

func (r *Registry) asideDir(slot int) string {
	return fmt.Sprintf("%s.aside.%d.%d", r.lockDir(slot), os.Getpid(), asideSeq.Add(1))
}

// replaceFile は、path を content で置き換えます。読み手に書きかけを見せません。
func replaceFile(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return xerrors.Wrap(err, "failed to create temporary file")
	}

	_, err = tmp.Write(content)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())

		return xerrors.Wrap(err, "failed to replace file")
	}

	return nil
}
