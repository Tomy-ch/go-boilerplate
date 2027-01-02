package dbslot

import (
	"context"
	"io"
	"path/filepath"
	"strconv"
)

const (
	// defaultDBLocal / defaultDBTest は、スロットを保持しない checkout（＝主 checkout）の
	// 所有データベースです。
	defaultDBLocal = "local"
	defaultDBTest  = "test"

	defaultSchemaGenDB = "gen_schema"

	// noRecreateFlag は、共有インフラの稼働中コンテナを作り直させない compose のフラグです。
	noRecreateFlag = "--no-recreate"

	// mockAuthIssuerPath は、mock 認証サーバーが issuer を生やすパスです。値は
	// docker/mock-auth-server/config.json の issuerId と一致していなければなりません。
	mockAuthIssuerPath = "/default"

	// slotInfixTable / slotInfixName は、基底名とスロット番号の間に入る区切りです
	// （table だけ `_` である理由は docs/maintenance/db-worktree-pool.md）。
	slotInfixTable = "_wt"
	slotInfixName  = "-wt"
)

// Values は、スロットから導かれる解決済みの値です
// （env / status の双方へ同一の導出を流す理由は README.md「Resolved values」）。
type Values struct {
	Git             GitContext
	SlotHeld        bool   // .gobp-db-slot が宣言するスロットのリースを実際に保持しているか
	DBLocal         string // 所有する local 系データベース（スロットを保持しないリンク worktree では空）
	DBTest          string // 所有する test 系データベース（同上）
	SchemaGenDB     string // 所有する、スキーマ生成用の使い捨てデータベース（リンク worktree か git の無い環境で、スロットを保持していなければ空）
	AppProject      string // app 層の compose プロジェクト名（スロットを保持しないリンク worktree では空）
	AuthIssuer      string // mock 認証サーバーのホスト公開 URL（トークンの iss）
	InfraNoRecreate string // 共有インフラへ渡す --no-recreate（不要なら空）

	// Realtime Delivery の資源名。共有の DynamoDB Local / GoAWS 上でスロット毎に名前空間を分けます
	// （docs/maintenance/db-worktree-pool.md「The Realtime Delivery emulators are shared instances」）。
	// スロットを保持しないリンク worktree では空です。
	RealtimeTableSuffix string // table 名の末尾（realtime_event_log_<suffix> の suffix）
	RealtimeQueuePrefix string // serve instance ごとの queue 名の先頭
	RealtimeTopic       string // fan-out topic の ARN
}

// Resolver は、スロットから導かれる値の解決と所有者判定を担います。
// .gobp-db-slot を書いているのが Pool である以上、そこから導かれる値の所有者も同じ側に置きます。
type Resolver struct {
	cfg   Config
	probe GitProbe
	lease LeaseProbe
	out   io.Writer
}

// NewResolver は Resolver を生成します。probe が nil の場合はホストの git を使います。
// lease が nil のときはリースを確認できないため、どのスロットも保持していないものとして解決します
// （所有を騙るより、スロットの取り直しを案内して止まるほうが安全なため）。
func NewResolver(cfg Config, probe *GitProbe, lease *LeaseProbe, out io.Writer) *Resolver {
	p := realGitProbe()
	if probe != nil {
		p = *probe
	}

	var l LeaseProbe
	if lease != nil {
		l = *lease
	}

	return &Resolver{cfg: cfg, probe: p, lease: l, out: out}
}

// Resolve は、git 文脈と .gobp-db-slot から解決済みの値を組み立てます。
// git の構成・スロット定義・リースのどれかが在るのに読めなかった場合はエラーを返します。
func (r *Resolver) Resolve(ctx context.Context) (Values, error) {
	gitCtx, err := r.inspectGit(ctx)
	if err != nil {
		return Values{}, err
	}

	values := Values{
		Git:         gitCtx,
		DBLocal:     defaultDBLocal,
		DBTest:      defaultDBTest,
		SchemaGenDB: defaultSchemaGenDB,
		AppProject:  "gobp-app-" + filepath.Base(r.cfg.Root),
		AuthIssuer:  mockAuthIssuer(r.cfg.MockAuthBase),

		RealtimeTableSuffix: r.cfg.Realtime.TableSuffix,
		RealtimeQueuePrefix: r.cfg.Realtime.QueuePrefix,
		RealtimeTopic:       r.cfg.Realtime.Topic,
	}

	// リースを保持しているスロットの値だけを、その番号から導く
	// （.gobp-db-slot の他フィールドを読まない理由は README.md「Resolved values」）。
	slot, held, err := r.ownedSlot()
	if err != nil {
		return Values{}, err
	}
	if held {
		num := strconv.Itoa(slot)
		values.SlotHeld = true
		values.DBLocal = dbLocal(slot)
		values.DBTest = dbTest(slot)
		values.SchemaGenDB = schemaGenDB(slot)
		values.AppProject = serveProject(slot)
		values.AuthIssuer = mockAuthIssuer(r.cfg.MockAuthBase + slot)
		values.RealtimeTableSuffix = realtimeName(r.cfg.Realtime.TableSuffix, num, slotInfixTable)
		values.RealtimeQueuePrefix = realtimeName(r.cfg.Realtime.QueuePrefix, num, slotInfixName)
		values.RealtimeTopic = realtimeName(r.cfg.Realtime.Topic, num, slotInfixName)
	}

	if (gitCtx == GitLinkedWorktree || gitCtx == GitUnavailable) && !values.SlotHeld {
		values.SchemaGenDB = ""
	}

	// 既定の名前は主 checkout のものなので、所有者の居ないリンク worktree には渡さない。
	if gitCtx == GitLinkedWorktree && !values.SlotHeld {
		values.DBLocal, values.DBTest, values.AppProject = "", "", ""
		values.RealtimeTableSuffix, values.RealtimeQueuePrefix, values.RealtimeTopic = "", "", ""
	}

	// 共有インフラを奪い合う相手が居るのはリンク worktree のときだけなので、単一 checkout では空にします。
	if gitCtx == GitLinkedWorktree {
		values.InfraNoRecreate = noRecreateFlag
	}

	return values, nil
}

// mockAuthIssuer は、mock 認証サーバーのホスト公開ポートから issuer URL を組み立てます。
func mockAuthIssuer(port int) string {
	return "http://localhost:" + strconv.Itoa(port) + mockAuthIssuerPath
}

// realtimeName は、基底名にスロット番号を継いだ資源名を返します（基底の出所は Config.Realtime）。
// 基底が空なら継ぎません。LoadRealtimeBase が空を弾くので今は届きませんが、継ぐと `-wt2` のような
// 名前でない値になるため、基底の検査が緩んだときにここで止めます。
func realtimeName(base, slot, infix string) string {
	if base == "" || slot == "" {
		return base
	}

	return base + infix + slot
}
