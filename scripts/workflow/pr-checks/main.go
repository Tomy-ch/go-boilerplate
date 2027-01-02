// Package main は pull request で起動する検査の起動条件を SSOT から生成・検証し、その結果を確かめるツール。
//
//	apply:       .github/settings/checks.json を元に各 workflow の on.pull_request を書き換える。
//	gate:        PR で走るべき検査がすべて成功するまで待つ（ci-gate.yaml 用）。
//	line-start:  いまのブランチの先端で、入力で絞らない検査を手動で起こす。
//	line-status: 同じ先端での結果を表に出し、成功していない検査があれば非ゼロ終了する。
//	verdict:     手元から、1 つの PR の検査を待たずに 1 回だけ判定し、通れば head の SHA を標準出力に書く。
//	check:       apply と同じ判定を書き換えなしで行い、ドリフトがあれば非ゼロ終了する（CI / hook 用）。
//
// 外部 module を取得できないときも動くよう、標準ライブラリだけで書いています。pkg/xerrors は外部 module に
// 依存するため使いません。
//
// 詳細は .github/workflows/README.md の Pull Request Triggers 節を参照。
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	declarationFile = ".github/settings/checks.json"
	workflowDir     = ".github/workflows"
	gateFile        = "ci-gate.yaml"
	filePerm        = 0o600
)

const (
	errUsage             checkError = "usage: pr-checks <apply|check|gate|line-start|line-status|verdict <PR の番号>>"
	errNoWorkflow        checkError = "workflow が 1 本も見つかりません"
	errDrift             checkError = "起動条件が宣言からずれています"
	errNotDeclared       checkError = "宣言の無い検査があります"
	errWorkflowGone      checkError = "対応する workflow の無い宣言があります"
	errSyntax            checkError = "宣言を解釈できません"
	errDuplicate         checkError = "宣言に重複があります"
	errCondition         checkError = "宣言の起動条件が不正です"
	errPattern           checkError = "解釈できないパターンです"
	errTriggerForm       checkError = "pull_request の書き方が想定外です"
	errTriggerKey        checkError = "pull_request に使えないキーがあります"
	errSelfUnwatched     checkError = "paths が自分の workflow に当たりません"
	errMiseUnwatched     checkError = "setup-mise を使う検査の paths が mise の設定に当たりません"
	errPathGone          checkError = "宣言の path が実在しません"
	errJobForm           checkError = "job の書き方を読み取れません（字下げは 2 と 4 にし、if は 1 行で書いてください）"
	errJobSkipped        checkError = "pull request で飛ばされうる job があります"
	errJobElsewhere      checkError = "pull request で決して走らない job が、ほかの job を待っていません"
	errJobUnread         checkError = "中を確かめられない workflow を呼び出しています"
	errJobTolerant       checkError = "失敗しても成功になる job があります"
	errSkipUnused        checkError = "要らない skippableJobs があります"
	errConcurrency       checkError = "古い run を取り消す concurrency がありません（group に ${{ github.ref }} を入れ、cancel-in-progress を true にしてください）"
	errGit               checkError = "git の読み取りに失敗しました"
	errAPI               checkError = "GitHub API の応答が不正です"
	errRunList           checkError = "workflow run の一覧がそろいません"
	errRateLimit         checkError = "API の上限の回復を待つと、判定の期限を過ぎます"
	errMergeCommit       checkError = "merge commit の第 2 の親が PR の head と違います"
	errNoDeclaration     checkError = "base にも PR にも宣言がありません"
	errNotRemovable      checkError = "base の宣言に removable の無い検査の workflow が消えています"
	errBaseChangeUnknown checkError = "base の変更を PR の履歴で確かめられませんでした（この job を再実行してください）"
	errPullRequestMoved  checkError = "判定の間に PR の head か base が変わりました"
	errNotFinished       checkError = "期限までに判定できませんでした"
	errNotSucceeded      checkError = "成功を確認できない検査があります"
	errLogin             checkError = "GitHub の認証を読めません（gh auth login をしてください）"
	errRepository        checkError = "origin の URL を github.com のリポジトリとして読めません"
	errNotAtTip          checkError = "手元の HEAD が origin の同じ名前のブランチの先端と違います"
	errNotDispatchable   checkError = "workflow_dispatch の無い検査があります（足すか、宣言の skipUnfilteredRun に外す理由を書いてください）"
	errNoLineCheck       checkError = "起こす対象の検査が 1 本もありません"
	errNotStarted        checkError = "途中で止めたので、まだ起こしていない検査があります（少し待って make line-checks-start をやり直してください）"
	errLineNotReady      checkError = "この先端で成功していない検査があります"
	errPullNumber        checkError = "PR=<番号> を指定してください"
	errNotOpen           checkError = "開いている pull request ではありません"
	errPullRequest       checkError = "pull request の値が欠けています"
	errHistory           checkError = "pull request の履歴を読めません"
	errBaseGone          checkError = "base のブランチが origin にありません"
	errMergeTree         checkError = "merge した後の木を作れません（base と競合しているか、git が 2.38 より古い）"
)

type checkError string

type detailError struct {
	kind   error
	detail string
}

type problemsError []error

func (e checkError) Error() string {
	return string(e)
}

func (e *detailError) Error() string {
	return e.kind.Error() + ": " + e.detail
}

func (e *detailError) Unwrap() error {
	return e.kind
}

func (e problemsError) Error() string {
	messages := make([]string, 0, len(e))
	for _, problem := range e {
		messages = append(messages, problem.Error())
	}
	return strings.Join(messages, "\n")
}

func (e problemsError) Unwrap() []error {
	return e
}

func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], os.Getwd); err != nil {
		log.Fatalf("❌ %v", err)
	}
}

func run(args []string, wd func() (string, error)) error {
	ctx, wall := context.Background(), clock{now: time.Now, sleep: time.Sleep}
	if command, number, ok := strings.Cut(strings.Join(args, " "), " "); ok && command == verdictCommand {
		return runVerdict(ctx, number, os.Stdout, runGit, ghToken, wall, defaultAPIURL)
	}
	if len(args) != 1 {
		return errUsage
	}
	root, err := wd()
	if err != nil {
		return err
	}
	switch args[0] {
	case "apply":
		return applyOrCheck(root, false)
	case "check":
		return applyOrCheck(root, true)
	case "gate":
		return runGate(ctx, os.Getenv, runGit, wall)
	case lineStart, lineStatus:
		return runLine(ctx, args[0], runGit, ghToken, wall, defaultAPIURL)
	default:
		return errUsage
	}
}

func applyOrCheck(root string, dryRun bool) error {
	raw, err := os.ReadFile(filepath.Join(root, declarationFile)) //nolint:gosec // path is cwd + literal filename
	if err != nil {
		return err
	}
	decls, err := parseDeclarations(string(raw))
	if err != nil {
		return err
	}
	workflows, err := loadWorkflows(root)
	if err != nil {
		return err
	}

	changed, problems := decls.plan(workflows)
	problems = slices.Concat(problems, decls.undispatchable(workflows),
		decls.inspectPaths(os.DirFS(root)), decls.inspectJobs(workflows))
	if dryRun {
		for _, w := range changed {
			problems = append(problems, &detailError{errDrift, w.name + "（make pr-checks-apply してコミットしてください）"})
		}
	}
	if len(problems) > 0 {
		return problemsError(problems)
	}
	if dryRun {
		log.Printf("✅ 検査 %d 本の起動条件が %s 通りです", len(decls.names), declarationFile)
		return nil
	}
	return writeWorkflows(changed)
}

func loadWorkflows(root string) ([]workflow, error) {
	entries, err := os.ReadDir(filepath.Join(root, workflowDir))
	if err != nil {
		return nil, err
	}
	workflows := make([]workflow, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !slices.Contains([]string{".yaml", ".yml"}, filepath.Ext(entry.Name())) {
			continue
		}
		path := filepath.Join(root, workflowDir, entry.Name())
		data, err := os.ReadFile(path) //nolint:gosec // path from the workflow directory listing
		if err != nil {
			return nil, err
		}
		workflows = append(workflows, workflow{name: entry.Name(), path: path, lines: strings.Split(string(data), "\n")})
	}
	if len(workflows) == 0 {
		return nil, &detailError{errNoWorkflow, workflowDir}
	}
	return workflows, nil
}

func writeWorkflows(workflows []workflow) error {
	for _, w := range workflows {
		if err := os.WriteFile(w.path, []byte(strings.Join(w.lines, "\n")), filePerm); err != nil {
			return err
		}
		log.Printf("  updated %s", w.name)
	}
	log.Printf("✅ %d ファイルへ反映しました", len(workflows))
	return nil
}
