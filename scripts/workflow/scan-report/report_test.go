// Package scanreport は、検査の結果を issue に写す workflow の script を、GitHub の API を差し替えて動かして確かめる。
//
// 対象は scan-issue-report.yaml と tool-outdated-report.yaml。どちらも script を workflow の中に持つので、
// このパッケージに production code は無い。
package scanreport

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/scripts/lib/workflow"
)

const (
	root = "../../.."

	scanReport = ".github/workflows/scan-issue-report.yaml"
	toolReport = ".github/workflows/tool-outdated-report.yaml"

	githubScript   = "actions/github-script@"
	uploadArtifact = "actions/upload-artifact@"

	scanMarker = "<!-- scan-issue-report -->"
	toolMarker = "<!-- tool-outdated-report -->"
	toolTitle  = "Tool Version Report: 窓を満たす更新があります"
	titleHead  = "Code Scan Report: "

	bot    = "github-actions[bot]"
	branch = "release/v1.0.0"

	resultFile = "scan-result.json"
	success    = "success"
	failure    = "failure"

	// requireNodeEnv を立てた実行では、node が無いときに飛ばさず落とす。
	requireNodeEnv = "REQUIRE_NODE"

	// harness は、標準入力の JSON にある script を actions/github-script と同じ引数で動かし、
	// 書き込みの呼び出しと、失敗と警告の文を書き出す。用意していない API を呼ぶと失敗する。
	harness = `const input = JSON.parse(require("node:fs").readFileSync(0, "utf8"));
const calls = [];
const warnings = [];
let failed = "";
const page = (data) => async () => ({ data });
const write = (op) => async (call) => {
  if (input.failOn && input.failOn === (call.title ?? call.issue_number)) throw new Error("API error");
  calls.push({ op: call.state === "closed" ? "close" : op, number: call.issue_number, title: call.title, body: call.body });
};
const github = {
  paginate: async (method, params) => (await method(params)).data,
  rest: {
    actions: {
      listWorkflowRuns: page({ workflow_runs: input.runs ?? [] }),
      listWorkflowRunArtifacts: async ({ run_id }) => ({ data: (input.artifacts ?? []).filter(({ run = 1 }) => run === run_id) }),
    },
    codeScanning: { listAlertsForRepo: page(input.alerts ?? []) },
    issues: {
      listForRepo: page(input.issues ?? []),
      create: write("create"), update: write("update"), createComment: write("comment"),
    },
  },
};
const context = {
  repo: input.repository ?? { owner: "owner", repo: "project" }, serverUrl: "https://github.com", runId: 1,
  workflow: "Tool Version Report", payload: input.payload ?? {},
};
const core = { setFailed: (message) => { failed = message; }, warning: (message) => warnings.push(message), info: () => {} };
const byId = new Map((input.artifacts ?? []).map((artifact) => [String(artifact.id), artifact.files]));
const idOf = (text) => /(\d+)(?:\.zip|\/zip)$/.exec(text)[1];
const execFileSync = (command, args, options = {}) => {
  if (command === "go") return require("node:child_process").execFileSync(command, args, options);
  const text = command === "gh" ? "zip" + idOf(args[1])
    : args[0] === "-Z1" ? Object.keys(byId.get(idOf(args[1]))).join("\n")
    : byId.get(idOf(args[1]))[args[2]];
  if (Buffer.byteLength(text) > (options.maxBuffer ?? 1024 * 1024)) throw Object.assign(new Error("spawnSync"), { code: "ENOBUFS" });
  return text;
};
const load = (name) => name === "child_process" ? { execFileSync } : require(name);
const AsyncFunction = (async () => {}).constructor;
new AsyncFunction("github", "context", "core", "require", input.script)(github, context, core, load)
  .then(() => console.log(JSON.stringify({ calls, failed, warnings })));`
)

var (
	targetRe  = regexp.MustCompile(`\{ name: '[^']+', artifact: '([^']+)', file: '([^']+)'`)
	entryRe   = regexp.MustCompile(`(?m)^  '([^']+)': \[`)
	matrixRef = "${{ matrix.workspace }}"
)

type (
	object map[string]any

	call struct {
		Op     string `json:"op"`
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
	}

	outcome struct {
		Calls    []call   `json:"calls"`
		Failed   string   `json:"failed"`
		Warnings []string `json:"warnings"`
	}

	target struct {
		scan, artifact, file string
	}

	upload struct {
		name  string
		paths []string
	}
)

func (o outcome) ops() []string {
	ops := make([]string, 0, len(o.Calls))
	for _, c := range o.Calls {
		ops = append(ops, c.Op)
	}

	return ops
}

func readWorkflow(t *testing.T, rel string) workflow.File {
	t.Helper()

	source, err := workflow.ReadFile(root, rel)
	require.NoError(t, err)
	file, err := workflow.Parse(rel, string(source))
	require.NoError(t, err)

	return file
}

func scriptOf(t *testing.T, file workflow.File) string {
	t.Helper()

	for _, job := range file.Jobs {
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Field("uses").Text(), githubScript) {
				return step.Field("with").Field("script").Text()
			}
		}
	}
	require.Fail(t, "script が見つからない", file.Path)

	return ""
}

func play(t *testing.T, rel string, input object, env ...string) outcome {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil && os.Getenv(requireNodeEnv) == "" {
		t.Skip("workflow の script を動かす node が無い")
	}
	require.NoError(t, err)

	input["script"] = scriptOf(t, readWorkflow(t, rel))
	encoded, err := json.Marshal(input)
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tool-outdated.md"), []byte("更新の一覧"), 0o600))

	var stderr bytes.Buffer
	cmd := exec.CommandContext(context.Background(), node, "-e", harness) //nolint:gosec // G204: 引数はテストの中で決めた値のみ
	cmd.Dir = dir
	if rel == scanReport {
		cmd.Dir = root
	}
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = bytes.NewReader(encoded)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, stderr.String())

	var got outcome
	require.NoError(t, json.Unmarshal(out, &got))

	return got
}

func scanInput(scan, conclusion string, artifacts ...object) object {
	return object{
		"artifacts": artifacts,
		"payload": object{
			"workflow": object{"name": scan},
			"workflow_run": object{
				"id": 1, "name": scan, "workflow_id": 7, "event": "schedule", "run_number": 10, "conclusion": conclusion,
				"head_branch": branch, "head_sha": "0123456789abcdef", "html_url": "https://github.com/owner/project/actions/runs/1",
			},
		},
	}
}

func artifact(id int, name string, files map[string]string) object {
	return object{"id": id, "name": name, "files": files}
}

func grype(sarif string) object {
	return artifact(1, "grype", map[string]string{"grype.sarif": sarif})
}

// sarifOf は、規則 quiet（既定 note）・loud（既定 error）・plain（既定なし）を持つ SARIF を返す。
func sarifOf(t *testing.T, results ...object) string {
	t.Helper()

	return sarifWithDriver(t, "", results...)
}

func sarifWithDriver(t *testing.T, driver string, results ...object) string {
	t.Helper()

	encoded, err := json.Marshal(object{"runs": []object{{
		"tool": object{"driver": object{"name": driver, "rules": []object{
			{"id": "quiet", "defaultConfiguration": object{"level": "note"}},
			{"id": "loud", "defaultConfiguration": object{"level": "error"}},
			{"id": "plain"},
		}}},
		"results": append([]object{}, results...),
	}}})
	require.NoError(t, err)

	return string(encoded)
}

func finding(ruleID, level, message string) object {
	result := object{"ruleId": ruleID, "message": object{"text": message}}
	if level != "" {
		result["level"] = level
	}

	return result
}

func locatedFinding(ruleID, message, uri string) object {
	result := finding(ruleID, "error", message)
	result["locations"] = []object{{"physicalLocation": object{"artifactLocation": object{"uri": uri}}}}

	return result
}

func report(number int, title, marker string) object {
	return object{"number": number, "title": title, "body": marker + "\n本文", "user": object{"login": bot}}
}

func grypeReport() object {
	return report(5, titleHead+"Grype Scan", scanMarker)
}

// requireRegistered は、scan を撤去したリポジトリで、そのテストを飛ばす。
func requireRegistered(t *testing.T, scan string) {
	t.Helper()

	if !strings.Contains(scriptOf(t, readWorkflow(t, scanReport)), "'"+scan+"': [") {
		t.Skip(scan + " は、このリポジトリから撤去されている")
	}
}

// assertCountOnly は、scan の成果物 name にある件数だけが issue に載ることを確かめる。
func assertCountOnly(t *testing.T, scan, name string) {
	t.Helper()

	got := play(t, scanReport, scanInput(scan, success, artifact(1, name, map[string]string{
		resultFile: `{"count": 3}`, name + "-summary.md": "- [detector] secret.txt:1",
	})))

	require.Equal(t, []string{"create"}, got.ops())
	assert.Contains(t, got.Calls[0].Body, "検出: **3**")
	assert.NotContains(t, got.Calls[0].Body, "secret.txt")
}

// assertUnknown は、確認できない結果を、報告が無ければ起票し、開いていれば閉じずにコメントすることを確かめる。
func assertUnknown(t *testing.T, scan string, input object) {
	t.Helper()

	got := play(t, scanReport, input)
	require.Equal(t, []string{"create"}, got.ops())
	assert.Contains(t, got.Calls[0].Body, "検出の有無を確認できません")

	input["issues"] = []object{report(5, titleHead+scan, scanMarker)}
	got = play(t, scanReport, input)
	require.Equal(t, []string{"comment"}, got.ops())
	assert.Contains(t, got.Calls[0].Body, "開いたままにします")
}

func Test_scanIssueReport_acceptedScorecardFindings(t *testing.T) {
	t.Parallel()

	const (
		scan        = "OpenSSF Scorecard"
		scope       = "no file associated with this alert"
		remediation = "\nClick Remediation section below to solve this issue"
		protection  = "score is 3: branch protection is not maximal on development and all release branches:"
		approval    = "\nWarn: branch 'release/v3.0.0' does not require approvers"
	)

	accepted := []object{
		locatedFinding("BranchProtectionID", protection+approval+remediation, scope),
		locatedFinding("CodeReviewID", "score is 0: Found 0/8 approved changesets -- score normalized to 0"+remediation, scope),
		locatedFinding("CIIBestPracticesID", "score is 0: no effort to earn an OpenSSF best practices badge detected"+remediation, scope),
	}

	newInput := func(t *testing.T, results ...object) object {
		t.Helper()

		input := scanInput(scan, success, artifact(1, "scorecard", map[string]string{
			"scorecard.sarif": sarifWithDriver(t, "Scorecard", results...),
		}))
		input["repository"] = object{"owner": "CompBaseline", "repo": "go-boilerplate"}
		input["issues"] = []object{report(2344, titleHead+scan, scanMarker)}

		return input
	}

	t.Run("既知の3件だけなら既存の報告を閉じる", func(t *testing.T) {
		t.Parallel()

		got := play(t, scanReport, newInput(t, accepted...))
		assert.Equal(t, []string{"comment", "close"}, got.ops())
		assert.Empty(t, got.Failed)
	})

	t.Run("別の指摘と同じ規則の新しい警告は報告する", func(t *testing.T) {
		t.Parallel()

		results := append([]object{}, accepted...)
		results = append(results,
			locatedFinding("VulnerabilitiesID", "新しい指摘", scope),
			locatedFinding("BranchProtectionID", protection+approval+"\nWarn: new branch protection concern"+remediation, scope),
		)
		got := play(t, scanReport, newInput(t, results...))
		require.Equal(t, []string{"update"}, got.ops())
		assert.Contains(t, got.Calls[0].Body, "エラー: **2**")
		assert.Contains(t, got.Calls[0].Body, "[VulnerabilitiesID]")
		assert.Contains(t, got.Calls[0].Body, "new branch protection concern")
	})

	t.Run("派生リポジトリでは例外を適用しない", func(t *testing.T) {
		t.Parallel()

		input := newInput(t, accepted...)
		input["repository"] = object{"owner": "another-owner", "repo": "go-boilerplate"}
		got := play(t, scanReport, input)
		require.Equal(t, []string{"update"}, got.ops())
		assert.Contains(t, got.Calls[0].Body, "エラー: **3**")
	})
}

func Test_scanIssueReport_acceptedBearerFinding(t *testing.T) {
	t.Parallel()

	const (
		scan        = "Bearer Scan"
		rule        = "go_gosec_leak_pprof_endpoint"
		message     = "Usage of active debug code (pprof enabled)"
		uri         = "internal/cli/server/metrics.go"
		fingerprint = "2df20a0401f6ba16da53038dd68118ad_0"
	)

	requireRegistered(t, scan)

	for _, tc := range []struct {
		name, uri, fingerprint string
		want                   []string
	}{
		{"既知の検出だけなら報告を閉じる", uri, fingerprint, []string{"comment", "close"}},
		{"同じ規則でも別ファイルの検出は報告する", "internal/cli/server/other.go", fingerprint, []string{"update"}},
		{"同じファイルでも別の指摘は報告する", uri, "another-finding", []string{"update"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			result := locatedFinding(rule, message, tc.uri)
			result["partialFingerprints"] = object{"primaryLocationLineHash": tc.fingerprint}
			input := scanInput(scan, success, artifact(1, "bearer", map[string]string{
				"bearer.sarif": sarifWithDriver(t, "Bearer", result),
			}))
			input["repository"] = object{"owner": "CompBaseline", "repo": "go-boilerplate"}
			input["issues"] = []object{report(2376, titleHead+scan, scanMarker)}
			assert.Equal(t, tc.want, play(t, scanReport, input).ops())
		})
	}
}

func Test_scanIssueReport_script(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("SARIF の検出を、水準ごとの件数と文で起票する", func(t *testing.T) {
			t.Parallel()

			got := play(t, scanReport, scanInput("Grype Scan", success, grype(sarifOf(t,
				finding("loud", "error", "重い検出"), finding("plain", "warning", "軽い検出"), finding("plain", "note", "数えない検出"),
			))))

			require.Equal(t, []string{"create"}, got.ops())
			assert.Equal(t, titleHead+"Grype Scan", got.Calls[0].Title)
			assert.True(t, strings.HasPrefix(got.Calls[0].Body, scanMarker+"\n"))
			assert.Contains(t, got.Calls[0].Body, "エラー: **1**\n警告: **1**")
			assert.Contains(t, got.Calls[0].Body, "[loud] 重い検出\n[plain] 軽い検出")
			assert.NotContains(t, got.Calls[0].Body, "数えない検出")
			assert.Empty(t, got.Failed)
		})

		t.Run("水準の無い検出は、規則の既定か warning で数え、文は書かない", func(t *testing.T) {
			t.Parallel()

			byIndex := object{"ruleIndex": 1, "message": object{"text": "番号で指す検出"}}
			passed := object{"ruleId": "loud", "kind": "pass", "message": object{"text": "合格"}}
			got := play(t, scanReport, scanInput("Grype Scan", success, grype(sarifOf(t,
				finding("loud", "", "既定が error"), finding("quiet", "", "既定が note"), finding("plain", "", "既定なし"), byIndex, passed,
			))))

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "エラー: **2**\n警告: **1**")
			assert.NotContains(t, got.Calls[0].Body, "既定")
			assert.NotContains(t, got.Calls[0].Body, "番号で指す検出")
		})

		t.Run("水準の無い検出を、拡張の規則の既定でも数える", func(t *testing.T) {
			t.Parallel()

			got := play(t, scanReport, scanInput("Grype Scan", success, grype(`{"runs": [{
				"tool": {"driver": {"rules": [{"id": "a", "defaultConfiguration": {"level": "note"}}]},
					"extensions": [{"rules": [{"id": "b", "defaultConfiguration": {"level": "error"}}]},
						{"rules": [{"id": "a", "defaultConfiguration": {"level": "error"}}]}]},
				"results": [{"ruleId": "b"}, {"rule": {"id": "a", "toolComponent": {"index": 1}}}]}]}`)))

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "エラー: **2**\n警告: **0**")
		})

		t.Run("抑制した検出だけなら 0 件として扱う", func(t *testing.T) {
			t.Parallel()

			suppressed := finding("loud", "error", "抑制済み")
			suppressed["suppressions"] = []object{{"kind": "inSource"}}

			assert.Empty(t, play(t, scanReport, scanInput("Grype Scan", success, grype(sarifOf(t, suppressed)))).Calls)
		})

		t.Run("却下された抑制の検出は数える", func(t *testing.T) {
			t.Parallel()

			rejected := finding("loud", "error", "検出")
			rejected["suppressions"] = []object{{"kind": "inSource"}, {"kind": "external", "status": "rejected"}}

			assert.Equal(t, []string{"create"}, play(t, scanReport, scanInput("Grype Scan", success, grype(sarifOf(t, rejected)))).ops())
		})

		t.Run("govulncheck の件数だけで起票する", func(t *testing.T) {
			t.Parallel()

			assertCountOnly(t, "Vulnerability Scan", "govulncheck")
		})

		t.Run("TruffleHog の件数だけで起票し、場所を書かない", func(t *testing.T) {
			t.Parallel()

			assertCountOnly(t, "Secret Scan (TruffleHog)", "trufflehog")
		})

		t.Run("Trivy の秘密の件数だけで起票し、場所を書かない", func(t *testing.T) {
			t.Parallel()

			assertCountOnly(t, "Secret Scan", "trivy-secret")
		})

		t.Run("ESLint の検出は、件数だけを書く", func(t *testing.T) {
			t.Parallel()

			got := play(t, scanReport, scanInput("ESLint Scan", success, artifact(1, "eslint-scripts", map[string]string{
				"eslint.sarif": sarifOf(t, finding("plain", "warning", "規則の文")),
			})))

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "警告: **1**")
			assert.NotContains(t, got.Calls[0].Body, "規則の文")
		})

		t.Run("開いている報告があれば、本文を書き換える", func(t *testing.T) {
			t.Parallel()

			input := scanInput("Grype Scan", success, grype(sarifOf(t, finding("loud", "error", "検出"))))
			input["issues"] = []object{grypeReport()}
			got := play(t, scanReport, input)

			require.Equal(t, []string{"update"}, got.ops())
			assert.Equal(t, 5, got.Calls[0].Number)
		})

		t.Run("成功した run が 0 件なら、理由を書いて閉じる", func(t *testing.T) {
			t.Parallel()

			input := scanInput("Grype Scan", success, grype(sarifOf(t)))
			input["issues"] = []object{grypeReport()}
			got := play(t, scanReport, input)

			require.Equal(t, []string{"comment", "close"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "検出が 0 件になったので閉じます")
			assert.Equal(t, 5, got.Calls[1].Number)
		})

		t.Run("失敗した run でも、検出があれば件数を報告する", func(t *testing.T) {
			t.Parallel()

			got := play(t, scanReport, scanInput("Secret Scan", failure, artifact(1, "trivy-secret", map[string]string{resultFile: `{"count": 2}`})))

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "検出: **2**")
		})

		t.Run("Image Scan の 3 対象を、1 回ずつ報告する", func(t *testing.T) {
			t.Parallel()

			input := scanInput("Image Scan", success,
				artifact(1, "trivy-image-scan.txt", map[string]string{resultFile: `{"count": 8}`}),
				artifact(2, "image-practice-scan", map[string]string{
					"dockle.sarif": sarifOf(t, finding("plain", "warning", "検出")), "trivy-sbom-scan.sarif": sarifOf(t),
				}))
			input["issues"] = []object{report(6, titleHead+"Image Scan / Trivy SBOM", scanMarker)}
			got := play(t, scanReport, input)

			require.Equal(t, []string{"create", "create", "comment", "close"}, got.ops())
			assert.Equal(t, titleHead+"Image Scan / Trivy", got.Calls[0].Title)
			assert.Equal(t, titleHead+"Image Scan / Dockle", got.Calls[1].Title)
			assert.Equal(t, 6, got.Calls[3].Number)
		})

		t.Run("CodeQL は、code scanning の警告を数える", func(t *testing.T) {
			t.Parallel()
			requireRegistered(t, "CodeQL Scan")

			input := scanInput("CodeQL Scan", success)
			input["alerts"] = []object{
				{"rule": object{"id": "go/a", "severity": "error"}, "most_recent_instance": object{"analysis_key": "code-ql.yaml:codeql"}},
				{"rule": object{"id": "go/b", "severity": "error"}, "most_recent_instance": object{"analysis_key": "grype.yaml:grype"}},
			}
			got := play(t, scanReport, input)

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "エラー: **1**")
			assert.NotContains(t, got.Calls[0].Body, "go/b")
		})

		t.Run("成果物を持たない Fuzz は、成功なら閉じる", func(t *testing.T) {
			t.Parallel()

			input := scanInput("Fuzz", success)
			input["issues"] = []object{report(7, titleHead+"Fuzz", scanMarker)}

			assert.Equal(t, []string{"comment", "close"}, play(t, scanReport, input).ops())
		})

		t.Run("1 MiB を超える SARIF も読む", func(t *testing.T) {
			t.Parallel()

			large := finding("plain", "note", strings.Repeat("a", 2<<20))
			got := play(t, scanReport, scanInput("Grype Scan", success, grype(sarifOf(t, large, finding("loud", "error", "検出")))))

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "エラー: **1**")
		})

		t.Run("長い検出の文は、issue に収まる長さで切る", func(t *testing.T) {
			t.Parallel()

			results := make([]object, 0, 100)
			for range 100 {
				results = append(results, finding("loud", "error", strings.Repeat("`", 999)+"a"))
			}
			got := play(t, scanReport, scanInput("Grype Scan", success, grype(sarifOf(t, results...))))

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "エラー: **100**")
			assert.Regexp(t, `ほか \d+ 件`, got.Calls[0].Body)
			assert.NotContains(t, strings.TrimSuffix(strings.Replace(got.Calls[0].Body, "````text", "", 1), "````"), "````")
			assert.Less(t, len(got.Calls[0].Body), 65536)
		})

		t.Run("やり直した run では、新しいほうの成果物を読む", func(t *testing.T) {
			t.Parallel()

			newer := grype(sarifOf(t, finding("loud", "error", "検出")))
			newer["id"] = 2
			got := play(t, scanReport, scanInput("Grype Scan", success, newer, grype(sarifOf(t))))

			assert.Equal(t, []string{"create"}, got.ops())
		})

		t.Run("より新しい run が終わっていれば、最も新しい run を報告する", func(t *testing.T) {
			t.Parallel()

			newer := func(id, number int) object {
				return object{
					"id": id, "run_number": number, "event": "schedule", "conclusion": success, "head_branch": branch,
					"head_sha": "0123456789abcdef", "html_url": "https://github.com/owner/project/actions/runs/latest",
				}
			}
			stale := grype(sarifOf(t))
			latest := grype(sarifOf(t, finding("loud", "error", "検出")))
			latest["id"], latest["run"] = 3, 3
			input := scanInput("Grype Scan", success, stale, latest)
			input["runs"] = []object{newer(2, 11), newer(3, 12)}
			got := play(t, scanReport, input)

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "[Grype Scan #12](https://github.com/owner/project/actions/runs/latest)")
		})

		t.Run("新しい run が push か、スキャンを飛ばしたものなら、この run を報告する", func(t *testing.T) {
			t.Parallel()

			input := scanInput("Grype Scan", success, grype(sarifOf(t, finding("loud", "error", "検出"))))
			input["runs"] = []object{
				{"id": 2, "run_number": 12, "event": "push", "conclusion": success},
				{"id": 3, "run_number": 11, "event": "schedule", "conclusion": "skipped"},
				{"id": 4, "run_number": 9, "event": "schedule", "conclusion": success},
			}
			got := play(t, scanReport, input)

			require.Equal(t, []string{"create"}, got.ops())
			assert.Contains(t, got.Calls[0].Body, "エラー: **1**")
		})

		t.Run("スキャンを飛ばした run だけなら、何も変えない", func(t *testing.T) {
			t.Parallel()

			got := play(t, scanReport, scanInput("Grype Scan", "skipped"))

			assert.Empty(t, got.Calls)
			assert.Empty(t, got.Failed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("成果物が無ければ、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Grype Scan", scanInput("Grype Scan", success))
		})

		t.Run("成果物にファイルが無ければ、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Grype Scan", scanInput("Grype Scan", success, artifact(1, "grype", map[string]string{"grype.json": "{}"})))
		})

		t.Run("JSON として読めなければ、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Grype Scan", scanInput("Grype Scan", success, grype("途中で切れた")))
		})

		t.Run("run の無い SARIF は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Grype Scan", scanInput("Grype Scan", success, grype(`{"runs": []}`)))
		})

		t.Run("結果の無い SARIF は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Grype Scan", scanInput("Grype Scan", success, grype(`{"runs": [{"tool": {}}]}`)))
		})

		t.Run("知らない水準の SARIF は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Grype Scan", scanInput("Grype Scan", success, grype(sarifOf(t, finding("loud", "critical", "検出")))))
		})

		t.Run("失敗した run の 0 件は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Grype Scan", scanInput("Grype Scan", failure, grype(sarifOf(t))))
		})

		t.Run("件数の無いファイルは、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Vulnerability Scan", scanInput("Vulnerability Scan", success,
				artifact(1, "govulncheck", map[string]string{resultFile: `{}`})))
		})

		t.Run("文字列の件数は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Vulnerability Scan", scanInput("Vulnerability Scan", success,
				artifact(1, "govulncheck", map[string]string{resultFile: `{"count": "3"}`})))
		})

		t.Run("負の件数は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Vulnerability Scan", scanInput("Vulnerability Scan", success,
				artifact(1, "govulncheck", map[string]string{resultFile: `{"count": -1}`})))
		})

		t.Run("小数の件数は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Vulnerability Scan", scanInput("Vulnerability Scan", success,
				artifact(1, "govulncheck", map[string]string{resultFile: `{"count": 1.5}`})))
		})

		t.Run("null の結果は、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Vulnerability Scan", scanInput("Vulnerability Scan", success,
				artifact(1, "govulncheck", map[string]string{resultFile: `null`})))
		})

		t.Run("空のファイルは、確認できない結果として扱う", func(t *testing.T) {
			t.Parallel()

			assertUnknown(t, "Vulnerability Scan", scanInput("Vulnerability Scan", success,
				artifact(1, "govulncheck", map[string]string{resultFile: ``})))
		})

		t.Run("読めなかった結果の中身を、警告にも issue にも書かない", func(t *testing.T) {
			t.Parallel()

			got := play(t, scanReport, scanInput("Secret Scan", success, artifact(1, "trivy-secret", map[string]string{resultFile: "hunter2"})))

			require.Equal(t, []string{"create"}, got.ops())
			require.Len(t, got.Warnings, 1)
			assert.NotContains(t, got.Warnings[0], "hunter2")
			assert.NotContains(t, got.Calls[0].Body, "hunter2")
		})

		t.Run("同じ題でも、自動の報告でなければ触らずに起票する", func(t *testing.T) {
			t.Parallel()

			manual := grypeReport()
			manual["user"] = object{"login": "someone"}
			unmarked := grypeReport()
			unmarked["body"] = "調査メモ\n" + scanMarker
			empty := grypeReport()
			empty["body"] = nil
			pull := grypeReport()
			pull["pull_request"] = object{}

			input := scanInput("Grype Scan", success, grype(sarifOf(t, finding("loud", "error", "検出"))))
			input["issues"] = []object{manual, unmarked, empty, pull}

			assert.Equal(t, []string{"create"}, play(t, scanReport, input).ops())
		})

		t.Run("報告が 2 件開いていれば、どちらも変えずに失敗する", func(t *testing.T) {
			t.Parallel()

			second := grypeReport()
			second["number"] = 6
			input := scanInput("Grype Scan", success, grype(sarifOf(t)))
			input["issues"] = []object{grypeReport(), second}
			got := play(t, scanReport, input)

			assert.Empty(t, got.Calls)
			assert.Contains(t, got.Failed, "#5, #6")
		})

		t.Run("1 つの対象を書けなくても、残りを報告してから失敗する", func(t *testing.T) {
			t.Parallel()

			input := scanInput("Image Scan", success)
			input["failOn"] = titleHead + "Image Scan / Trivy"
			got := play(t, scanReport, input)

			assert.Equal(t, []string{"create", "create"}, got.ops())
			assert.Contains(t, got.Failed, "Image Scan / Trivy: API error")
		})

		t.Run("登録に無い workflow なら失敗する", func(t *testing.T) {
			t.Parallel()

			got := play(t, scanReport, scanInput("Unknown Scan", success))

			assert.Empty(t, got.Calls)
			assert.Contains(t, got.Failed, "Unknown Scan")
		})
	})
}

func Test_toolOutdatedReport_script(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("更新があれば起票し、報告が開いていれば書き換える", func(t *testing.T) {
			t.Parallel()

			got := play(t, toolReport, object{}, "ACTIONABLE=2")
			require.Equal(t, []string{"create"}, got.ops())
			assert.True(t, strings.HasPrefix(got.Calls[0].Body, toolMarker+"\n更新の一覧"))

			got = play(t, toolReport, object{"issues": []object{report(5, toolTitle, toolMarker)}}, "ACTIONABLE=2")
			require.Equal(t, []string{"update"}, got.ops())
			assert.Equal(t, 5, got.Calls[0].Number)
		})

		t.Run("更新が無くなれば、理由を書いて閉じる", func(t *testing.T) {
			t.Parallel()

			got := play(t, toolReport, object{"issues": []object{report(5, toolTitle, toolMarker)}}, "ACTIONABLE=0")

			assert.Equal(t, []string{"comment", "close"}, got.ops())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ題でも、自動の報告でなければ閉じない", func(t *testing.T) {
			t.Parallel()

			manual := report(5, toolTitle, toolMarker)
			manual["user"] = object{"login": "someone"}
			pull := report(6, toolTitle, toolMarker)
			pull["pull_request"] = object{}

			assert.Empty(t, play(t, toolReport, object{"issues": []object{manual, pull, report(7, toolTitle, "メモ")}}, "ACTIONABLE=0").Calls)
		})

		t.Run("報告が 2 件開いていれば、どちらも変えずに失敗する", func(t *testing.T) {
			t.Parallel()

			got := play(t, toolReport, object{"issues": []object{report(5, toolTitle, toolMarker), report(6, toolTitle, toolMarker)}}, "ACTIONABLE=0")

			assert.Empty(t, got.Calls)
			assert.Contains(t, got.Failed, "#5, #6")
		})

		t.Run("件数が渡らなければ、閉じずに失敗する", func(t *testing.T) {
			t.Parallel()

			got := play(t, toolReport, object{"issues": []object{report(5, toolTitle, toolMarker)}}, "ACTIONABLE=")

			assert.Empty(t, got.Calls)
			assert.NotEmpty(t, got.Failed)
		})
	})
}

// uploadsOf は、file が上げる成果物を返す。matrix の workspace は、宣言された値に展開する。
func uploadsOf(file workflow.File) []upload {
	var uploads []upload
	for _, job := range file.Jobs {
		workspaces := append([]string{""}, job.Field("strategy").Field("matrix").Field("workspace").Names()...)
		for _, step := range job.Steps {
			if !strings.HasPrefix(step.Field("uses").Text(), uploadArtifact) {
				continue
			}
			with := step.Field("with")
			for _, workspace := range workspaces {
				uploads = append(uploads, upload{
					name:  strings.ReplaceAll(with.Field("name").Text(), matrixRef, workspace),
					paths: strings.Fields(with.Field("path").Text()),
				})
			}
		}
	}

	return uploads
}

func targetsOf(script string) []target {
	var (
		targets []target
		scan    string
	)
	for line := range strings.Lines(script) {
		if match := entryRe.FindStringSubmatch(line); match != nil {
			scan = match[1]
		}
		if match := targetRe.FindStringSubmatch(line); match != nil {
			targets = append(targets, target{scan: scan, artifact: match[1], file: match[2]})
		}
	}

	return targets
}

// carries は、拡張子の無い path を、wanted を置くディレクトリとみなす。
func carries(uploads []upload, name, wanted string) bool {
	for _, u := range uploads {
		if u.name != name {
			continue
		}
		for _, p := range u.paths {
			if path.Base(p) == wanted || path.Ext(p) == "" {
				return true
			}
		}
	}

	return false
}

func Test_scanIssueReport_registration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("監視する workflow は実在し、報告の対象と過不足なく対応する", func(t *testing.T) {
			t.Parallel()

			files, err := workflow.Load(root)
			require.NoError(t, err)
			names := make([]string, 0, len(files))
			for _, file := range files {
				names = append(names, file.Root.Field("name").Text())
			}

			report := readWorkflow(t, scanReport)
			watched := report.Root.Field("on").Field("workflow_run").Field("workflows").Names()
			entries := entryRe.FindAllStringSubmatch(scriptOf(t, report), -1)
			registered := make([]string, 0, len(entries))
			for _, match := range entries {
				registered = append(registered, match[1])
			}

			require.NotEmpty(t, watched)
			assert.Subset(t, names, watched)
			assert.ElementsMatch(t, watched, registered)
		})

		t.Run("報告が読むファイルは、その名前の workflow が成果物に入れている", func(t *testing.T) {
			t.Parallel()

			files, err := workflow.Load(root)
			require.NoError(t, err)
			uploads := make(map[string][]upload, len(files))
			for _, file := range files {
				uploads[file.Root.Field("name").Text()] = uploadsOf(file)
			}

			script := scriptOf(t, readWorkflow(t, scanReport))
			targets := targetsOf(script)
			for _, got := range targets {
				assert.True(t, carries(uploads[got.scan], got.artifact, got.file), "%s の %s に %s が無い", got.scan, got.artifact, got.file)
			}
			assert.Len(t, targets, strings.Count(script, "{ name: '")-strings.Count(script, "category: "))
		})
	})
}
