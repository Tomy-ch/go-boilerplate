package dbslot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	// GitUnavailable は、git 実行ファイルが無い状態です（ツールランナーのコンテナ内など）。
	GitUnavailable GitContext = iota
	// GitNoRepository は、git はあるが作業ディレクトリが git リポジトリでない状態です。
	GitNoRepository
	// GitMainCheckout は、主 checkout です（git-dir と git-common-dir が一致する）。
	GitMainCheckout
	// GitLinkedWorktree は、git worktree add で作ったリンク worktree です（両者が食い違う）。
	GitLinkedWorktree
)

const (
	// defaultDBLocal / defaultDBTest は、スロットを保持しない checkout（＝主 checkout）の
	// 所有データベースです。
	defaultDBLocal = "local"
	defaultDBTest  = "test"

	defaultSchemaGenDB = "gen_schema"

	// slotFileName は、取得したスロットを checkout のルートに記録するファイルの名前です。
	slotFileName = ".gobp-db-slot"

	// noRecreateFlag は、共有インフラの稼働中コンテナを作り直させない compose のフラグです。
	noRecreateFlag = "--no-recreate"

	// gitDirsFields は `git rev-parse --git-dir --git-common-dir` が返す行数です。
	gitDirsFields = 2

	// mockAuthIssuerPath は、mock 認証サーバーが issuer を生やすパスです。値は
	// docker/mock-auth-server/config.json の issuerId と一致していなければなりません。
	mockAuthIssuerPath = "/default"

	// slotInfixTable / slotInfixName は、基底名とスロット番号の間に入る区切りです
	// （table だけ `_` である理由は docs/maintenance/db-worktree-pool.md）。
	slotInfixTable = "_wt"
	slotInfixName  = "-wt"
)

var (
	// errGitLayoutUnreadable は、git リポジトリではあるのにその構成を読み取れなかったことを表します。
	errGitLayoutUnreadable = xerrors.New("git repository exists but its layout could not be read")

	// errNoDatabaseOwner は、リンク worktree がスロットを取得しておらず所有データベースが無いことを表します。
	errNoDatabaseOwner = xerrors.New("this worktree owns no database; run `make slot-acquire`")

	// errSlotFileMismatch は、.gobp-db-slot の DB 名が、この checkout のリースと食い違うことを表します。
	errSlotFileMismatch = xerrors.New(
		".gobp-db-slot names databases this checkout does not lease; run `make slot-acquire`, or `make slot-free` to drop it",
	)

	// gitRedirects は、呼び出し元の環境にあると、root ではない別のリポジトリを git に見せる変数です。
	gitRedirects = []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE", "GIT_PREFIX",
	}
)

// GitContext は、この checkout がどの git 文脈にあるかを表します。
// 文脈ごとの扱いは RequireOwner を参照。
type GitContext int

// GitProbe は、git 文脈の判定に使う外部依存の注入点です（テストで差し替えます）。
type GitProbe struct {
	// LookGit は、git 実行ファイルが使えるかを返します。
	LookGit func() error
	// GitDirs は、root で `git rev-parse --git-dir --git-common-dir` を実行した標準出力を返します。
	GitDirs func(ctx context.Context, root string) (string, error)
	// HasGitEntry は、root か その祖先に .git が存在するかを返します。
	HasGitEntry func(root string) bool
}

// LeaseProbe は、リース所有権の判定に使う外部依存の注入点です（テストで差し替えます。
// ファイルの存在が所有の証明にならない理由は README.md「Slot file」）。
type LeaseProbe struct {
	// OwnedBySelf は、そのスロットのリースを自 worktree が保持しているかを返します。
	// 確認できなければエラーを返します。
	OwnedBySelf func(slot int) (bool, error)
}

// Values は、スロットから導かれる解決済みの値です
// （env / status の双方へ同一の導出を流す理由は README.md「Resolved values」）。
type Values struct {
	Git             GitContext
	SlotHeld        bool   // .gobp-db-slot が宣言するスロットのリースを実際に保持しているか
	DBLocal         string // 所有する local 系データベース
	DBTest          string // 所有する test 系データベース
	SchemaGenDB     string // 所有する、スキーマ生成用の使い捨てデータベース（リンク worktree か git の無い環境で、スロットを保持していなければ空）
	AppProject      string // app 層の compose プロジェクト名
	AuthIssuer      string // mock 認証サーバーのホスト公開 URL（トークンの iss）
	InfraNoRecreate string // 共有インフラへ渡す --no-recreate（不要なら空）

	// Realtime Delivery の資源名。共有の DynamoDB Local / GoAWS 上でスロット毎に名前空間を分けます
	// （docs/maintenance/db-worktree-pool.md「The Realtime Delivery emulators are shared instances」）。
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

// String は、GitContext の表示名を返します。
func (c GitContext) String() string {
	switch c {
	case GitUnavailable:
		return "git-unavailable"
	case GitNoRepository:
		return "no-repository"
	case GitMainCheckout:
		return "main-checkout"
	case GitLinkedWorktree:
		return "linked-worktree"
	default:
		return "unknown"
	}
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
// git の構成・スロット定義・リースのどれかが在るのに読めなかった場合はエラーにします。未取得とみなすと、
// 主 checkout の資源名を返してしまうためです。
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
	slot, held, err := r.heldSlot()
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

	// 共有インフラを奪い合う相手が居るのはリンク worktree のときだけなので、単一 checkout では空にします。
	if gitCtx == GitLinkedWorktree {
		values.InfraNoRecreate = noRecreateFlag
	}

	return values, nil
}

// RequireOwner は、この checkout が触ってよいデータベースを持たない状態を検出してエラーにします。
// リンク worktree でスロットを保持していない場合と、.gobp-db-slot の DB 名がリースと食い違う場合です。
// ツールランナー内と、スロット定義の無い主 checkout・CI は素通りします。
//
// 判定は三値です。「git 実行ファイルが無い」「リポジトリでない」は素通り、
// 「リポジトリなのに読めない」は失敗（理由は docs/maintenance/db-worktree-pool.md）。
func (r *Resolver) RequireOwner(ctx context.Context) error {
	values, err := r.Resolve(ctx)
	if err != nil {
		return err
	}

	if values.Git == GitUnavailable || values.Git == GitNoRepository {
		return nil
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
		_, _ = fmt.Fprintf(r.out, "❌ .gobp-db-slot の指すデータベース（%s / %s）が、この checkout の所有する\n"+
			"   データベース（%s / %s）と違います。スロットが他 worktree に回収されたか、\n"+
			"   ファイルが壊れています。\n"+
			"   → make slot-acquire で取り直すか、スロットが要らなければ make slot-free で\n"+
			"     ファイルを片付けてください。\n", dbLocal, dbTest, values.DBLocal, values.DBTest)

		return errSlotFileMismatch
	}

	return nil
}

// makeDatabases は、make が .gobp-db-slot から決める DB 名（.makefiles/database/pool.mk の
// DB_LOCAL / DB_TEST）を、local、test の順に返します。
func (r *Resolver) makeDatabases() (string, string, error) {
	slot, err := readSlotFile(filepath.Join(r.cfg.Root, slotFileName))
	if err != nil {
		return "", "", err
	}

	return orDefault(slot["DB_NAME_LOCAL"], defaultDBLocal), orDefault(slot["DB_NAME_TEST"], defaultDBTest), nil
}

// PrintEnv は、make のレシピが eval して読む KEY=VALUE を出力します。
func (r *Resolver) PrintEnv(ctx context.Context) error {
	values, err := r.Resolve(ctx)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(r.out, RenderEnv(values))

	return nil
}

// PrintValues は、解決済みの値を人間向けに表示します。どの compose プロジェクトとどの
// データベースを叩くのかは、この経路が唯一の確認窓口になります。
func (r *Resolver) PrintValues(ctx context.Context) error {
	values, err := r.Resolve(ctx)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(r.out, RenderValues(values))

	return nil
}

// heldSlot は、.gobp-db-slot が宣言するスロットのうち、自 worktree がリースを保持しているものを返します。
// 宣言が壊れている（スロット番号や DB 名が無い）場合と、リースの判定点が無い場合は保持なしとします。
func (r *Resolver) heldSlot() (int, bool, error) {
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

// inspectGit は、git 文脈を判定します。
// git を引けなかったときは、.git の有無で「リポジトリでない」と「リポジトリなのに読めない」を
// 分けます。git のエラーメッセージはロケールで変わるため、メッセージは判定材料にしません。
func (r *Resolver) inspectGit(ctx context.Context) (GitContext, error) {
	if err := r.probe.LookGit(); err != nil {
		return GitUnavailable, nil //nolint:nilerr // git が無いのは異常ではなく「判定できない文脈」であり、素通りが正しい
	}

	out, err := r.probe.GitDirs(ctx, r.cfg.Root)
	if err != nil {
		if r.probe.HasGitEntry(r.cfg.Root) {
			return 0, xerrors.Wrap(errGitLayoutUnreadable, err.Error())
		}

		return GitNoRepository, nil
	}

	fields := strings.Fields(out)
	if len(fields) != gitDirsFields {
		return 0, xerrors.Wrap(errGitLayoutUnreadable, "unexpected `git rev-parse` output: "+strconv.Quote(out))
	}

	if r.absDir(fields[0]) == r.absDir(fields[1]) {
		return GitMainCheckout, nil
	}

	return GitLinkedWorktree, nil
}

// absDir は、git が返したパス（cwd 相対のことがある）を比較できる形へ揃えます。
func (r *Resolver) absDir(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.cfg.Root, path)
	}

	return filepath.Clean(path)
}

// RenderEnv は、解決済みの値を make のレシピが eval できる KEY=VALUE へ整形します。
func RenderEnv(v Values) string {
	pairs := [][2]string{
		{"GOBP_GIT_CONTEXT", v.Git.String()},
		{"DB_LOCAL", v.DBLocal},
		{"DB_TEST", v.DBTest},
		{"SCHEMA_GEN_DB", v.SchemaGenDB},
		{"APP_PROJECT", v.AppProject},
		{"AUTH_ISSUER", v.AuthIssuer},
		{"INFRA_NO_RECREATE", v.InfraNoRecreate},
		{"REALTIME_TABLE_SUFFIX", v.RealtimeTableSuffix},
		{"REALTIME_QUEUE_PREFIX", v.RealtimeQueuePrefix},
		{"REALTIME_TOPIC", v.RealtimeTopic},
	}

	var sb strings.Builder
	for _, kv := range pairs {
		fmt.Fprintf(&sb, "%s='%s'\n", kv[0], strings.ReplaceAll(kv[1], "'", `'\''`))
	}

	return sb.String()
}

// RenderValues は、解決済みの値を人間向けの一覧へ整形します。
func RenderValues(v Values) string {
	var sb strings.Builder

	sb.WriteString("\n--- この checkout の解決済みの値 ---\n")
	fmt.Fprintf(&sb, "git context       : %s\n", v.Git)
	fmt.Fprintf(&sb, "slot held         : %s\n", yesNo(v.SlotHeld))
	fmt.Fprintf(&sb, "DB_LOCAL          : %s\n", v.DBLocal)
	fmt.Fprintf(&sb, "DB_TEST           : %s\n", v.DBTest)
	fmt.Fprintf(&sb, "SCHEMA_GEN_DB     : %s\n", orDefault(v.SchemaGenDB, "（なし）"))
	fmt.Fprintf(&sb, "APP_PROJECT       : %s\n", v.AppProject)
	fmt.Fprintf(&sb, "AUTH_ISSUER       : %s\n", v.AuthIssuer)
	fmt.Fprintf(&sb, "INFRA_NO_RECREATE : %s\n", orDefault(v.InfraNoRecreate, "（渡さない）"))
	fmt.Fprintf(&sb, "REALTIME_TABLE    : %s\n", v.RealtimeTableSuffix)
	fmt.Fprintf(&sb, "REALTIME_QUEUE    : %s\n", v.RealtimeQueuePrefix)
	fmt.Fprintf(&sb, "REALTIME_TOPIC    : %s\n", v.RealtimeTopic)

	return sb.String()
}

// realGitProbe は、ホストの git を使う GitProbe を返します。
func realGitProbe() GitProbe {
	return GitProbe{
		LookGit: func() error {
			_, err := exec.LookPath("git")

			return err
		},
		GitDirs: func(ctx context.Context, root string) (string, error) {
			cmd := exec.CommandContext(ctx, "git", "rev-parse", "--git-dir", "--git-common-dir")
			cmd.Dir = root
			cmd.Env = withoutGitRedirects(os.Environ())
			out, err := cmd.Output()

			return string(out), err
		},
		HasGitEntry: hasGitEntry,
	}
}

// withoutGitRedirects は、environ から gitRedirects を除いた複製を返します。
func withoutGitRedirects(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")

		return slices.Contains(gitRedirects, name)
	})
}

// hasGitEntry は、dir か その祖先に .git（ディレクトリ、またはリンク worktree の .git ファイル）が
// あるかを返します。
func hasGitEntry(dir string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}

		dir = parent
	}
}

// readSlotFile は、.gobp-db-slot の KEY=VALUE を読み取ります。
// ファイルが無い状態は「スロット未取得」という正常な状態なので、空の map を返します。
func readSlotFile(path string) (map[string]string, error) {
	values := make(map[string]string)

	b, err := os.ReadFile(path) //nolint:gosec // 読むのは自 worktree の .gobp-db-slot のみ
	if errors.Is(err, fs.ErrNotExist) {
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

		values[key] = value
	}

	return values, nil
}

// slotNumber は、.gobp-db-slot の内容からスロット番号を返します（読み取れなければ ok=false）。
func slotNumber(values map[string]string) (int, bool) {
	n, err := strconv.Atoi(values["SLOT"])

	return n, err == nil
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

// orDefault は、value が空なら def を返します。
func orDefault(value, def string) string {
	if value == "" {
		return def
	}

	return value
}

// yesNo は、真偽を表示用の文字列にします。
func yesNo(v bool) string {
	if v {
		return "yes"
	}

	return "no"
}
