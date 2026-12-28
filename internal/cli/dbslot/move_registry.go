package dbslot

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

var (
	// errOtherRegistry は、PostgreSQL に別の台帳が記録されている場合のエラーです。
	errOtherRegistry = xerrors.New("this PostgreSQL instance is recorded under another lease registry")
	// errDefaultRegistryInUse は、既定でない台帳を最初に記録しようとしたとき、既定の台帳にリースが在る場合のエラーです。
	errDefaultRegistryInUse = xerrors.New("the default lease registry still holds leases, so another one cannot be recorded")
	// errRegistryNotEmpty は、記録済みの台帳にリースが残っている場合のエラーです。
	errRegistryNotEmpty = xerrors.New("the recorded lease registry still holds leases")
	// errRegistryChanged は、台帳を移す間に、記録が替わった場合のエラーです。
	errRegistryChanged = xerrors.New("the recorded lease registry changed in the meantime; run the same command again")
)

// MoveRegistry は、PostgreSQL が受け付ける台帳の記録を、この checkout の台帳に替えます。
// すでにこの checkout の台帳が記録されていれば、何も変えずに成功します。
// 別の台帳が記録されていて、そこにリースが 1 つでも在れば、期限切れでも替えずにエラーを返します。
// 記録済みの台帳のフォルダが無ければ、リースを確かめられなかったことを表示して替えます。
func (p *Pool) MoveRegistry(ctx context.Context) error {
	if err := p.ensureLocalEnv(); err != nil {
		return err
	}
	if err := p.comp.UpSharedDB(ctx, p.cfg.SharedProject); err != nil {
		return err
	}
	recorded, err := p.admin.RecordedRegistry(ctx)
	if err != nil {
		return err
	}
	// 移す先が記録済みの台帳の下に在ると、移す先を作ったときに、消えていたフォルダも作られる。
	missing, err := isMissing(recorded)
	if err != nil {
		return err
	}
	if err := p.pinRegistry(); err != nil {
		return err
	}

	if recorded == "" {
		if recorded, err = p.recordFirst(ctx); err != nil {
			return err
		}
	}
	if recorded == p.reg.dir {
		p.logf("this PostgreSQL instance is recorded under %s; nothing to move", recorded)

		return nil
	}

	return p.replaceRegistry(ctx, recorded, missing)
}

// pinRegistry は、台帳を用意し、以後の操作の対象を、リンクを解いた絶対パスに固定します。
// 固定しないと、途中のリンクが替わったとき、確かめた台帳と違う台帳にリースを書きます。
func (p *Pool) pinRegistry() error {
	if err := p.reg.EnsureDir(); err != nil {
		return err
	}
	dir, err := p.reg.Location()
	if err != nil {
		return err
	}
	p.reg = p.reg.at(dir)

	return nil
}

// requireRegistry は、この checkout の台帳が、PostgreSQL の受け付ける台帳であることを確かめます。
// 記録が無ければ、この checkout の台帳を記録します。Lock を保持して、pinRegistry の後に呼びます。
func (p *Pool) requireRegistry(ctx context.Context) error {
	recorded, err := p.admin.RecordedRegistry(ctx)
	if err != nil {
		return err
	}
	if recorded == "" {
		if recorded, err = p.recordFirst(ctx); err != nil {
			return err
		}
	}
	// 記録もリンクを解いたパスなので、文字列で比べる。記録の側のリンクをたどると、
	// 記録された場所がほかの台帳へのリンクに替わったとき、別の台帳を通してしまう。
	if recorded != p.reg.dir {
		return xerrors.Wrap(errOtherRegistry, fmt.Sprintf(
			"recorded %q, this checkout uses %q; set GOBP_DB_POOL_DIR to the recorded one, "+
				"or free every slot and run `go run ./cmd/ db-slot move-registry`",
			recorded, p.reg.dir,
		))
	}

	return nil
}

// recordFirst は、この checkout の台帳を最初の台帳として記録し、終わった時点の記録を返します。
// ほかの既定の台帳にリースが在れば、記録せずに errDefaultRegistryInUse を返します。
func (p *Pool) recordFirst(ctx context.Context) (string, error) {
	for _, dir := range p.cfg.DefaultRegistries {
		if sameDir(dir, p.reg.dir) {
			continue
		}
		other := p.reg.at(dir)
		leases, err := other.Leases()
		if err != nil {
			return "", err
		}
		if len(leases) > 0 {
			return "", xerrors.Wrap(errDefaultRegistryInUse, describeLeases(other, leases))
		}
	}

	return p.admin.RecordRegistry(ctx, p.reg.dir)
}

// replaceRegistry は、記録を from からこの checkout の台帳に替えます。
// missing は、from のフォルダが、このコマンドの始めに無かったことを表します。
func (p *Pool) replaceRegistry(ctx context.Context, from string, missing bool) error {
	// 記録済みの台帳で取得している途中の checkout と重ならないよう、フォルダが無くても作ってロックを取る。
	old := p.reg.at(from)
	gone, err := isMissing(from)
	if err != nil {
		return err
	}
	missing = missing || gone
	if err := old.EnsureDir(); err != nil {
		return xerrors.Wrap(err, fmt.Sprintf("the recorded registry %q cannot be opened: put its original directory back "+
			"there and free every slot; if that directory is lost, delete what replaced it and run this again", from))
	}
	p.logf("moving the registry from %s to %s (waits while another checkout uses the pool)", from, p.reg.dir)
	unlock, err := old.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	leases, err := old.Leases()
	if err != nil {
		return err
	}
	if len(leases) > 0 {
		return xerrors.Wrap(errRegistryNotEmpty, describeLeases(old, leases))
	}
	if missing {
		p.logf("%s did not exist, so its leases cannot be checked", from)
	}

	replaced, err := p.admin.ReplaceRegistry(ctx, from, p.reg.dir)
	if err != nil {
		return err
	}
	if !replaced {
		return xerrors.Wrap(errRegistryChanged, from)
	}
	if missing {
		p.logf("moved the registry to %s WITHOUT checking the leases of %s", p.reg.dir, from)

		return nil
	}
	p.logf("moved the registry to %s", p.reg.dir)

	return nil
}

// isMissing は、記録済みの台帳のフォルダが無いかを返します。記録が無ければ false です。
func isMissing(recorded string) (bool, error) {
	if recorded == "" {
		return false, nil
	}
	_, err := os.Lstat(recorded)
	if xerrors.Is(err, fs.ErrNotExist) {
		return true, nil
	}

	return false, xerrors.Wrap(err, "failed to inspect the recorded lease registry")
}

// describeLeases は、残っているリースと、それを片付ける方法を返します。
func describeLeases(reg *Registry, leases []Meta) string {
	var msg strings.Builder
	for _, m := range leases {
		owner := m.Owner
		if owner == "" {
			owner = "unknown"
		}
		_, _ = fmt.Fprintf(&msg, "slot %d held by %s (%s); ", m.Slot, owner, reg.lockDir(m.Slot))
	}
	_, _ = fmt.Fprintf(&msg, "run `make slot-free` with GOBP_DB_POOL_DIR=%s in each of those checkouts "+
		"or delete the lease directory when its checkout no longer exists, or when it has no .gobp-db-slot and no slot-acquire is running in it", reg.dir)

	return msg.String()
}
