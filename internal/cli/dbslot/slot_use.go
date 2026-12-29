package dbslot

import (
	"context"
	"fmt"
	"os"
	"syscall"

	"go-boilerplate/pkg/xerrors"
)

const (
	// defaultSlot は、スロットを保持しない checkout の、既定のデータベースを表す番号です。
	defaultSlot = 0

	slotUseLock = "slot-use lock"
)

var (
	// errSlotInUse は、取るか手放そうとしたスロットのデータベースを、make のターゲットが使っている場合のエラーです。
	errSlotInUse = xerrors.New("a make target is using the databases; wait for it to finish, then run the same command again")
	// errSlotChanging は、使おうとしたスロットが、取得か解放の途中だった場合のエラーです。
	errSlotChanging = xerrors.New("the slot is being leased or released; run the same command again")
	// errSlotUseFD は、渡されたファイル記述子が、いま使うスロットのロックのファイルを指さない場合のエラーです。
	errSlotUseFD = xerrors.New("the descriptor does not refer to the in-use lock of this checkout's slot; run the public make target instead")
)

// SlotUseLocks は、スロットのデータベースを使っていることを表すロックを、dir の下のファイルで管理します。
// 使う側は共有で、取る側と手放す側は排他で取ります。どちらも待ちません。
type SlotUseLocks struct {
	dir string
}

// SlotUse は、この checkout がスロットのデータベースを使う間と、使うスロットを替える間のロックを扱います。
type SlotUse struct {
	resolver *Resolver
	locks    *SlotUseLocks
}

// NewSlotUseLocks は SlotUseLocks を生成します。
// dir は、同じ PostgreSQL を使う checkout のすべてで同じ場所にします。
func NewSlotUseLocks(dir string) *SlotUseLocks { return &SlotUseLocks{dir: dir} }

// NewSlotUse は SlotUse を生成します。
func NewSlotUse(resolver *Resolver, locks *SlotUseLocks) *SlotUse {
	return &SlotUse{resolver: resolver, locks: locks}
}

// TryExclusive は、slot を取るか手放すためのロックを取ります。ほかが持っていれば ok=false を返します。
// 戻り値を閉じるとロックを放します。
func (l *SlotUseLocks) TryExclusive(slot int) (*heldLock, bool, error) {
	f, err := l.open(slot)
	if err != nil {
		return nil, false, err
	}

	return lockOrClose(f, slotUseLock)
}

// Hold は、fd に使用中のロックを付けてから、check の所有を確かめます。
// fd は、開いたばかりで、まだロックを付けていないものにします。
// ロックは、fd を開いた側が閉じるまで残ります。エラーを返すときは、fd のロックを外します。
// check.AllowNoGit で git 実行ファイルが無ければ、起動した側が持っているものとして、ロックを付けません。
func (u *SlotUse) Hold(ctx context.Context, fd int, check OwnerCheck) error {
	if check.AllowNoGit && u.resolver.probe.LookGit() != nil {
		return u.resolver.RequireOwner(ctx, check)
	}

	// 先に複製する。後にすると、閉じている番号をこのプロセスの開いたファイルが使い、渡されたものと取り違える。
	dup, err := dupCloseOnExec(fd)
	if err != nil {
		return xerrors.Wrap(errSlotUseFD, err.Error())
	}
	held := os.NewFile(uintptr(dup), slotUseLock)
	defer func() { _ = held.Close() }()

	err = syscall.Flock(dup, syscall.LOCK_SH|syscall.LOCK_NB)
	if xerrors.Is(err, syscall.EWOULDBLOCK) {
		return errSlotChanging
	}
	if err != nil {
		return xerrors.Wrap(errSlotUseFD, err.Error())
	}

	if err := u.requireHeld(ctx, held, check); err != nil {
		return xerrors.Join(err, syscall.Flock(dup, syscall.LOCK_UN))
	}

	return nil
}

// SwitchSlot は、スロットを取る switchSlot を実行します。
// リンク worktree でなければ、その間、既定のデータベースを使うターゲットを始めさせません。
// すでに動いているものがあれば、switchSlot を呼ばずにエラーを返します。
func (u *SlotUse) SwitchSlot(ctx context.Context, switchSlot func(context.Context) error) error {
	gitCtx, err := u.resolver.inspectGit(ctx)
	if err != nil {
		return err
	}
	if gitCtx == GitLinkedWorktree {
		return switchSlot(ctx)
	}

	lock, ok, err := u.locks.TryExclusive(defaultSlot)
	if err != nil {
		return err
	}
	if !ok {
		return xerrors.Wrap(errSlotInUse, slotUseName(defaultSlot))
	}
	defer func() { _ = lock.Close() }()

	return switchSlot(ctx)
}

// requireHeld は、ロックの付いた held が、いま使うスロットのロックのファイルを指すことと、check の所有を確かめます。
func (u *SlotUse) requireHeld(ctx context.Context, held *os.File, check OwnerCheck) error {
	// 番号は所有より先に読む。held がその番号のロックなら、所有を確かめる間に番号は替わらない。
	slot, leased, err := u.resolver.ownedSlot()
	if err != nil {
		return err
	}
	if !leased {
		slot = defaultSlot
	}
	matched, err := u.locks.matches(slot, held)
	if err != nil {
		return err
	}

	if err := u.resolver.RequireOwner(ctx, check); err != nil {
		return err
	}
	if !matched {
		return xerrors.Wrap(errSlotUseFD, slotUseName(slot))
	}
	if leased {
		return nil
	}

	return u.requireDefaultHeld(ctx)
}

// requireDefaultHeld は、既定のロックで取得を止められない checkout を断ります。
// リンク worktree の取得は既定のロックを取らないため、所有を確かめる直前にスロットを取ると、所有だけは通ります。
func (u *SlotUse) requireDefaultHeld(ctx context.Context) error {
	gitCtx, err := u.resolver.inspectGit(ctx)
	if err != nil {
		return err
	}
	if gitCtx == GitLinkedWorktree {
		return errSlotChanging
	}

	return nil
}

// matches は、f が slot のロックのファイルを指すかを返します。
func (l *SlotUseLocks) matches(slot int, f *os.File) (bool, error) {
	want, err := l.open(slot)
	if err != nil {
		return false, err
	}
	defer func() { _ = want.Close() }()

	wantInfo, err := want.Stat()
	if err != nil {
		return false, xerrors.Wrap(err, "failed to inspect the slot-use lock")
	}
	gotInfo, err := f.Stat()
	if err != nil {
		return false, xerrors.Wrap(err, "failed to inspect the inherited lock")
	}

	return os.SameFile(wantInfo, gotInfo), nil
}

func (l *SlotUseLocks) open(slot int) (*os.File, error) {
	return openLockFile(l.dir, slotUseName(slot), slotUseLock)
}

// slotUseName は、slot のロックのファイルの、拡張子を除いた名前を返します。
// .makefiles/database/pool.mk の hold_slot が、同じ名前のファイルを開きます。
func slotUseName(slot int) string {
	if slot == defaultSlot {
		return "default"
	}

	return fmt.Sprintf("wt%d", slot)
}
