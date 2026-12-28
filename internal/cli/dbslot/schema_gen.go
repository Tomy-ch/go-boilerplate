package dbslot

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"go-boilerplate/pkg/xerrors"
)

const (
	// SchemaGenDBEnv は、生成用データベースの名前を、ロックを持って動くコマンドへ渡す環境変数です。
	SchemaGenDBEnv = "SCHEMA_GEN_DB"
	// SchemaGenLockEnv は、ロックを持つファイル記述子の番号を、同じコマンドへ渡す環境変数です。
	SchemaGenLockEnv = "GOBP_SCHEMA_GEN_LOCK_FD"

	minInheritedFD = 64

	schemaGenLock = "schema-generation lock"
)

var (
	errNotSchemaGenDB = xerrors.New("not a schema-generation database")
	// errNoSchemaGenDB は、この checkout が生成用データベースを所有していない場合のエラーです。
	errNoSchemaGenDB = xerrors.New("this checkout owns no schema-generation database")
	// errSchemaGenDBChanged は、ロックを待つ間に、所有する生成用データベースが替わった場合のエラーです。
	errSchemaGenDBChanged = xerrors.New("the schema-generation database changed while waiting for the lock; run the same command again")
	// errSchemaGenRunning は、スロットを替えると巻き込む生成が動いている場合のエラーです。
	errSchemaGenRunning = xerrors.New("a schema generation is running; wait for it to finish, then run the same command again")
	// errSchemaGenNested は、ロックを持って動くコマンドの中から、もう一度ロックを取ろうとした場合のエラーです。
	// 待つと、外側の終わりを待つ内側と、内側の終わりを待つ外側が、どちらも進まなくなります。データベースが違っても、
	// さらに外側が持つことがあるので断ります。
	errSchemaGenNested = xerrors.New("this command already runs inside a schema generation; do not start another one from it")
	// errSchemaGenLockMissing は、生成用データベースのロックを持たずに呼ばれた場合のエラーです。
	errSchemaGenLockMissing = xerrors.New("the schema-generation lock is not held; run the public make target instead")

	schemaGenDBPattern = regexp.MustCompile(`^` + defaultSchemaGenDB + `(_wt[0-9]+)?$`)
)

// SchemaGenLocks は、生成用データベースごとの排他ロックを、dir の下のファイルで管理します。
// ロックはファイル記述子に付くので、引き継いだプロセスがすべて終われば、異常終了でも外れます。
type SchemaGenLocks struct {
	dir string
}

// heldLock は、排他ロックを付けたファイルです。
type heldLock struct {
	*os.File
}

// SchemaGen は、生成用データベースのロックを持ったままコマンドを動かします。
type SchemaGen struct {
	resolver *Resolver
	locks    *SchemaGenLocks
	exec     func(path string, argv, env []string) error
	logw     io.Writer
}

// NewSchemaGenLocks は SchemaGenLocks を生成します。
// dir は、同じ PostgreSQL を使う checkout のすべてで同じ場所にします。
func NewSchemaGenLocks(dir string) *SchemaGenLocks { return &SchemaGenLocks{dir: dir} }

// NewSchemaGen は SchemaGen を生成します。execve が nil なら syscall.Exec を使います。
func NewSchemaGen(
	resolver *Resolver, locks *SchemaGenLocks, execve func(path string, argv, env []string) error, logw io.Writer,
) *SchemaGen {
	if execve == nil {
		execve = syscall.Exec
	}

	return &SchemaGen{resolver: resolver, locks: locks, exec: execve, logw: logw}
}

// Close は、ロックを外してからファイルを閉じます。
// 閉じるだけでは、同じ時に起動した子が、記述子の複製を exec で閉じるまで、ロックが残ります。
func (l *heldLock) Close() error {
	_ = syscall.Flock(int(l.Fd()), syscall.LOCK_UN)

	return l.File.Close()
}

// Lock は、name のロックを取れるまで待ちます。待つ必要があれば、先に onWait を 1 度だけ呼びます。
// 戻り値を閉じるとロックを放します。
func (l *SchemaGenLocks) Lock(name string, onWait func()) (*heldLock, error) {
	lock, ok, err := l.TryLock(name)
	if err != nil || ok {
		return lock, err
	}

	onWait()
	f, err := l.open(name)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()

		return nil, xerrors.Wrap(err, "failed to acquire the schema-generation lock")
	}

	return &heldLock{File: f}, nil
}

// TryLock は、name のロックを待たずに取ります。ほかが持っていれば ok=false を返します。
// 戻り値を閉じるとロックを放します。
func (l *SchemaGenLocks) TryLock(name string) (*heldLock, bool, error) {
	f, err := l.open(name)
	if err != nil {
		return nil, false, err
	}

	return lockOrClose(f, schemaGenLock)
}

// Verify は、fd が name のロックを持つことを確かめます。fd は閉じません。
func (l *SchemaGenLocks) Verify(name string, fd int) error {
	// 先に複製する。後にすると、閉じている番号を want が使い、want を渡されたものと取り違える。
	dup, err := dupCloseOnExec(fd)
	if err != nil {
		return xerrors.Wrap(errSchemaGenLockMissing, err.Error())
	}
	got := os.NewFile(uintptr(dup), name)
	defer func() { _ = got.Close() }()

	want, err := l.open(name)
	if err != nil {
		return err
	}
	defer func() { _ = want.Close() }()

	wantInfo, err := want.Stat()
	if err != nil {
		return xerrors.Wrap(err, "failed to inspect the schema-generation lock")
	}
	gotInfo, err := got.Stat()
	if err != nil {
		return xerrors.Wrap(err, "failed to inspect the inherited lock")
	}
	if !os.SameFile(wantInfo, gotInfo) {
		return xerrors.Wrap(errSchemaGenLockMissing, name)
	}

	// 別に開いた側が取れず、渡された側が取れるのは、渡された側がすでに持っているときだけである。
	if err := tryFlock(want); !xerrors.Is(err, syscall.EWOULDBLOCK) {
		return xerrors.Wrap(errSchemaGenLockMissing, name)
	}
	if err := tryFlock(got); err != nil {
		return xerrors.Wrap(errSchemaGenLockMissing, err.Error())
	}

	return nil
}

// Run は、この checkout の生成用データベースのロックを取り、このプロセスを command に置き換えます。
// 成功すれば戻りません。ロックは、command とその子がすべて終わるまで外れません。
func (g *SchemaGen) Run(ctx context.Context, command []string) error {
	path, err := exec.LookPath(command[0])
	if err != nil {
		return xerrors.Wrap(err, "failed to find the command")
	}
	name, err := g.ownedDB(ctx)
	if err != nil {
		return err
	}

	if fd := os.Getenv(SchemaGenLockEnv); fd != "" {
		return xerrors.Wrap(errSchemaGenNested, SchemaGenLockEnv+"="+fd)
	}

	lock, err := g.locks.Lock(name, func() {
		_, _ = fmt.Fprintf(g.logw, "[db-slot] waiting for another schema generation to finish (%s)\n", name)
	})
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	// ロックを持つ間は、所有するデータベースが替わらないので、所有の確認はここで 1 度やり直せば足りる。
	current, err := g.ownedDB(ctx)
	if err != nil {
		return err
	}
	if current != name {
		return xerrors.Wrap(errSchemaGenDBChanged, name+" -> "+current)
	}

	fd, err := inheritableFD(int(lock.Fd()))
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Close(fd) }()

	env := replaceEnv(os.Environ(), SchemaGenDBEnv, name)
	env = replaceEnv(env, SchemaGenLockEnv, strconv.Itoa(fd))

	return xerrors.Wrap(g.exec(path, command, env), "failed to start the command")
}

// SwitchSlot は、スロットを取る switchSlot を実行します。
// 主 checkout では、その間、既定の生成用データベースのロックを持ちます。動いている生成があれば、switchSlot を
// 呼ばずにエラーを返します。スロットを取ると使うデータベースが替わり、同じ checkout で 2 つ目を始められるためです。
// スロットを持っていても同じにします。確かめた直後に解放されると、既定のデータベースの生成が始まるためです。
func (g *SchemaGen) SwitchSlot(ctx context.Context, switchSlot func(context.Context) error) error {
	gitCtx, err := g.resolver.inspectGit(ctx)
	if err != nil {
		return err
	}
	if gitCtx == GitLinkedWorktree || gitCtx == GitUnavailable {
		return switchSlot(ctx)
	}

	lock, ok, err := g.locks.TryLock(defaultSchemaGenDB)
	if err != nil {
		return err
	}
	if !ok {
		return xerrors.Wrap(errSchemaGenRunning, defaultSchemaGenDB)
	}
	defer func() { _ = lock.Close() }()

	return switchSlot(ctx)
}

// RequireLock は、Run の渡した database と fd が、本物のロックを指すことを確かめます。
func (g *SchemaGen) RequireLock(database, fd string) error {
	n, err := strconv.Atoi(fd)
	if err != nil {
		return xerrors.Wrap(errSchemaGenLockMissing, SchemaGenLockEnv+"="+strconv.Quote(fd))
	}

	return g.locks.Verify(database, n)
}

func (l *SchemaGenLocks) open(name string) (*os.File, error) {
	if !schemaGenDBPattern.MatchString(name) {
		return nil, xerrors.Wrap(errNotSchemaGenDB, strconv.Quote(name))
	}

	return openLockFile(l.dir, name, schemaGenLock)
}

// ownedDB は、この checkout の所有する生成用データベースの名前を返します。
func (g *SchemaGen) ownedDB(ctx context.Context) (string, error) {
	if err := g.resolver.RequireOwner(ctx, OwnerCheck{}); err != nil {
		return "", err
	}
	values, err := g.resolver.Resolve(ctx)
	if err != nil {
		return "", err
	}
	if values.SchemaGenDB == "" {
		return "", errNoSchemaGenDB
	}

	return values.SchemaGenDB, nil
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

// inheritableFD は、fd と同じロックを指し、exec の後も開いたままの記述子を返します。
// 小さい番号は避けます。親の make -j が 3 と 4 をジョブの受け渡しに使い、子の make は環境変数の番号だけを見て読むためです。
func inheritableFD(fd int) (int, error) {
	var low []int
	defer func() {
		for _, n := range low {
			_ = syscall.Close(n)
		}
	}()

	for {
		n, err := syscall.Dup(fd)
		if err != nil {
			return 0, xerrors.Wrap(err, "failed to duplicate the schema-generation lock")
		}
		if n >= minInheritedFD {
			return n, nil
		}
		low = append(low, n)
	}
}

// replaceEnv は、environ の key を value だけにした環境を返します。
func replaceEnv(environ []string, key, value string) []string {
	kept := slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		return strings.HasPrefix(entry, key+"=")
	})

	return append(kept, key+"="+value)
}
