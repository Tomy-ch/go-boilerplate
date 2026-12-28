package dbslot

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	// slotFileName は、取得したスロットを checkout のルートに記録するファイルの名前です。
	slotFileName = ".gobp-db-slot"
)

var (
	// errSlotFileBroken は、.gobp-db-slot からスロット番号を読み取れない場合のエラーです。
	errSlotFileBroken = xerrors.New(".gobp-db-slot carries no readable slot number")
)

func (p *Pool) slotFilePath() string { return filepath.Join(p.cfg.Root, slotFileName) }

func (p *Pool) removeSlotFile() error {
	if err := os.Remove(p.slotFilePath()); err != nil && !xerrors.Is(err, fs.ErrNotExist) {
		return xerrors.Wrap(err, "failed to delete "+slotFileName)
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

// readSlotFile は、.gobp-db-slot の KEY=VALUE を読み取ります。
// ファイルが無い状態は「スロット未取得」という正常な状態なので、空の map を返します。
func readSlotFile(path string) (map[string]string, error) {
	values := make(map[string]string)

	b, err := os.ReadFile(path) //nolint:gosec // 読むのは自 worktree の .gobp-db-slot のみ
	if xerrors.Is(err, fs.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read "+slotFileName)
	}

	for line := range strings.SplitSeq(string(b), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found {
			continue
		}

		values[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}

	return values, nil
}

// slotNumber は、.gobp-db-slot の内容からスロット番号を返します（読み取れなければ ok=false）。
func slotNumber(values map[string]string) (int, bool) {
	n, err := strconv.Atoi(values["SLOT"])

	return n, err == nil
}
