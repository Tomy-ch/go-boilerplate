package dbslot

import (
	"os"
	"syscall"

	"go-boilerplate/pkg/xerrors"
)

type heldLock struct {
	*os.File
}

// Close は、ロックを外してからファイルを閉じます。
// 閉じるだけでは、同じ時に起動した子が、記述子の複製を exec で閉じるまで、ロックが残ります。
func (l *heldLock) Close() error {
	return xerrors.Join(syscall.Flock(int(l.Fd()), syscall.LOCK_UN), l.File.Close())
}

// dupCloseOnExec は、fd の複製を返します。複製は、このプロセスの起動するコマンドへ引き継がれません。
func dupCloseOnExec(fd int) (int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	dup, err := syscall.Dup(fd)
	if err != nil {
		return 0, err
	}
	syscall.CloseOnExec(dup)

	return dup, nil
}

// openLockFile は、dir の下の name のロックのファイルを、無ければ作って開きます。what は、エラーに出すロックの呼び名です。
func openLockFile(dir, name, what string) (*os.File, error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, xerrors.Wrap(err, "failed to create the "+what+" dir")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to open the "+what+" dir")
	}
	defer func() { _ = root.Close() }()

	f, err := root.OpenFile(name+".lock", os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to open the "+what)
	}

	return f, nil
}

// lockOrClose は、f の排他ロックを待たずに取ります。取れなければ f を閉じ、ほかが持っていれば ok=false を返します。
func lockOrClose(f *os.File, what string) (*heldLock, bool, error) {
	err := tryFlock(f)
	if err == nil {
		return &heldLock{File: f}, true, nil
	}
	_ = f.Close()
	if xerrors.Is(err, syscall.EWOULDBLOCK) {
		return nil, false, nil
	}

	return nil, false, xerrors.Wrap(err, "failed to acquire the "+what)
}

// tryFlock は、f のロックを待たずに取ります。ほかが持っていれば EWOULDBLOCK を返します。
func tryFlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
