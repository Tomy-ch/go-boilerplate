package main

import "slices"

const readmeEN = ".github/workflows/README.md"

const makeReadmeEN = ".makefiles/README.md"

const setupReadmeEN = "scripts/setup/README.md"

const readmeJA = ".github/workflows/README.ja.md"

const makeReadmeJA = ".makefiles/README.ja.md"

const setupReadmeJA = "scripts/setup/README.ja.md"

const (
	scanIssueReport = ".github/workflows/scan-issue-report.yaml"
	setupMake       = ".makefiles/github/operation/setup-repository.mk"
	setupTools      = ".makefiles/setup/tools.mk"
)

// edits は、file から完全一致で取り除く文字列の宣言。headings、blocks、fragments の順に取り除く。
type edits struct {
	file string
	// headings は、本文ごと取り除く節の見出し。
	headings []string
	// blocks は、行か段落ごと取り除く文字列。前後の改行を含む。
	blocks []string
	// fragments は、行の中から取り除く語句。
	fragments []string
}

// scanner は、1 製品分の撤去の宣言。
type scanner struct {
	label         string
	commitSubject string
	// paths は、製品のファイル。どれも無ければ、撤去済みとみなしてその製品には手を付けない。
	paths []string
	// toolPaths は、製品と一緒に消す、この道具と検証。残っていても、撤去済みかの判断には使わない。
	toolPaths []string
	// pinKeys は、撤去した後にどこからも参照されなくなったときだけ取り除く pin のキー。
	pinKeys []string
	// workflowEdits は、文書のほかに、残るファイルの書き換え。製品のコミットに含めるので、revert で一緒に戻る。
	workflowEdits []edits
	docEdits      []edits
}

// allPaths は、製品と一緒に消すパスをすべて返す。
func (s scanner) allPaths() []string { return slices.Concat(s.paths, s.toolPaths) }

// transformer は、paths のうち present 個が在る木で、workflowEdits を当てる方法を返す。
// 一部が無ければ手で消した木なので、残るファイルの行も手で消してあることを許す。
func (s scanner) transformer(present int) transformer {
	if present < len(s.paths) {
		return edits.applyUnlessRemoved
	}

	return edits.apply
}

// scanners は、撤去の対象を撤去する順で返す。2 製品をまとめて説明する文を持つ CodeQL は最後に置く。
//
//nolint:misspell // 本文の綴りのまま宣言する
func scanners() []scanner {
	return []scanner{
		{
			label:         "SonarQube Cloud",
			commitSubject: "CI: SonarQube Cloud のワークフローを撤去する",
			paths: []string{
				".github/workflows/sonarqube.yaml",
				"sonar-project.properties",
			},
			pinKeys: []string{"SonarSource/sonarqube-scan-action@v9.0.0", "actions/download-artifact@v8"},
			docEdits: []edits{
				{
					file: readmeEN,
					blocks: []string{
						"|SonarQube Cloud Scan|`sonarqube.yaml`|SonarQube Cloud analysis of first-party source, read back over the Web " +
							"API and converted to SARIF (**gates on Sonar's quality gate**, issue list report-only; needs `SONAR_TOKEN`, " +
							"see [Removing the credential-bearing scanners](#removing-the-credential-bearing-scanners))|\n",
						"| SonarQube Cloud | Go / JavaScript / TypeScript, Dockerfile, scanner config, or workflow changes | \u2014 | \u2014 (see below) |\n",
						"| `sonarqube.yaml` `sonarqube` | 15 | vendor-side analysis can queue for up to 10 minutes; test and coverage " +
							"gates run in their owning workflows |\n",
						"\n" +
							"SonarQube Cloud runs only for pull requests and fetches findings for the PR being analyzed. The SonarQube " +
							"Cloud API refused access to the release branch analysis under its restrictions on non-main branches. Existing " +
							"SonarQube Cloud alerts on protected branches may stay open until an analysis of the same ref updates them.\n",
					},
					fragments: []string{
						" + `sonarqube.yaml` (SonarQube Cloud) **(gate, quality gate)**",
						" + `sonarqube.yaml` (SonarQube Cloud) **(gate, quality gate)**",
						" SonarQube Cloud is unconnected for a plainer one: it has no scheduled run to notify from.",
					},
				},
				{
					file: readmeJA,
					blocks: []string{
						"|SonarQube Cloud Scan|`sonarqube.yaml`|SonarQube Cloud による一次ソースの解析。結果は Web API から読み戻して SARIF へ変換する（**Sonar " +
							"の品質ゲートでブロックする**。issue の一覧は報告専用。`SONAR_TOKEN` が必要。[資格情報を要するスキャナの撤去](#資格情報を要するスキャナの撤去)を参照）|\n",
						"| SonarQube Cloud | Go / JavaScript / TypeScript、Dockerfile、スキャナ設定、ワークフローの変更 | \u2014 | \u2014 （下記参照） |\n",
						"| `sonarqube.yaml` `sonarqube` | 15 | ベンダー側の解析キューが最大 10 分待つため。テストとカバレッジのゲートはそれぞれの所有ワークフローで実行する |\n",
						"\n" +
							"SonarQube Cloud は pull request でのみ実行し、対象 PR の所見を取得します。release ブランチは Sonar プロジェクトの main ブランチではないため、SonarQube " +
							"Cloud API は解析結果へのアクセスを拒否しました。保護ブランチにある既存の SonarQube Cloud アラートは、同じ ref の解析で更新されるまで残ることがあります。\n",
					},
					fragments: []string{
						" + `sonarqube.yaml`（SonarQube Cloud） **(gate, 品質ゲート)**",
						" + `sonarqube.yaml`（SonarQube Cloud） **(gate, 品質ゲート)**",
						"SonarQube Cloud はもっと単純な理由で未接続です。通知の元になる定期実行を持っていません。",
					},
				},
			},
		},
		{
			label:         "CodeQL",
			commitSubject: "CI: CodeQL のワークフローを撤去する",
			paths: []string{
				".github/workflows/code-ql.yaml",
				".github/codeql",
			},
			toolPaths: []string{
				".github/workflows/licensed-scanners-removal-check.yaml",
				"scripts/setup/remove-licensed-scanners",
			},
			pinKeys: []string{"github/codeql-action@v4.39.7"},
			workflowEdits: []edits{
				{
					file: scanIssueReport,
					blocks: []string{
						"      - CodeQL Scan\n",
						"              'CodeQL Scan': [{ name: 'CodeQL Scan', category: 'codeql' }],\n",
					},
				},
				{file: ".gitignore", blocks: []string{"/remove-licensed-scanners\n"}},
				{
					file: setupMake,
					blocks: []string{
						".PHONY: setup-remove-licensed-scanners ## 資格情報/課金を要するスキャナ2件を撤去し製品ごとにコミット\n",
						"\n" +
							"# 資格情報 / ライセンス費用を要するスキャナ 2 件の撤去。\n" +
							"# 製品ごとに git commit を積む。\n" +
							"# プレビューは DRY_RUN=1 を付ける（書き込みもコミットも行わない）。\n" +
							"setup-remove-licensed-scanners:\n" +
							"\t@$(SETUP_REMOVE_LICENSED_SCANNERS) $(SETUP_DRY_RUN_FLAG)\n",
					},
				},
				{
					file: setupTools,
					blocks: []string{
						"\n" +
							"# git commit を積むため、ツールランナーを経由せずホストで走らせる。\n" +
							"SETUP_REMOVE_LICENSED_SCANNERS = go run ./scripts/setup/remove-licensed-scanners\n",
					},
				},
			},
			docEdits: []edits{
				{
					file: readmeEN,
					headings: []string{
						"#### Removing the credential-bearing scanners",
					},
					blocks: []string{
						"|CodeQL Scan|`code-ql.yaml`|CodeQL analysis on the `security-extended` suite, one matrix leg per language: " +
							"`go`, `javascript-typescript` (scripts) and `actions` (the workflow definitions themselves)|\n",
						"| CodeQL | Go / TypeScript / Actions-definition-change PRs | same as above | weekly |\n",
						"|Licensed Scanners Removal Check|`licensed-scanners-removal-check.yaml`|Remove the licence-conditional " +
							"scanners and verify `make pin-actions-check` / `make egress-check` / `make pr-checks-check` / Markdown lint " +
							"stay green afterwards \u2014 each of those fails on an entry no workflow references, so a missed one surfaces only " +
							"in the repository that ran the removal|\n",
						"| `code-ql.yaml` `codeql` | 30 | the limit covers whichever matrix leg is slowest, and no leg but `go` has a " +
							"completed run to measure; `security-extended` is also a larger suite than the one the previous value was " +
							"measured against |\n",
						"\n" +
							"The `First-party Go source` and `First-party TypeScript source` rows carry the vendor-hosted scanner as well. " +
							"Sonar is the one deliberate departure from \"one owner per rule\" in this table. Its quality gate judges static " +
							"analysis and duplication alongside its own issue taxonomy, while the Go and TypeScript test workflows own " +
							"coverage thresholds. A finding both engines recognize can still turn a pull request red twice; that is " +
							"accepted because discarding the vendor's verdict entirely would leave the scan reporting into a run that " +
							"merged regardless.\n",
					},
					fragments: []string{
						", `01:15` CodeQL",
						"`code-ql.yaml` (`javascript-typescript` leg) + ",
						" + `code-ql.yaml` (`actions` leg)",
					},
				},
				{
					file: makeReadmeEN,
					blocks: []string{
						"| `make setup-remove-licensed-scanners` | Removes the two scanners that need credentials or billing, committing " +
							"once per product. | `DRY_RUN=1` reports what it would remove without writing. |\n",
					},
				},
				{
					file: setupReadmeEN,
					blocks: []string{
						"|`remove-licensed-scanners/`|Remove the scanners that need a credential or a paid licence (SonarQube Cloud, " +
							"CodeQL), with one commit per product. The CodeQL commit also removes this script, its `make` target, and its " +
							"check workflow|\n",
					},
				},
				{
					file: readmeJA,
					headings: []string{
						"#### 資格情報を要するスキャナの撤去",
					},
					blocks: []string{
						"|CodeQL Scan|`code-ql.yaml`|`security-extended` スイートでの CodeQL 解析。言語ごとに matrix を分け、`go` / " +
							"`javascript-typescript`（scripts）/ `actions`（ワークフロー定義そのもの）を対象とする|\n",
						"| CodeQL | Go / TypeScript / Actions 定義の変更 PR | 同上 | 週次 |\n",
						"| `code-ql.yaml` `codeql` | 30 | 上限は matrix の最も遅い leg に掛かるが、`go` 以外の leg には完了実行が無く実測できない。加えて " +
							"`security-extended` は従前の値を測ったスイートより大きい |\n",
						"|Licensed Scanners Removal Check|`licensed-scanners-removal-check.yaml`|ライセンス条件付きのスキャナを撤去し、その後も `make " +
							"pin-actions-check` / `make egress-check` / `make pr-checks-check` / Markdown lint が緑であることを検証する。いずれも「どの " +
							"workflow も参照しないエントリ」で落ちるため、取りこぼしは撤去を走らせたリポジトリでしか現れない|\n",
						"\n" +
							"`自前の Go ソース` と `自前の TypeScript ソース` の行にはベンダーホスト型のスキャナも乗っています。Sonar はこの表で唯一「ルール単位で担当 1 " +
							"つ」から意図的に外れています。品質ゲートは静的解析・重複と Sonar 自身の issue 分類をまとめて判定し、カバレッジの閾値は Go / TypeScript " +
							"のテストワークフローがそれぞれ担います。両者が認識する検出で PR が 2 回赤くなり得ますが、それを受け入れているのは、ベンダーの判定を捨てると「スキャンは報告するが run " +
							"はそのままマージされる」状態になるためです。\n",
					},
					fragments: []string{
						"、`01:15` CodeQL",
						"`code-ql.yaml`（`javascript-typescript` レグ）+ ",
						"+ `code-ql.yaml`（`actions` レグ）",
					},
				},
				{
					file: makeReadmeJA,
					blocks: []string{
						"| `make setup-remove-licensed-scanners` | 資格情報または課金を要するスキャナ 2 件を撤去し、製品ごとにコミットします。 | " +
							"`DRY_RUN=1` を付けると、書き込まずに撤去内容だけを報告します。 |\n",
					},
				},
				{
					file: setupReadmeJA,
					blocks: []string{
						"|`remove-licensed-scanners/`|資格情報か有償のライセンスが要るスキャナ（SonarQube Cloud、CodeQL）を撤去し、製品ごとにコミットする。" +
							"CodeQL のコミットは、このスクリプト、`make` ターゲット、検証のワークフローも消す|\n",
					},
				},
			},
		},
	}
}
