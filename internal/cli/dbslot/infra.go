package dbslot

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"
)

// infraCheckTimeout は、使用中かの確認で docker と PostgreSQL を待つ上限です。
const infraCheckTimeout = 15 * time.Second

// appProjects は、app 層の compose プロジェクトの名前の先頭です。
var appProjects = []string{"gobp-app-", "gobp-wt-"}

// slotDatabasePattern は、スロットの持つデータベースの名前です。
var slotDatabasePattern = regexp.MustCompile(`^(wt[0-9]+_(local|test)|` + defaultSchemaGenDB + `_wt[0-9]+)$`)

// errUnexpectedLabels は、docker の返したラベルの数が、求めた数と違うことを表します。
var errUnexpectedLabels = xerrors.New("unexpected container labels")

// InfraGuard は、共有インフラの稼働中コンテナを作り直してよいかを判定します。
// 判定は読むだけで、台帳もコンテナも変えません。
type InfraGuard struct {
	cfg   Config
	reg   *Registry
	comp  Compose
	admin DBAdmin
	out   io.Writer
	logw  io.Writer
}

// runningContainer は、compose が起動した稼働中のコンテナです。
type runningContainer struct {
	project    string
	service    string
	workingDir string // compose を起動した場所
}

// NewInfraGuard は InfraGuard を生成します。フラグは out へ、作り直さない理由は logw へ書きます。
func NewInfraGuard(cfg Config, reg *Registry, comp Compose, admin DBAdmin, out, logw io.Writer) *InfraGuard {
	return &InfraGuard{cfg: cfg, reg: reg, comp: comp, admin: admin, out: out, logw: logw}
}

// PrintFlag は、共有インフラを起動する compose の up へ渡すフラグを 1 行で出力します。
// ほかの checkout が使用中か、使用中かを確かめられなければ --no-recreate を、それ以外は空行を出力します。
func (g *InfraGuard) PrintFlag(ctx context.Context, values Values) error {
	flag := values.InfraNoRecreate
	if flag == "" {
		if users := g.users(ctx, values); len(users) > 0 {
			flag = noRecreateFlag
			_, _ = fmt.Fprintf(g.logw, "⚠️ ほかの checkout が使用中か、使用中かを確かめられないため、共有インフラの\n"+
				"   稼働中のコンテナは作り直しません。\n   - %s\n"+
				"   定義の変更を反映するには、全 checkout が中断できるときに、同じコマンドへ\n"+
				"   INFRA_NO_RECREATE= を付けて実行してください。\n", strings.Join(users, "\n   - "))
		}
	}

	_, err := fmt.Fprintln(g.out, flag)

	return err
}

// users は、共有インフラを使っているほかの checkout と、確かめられなかったものを、人間向けの文で返します。
func (g *InfraGuard) users(ctx context.Context, values Values) []string {
	ctx, cancel := context.WithTimeout(ctx, infraCheckTimeout)
	defer cancel()

	var users []string

	leases, err := g.reg.LiveOthers()
	if err != nil {
		users = append(users, "スロットの台帳を読めません: "+err.Error())
	}
	for _, lease := range leases {
		users = append(users, fmt.Sprintf("スロット %d: %s", lease.Slot, lease.Owner))
	}

	containers, err := g.runningContainers(ctx)
	if err != nil {
		return append(users, "docker のコンテナを確かめられません: "+err.Error())
	}

	users = append(users, g.otherApps(containers)...)
	if !slices.ContainsFunc(containers, g.isSharedDatabase) {
		return users
	}

	databases, err := g.admin.ConnectedDatabases(ctx)
	if err != nil {
		return append(users, "データベースの接続を確かめられません: "+err.Error())
	}

	return append(users, otherSlotDatabases(databases, values)...)
}

func (g *InfraGuard) runningContainers(ctx context.Context) ([]runningContainer, error) {
	labels := []string{labelProject, labelService, labelWorkingDir}

	rows, err := g.comp.RunningLabels(ctx, labels...)
	if err != nil {
		return nil, err
	}

	containers := make([]runningContainer, 0, len(rows))
	for _, row := range rows {
		if len(row) != len(labels) {
			return nil, xerrors.Wrap(errUnexpectedLabels, fmt.Sprintf("%q", row))
		}

		containers = append(containers, runningContainer{project: row[0], service: row[1], workingDir: row[2]})
	}

	return containers, nil
}

// otherApps は、ほかの checkout が起動した app のプロジェクトを、重複を除いて返します。
// 同じフォルダ名の checkout はプロジェクト名も同じになるため、起動した場所で見分けます。
func (g *InfraGuard) otherApps(containers []runningContainer) []string {
	var apps []string

	for _, c := range containers {
		isApp := slices.ContainsFunc(appProjects, func(prefix string) bool { return strings.HasPrefix(c.project, prefix) })
		if !isApp || sameDir(c.workingDir, g.cfg.Root) {
			continue
		}

		app := fmt.Sprintf("アプリ %s: %s", c.project, orDefault(c.workingDir, "（起動した場所が分かりません）"))
		if !slices.Contains(apps, app) {
			apps = append(apps, app)
		}
	}

	return apps
}

func (g *InfraGuard) isSharedDatabase(c runningContainer) bool {
	return c.project == g.cfg.SharedProject && c.service == "database"
}

// otherSlotDatabases は、接続のあるデータベースのうち、ほかのスロットのものを返します。
func otherSlotDatabases(databases []string, values Values) []string {
	own := []string{values.DBLocal, values.DBTest, values.SchemaGenDB}

	var others []string

	for _, name := range databases {
		if slotDatabasePattern.MatchString(name) && !slices.Contains(own, name) {
			others = append(others, "接続中のデータベース: "+name)
		}
	}

	return others
}

// sameDir は、2 つのパスが同じディレクトリを指すかを返します。
func sameDir(a, b string) bool {
	if a == b {
		return true
	}

	infoA, err := os.Stat(a)
	if err != nil {
		return false
	}

	infoB, err := os.Stat(b)

	return err == nil && os.SameFile(infoA, infoB)
}
