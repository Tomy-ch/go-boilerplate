// Package main は、boilerplate を自分のリポジトリとして初期化する際の
// git / gh 操作を担うツール。
//
//	preflight           初期化してよい状態かを確かめる（中止する条件は scripts/repo/README.md の repo-setup 行）
//	bootstrap           タグを作り直し、develop / staging / production を用意してデフォルトブランチを移す
//	prune-release-notes v0.0.0.md 以外のリリースノートを削除する
//
// ラベル・ルールセット・ワークフローの初期化と全体の連鎖は setup-repository.mk が持ち、
// ここが持つのは git / gh の手順だけ。取り消しの効かない操作（タグの一括削除 / デフォルト
// ブランチの移動）を含むため make のレシピにしない。理由は scripts/repo/README.md の repo-setup 行。
//
// git / gh はホストの認証情報を使うため、ツールランナーではなくホストで実行する
// （cmd/db-slot と同じ扱い）。
package main

import (
	"context"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"go-boilerplate/pkg/xerrors"
)

const (
	// initialTag は、初期化後に唯一残るタグ。
	initialTag = "v0.0.0"
	// gitHubHost は、初期化してよいリポジトリの在るホスト。
	gitHubHost = "github.com"
	// defaultBranch は、初期化後のデフォルトブランチ。
	defaultBranch = "production"
	// releaseNoteDir は、リリースノートの置き場所。
	releaseNoteDir = ".github/release"
	// gateFile は、必須の検査にする workflow。
	gateFile = ".github/workflows/ci-gate.yaml"
	// gateSwitch は、gateFile が検査の結果を読まずに成功する間だけ在る設定。
	gateSwitch     = "READ_RESULTS"
	branchesPrefix = "refs/heads/"
	tagsPrefix     = "refs/tags/"
	branchLabel    = "❌ ブランチ 【"
	getURL         = "get-url"
	pushOption     = "--push"
	ownerAndName   = 2
	// stepsPerTag は、タグ 1 件あたりの削除手順数（ローカル + リモート）。
	stepsPerTag = 2
	// commandTimeout は、git / gh 1 コマンドあたりの上限。
	commandTimeout = 120 * time.Second
)

var (
	// managedBranches は、初期化時に用意するブランチ。
	managedBranches = []string{"develop", "staging", defaultBranch}
	// gitHubGitHosts は、git の push 先にしてよいホスト。ssh.github.com は、443 番で ssh につなぐときの名前。
	gitHubGitHosts = []string{gitHubHost, "ssh.github.com"}
	// errInitialTagExists は、初期タグが既に在り初期化してはいけないことを表す。
	errInitialTagExists = xerrors.New("があります。初期化を停止します")
	// errGateReadsNothing は、ci-gate が検査の結果を読まずに成功する設定のままであることを表す。
	errGateReadsNothing = xerrors.New("が検査の結果を読まない設定のままです。make setup-verify を実行し、変更を commit してください")
	// errBranchNotAtHead は、手元の managedBranches に HEAD と違うコミットを指すものがあることを表す。
	errBranchNotAtHead = xerrors.New("HEAD と違うコミットを指しています。" +
		"中身を確かめ、要らなければ手元のブランチを削除してから、もう一度実行してください")
	errOperationInProgress = xerrors.New("❌ merge や rebase などが途中です。終えるか取り消してから、もう一度実行してください")
	errNoCommitter         = xerrors.New("❌ タグを作る人の名前とメールアドレスが決まりません。git config で user.name と user.email を設定してください")
	errBranchHeldElsewhere = xerrors.New("を別の worktree が使っています。" +
		"その worktree で別のブランチに切り替えてから、もう一度実行してください")
	errBranchNotCreatable = xerrors.New("を作れません。" +
		"名前がぶつかるブランチか、壊れた参照を直してから、もう一度実行してください")
	errTargetOverridden = xerrors.New("❌ 環境変数 GH_REPO が在ると、gh が origin と違うリポジトリを変えることがあります。" +
		"GH_REPO を外してから、もう一度実行してください")
	errConfigOverridden = xerrors.New("❌ 環境変数 GIT_CONFIG が在ると、git の実際の設定を確かめられません。何も変えずに止めました。" +
		"GIT_CONFIG を外してから、もう一度実行してください")
	errOtherRemotes = xerrors.New("が在ると、gh が origin と違うリポジトリを変えることがあります。" +
		"git remote remove <名前> で消してから、もう一度実行してください。" +
		"消した remote は、終わった後で足し直せます。消す前に git remote -v で URL を控えてください")
	errTargetMarked = xerrors.New("❌ gh の既定が、origin と違うリポジトリになっています。" +
		"git config --unset-all remote.origin.gh-resolved で外してから、もう一度実行してください。" +
		"外しても止まるときは、git config --show-origin --get-all remote.origin.gh-resolved で、書かれている場所を確かめてください")
	errOriginSplit = xerrors.New("❌ origin の読み取り先と push 先が、違うリポジトリです。" +
		"git remote -v で確かめ、読み取り先は git remote set-url origin <URL>、" +
		"push 先は git remote set-url --push origin <URL> でそろえてから、もう一度実行してください")
	errHostUnreadable = xerrors.New("❌ origin の在るホストを確かめられません。何も変えずに止めました。" +
		"gh repo view と git remote -v と git config --show-origin --get-regexp '^(remote\\.origin|url)\\.' で" +
		"原因を確かめてください。初期化できるのは、github.com に在るリポジトリだけです")
	errHostNotGitHub = xerrors.New("❌ origin が github.com に在りません。何も変えずに止めました。" +
		"初期化できるのは、github.com に在るリポジトリだけです")
	errRewrittenTwice = xerrors.New("❌ origin の push 先に、git の URL の書き換えが二重に掛かります。何も変えずに止めました。" +
		"git config --show-origin --get-regexp '^url\\.' で確かめ、書き換えの設定を外すか、" +
		"書き換えた後の最終の URL を git remote set-url origin <URL> で書いてから、もう一度実行してください。" +
		"push 先を別に設定しているなら、git remote set-url --push origin <URL> で書いてください")
	errOriginUnreadable = xerrors.New("❌ origin の push 先を読めません。何も変えずに止めました。git ls-remote origin で原因を確かめてください")
	errOriginBlocksPush = xerrors.New("が origin に在り、push が通ると確かめられません。何も変えずに止めました。" +
		"浅い clone なら git fetch --unshallow で履歴を取ってください。" +
		"そうでなければ中身を確かめ、要らなければ origin から削除してから、もう一度実行してください")
	// errUsage は、サブコマンドが指定されていないことを表す。
	errUsage = xerrors.New("❌ usage: repo-setup <preflight|bootstrap|prune-release-notes>")
	// errUnknownSubcommand は、未知のサブコマンドが指定されたことを表す。
	errUnknownSubcommand = xerrors.New("❌ unknown subcommand (preflight / bootstrap / prune-release-notes)")
)

// step は、実行する 1 コマンド。allowFail はリモートに対象が無い場合など、
// 失敗しても続行してよい操作に付ける。
type step struct {
	name      string
	args      []string
	allowFail bool
}

// runner は、手順を実際に走らせる実行層。中止条件と手順の順序を実リポジトリを壊さずに
// 検証するための seam（scripts/README.md の Test Strategy「An irreversible step…」）。
type runner struct {
	// run は、手順を 1 つ実行する。
	run func(s step) error
	// output は、コマンドの標準出力を取り出す。
	output func(name string, args ...string) (string, error)
	// branchExists は、ローカルブランチの有無を返す。
	branchExists func(branch string) bool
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

	switch args[0] {
	case "preflight":
		return runPreflight()
	case "bootstrap":
		if err := inspectViewedHost(r); err != nil {
			return err
		}

		if err := inspectPushHosts(r); err != nil {
			return err
		}

		if err := inspectOrigin(r); err != nil {
			return err
		}

		// 認証と origin の応答を待つ間に手元が変わることがあるので、消す直前に調べる。
		if err := runPreflight(); err != nil {
			return err
		}

		if err := inspectPushHosts(r); err != nil {
			return err
		}

		return runBootstrap(r)
	case "prune-release-notes":
		return runPruneReleaseNotes()
	default:
		return errUnknownSubcommand
	}
}

// ---- 手順の組み立て（純粋） -------------------------------------------------

func (s step) String() string { return s.name + " " + strings.Join(s.args, " ") }

// parseLines は、コマンド出力を空行を除いた行の並びへ変換します。
func parseLines(out string) []string {
	lines := make([]string, 0)

	for line := range strings.SplitSeq(out, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			lines = append(lines, t)
		}
	}

	return lines
}

// tagDeletionSteps は、既存タグをローカルとリモートの両方から消す手順を返します。
// リモートに存在しないタグの削除は失敗しても続行します（ローカルにだけ在るタグは正常な状態）。
func tagDeletionSteps(tags []string) []step {
	steps := make([]step, 0, len(tags)*stepsPerTag)

	for _, tag := range tags {
		steps = append(steps,
			step{name: "git", args: []string{"tag", "-d", tag}},
			step{name: "git", args: []string{"push", "origin", ":refs/tags/" + tag}, allowFail: true},
		)
	}

	return steps
}

// initialTagSteps は、初期タグを作って push する手順を返します。
func initialTagSteps() []step {
	return []step{
		{name: "git", args: []string{"tag", "-a", initialTag, "-m", "Initial boilerplate tag"}},
		{name: "git", args: []string{"push", "origin", fullRefspec(tagsPrefix + initialTag)}},
	}
}

// branchCreationSteps は、まだ無いブランチだけを作る手順と、既存のためスキップした名前を返します。
func branchCreationSteps(existing []string) ([]step, []string) {
	have := make(map[string]bool, len(existing))
	for _, b := range existing {
		have[b] = true
	}

	steps := make([]step, 0, len(managedBranches))
	skipped := make([]string, 0)

	for _, b := range managedBranches {
		if have[b] {
			skipped = append(skipped, b)

			continue
		}

		steps = append(steps, step{name: "git", args: []string{"branch", b}})
	}

	return steps, skipped
}

// branchPushStep は、用意したブランチをまとめて push する手順を返します。
func branchPushStep() step {
	refspecs := make([]string, 0, len(managedBranches))
	for _, branch := range managedBranches {
		refspecs = append(refspecs, fullRefspec(branchesPrefix+branch))
	}

	return step{name: "git", args: append([]string{"push", "origin"}, refspecs...)}
}

// fullRefspec を使うのは、短い名前だと、同名のタグとブランチが在るときに送る元が決まらず、remote.origin.push で宛先も変わる。
func fullRefspec(ref string) string { return ref + ":" + ref }

// defaultBranchStep は、GitHub 上のデフォルトブランチを移す手順を返します。
func defaultBranchStep(repo string) step {
	return step{name: "gh", args: []string{
		"api", "--hostname", gitHubHost, "-X", "PATCH", "repos/" + repo, "-f", "default_branch=" + defaultBranch,
	}}
}

// isReleaseBranch は、初期化時に破棄してよいリリースブランチかを返します。
// 判定は前方一致ではなく部分一致（hotfix/release/... のような名前も対象に含める）。
func isReleaseBranch(name string) bool {
	return strings.Contains(name, "release/")
}

// originalBranchCleanupSteps は、初期化前に居たブランチがリリースブランチだった場合に
// それを削除する手順を返します。リリースブランチでなければ何もしません。
// リモートに未 push のブランチもあり得るため、リモート削除の失敗は許容します。
func originalBranchCleanupSteps(original string) []step {
	if !isReleaseBranch(original) {
		return nil
	}

	return []step{
		{name: "git", args: []string{"branch", "-D", original}},
		{name: "git", args: []string{"push", "origin", "--delete", original}, allowFail: true},
	}
}

// releaseNotesToDelete は、リリースノートのうち削除すべきものを返します。
func releaseNotesToDelete(entries []string) []string {
	keep := initialTag + ".md"
	targets := make([]string, 0, len(entries))

	for _, e := range entries {
		if e != keep {
			targets = append(targets, e)
		}
	}

	return targets
}

// ---- 実行 -------------------------------------------------------------------

func runPreflight() error {
	log.Printf("🔧 設定を確認中...")

	if tagExists(initialTag) {
		return xerrors.Wrap(errInitialTagExists, "❌ タグ 【"+initialTag+"】")
	}

	// タグと新しいブランチは HEAD から作る。
	committed, err := output("git", "ls-tree", "--name-only", "HEAD", "--", gateFile)
	if err != nil {
		return err
	}

	if committed != "" {
		gate, err := output("git", "show", "HEAD:"+gateFile)
		if err != nil {
			return err
		}

		if strings.Contains(gate, gateSwitch) {
			return xerrors.Wrap(errGateReadsNothing, "❌ "+gateFile)
		}
	}

	if err := inspectWorktree(); err != nil {
		return err
	}

	if err := inspectLocalBranches(); err != nil {
		return err
	}

	if err := inspectTarget(); err != nil {
		return err
	}

	log.Printf("✅ 初期化を開始します")

	return nil
}

func inspectWorktree() error {
	gitDir, err := gitDirOf(".")
	if err != nil {
		return err
	}

	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(gitDir, name)); err == nil {
			return errOperationInProgress
		}
	}

	unmerged, err := output("git", "ls-files", "--unmerged")
	if err != nil {
		return err
	}

	if unmerged != "" {
		return errOperationInProgress
	}

	if _, err := output("git", "var", "GIT_COMMITTER_IDENT"); err != nil {
		return errNoCommitter
	}

	return nil
}

// inspectTarget は、gh の相手が origin のほかになり得る設定が在れば失敗する。
// gh は、相手を指定しないと、remote の名前、ホスト、既定の印、読み取り先の URL から選ぶ。
func inspectTarget() error {
	if os.Getenv("GH_REPO") != "" {
		return errTargetOverridden
	}

	listed, err := output("git", "remote")
	if err != nil {
		return err
	}

	remotes := parseLines(listed)
	if len(remotes) == 0 {
		return nil
	}

	if others := slices.DeleteFunc(remotes, func(name string) bool { return name == "origin" }); len(others) > 0 {
		return xerrors.Wrap(errOtherRemotes, "❌ remote 【"+strings.Join(others, ", ")+"】")
	}

	mark, err := output("git", "config", "--default", "", "--get", "remote.origin.gh-resolved")
	if err != nil {
		return err
	}

	if chosen := strings.TrimSpace(mark); chosen != "" && chosen != "base" {
		return errTargetMarked
	}

	return inspectOriginURLs()
}

func inspectOriginURLs() error {
	fetchURL, err := originURLs()
	if err != nil {
		return err
	}

	pushURLs, err := originURLs(pushOption, "--all")
	if err != nil {
		return err
	}

	target := repositoryOf(strings.TrimSpace(fetchURL))

	for _, destination := range parseLines(pushURLs) {
		if !strings.EqualFold(repositoryOf(destination), target) {
			return errOriginSplit
		}
	}

	return nil
}

func originURLs(options ...string) (string, error) {
	return output("git", slices.Concat([]string{"remote", getURL}, options, []string{"origin"})...)
}

// repositoryOf は、remote の URL の「所有者/名前」を返す。同じリポジトリでも、ホストの書き方は接続の方式で変わる。
func repositoryOf(address string) string {
	path := strings.TrimSuffix(strings.TrimRight(address, "/"), ".git")
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == ':' })

	return strings.Join(parts[max(0, len(parts)-ownerAndName):], "/")
}

func gitDirOf(worktree string) (string, error) {
	dir, err := output("git", "-C", worktree, "rev-parse", "--absolute-git-dir")

	return strings.TrimSpace(dir), err
}

func inspectLocalBranches() error {
	stale, err := branchesNotAtHead()
	if err != nil {
		return err
	}

	if len(stale) > 0 {
		return xerrors.Wrap(errBranchNotAtHead, branchLabel+strings.Join(stale, ", ")+"】")
	}

	current, err := output("git", "branch", "--show-current")
	if err != nil {
		return err
	}

	needed := []string{defaultBranch}
	if original := strings.TrimSpace(current); isReleaseBranch(original) {
		needed = append(needed, original)
	}

	for _, branch := range needed {
		holder, err := otherWorktreeOf(branch)
		if err != nil {
			return err
		}

		if holder != "" {
			return xerrors.Wrap(errBranchHeldElsewhere, branchLabel+branch+"】（"+holder+"）")
		}
	}

	for _, branch := range managedBranches {
		if branchExists(branch) {
			continue
		}

		if err := tryCreateBranch(branch); err != nil {
			return err
		}
	}

	return nil
}

// otherWorktreeOf は、branch を使っている別の worktree の場所を返す。
func otherWorktreeOf(branch string) (string, error) {
	own, err := gitDirOf(".")
	if err != nil {
		return "", err
	}

	list, err := output("git", "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}

	for entry := range strings.SplitSeq(list, "\n\n") {
		attributes := parseLines(entry)
		if len(attributes) == 0 || slices.Contains(attributes, "bare") {
			continue
		}

		path := strings.TrimPrefix(attributes[0], "worktree ")

		// 場所が消えた worktree も、git は使用中とみなす。
		gitDir, err := gitDirOf(path)
		if err == nil && gitDir == own {
			continue
		}

		if slices.Contains(attributes, "branch refs/heads/"+branch) || (err == nil && operatesOn(gitDir, branch)) {
			return path, nil
		}
	}

	return "", nil
}

// operatesOn は、gitDir の worktree が branch を rebase か bisect の途中かを返す。
// 途中の間は HEAD がブランチから離れ、worktree の一覧に名前が出ない。
func operatesOn(gitDir, branch string) bool {
	for _, name := range []string{"rebase-merge/head-name", "rebase-apply/head-name", "BISECT_START"} {
		content, err := os.ReadFile(filepath.Join(gitDir, name)) //nolint:gosec // git が返したディレクトリの下の固定の名前
		if err == nil && strings.TrimPrefix(strings.TrimSpace(string(content)), branchesPrefix) == branch {
			return true
		}
	}

	return false
}

// tryCreateBranch は、branch を作れるかを git に確かめさせる。
// 取り消しても参照のフックは走るので、フックのディレクトリを外して呼ぶ。
func tryCreateBranch(branch string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader("start\ncreate refs/heads/" + branch + " HEAD\nprepare\nabort\n")

	var reason strings.Builder

	cmd.Stderr = &reason

	if err := cmd.Run(); err != nil {
		return xerrors.Wrap(errBranchNotCreatable, branchLabel+branch+"】（"+strings.TrimSpace(reason.String())+"）")
	}

	return nil
}

func branchesNotAtHead() ([]string, error) {
	refs, err := output("git", "for-each-ref", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads")
	if err != nil {
		return nil, err
	}

	head, err := output("git", "rev-parse", "HEAD^{commit}")
	if err != nil {
		return nil, err
	}

	stale := make([]string, 0)

	for _, line := range parseLines(refs) {
		branch, tip, _ := strings.Cut(line, " ")
		if slices.Contains(managedBranches, branch) && tip != strings.TrimSpace(head) {
			stale = append(stale, branch)
		}
	}

	return stale, nil
}

func runBootstrap(r runner) error {
	if err := resetTags(r); err != nil {
		return err
	}

	if err := createBranches(r); err != nil {
		return err
	}

	return moveDefaultBranch(r)
}

// inspectViewedHost は、gh が見る origin が github.com に無ければ失敗する。
func inspectViewedHost(r runner) error {
	viewed, err := r.output("gh", "repo", "view", "--json", "url", "-q", ".url")
	if err != nil {
		return errHostUnreadable
	}

	repository, err := url.Parse(strings.TrimSpace(viewed))
	if err != nil {
		return errHostUnreadable
	}

	if !strings.EqualFold(repository.Hostname(), gitHubHost) {
		return errHostNotGitHub
	}

	return nil
}

// inspectOriginConfig は、接続先を URL から確かめられなくする設定が在れば失敗する。
func inspectOriginConfig(r runner) error {
	// GIT_CONFIG が在ると、git config だけがそのファイルを読み、git push は実際の設定を使う。
	if os.Getenv("GIT_CONFIG") != "" {
		return errConfigOverridden
	}

	settings, err := r.output("git", "config", "--null", "--list")
	if err != nil {
		return errOriginUnreadable
	}

	for setting := range strings.SplitSeq(settings, "\x00") {
		key, value, _ := strings.Cut(setting, "\n")

		// remote.origin.vcs が在ると、値が何でも、git は URL に関わらず別のコマンドに接続を任せる。
		if key == "remote.origin.vcs" {
			return errHostUnreadable
		}

		// git は URL を 1 行に 1 つずつ出すので、改行を含む URL は 2 つの宛先に見える。
		if decidesDestination(key) && strings.ContainsFunc(key+value, unicode.IsControl) {
			return errHostUnreadable
		}
	}

	return nil
}

// decidesDestination は、git の設定 key が origin の接続先を決めるかを返す。
func decidesDestination(key string) bool {
	switch key {
	case "remote.origin.url", "remote.origin.pushurl":
		return true
	default:
		return strings.HasPrefix(key, "url.") &&
			(strings.HasSuffix(key, ".insteadof") || strings.HasSuffix(key, ".pushinsteadof"))
	}
}

// inspectPushHosts は、origin の push 先のホストが、どれも gitHubGitHosts に含まれることを確かめる。手元のパスは通す。
func inspectPushHosts(r runner) error {
	if err := inspectOriginConfig(r); err != nil {
		return err
	}

	destinations, err := r.output("git", "remote", getURL, pushOption, "--all", "origin")
	if err != nil {
		return errOriginUnreadable
	}

	for destination := range strings.SplitSeq(strings.TrimSuffix(destinations, "\n"), "\n") {
		if err := inspectPushHost(r, destination); err != nil {
			return err
		}
	}

	return nil
}

func inspectPushHost(r runner, destination string) error {
	if destination == "" || strings.TrimSpace(destination) != destination {
		return errHostUnreadable
	}

	// destination は書き換え済みで、origin を調べる git ls-remote に渡すと、もう一度書き換えの対象になる。
	// --get-url は、書き換えた結果を出すだけで接続しない。
	queried, err := r.output("git", "ls-remote", "--get-url", "--", destination)
	if err != nil {
		return errOriginUnreadable
	}

	if strings.TrimSuffix(queried, "\n") != destination {
		return errRewrittenTwice
	}

	host, err := hostOf(r, destination)
	if err != nil {
		return err
	}

	if host != "" && !slices.Contains(gitHubGitHosts, strings.ToLower(host)) {
		return errHostNotGitHub
	}

	return nil
}

// hostOf は、git の宛先 destination が実際につなぐホストを返す。手元のパスなら空を返し、接続先の決まり方を
// 知らない形なら失敗する。失敗の文に destination を入れない。資格情報を含むことがある。
func hostOf(r runner, destination string) (string, error) {
	// git は、最初のコロンより前にスラッシュが在れば、手元のパスとして読む。
	head, rest, found := strings.Cut(destination, ":")
	if !found || strings.Contains(head, "/") {
		return "", nil
	}

	// <名前>::<宛先> の形では、git は名前の付いた別のコマンドに接続を任せる。
	if strings.HasPrefix(rest, ":") {
		return "", errHostUnreadable
	}

	if !strings.HasPrefix(rest, "//") {
		return sshHostOf(r, head, "")
	}

	parsed, err := url.Parse(destination)
	if err != nil {
		return "", errHostUnreadable
	}

	// git は方式の大文字と小文字を区別し、小文字でない方式を別のコマンドに任せる。
	switch head {
	case "file":
		return "", nil
	case "https", "http":
		if parsed.Hostname() == "" {
			return "", errHostUnreadable
		}

		return parsed.Hostname(), nil
	case "ssh", "git+ssh", "ssh+git":
		login := parsed.Hostname()
		if user := parsed.User.Username(); user != "" {
			login = user + "@" + login
		}

		return sshHostOf(r, login, parsed.Port())
	default:
		return "", errHostUnreadable
	}
}

// sshHostOf は、login（ホストか、ユーザー名@ホスト）へつなぐときに、ssh の設定が決めるホストを返す。
// 接続はしない。
func sshHostOf(r runner, login, port string) (string, error) {
	args := []string{"-G"}
	if port != "" {
		args = append(args, "-p", port)
	}

	settings, err := r.output("ssh", append(args, "--", login)...)
	if err != nil {
		return "", errHostUnreadable
	}

	for _, line := range parseLines(settings) {
		if host, found := strings.CutPrefix(line, "hostname "); found {
			return host, nil
		}
	}

	return "", errHostUnreadable
}

// inspectOrigin は、履歴か名前のせいで push が拒まれると見込むブランチとタグが origin に在れば、名前を挙げて失敗する。
func inspectOrigin(r runner) error {
	// push の宛先は、読み取りの宛先と違うことも、複数あることもある。
	urls, err := r.output("git", "remote", getURL, pushOption, "--all", "origin")
	if err != nil {
		return errOriginUnreadable
	}

	blocking := make([]string, 0)

	for _, destination := range parseLines(urls) {
		refs, err := r.output("git", "ls-remote", "--refs", destination,
			branchesPrefix+"*", tagsPrefix+initialTag, tagsPrefix+initialTag+"/*")
		if err != nil {
			// 元の失敗の文は URL を含み、URL は資格情報を含むことがある。
			return errOriginUnreadable
		}

		for _, line := range parseLines(refs) {
			tip, ref, _ := strings.Cut(line, "\t")
			if blocksPush(r, ref, tip) && !slices.Contains(blocking, ref) {
				blocking = append(blocking, ref)
			}
		}
	}

	if len(blocking) > 0 {
		return xerrors.Wrap(errOriginBlocksPush, "❌ 【"+strings.Join(blocking, ", ")+"】")
	}

	return nil
}

// blocksPush は、先端が tip の origin の参照が、初期タグか managedBranches の push を拒ませると見込むかを返す。
func blocksPush(r runner, ref, tip string) bool {
	if ref == tagsPrefix+initialTag {
		return true
	}

	if strings.HasPrefix(ref, tagsPrefix+initialTag+"/") {
		// 手元にも在るタグは、resetTags が origin からも消そうとする。
		listed, err := r.output("git", "for-each-ref", "--format=%(refname)", ref)

		return err != nil || !slices.Contains(parseLines(listed), ref)
	}

	for _, managed := range managedBranches {
		if strings.HasPrefix(ref, branchesPrefix+managed+"/") {
			return true
		}

		if ref == branchesPrefix+managed {
			_, err := r.output("git", "merge-base", "--is-ancestor", tip, "HEAD")

			return err != nil
		}
	}

	return false
}

func resetTags(r runner) error {
	log.Printf("🔧 タグの初期化を開始します...")

	out, err := r.output("git", "tag")
	if err != nil {
		return err
	}

	tags := parseLines(out)
	if len(tags) == 0 {
		log.Printf("🟡 削除対象のタグが存在しません。")
	} else {
		if err := r.runAll(tagDeletionSteps(tags)); err != nil {
			return err
		}

		log.Printf("🧹 すべてのタグを削除しました。")
	}

	log.Printf("✅ タグの初期化を終了します。")
	log.Printf("🔧 %s のタグ打ちを開始します...", initialTag)

	if err := r.runAll(initialTagSteps()); err != nil {
		return err
	}

	log.Printf("✅ %s のタグ打ちが完了しました。", initialTag)

	return nil
}

func createBranches(r runner) error {
	log.Printf("🔧 ブランチ作成を開始します...")

	existing := make([]string, 0, len(managedBranches))

	for _, b := range managedBranches {
		if r.branchExists(b) {
			existing = append(existing, b)
		}
	}

	steps, skipped := branchCreationSteps(existing)

	for _, b := range skipped {
		log.Printf("🟡 ブランチ 【%s】 は既に存在します。作成処理をスキップします。", b)
	}

	if err := r.runAll(steps); err != nil {
		return err
	}

	if err := r.run(branchPushStep()); err != nil {
		return err
	}

	log.Printf("✅ ブランチの作成を終了します。")

	return nil
}

func moveDefaultBranch(r runner) error {
	log.Printf("🔧 デフォルトブランチの設定を開始します...")

	repo, err := r.output("gh", "repo", "view", "--json", "name,owner", "-q", `.owner.login + "/" + .name`)
	if err != nil {
		return err
	}

	if err := r.run(defaultBranchStep(strings.TrimSpace(repo))); err != nil {
		return err
	}

	if err := r.run(step{name: "git", args: []string{"fetch", "--prune", "origin"}}); err != nil {
		return err
	}

	// 元居たブランチ名は switch する前に控える。
	original, err := r.output("git", "branch", "--show-current")
	if err != nil {
		return err
	}

	if err := r.run(step{name: "git", args: []string{"switch", defaultBranch}}); err != nil {
		return err
	}

	if err := r.runAll(originalBranchCleanupSteps(strings.TrimSpace(original))); err != nil {
		return err
	}

	log.Printf("✅ デフォルトブランチの設定を終了します。")

	return nil
}

func runPruneReleaseNotes() error {
	log.Printf("🔧 リリースノートの初期化を開始します...")

	entries, err := os.ReadDir(releaseNoteDir)
	if err != nil {
		if os.IsNotExist(err) {
			log.Printf("🟡 %s ディレクトリが存在しないためスキップします。", releaseNoteDir)

			return nil
		}

		return xerrors.Wrap(err, "failed to read "+releaseNoteDir)
	}

	names := make([]string, 0, len(entries))

	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}

	for _, name := range releaseNotesToDelete(names) {
		if err := os.Remove(filepath.Join(releaseNoteDir, name)); err != nil {
			return xerrors.Wrap(err, "failed to remove "+name)
		}
	}

	log.Printf("🧹 %s.md 以外のリリースノートを削除しました。", initialTag)
	log.Printf("✅ リリースノートの初期化を終了します。")

	return nil
}

// ---- コマンド実行 -----------------------------------------------------------

// hostRunner は、ホストの git / gh を実際に起動する実行器を返します。
func hostRunner() runner {
	return runner{run: run, output: output, branchExists: branchExists}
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

func tagExists(tag string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	//nolint:gosec // tag は本ファイル内の定数
	return exec.CommandContext(ctx, "git", "show-ref", "--verify", "--quiet", tagsPrefix+tag).Run() == nil
}

func branchExists(branch string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	//nolint:gosec // branch は managedBranches の要素
	return exec.CommandContext(ctx, "git", "show-ref", "--verify", "--quiet", branchesPrefix+branch).Run() == nil
}

func run(s step) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, s.name, s.args...) //nolint:gosec // 引数は本ファイル内で組み立てた固定手順
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil && !s.allowFail {
		return xerrors.Wrap(err, "failed: "+s.String())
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
