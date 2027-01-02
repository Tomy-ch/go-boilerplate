package send

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/window"
	"go-boilerplate/scripts/lib/atomicwrite"
)

const (
	privateDirectory = 0o700
	privateFile      = 0o600
	attemptSuffix    = ".json"
	attemptFields    = 2
)

// ErrBusy は、別の送出が動いていることを表します。
var ErrBusy = xerrors.New("別の送出が動いています。完了を待ってください")

var (
	errDirectory = xerrors.New("送出状態のディレクトリが不正です")
	errFile      = xerrors.New("送出状態が通常ファイルではありません")
	errAttempt   = xerrors.New("送出試行記録が不正です")
	errWindowID  = xerrors.New("窓 ID が不正です")
)

var windowIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

// attempt は、Issue の作成を始めたことの記録です。作成の結果が分かるまで残します。
type attempt struct {
	WindowID string `json:"windowId"`
	// Repository は、作成先のリポジトリの URL です。
	Repository string `json:"repository"`
}

// state は、送出の状態の置き場です。
type state struct {
	records window.Records
}

// IsWindowID は、窓の ID として使える文字列かどうかを返します。
func IsWindowID(id string) bool {
	return windowIDPattern.MatchString(id)
}

// Lock は、送出のロックを待たずに取ります。別の送出が持っていれば ErrBusy です。ロックは、返したファイルを渡した子プロセスも
// 含めて、全員が閉じるまで続きます。ファイルは消さずに残します。消すと、別々のファイルを 2 つのプロセスが同時に
// ロックできるためです。
func Lock(records window.Records) (*os.File, error) {
	if _, err := reachable(records.Base, filepath.Dir(records.Lock)); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(records.Lock), privateDirectory); err != nil {
		return nil, err
	}

	file, err := os.OpenFile(records.Lock, os.O_APPEND|os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW, privateFile)
	if err != nil {
		return nil, xerrors.Wrap(err, "送出のロックを開けません")
	}

	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return file, nil
	}

	if xerrors.Is(err, syscall.EWOULDBLOCK) {
		err = ErrBusy
	}

	return nil, xerrors.Join(err, file.Close())
}

// index は、索引を読みます。まだ無ければ空の索引です。
func (s state) index() (index, error) {
	content, err := s.read(s.records.Index)
	if xerrors.Is(err, fs.ErrNotExist) {
		return index{}, nil
	}

	if err != nil {
		return index{}, err
	}

	return parseIndex(content)
}

func (s state) saveIndex(store index) error {
	return write(s.records.Index, store)
}

// attempts は、残っている試行を窓の ID の順に返します。
func (s state) attempts() ([]attempt, error) {
	found, err := reachable(s.records.Base, s.records.Attempts)
	if err != nil || !found {
		return nil, err
	}

	files, err := os.ReadDir(s.records.Attempts)
	if err != nil {
		return nil, err
	}

	var attempts []attempt

	for _, file := range files {
		id, found := strings.CutSuffix(file.Name(), attemptSuffix)
		if !found {
			continue
		}

		content, err := s.read(filepath.Join(s.records.Attempts, file.Name()))
		if err != nil {
			return nil, err
		}

		a, err := parseAttempt(content, id)
		if err != nil {
			return nil, err
		}

		attempts = append(attempts, a)
	}

	return attempts, nil
}

func (s state) saveAttempt(a attempt) error {
	if !IsWindowID(a.WindowID) {
		return errWindowID
	}

	return write(s.attemptFile(a.WindowID), a)
}

func (s state) removeAttempt(windowID string) error {
	return os.Remove(s.attemptFile(windowID))
}

func (s state) saveFiltered(windowID string) error {
	if !IsWindowID(windowID) {
		return errWindowID
	}
	dir := filepath.Join(s.records.Marks, windowID)
	found, err := reachable(s.records.Base, dir)
	if err != nil {
		return err
	}
	if !found {
		return fs.ErrNotExist
	}

	return atomicwrite.File(filepath.Join(dir, "feedbackFiltered"), []byte("true\n"), privateFile)
}

func (s state) attemptFile(windowID string) string {
	return filepath.Join(s.records.Attempts, windowID+attemptSuffix)
}

// read は、状態のファイルを読みます。無ければ fs.ErrNotExist です。リンクはパスの途中でもたどりません。
func (s state) read(file string) ([]byte, error) {
	found, err := reachable(s.records.Base, filepath.Dir(file))
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, fs.ErrNotExist
	}

	// 種類を先に見るのは、読めないリンクや FIFO を、無いファイルと取り違えずに断るため。
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() {
		return nil, errFile
	}

	f, err := os.OpenFile(filepath.Clean(file), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}

	defer func() { _ = f.Close() }()

	if opened, err := f.Stat(); err != nil || !opened.Mode().IsRegular() {
		return nil, xerrors.Join(errFile, err)
	}

	return io.ReadAll(f)
}

// reachable は、base の下の dir があるかどうかを返します。base から dir までに、リンクなどディレクトリでないものが
// あれば失敗します。
func reachable(base, dir string) (bool, error) {
	relative, err := filepath.Rel(base, dir)
	if err != nil {
		return false, err
	}

	current := base

	for name := range strings.SplitSeq(relative, string(filepath.Separator)) {
		current = filepath.Join(current, name)

		info, err := os.Lstat(current)
		if xerrors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		if err != nil {
			return false, err
		}

		if !info.IsDir() {
			return false, errDirectory
		}
	}

	return true, nil
}

func write(file string, value any) error {
	if err := os.MkdirAll(filepath.Dir(file), privateDirectory); err != nil {
		return err
	}

	var content strings.Builder

	enc := json.NewEncoder(&content)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")

	if err := enc.Encode(value); err != nil {
		return err
	}

	return atomicwrite.File(file, []byte(content.String()), privateFile)
}

// parseAttempt は、窓 windowID の試行を読みます。
func parseAttempt(content []byte, windowID string) (attempt, error) {
	var raw map[string]*string
	if err := json.Unmarshal(content, &raw); err != nil {
		return attempt{}, xerrors.Wrap(errAttempt, err.Error())
	}

	id, repository := raw["windowId"], raw["repository"]
	if len(raw) != attemptFields || id == nil || repository == nil || !IsWindowID(windowID) || *id != windowID {
		return attempt{}, errAttempt
	}

	return attempt{WindowID: windowID, Repository: *repository}, nil
}
