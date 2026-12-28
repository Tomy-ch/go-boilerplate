// Package main は、リリースタグとリリースブランチを作成するツール。
//
//	tag    -bump <patch|minor|major>                     production HEAD にタグを打ち、GitHub Release を作る
//	branch -bump <patch|minor|major> -prefix <接頭辞>     次バージョンのブランチを切り、デフォルトブランチに設定する
//
// どちらも origin に在る最新のセマンティックバージョンのタグを起点に次バージョンを決める。
//
// 取り消しの効かない操作（タグの push / Release の作成 / デフォルトブランチの切り替え）を
// 含むため、make のレシピではなくここに在る。理由は scripts/release/README.md の release 行。
//
// git / gh はホストの認証情報を使うため、ツールランナーではなくホストで実行する
// （cmd/db-slot と同じ扱い）。
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go-boilerplate/pkg/xerrors"
)

const (
	// releaseNoteDir は、タグ作成時に読むリリースノートの置き場所。
	releaseNoteDir = ".github/release"
	// commandTimeout は、git / gh 1 コマンドあたりの上限。push や Release 作成は
	// ネットワーク越しのため、対話が無い前提で余裕を持たせる。
	commandTimeout = 120 * time.Second
	tagsPrefix     = "refs/tags/"
	tagLabel       = "❌ タグ【 "
	// productionTip は、同じ名前のタグが在っても取り違えないように、省略しない名前にする。
	productionTip = "refs/remotes/origin/production"
	lsRemote      = "ls-remote"
)

var (
	// semverPattern は、リリースタグとして扱う形式。プレリリースやビルドメタデータは対象外。
	semverPattern = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)
	// errNoTag は、起点となるリリースタグが 1 つも無いことを表す。
	errNoTag = xerrors.New("❌ リリースタグが存在しません。先に初期タグ(v0.0.0)を作成してください")
	// errNoTagForBranch は、ブランチ作成の起点となるタグが無いことを表す。
	errNoTagForBranch = xerrors.New("❌ 最新のリリースタグを取得できませんでした。初期タグ作成が必要です\n" +
		"➡️ 先に make tag-patch などで初期タグを作成してから再実行してください")
	// errUnknownBump は、-bump に未知の粒度が渡されたことを表す。
	errUnknownBump = xerrors.New("unknown -bump (patch / minor / major)")
	// errHelpRequested は、-h でヘルプを求められたことを表す。失敗ではないため 0 で終える。
	errHelpRequested = xerrors.New("help requested")
	// errNoReleaseNote は、タグ本文にするリリースノートが production に無いことを表す。
	errNoReleaseNote = xerrors.New("が存在しません。タグとリリースをスキップしました")
	// errBranchExists は、作成しようとしたブランチが origin に既に在ることを表す。
	errBranchExists = xerrors.New("は既に存在します。処理を中止します")
	// errDirtyWorktree は、作業ツリーに未コミットの変更が残っていることを表す。
	errDirtyWorktree = xerrors.New("❌ 作業ツリーに未コミットの変更があります。変更をコミットまたは退避してから再実行してください")
	// errTagElsewhere は、手元の次の版のタグが、HEAD と違うコミットを指していることを表す。
	errTagElsewhere = xerrors.New("は手元にだけ在り、production の先端と違うコミットを指しています。何も公開せずに止めました")
	// errTagTaken は、origin に、次の版と同じ名前で中身の違うタグが在ることを表す。
	errTagTaken = xerrors.New("は、中身の違う同じ名前のタグが origin に在るため、公開できません。" +
		"走らせ直すと次の版へ進むので、先に origin のタグを確かめてください")
	// errUnpublishedCommits は、手元の production に、origin に無いコミットが在ることを表す。
	errUnpublishedCommits = xerrors.New("❌ 手元の production に、origin に無いコミットが在ります。何も変えずに止めました。" +
		"git log origin/production..production で中身を確かめ、要るなら別のブランチに残し、" +
		"手元の production を消してから、もう一度実行してください")
	// errUsage は、サブコマンドが指定されていないことを表す。
	errUsage = xerrors.New("❌ usage: release <tag|branch> [flags]")
	// errUnknownSubcommand は、未知のサブコマンドが指定されたことを表す。
	errUnknownSubcommand = xerrors.New("❌ unknown subcommand (tag / branch)")
)

// version は、リリースタグの意味的なバージョン。
type version struct {
	major, minor, patch int
}

// step は、実行する 1 コマンド。
type step struct {
	name string
	args []string
}

// runner は、手順を実際に走らせる実行層。中止条件と手順の順序を実リポジトリへ触れずに
// 検証するための seam（scripts/README.md の Test Strategy「An irreversible step…」）。
type runner struct {
	// run は、手順を 1 つ実行する。
	run func(s step) error
	// output は、コマンドの標準出力を取り出す。
	output func(name string, args ...string) (string, error)
	// remoteBranchExists は、origin に同名ブランチがあるかを返す。
	remoteBranchExists func(branch string) bool
}

// main は 1:1 テスト規約の対象外で分岐を検査できないため、判断は execute に置きます
// （run は 1 手順を実行する関数として既に在るため名前を譲る）。
func main() {
	log.SetFlags(0)

	if err := execute(hostRunner(), os.Args[1:]); err != nil {
		log.Fatalf("%v", err)
	}
}

// execute は、サブコマンドを選んで実行します。
func execute(r runner, args []string) error {
	if len(args) == 0 {
		return errUsage
	}

	var err error

	switch args[0] {
	case "tag":
		err = runTag(r, args[1:])
	case "branch":
		err = runBranch(r, args[1:])
	default:
		return errUnknownSubcommand
	}

	// ヘルプ要求は失敗ではないので 0 で終える。usage は flag が既に出力している。
	if xerrors.Is(err, errHelpRequested) {
		return nil
	}

	return err
}

// ---- バージョン解決（純粋） -------------------------------------------------

func (v version) String() string {
	return "v" + strconv.Itoa(v.major) + "." + strconv.Itoa(v.minor) + "." + strconv.Itoa(v.patch)
}

// parseVersion は、`vX.Y.Z` 形式の文字列を version へ変換します。
func parseVersion(s string) (version, bool) {
	m := semverPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return version{}, false
	}

	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])

	return version{major: major, minor: minor, patch: patch}, true
}

// latestVersion は、1 行に 1 つのタグの名前から最新のリリースバージョンを選びます。
// 比較は数値ごとに行うため、v1.9.0 より v1.10.0 が新しいと判定されます。
func latestVersion(tagNames string) (version, bool) {
	versions := make([]version, 0)

	for line := range strings.SplitSeq(tagNames, "\n") {
		if v, ok := parseVersion(line); ok {
			versions = append(versions, v)
		}
	}

	if len(versions) == 0 {
		return version{}, false
	}

	sort.Slice(versions, func(i, j int) bool {
		a, b := versions[i], versions[j]
		if a.major != b.major {
			return a.major > b.major
		}

		if a.minor != b.minor {
			return a.minor > b.minor
		}

		return a.patch > b.patch
	})

	return versions[0], true
}

// remoteTagNames は、`git ls-remote` の出力から、タグの名前を 1 行に 1 つずつ取り出します。
func remoteTagNames(refs string) string {
	names := make([]string, 0)

	for line := range strings.SplitSeq(refs, "\n") {
		_, ref, _ := strings.Cut(line, "\t")
		if name, found := strings.CutPrefix(ref, tagsPrefix); found {
			names = append(names, name)
		}
	}

	return strings.Join(names, "\n")
}

// bump は、指定の粒度で次のバージョンを返します。
func bump(v version, kind string) (version, error) {
	switch kind {
	case "patch":
		return version{major: v.major, minor: v.minor, patch: v.patch + 1}, nil
	case "minor":
		return version{major: v.major, minor: v.minor + 1}, nil
	case "major":
		return version{major: v.major + 1}, nil
	default:
		return version{}, xerrors.Wrap(errUnknownBump, kind)
	}
}

// ---- 手順の組み立て（純粋） -------------------------------------------------

func (s step) String() string { return s.name + " " + strings.Join(s.args, " ") }

// syncProductionSteps は、手元の production を、取得済みの origin の先端へ合わせる手順を返します。
// post-checkout のフックは切り替えた時点の go.mod に合わせて vendor を作るので、切り替えと同時に先端を合わせます。
func syncProductionSteps() []step {
	return []step{
		{name: "git", args: []string{"switch", "-C", "production", productionTip}},
		{name: "git", args: []string{"reset", "--hard", productionTip}},
	}
}

// tagStep は、リリースノートを本文にタグを打つ手順を返します。
func tagStep(next, notePath string) step {
	return step{name: "git", args: []string{"tag", "-a", next, "-F", notePath}}
}

// fetchProductionStep は、origin の production の先端を origin/production に取得する手順を返します。
func fetchProductionStep() step {
	// 宛先を省くと、remote.origin.fetch の設定しだいで origin/production が古いまま残る。
	return step{name: "git", args: []string{
		"fetch", "--no-tags", "origin", "+refs/heads/production:" + productionTip,
	}}
}

func tagPushStep(next string) step {
	// 宛先を省くと、remote.origin.push の設定で別の名前へ公開されることがある。
	ref := tagsPrefix + next

	return step{name: "git", args: []string{"push", "--no-follow-tags", "origin", ref + ":" + ref}}
}

// releaseStep は、公開済みのタグに GitHub Release を作る手順を返します。タグが origin に無ければ、gh は作らずに失敗します。
func releaseStep(next, notePath string) step {
	return step{name: "gh", args: []string{"release", "create", next, "--verify-tag", "--title", next, "--notes-file", notePath}}
}

// branchSteps は、base からブランチを切って push し、デフォルトブランチに設定する手順を返します。
func branchSteps(base, branch string) []step {
	return []step{
		{name: "git", args: []string{"fetch", "origin", base}},
		{name: "git", args: []string{"switch", "-c", branch, "origin/" + base}},
		{name: "git", args: []string{"push", "origin", branch}},
		{name: "gh", args: []string{"repo", "edit", "--default-branch", branch}},
	}
}

// notePath は、指定バージョンのリリースノートのパスを返します。
func notePath(v string) string { return releaseNoteDir + "/" + v + ".md" }

// ---- 実行 -------------------------------------------------------------------

// resolveNext は、origin のタグだけを起点に、現在と次のバージョンをこの順で返します。
func resolveNext(r runner, bumpKind string) (version, version, error) {
	refs, err := r.output("git", lsRemote, "--tags", "--refs", "origin")
	if err != nil {
		return version{}, version{}, err
	}

	current, ok := latestVersion(remoteTagNames(refs))
	if !ok {
		return version{}, version{}, errNoTag
	}

	next, err := bump(current, bumpKind)
	if err != nil {
		return version{}, version{}, err
	}

	return current, next, nil
}

// ensureCleanWorktree は、作業ツリーに未コミットの変更が在れば、それを見せて失敗します。
func ensureCleanWorktree(r runner) error {
	status, err := r.output("git", "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return err
	}

	if strings.TrimSpace(status) != "" {
		_ = r.run(step{name: "git", args: []string{"status", "--short", "--untracked-files=normal"}})

		return errDirtyWorktree
	}

	return nil
}

// syncProduction は、production へ切り替えて origin の最新へ合わせます。手元にだけ在るコミットを捨てることになるなら、
// 切り替える前に失敗します。
func syncProduction(r runner) error {
	if err := r.run(fetchProductionStep()); err != nil {
		return err
	}

	ahead, err := r.output("git", "for-each-ref", "--no-merged="+productionTip, "refs/heads/production")
	if err != nil {
		return err
	}

	if strings.TrimSpace(ahead) != "" {
		return errUnpublishedCommits
	}

	return r.runAll(syncProductionSteps())
}

// ensureTag は、next のタグが手元に無ければ打ちます。既に在るタグが HEAD と違うコミットを指していれば失敗します。
func ensureTag(r runner, next, notePath string) error {
	tagged, err := r.output("git", "tag", "--list", "--format=%(objectname) %(*objectname)", next)
	if err != nil {
		return err
	}

	// 注釈付きのタグは、タグ自身と、それが指すコミットの 2 つを返す。
	commits := strings.Fields(tagged)
	if len(commits) == 0 {
		return r.run(tagStep(next, notePath))
	}

	head, err := r.output("git", "rev-parse", "HEAD")
	if err != nil {
		return err
	}

	if commits[len(commits)-1] != strings.TrimSpace(head) {
		log.Printf("🔎 手元のタグの中身を確かめ、要らなければ次のコマンドで消してから、もう一度実行してください\ngit tag -d %s", next)

		return xerrors.Wrap(errTagElsewhere, tagLabel+next+" 】")
	}

	return nil
}

// publishTag は、手元の next のタグを push します。push が失敗を返しても、同じタグが origin に在れば成功とします。
func publishTag(r runner, next string) error {
	pushErr := r.run(tagPushStep(next))
	if pushErr == nil {
		return nil
	}

	local, remote, err := tagObjects(r, next)

	switch {
	case err != nil:
		return xerrors.Wrap(pushErr, tagLabel+next+" 】が公開されたかを確かめられません。走らせ直す前に、"+
			"git ls-remote --tags --refs origin "+tagsPrefix+next+" を成功するまで実行し、"+
			"名前が "+tagsPrefix+next+" の行の ID を git rev-parse "+tagsPrefix+next+" と比べてください。"+
			"同じなら公開済みなので、走らせ直さずに GitHub Release を作ってください。成功してその行が無いときだけ、走らせ直してください")
	case remote == "":
		return pushErr
	case remote != local:
		return xerrors.Wrap(errTagTaken, tagLabel+next+" 】")
	default:
		return nil
	}
}

// tagObjects は、next のタグのオブジェクト ID を、手元、origin の順に返します。origin に無ければ、後のほうは空です。
func tagObjects(r runner, next string) (string, string, error) {
	local, err := r.output("git", "rev-parse", tagsPrefix+next)
	if err != nil {
		return "", "", err
	}

	refs, err := r.output("git", lsRemote, "--tags", "--refs", "origin", tagsPrefix+next)
	if err != nil {
		return "", "", err
	}

	// ls-remote の引数は ref の末尾にも一致するので、名前の全体で選ぶ。
	for line := range strings.Lines(refs) {
		if object, name, _ := strings.Cut(strings.TrimSpace(line), "\t"); name == tagsPrefix+next {
			return strings.TrimSpace(local), object, nil
		}
	}

	return strings.TrimSpace(local), "", nil
}

// parseFlags は、サブコマンドのフラグを解釈します。ヘルプ要求は失敗ではないため、通常のエラーと
// 区別できるよう errHelpRequested を返します。
func parseFlags(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	switch {
	case err == nil:
		return nil
	case xerrors.Is(err, flag.ErrHelp):
		return errHelpRequested
	default:
		return xerrors.Wrap(err, "failed to parse flags")
	}
}

func runTag(r runner, args []string) error {
	fs := flag.NewFlagSet("tag", flag.ContinueOnError)
	bumpKind := fs.String("bump", "", "patch / minor / major")

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	if err := ensureCleanWorktree(r); err != nil {
		return err
	}

	current, next, err := resolveNext(r, *bumpKind)
	if err != nil {
		return err
	}

	log.Printf("🔖 タグから最新タグバージョンを取得: %s", current)
	log.Printf("➡️ 次のリリースバージョンを作成: %s", next)

	// production を最新へ合わせてからリリースノートの有無を見る。順序は入れ替えないこと。
	// タグは production HEAD に打つので、確かめるべきは「production にノートがあるか」であり、
	// switch 前の作業ツリー（別ブランチ）にノートがあるかではない。
	log.Printf("🔄 productionブランチの最新を取得中...")

	if err := syncProduction(r); err != nil {
		return err
	}

	log.Printf("✅ 最新のproductionを取得完了")

	note := notePath(next.String())
	if _, err := os.Stat(note); err != nil {
		return xerrors.Wrap(errNoReleaseNote, "❌ "+note)
	}

	if err := ensureTag(r, next.String(), note); err != nil {
		return err
	}

	if err := publishTag(r, next.String()); err != nil {
		return err
	}

	release := releaseStep(next.String(), note)
	if err := r.run(release); err != nil {
		log.Printf("❌ この版のタグは公開済みです。走らせ直さず、次のコマンドを実行してください\n%s", release)

		return err
	}

	log.Printf("✅ タグを打ちました %s on production HEAD", next)

	return nil
}

func runBranch(r runner, args []string) error {
	fs := flag.NewFlagSet("branch", flag.ContinueOnError)
	bumpKind := fs.String("bump", "", "patch / minor / major")
	prefix := fs.String("prefix", "release", "ブランチ名の接頭辞 (release / hotfix)")
	base := fs.String("base", "production", "分岐元ブランチ")

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	log.Printf("🔄 最新のタグを取得中...")

	current, next, err := resolveNext(r, *bumpKind)
	if err != nil {
		if xerrors.Is(err, errNoTag) {
			return errNoTagForBranch
		}

		return err
	}

	log.Printf("✅ 最新のタグを取得完了")

	branch := *prefix + "/" + next.String()

	log.Printf("🔖 タグから最新リリースバージョンを取得: 【 %s 】", current)
	log.Printf("➡️ 次のリリースバージョンを作成: 【 %s 】", next)
	log.Printf("🌱 ブランチを作成: %s → 【 %s 】", *base, branch)

	if r.remoteBranchExists(branch) {
		return xerrors.Wrap(errBranchExists, "❌ ブランチ【 "+branch+" 】")
	}

	if err := ensureCleanWorktree(r); err != nil {
		return err
	}

	if err := r.runAll(branchSteps(*base, branch)); err != nil {
		return err
	}

	log.Printf("✅ デフォルトブランチを %s に切り替えて、プッシュしました。", branch)

	return nil
}

// hostRunner は、ホストの git / gh を実際に起動する実行器を返します。
func hostRunner() runner {
	return runner{run: run, output: output, remoteBranchExists: remoteBranchExists}
}

// remoteBranchExists は、origin に同名ブランチが既にあるかを返します。
func remoteBranchExists(branch string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	//nolint:gosec // branch はタグ由来のバージョン文字列
	return exec.CommandContext(ctx, "git", lsRemote, "--exit-code", "--heads", "origin", branch).Run() == nil
}

func run(s step) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, s.name, s.args...) //nolint:gosec // 引数は本ファイル内で組み立てた固定手順
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return xerrors.Wrap(err, "failed: "+s.String())
	}

	return nil
}

// runAll は、手順を並び順に実行します。失敗した時点で残りは実行しません。
func (r runner) runAll(steps []step) error {
	for _, s := range steps {
		if err := r.run(s); err != nil {
			return err
		}
	}

	return nil
}

func output(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, name, args...).Output() //nolint:gosec // 引数は本ファイル内の固定値
	if err != nil {
		return "", xerrors.Wrap(err, "failed: "+name+" "+strings.Join(args, " "))
	}

	return string(out), nil
}
