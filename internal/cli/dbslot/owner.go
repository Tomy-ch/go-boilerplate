package dbslot

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"

	"go-boilerplate/pkg/xerrors"
)

const (
	roleLocal = "local"
	roleTest  = "test"
)

var (
	// errEmptyDatabase は、確かめる DB 名に空を渡されたことを表します。
	errEmptyDatabase = xerrors.New("the database name is empty")

	// errUnknownRole は、local でも test でもない役割を渡されたことを表します。
	errUnknownRole = xerrors.New("unknown database role; use local or test")

	// errForeignDatabase は、この checkout の所有しない DB 名を渡されたことを表します。
	errForeignDatabase = xerrors.New("this checkout does not own the database")

	// errNoDatabaseOwner は、リンク worktree がスロットを取得しておらず所有データベースが無いことを表します。
	errNoDatabaseOwner = xerrors.New("this worktree owns no database; run `make slot-acquire`")

	// errSlotFileMismatch は、.gobp-db-slot の DB 名が、この checkout のリースと食い違うことを表します。
	errSlotFileMismatch = xerrors.New(
		".gobp-db-slot names databases this checkout does not lease; run `make slot-acquire`, or `make slot-free` to drop it",
	)
)

// LeaseProbe は、リース所有権の判定に使う外部依存の注入点です。
type LeaseProbe struct {
	// OwnedBySelf は、そのスロットのリースを自 worktree が保持しているかを返します。
	// 確認できなければエラーを返します。
	OwnedBySelf func(slot int) (bool, error)
}

// OwnerCheck は、RequireOwner が確かめる内容です。ゼロ値なら、所有データベースがあることだけを確かめます。
type OwnerCheck struct {
	Database   *string // 所有しているべき DB 名（nil なら確かめない）
	Role       string  // Database の役割（local / test）。空なら、所有する DB のどれでもよい
	AllowNoGit bool    // git 実行ファイルが無い所（ツールランナーのコンテナ）では、確かめずに通す
}

// RequireOwner は、リンク worktree がスロットを保持していないか、make が .gobp-db-slot から選ぶ DB 名が
// この checkout の所有する DB 名と違うか、check の求める DB を所有していないときに、エラーを返します。
//
// 空の DB 名と未知の役割は、先に断ります。リポジトリでないか、AllowNoGit で git が無ければ、所有を確かめずに通します。
// それ以外で構成を確かめられなければエラーです（理由は docs/maintenance/db-worktree-pool.md）。
func (r *Resolver) RequireOwner(ctx context.Context, check OwnerCheck) error {
	if err := check.validate(); err != nil {
		return err
	}

	gitCtx, err := r.inspectGit(ctx)
	if check.AllowNoGit && xerrors.Is(err, errGitMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if gitCtx == GitUnavailable || gitCtx == GitNoRepository {
		return nil
	}

	values, err := r.Resolve(ctx)
	if err != nil {
		return err
	}

	if values.Git == GitLinkedWorktree && !values.SlotHeld {
		_, _ = fmt.Fprint(r.out, "❌ この worktree は DB スロットを取得していない（または取得したスロットが\n"+
			"   他 worktree に回収されている）ため、所有するデータベースがありません。\n"+
			"   1 つのデータベースを複数の checkout から触らないよう、既定の local / test へは\n"+
			"   フォールバックしません。\n"+
			"   → make slot-acquire でスロットを取得してください（make slot-status で空きを確認）。\n")

		return errNoDatabaseOwner
	}

	dbLocal, dbTest, err := r.makeDatabases()
	if err != nil {
		return err
	}

	if dbLocal != values.DBLocal || dbTest != values.DBTest {
		_, _ = fmt.Fprintf(r.out, "❌ .gobp-db-slot の指すデータベース（%q / %q）が、この checkout の所有する\n"+
			"   データベース（%q / %q）と違います。スロットが他 worktree に回収されたか、\n"+
			"   ファイルが壊れています。\n"+
			"   → make slot-acquire で取り直すか、スロットが要らなければ make slot-free で\n"+
			"     ファイルを片付けてください。\n", dbLocal, dbTest, values.DBLocal, values.DBTest)

		return errSlotFileMismatch
	}

	return r.requireOwned(check, values)
}

// validate は、空の DB 名と、local でも test でもない役割を断ります。
func (c OwnerCheck) validate() error {
	if c.Database != nil && *c.Database == "" {
		return errEmptyDatabase
	}
	if c.Role != "" && c.Role != roleLocal && c.Role != roleTest {
		return xerrors.Wrap(errUnknownRole, strconv.Quote(c.Role))
	}

	return nil
}

// requireOwned は、check の DB 名が、values の所有する DB（役割の指定があればその DB）と一致するかを確かめます。
func (r *Resolver) requireOwned(check OwnerCheck, values Values) error {
	if check.Database == nil {
		return nil
	}

	owned := []string{values.DBLocal, values.DBTest, values.SchemaGenDB}
	switch check.Role {
	case roleLocal:
		owned = owned[:1]
	case roleTest:
		owned = owned[1:2]
	}
	if slices.Contains(owned, *check.Database) {
		return nil
	}

	_, _ = fmt.Fprintf(r.out, "❌ データベース %q は、この checkout のものではないため触りません。\n"+
		"   ここで使えるのは %q です。\n"+
		"   → スロットを解放・取得した後は、make を分けて実行してください。\n", *check.Database, owned)

	return xerrors.Wrap(errForeignDatabase, strconv.Quote(*check.Database))
}

// makeDatabases は、make が .gobp-db-slot から決める DB 名（.makefiles/database/pool.mk の
// DB_LOCAL / DB_TEST）を、local、test の順に返します。
// 宣言に DB 名が欠けていれば空を返し、所有する DB との比較を不一致にします。
func (r *Resolver) makeDatabases() (string, string, error) {
	slot, err := readSlotFile(filepath.Join(r.cfg.Root, slotFileName))
	if err != nil {
		return "", "", err
	}

	if len(slot) == 0 {
		return defaultDBLocal, defaultDBTest, nil
	}

	return slot["DB_NAME_LOCAL"], slot["DB_NAME_TEST"], nil
}

// ownedSlot は、.gobp-db-slot のスロット番号と、自 worktree がそのリースを保持しているかを返します。
// DB_NAME_LOCAL が無い、SLOT を整数として読めない、リースの判定点が無い場合は、保持なしとします。
func (r *Resolver) ownedSlot() (int, bool, error) {
	slot, err := readSlotFile(filepath.Join(r.cfg.Root, slotFileName))
	if err != nil {
		return 0, false, err
	}
	if slot["DB_NAME_LOCAL"] == "" || r.lease.OwnedBySelf == nil {
		return 0, false, nil
	}

	n, ok := slotNumber(slot)
	if !ok {
		return 0, false, nil
	}

	held, err := r.lease.OwnedBySelf(n)

	return n, held, err
}
