package main

import "slices"

const (
	// anyLanguage は、差し替えの宣言が、どの言語を残すときも効くことを表す。
	anyLanguage language = ""
	english     language = "en"
	japanese    language = "ja"
	both        language = "both"
)

// language は、残す言語の選択。
type language string

// replacement は、file の from をすべて to に差し替える宣言。
type replacement struct {
	file string
	// mode は、宣言が効く言語。日本語を残すと、同じパスの中身が日本語に変わるので、宣言も言語ごとに要ることがある。
	mode     language
	from, to string
}

// change は、ファイルと言語を除いた、差し替えの宣言。
type change struct {
	from, to string
}

func forFile(file string, mode language, changes ...change) []replacement {
	declared := make([]replacement, 0, len(changes))
	for _, c := range changes {
		declared = append(declared, replacement{file: file, mode: mode, from: c.from, to: c.to})
	}

	return declared
}

func drop(from string) change { return change{from: from} }

func swap(from, to string) change { return change{from: from, to: to} }

// commitSubject は、choice のコミットの題を返す。知らない選択なら空を返す。
func commitSubject(choice language) string {
	switch choice {
	case english:
		return "Docs: 日本語の対訳を撤去し英語 1 本へ畳む"
	case japanese:
		return "Docs: 英語正本を撤去し日本語 1 本へ畳む"
	case both:
		return "Docs: 英日の両方を残すと決め、言語選択のマーカーを解決する"
	default:
		return ""
	}
}

// removedPaths は、対訳を 1 つの言語に畳むと役目が無くなるパスを返す。
func removedPaths() []string {
	return []string{
		".claude/skills/canonicalize-doc",
		".codex/skills/canonicalize-doc",
		"scripts/lint/doc-ref-lint/translation.go",
		"scripts/lint/doc-ref-lint/translation_test.go",
		"scripts/lint/skill-lint/translation.go",
		"scripts/lint/skill-lint/translation_test.go",
	}
}

// selfDestructPaths は、どの選択でも、終わった後に消すこのツールと、その検証を返す。
func selfDestructPaths() []string {
	return []string{
		".github/workflows/doc-language-removal-check.yaml",
		"scripts/setup/remove-doc-language",
	}
}

// allowedMentions は、対訳の名前に似ているが、対訳を指さない行を返す。畳んだ後も残す。
func allowedMentions() []string {
	return []string{
		"| `--output-path` | any relative path | `./TOOL_MAP.md` (en) or `./TOOL_MAP.ja.md` (ja) — only used if " +
			"`--output=file` |",
		"| `--output-path` | 任意の相対パス | `./TOOL_MAP.md`（en）または `./TOOL_MAP.ja.md`（ja）— `--output=file` のときのみ使用 |",
	}
}

// declaredLines は、行ごと落としても、前後の文が通じる行を返す。
// 文の途中で対訳に触れる行は、ここではなく、本文の印で差し替える。
func declaredLines() []string {
	return []string{
		"| skill | `SKILL.md` | `SKILL.ja.md` |",
		"- `SKILL.ja.md` (translation, Japanese):",
		"- Claude Code skill files: `SKILL.md` / `SKILL.ja.md` (under `.claude/skills/<name>/`)",
		"- If creating a `SKILL.md`, ensure it contains the one-line pointer to `SKILL.ja.md`.",
		"- If creating a `SKILL.ja.md`, ensure the leading blockquote sync note is present.",
	}
}

// toolReplacements は、このツールの説明のうち、印で囲めないものを返す。どの選択でも効く。
func toolReplacements() []replacement {
	return slices.Concat(
		forFile("sonar-project.properties", anyLanguage,
			drop("# 言語の選択の manifest.go は撤去の宣言台帳で、1 エントリが「ファイル・置換前・置換後」の同じ形を\n"+
				"# 取る。重なるのはその形式であって判断ではない。まとめる抽象（両環境を 1 行で書く等）は入れられる\n"+
				"# が、そうすると「どちらの AI 環境に対する宣言か」が読み取れなくなり、完全一致で照合する台帳と\n"+
				"# しての性質を損なう。行の重複だけを外し、静的解析の他の観点は対象に残す。\n"),
			drop("scripts/setup/remove-doc-language/manifest.go,"),
		),
		forFile(".gitignore", anyLanguage,
			drop("/remove-doc-language\n"),
		),
	)
}

// docReplacements は、対訳に触れた記述のうち、印で囲めないものを返す。
// 表は途中にコメントの行を置けず、フロントマターにも印は書けない。
//
//nolint:misspell // 本文の綴りのまま宣言する
func docReplacements() []replacement {
	const (
		gitleaksIgnore = ".gitleaksignore"
		envReadmeKey   = "env/README.md:generic-api-key:"
		envReadmeJaKey = "env/README.ja.md:generic-api-key:"
	)

	rootReadme := drop(" / `README.ja.md`")
	dockerReadme := drop(" / `docker/README.ja.md`")
	serverReadme := drop(" / `docker/server/README.ja.md`")
	toolsReadme := drop(" / `docker/tools/README.ja.md`")
	dockerReadmes := drop(", `docker/**/README.ja.md`")
	envReadme := drop(", `env/README.ja.md`")
	envReadmePath := drop(", env/README.ja.md")
	excludeGlob := drop("-g '!**/*.ja.md' ")
	denyJapaneseDocs := drop("  - action: read\n    resource: \"*.ja.md\"\n    effect: deny\n")

	return slices.Concat(
		forFile(".opencode/agents/impl-review-worker.md", anyLanguage, denyJapaneseDocs),
		forFile(".opencode/agents/workflow-reader.md", anyLanguage, denyJapaneseDocs),
		forFile("docs/portal/manifest.yaml", japanese,
			swap(
				"meta:\n",
				"meta:\n"+
					"  language: ja\n",
			),
		),
		forFile(".claude/skills/tool-map/SKILL.md", anyLanguage,
			drop(" (skip `SKILL.ja.md` and other `*.ja.md` translation files)"),
			drop("\n"+
				"- `*.ja.md` translation files (they are not loaded as entries)."),
			drop("\n"+
				"- [ ] `*.ja.md` files excluded from the skills scan"),
		),
		forFile(".codex/skills/tool-map/SKILL.md", anyLanguage,
			drop(" (skip `SKILL.ja.md` and other `*.ja.md` translation files)"),
			drop("\n"+
				"- `*.ja.md` translation files (they are not loaded as entries)."),
			drop("\n"+
				"- [ ] `*.ja.md` files excluded from the skills scan"),
		),
		forFile(".github/workflows/README.md", anyLanguage,
			drop(" and its `README.ja.md` translation"),
			swap(
				"| `make md-lint` checks the pair, not the rows |",
				"| `make md-lint` does not check these rows |",
			),
		),
		forFile(".claude/skills/back-prop/SKILL.md", anyLanguage,
			drop(", minus `*.ja.md`"),
		),
		forFile(".codex/skills/back-prop/SKILL.md", anyLanguage,
			drop(", excluding `*.ja.md`"),
		),
		forFile(".claude/skills/commit/SKILL.md", anyLanguage,
			drop(", `*.ja.md`"),
		),
		forFile(".claude/skills/context-map/SKILL.md", anyLanguage,
			drop(" and its `.ja.md` pair"),
		),
		forFile(".codex/skills/context-map/SKILL.md", anyLanguage,
			drop(" and `docs/design/context-map.ja.md`"),
		),
		forFile(".claude/skills/glossary/SKILL.md", anyLanguage,
			drop("、`.ja.md` ペアの作成"),
		),
		forFile(".codex/skills/glossary/SKILL.md", anyLanguage,
			drop(" Do not create a `.ja.md` pair for the glossary: this spec tree uses one Japanese file with English "+
				"headings."),
		),
		forFile(".claude/skills/go-upgrade/SKILL.md", anyLanguage,
			rootReadme,
			dockerReadme,
			serverReadme,
			toolsReadme,
		),
		forFile(".codex/skills/go-upgrade/SKILL.md", anyLanguage,
			rootReadme,
			dockerReadme,
			serverReadme,
			toolsReadme,
		),
		forFile(".claude/skills/new-env/SKILL.md", anyLanguage,
			envReadme,
			drop(" and `README.ja.md`"),
			envReadmePath,
			drop(" then `env/README.ja.md`"),
			drop(" and `env/README.ja.md`"),
			drop("; the skill translates for the other"),
			drop("\n"+
				"Resolution rules:\n"+
				"\n"+
				"- If only Japanese provided → skill writes Japanese to `env/README.ja.md` row, then translates to English "+
				"for `env/README.md` row.\n"+
				"- If only English provided → reverse direction.\n"+
				"- If both provided → use as-is, no translation.\n"+
				"- Translations are kept short and direct (single-line, technical register matching surrounding rows). If "+
				"the description is non-trivial or domain-specific, surface the proposed translation in the Step 2 plan "+
				"summary for user review before writing.\n"),
		),
		forFile(".codex/skills/new-env/SKILL.md", anyLanguage,
			drop(" Open the Japanese counterpart only while running `canonicalize-doc` on this pair."),
			drop(" and `README.ja.md`"),
			envReadmePath,
			drop("\n"+
				"Use `canonicalize-doc` on this pair to synchronize the approved Japanese description and notes.\n"),
			drop(", then its Japanese counterpart through `canonicalize-doc`"),
			drop(" and `env/README.ja.md`"),
			drop("; the skill translates for the other"),
			drop("\n"+
				"Resolution rules:\n"+
				"\n"+
				"- If only Japanese provided → skill writes Japanese to `env/README.ja.md` row, then translates to English "+
				"for `env/README.md` row.\n"+
				"- If only English provided → reverse direction.\n"+
				"- If both provided → use as-is, no translation.\n"+
				"- Translations are kept short and direct (single-line, technical register matching surrounding rows). If "+
				"the description is non-trivial or domain-specific, surface the proposed translation in the Step 2 plan "+
				"summary for user review before writing.\n"),
		),
		forFile(".claude/skills/portal-manifest-sync/SKILL.md", anyLanguage,
			rootReadme,
			drop("\n"+
				"- Japanese: `docs/portal/guides/ja/<flat-hyphenated-name>.ja.md` <!-- skill-lint-ignore -->"),
			drop("\n"+
				"  - src: foo/bar/README.ja.md"),
			swap(
				"1. Read the English README content (and the `*.ja.md` sibling for completeness check; sibling existence "+
					"already established via Step 2 preflight).",
				"1. Read the README content.",
			),
		),
		forFile(".codex/skills/portal-manifest-sync/SKILL.md", anyLanguage,
			rootReadme,
			drop("\n"+
				"- Japanese: `docs/portal/guides/ja/<flat-hyphenated-name>.ja.md` <!-- skill-lint-ignore -->"),
			drop("\n"+
				"  - src: foo/bar/README.ja.md"),
			swap(
				"1. Read the English README content (and the `*.ja.md` sibling for completeness check; sibling existence "+
					"already established via Step 2 preflight).",
				"1. Read the README content.",
			),
		),
		forFile(".claude/skills/readme-review/SKILL.md", anyLanguage,
			drop("\n"+
				"- Cross-reference to translation (`README.ja.md`) — its existence and sync convention compliance"),
		),
		forFile(".codex/skills/readme-review/SKILL.md", anyLanguage,
			drop("\n"+
				"- Cross-reference to translation (`README.ja.md`) — its existence and sync convention compliance"),
		),
		forFile(".claude/skills/repo-ops/SKILL.md", anyLanguage,
			excludeGlob,
			swap(
				"Much of the Markdown in this tree is a Japanese mirror you must not read, and the documentation\n"+
					"generated under `docs/` lags the code, so a naive repo-wide search buries the one file that actually\n"+
					"decides the answer.",
				"The documentation generated under `docs/` lags the code, so a naive repo-wide search can bury the one\n"+
					"file that actually decides the answer.",
			),
			swap(
				"are not ignored, so they turn up once generated locally and need these explicit globs.\n"+
					"Hitting a `*.ja.md` is still useful as a\n"+
					"**locator** (it proves the topic is documented); read the English original beside it, per\n"+
					"`AGENTS.md`'s rule never to read `*.ja.md`.",
				"are not ignored, so they turn up once generated locally and need these explicit globs.",
			),
		),
		forFile(".codex/skills/repo-ops/SKILL.md", anyLanguage,
			excludeGlob,
			swap(
				"Much of the Markdown in this tree is a Japanese mirror you must not read, and the documentation\n"+
					"generated under `docs/` lags the code, so a naive repo-wide search buries the one file that actually\n"+
					"decides the answer.",
				"The documentation generated under `docs/` lags the code, so a naive repo-wide search can bury the one\n"+
					"file that actually decides the answer.",
			),
			swap(
				"are not ignored, so they turn up once generated locally and need these explicit globs.\n"+
					"Hitting a `*.ja.md` is still useful as a\n"+
					"**locator** (it proves the topic is documented); read the English original beside it, per\n"+
					"`AGENTS.md`'s rule never to read `*.ja.md`.",
				"are not ignored, so they turn up once generated locally and need these explicit globs.",
			),
		),
		forFile(".claude/skills/repo-truth/SKILL.md", anyLanguage,
			swap(
				"actively misleading: much of the\n"+
					"Markdown is `*.ja.md` translations that `AGENTS.md` forbids reading, and\n"+
					"`docs/portal/**`",
				"actively misleading:\n"+
					"`docs/portal/**`",
			),
			swap(
				"Two things `repo-ops` section 0 establishes that this skill must not soften:\n"+
					"\n"+
					"- **Never read a `*.ja.md`.** Hitting one is still useful as a *locator* — it proves the topic is\n"+
					"  documented — but read the English original beside it.\n"+
					"- **Precedence when sources disagree**",
				"One thing `repo-ops` section 0 establishes that this skill must not soften:\n"+
					"\n"+
					"- **Precedence when sources disagree**",
			),
			swap(
				"- ❌ Read or cite a `*.ja.md`, or cite generated output (`docs/portal/**`, `docs/godoc/**`,\n"+
					"  `docs/db-schema/**`, `docs/openapi/**`, `docs/coverage/**`) as authority.",
				"- ❌ Cite generated output (`docs/portal/**`, `docs/godoc/**`, `docs/db-schema/**`,\n"+
					"  `docs/openapi/**`, `docs/coverage/**`) as authority.",
			),
			swap(
				"- [ ] No `*.ja.md` read; generated trees excluded from search.",
				"- [ ] Generated trees excluded from search.",
			),
		),
		forFile(".claude/skills/resolve-merge/SKILL.md", anyLanguage,
			swap(
				"- ❌ Hand-edit or side-pick any generated artifact, lockfile, or `.ja.md`.",
				"- ❌ Hand-edit or side-pick any generated artifact or lockfile.",
			),
		),
		forFile(".codex/skills/repo-truth/SKILL.md", anyLanguage,
			swap(
				"It also carries `*.ja.md` mirrors and generated copies that must not be treated",
				"It also carries generated copies that must not be treated",
			),
			swap(
				"Use keyword search only after the concern-owning indexes, as a final net. Never read a `*.ja.md`.",
				"Use keyword search only after the concern-owning indexes, as a final net.",
			),
			swap(
				"- Do NOT read or cite `*.ja.md` or generated documentation as authority.",
				"- Do NOT cite generated documentation as authority.",
			),
			swap(
				"- [ ] No `*.ja.md` read and generated trees excluded.",
				"- [ ] Generated trees excluded.",
			),
		),
		forFile(".claude/skills/repo-truth/SKILL.ja.md", anyLanguage,
			swap(
				"Markdown の多くは\n"+
					"`AGENTS.md` が読むことを禁じている `*.ja.md` 対訳であり、`docs/portal/**` /",
				"`docs/portal/**` /",
			),
			swap(
				"`repo-ops` §0 が定めていて、このスキルが緩めてはならないことが 2 つある:\n"+
					"\n"+
					"- **`*.ja.md` を決して読まない。** ヒットすること自体は*位置特定*として有用だが —— その話題が文書化されている\n"+
					"  証拠になる —— 読むのは隣にある英語原本である。\n"+
					"- **出典が食い違ったときの優先順位**",
				"`repo-ops` §0 が定めていて、このスキルが緩めてはならないことが 1 つある:\n"+
					"\n"+
					"- **出典が食い違ったときの優先順位**",
			),
			swap(
				"- ❌ `*.ja.md` を読む・引用する、生成物（`docs/portal/**`、`docs/godoc/**`、`docs/db-schema/**`、\n"+
					"  `docs/openapi/**`、`docs/coverage/**`）を権威として引用する。",
				"- ❌ 生成物（`docs/portal/**`、`docs/godoc/**`、`docs/db-schema/**`、`docs/openapi/**`、\n"+
					"  `docs/coverage/**`）を権威として引用する。",
			),
			swap(
				"- [ ] `*.ja.md` を読んでいない。生成ツリーを検索から除外した。",
				"- [ ] 生成ツリーを検索から除外した。",
			),
		),
		forFile(".claude/skills/resolve-merge/SKILL.ja.md", anyLanguage,
			swap(
				"- ❌ 生成物・lockfile・`.ja.md` を手で編集する、片側を選ぶ。",
				"- ❌ 生成物・lockfile を手で編集する、片側を選ぶ。",
			),
		),
		forFile(".claude/skills/how-to/SKILL.ja.md", anyLanguage,
			swap(
				"- ❌ 生成物・lockfile・`.ja.md` を手で編集する、片側を選ぶ。",
				"- ❌ 生成物・lockfile を手で編集する、片側を選ぶ。",
			),
		),
		forFile(".codex/skills/repo-truth/SKILL.ja.md", anyLanguage,
			swap(
				"一方、権威として扱ってはならない `*.ja.md` の対訳と生成コピーもあります。",
				"一方、権威として扱ってはならない生成コピーもあります。",
			),
			swap(
				"- `*.ja.md` や生成文書を権威として読み、引用しません。",
				"- 生成文書を権威として読み、引用しません。",
			),
			swap(
				"- [ ] `*.ja.md` を読まず、生成ツリーを除外した。",
				"- [ ] 生成ツリーを除外した。",
			),
		),
		forFile(".claude/skills/tools-upgrade/SKILL.md", anyLanguage,
			dockerReadmes,
		),
		forFile(".codex/skills/tools-upgrade/SKILL.md", anyLanguage,
			dockerReadmes,
		),
		forFile("docs/adr/0000-record-architecture-decisions.md", anyLanguage,
			drop(" (each ADR also needs its `.ja.md` translation)"),
		),
		forFile("scripts/lint/README.md", anyLanguage,
			drop(", translation pairs (`SKILL.ja.md` exists, carries no frontmatter, opens with a sync note, and its "+
				"heading-level sequence matches `SKILL.md`)"),
			drop(" A Codex skill also needs a\n"+
				"`SKILL.ja.md`, which is checked as a translation pair."),
		),
		forFile(".claude/skills/settle-comments/SKILL.md", anyLanguage,
			swap(
				"   Whichever is chosen, the English canonical file and its `.ja.md` translation — plus the log table in\n"+
					"   `docs/adr/README.md` and `docs/adr/README.ja.md` — are updated in the same change.",
				"   Whichever is chosen, the file and the log table in `docs/adr/README.md` are updated in the same\n"+
					"   change.",
			),
		),
		forFile("AGENTS.md", anyLanguage,
			swap(
				"**Documentation scope for agents** — the canonical sources are the English `README.md` and\n"+
					"`docs/**/*.md`. **Never read `*.ja.md` files: they are human-facing Japanese translations of\n"+
					"those canonical sources — read the canonical English original instead.**\n"+
					"\n"+
					"**One exception, and it is not an agent's to extend:** the skill that maintains a canonical /\n"+
					"translation pair (`canonicalize-doc`) may read the `*.ja.md` of the single pair it has been pointed\n"+
					"at, for that run only, because that pair is its subject — a sync that cannot read the side it\n"+
					"updates has to overwrite it blind or hand the work back, which ships a canonical beside a\n"+
					"translation a generation behind. This licenses no other `*.ja.md`, and everything else is still\n"+
					"reasoned from the English original.\n"+
					"\n"+
					"Also ignore the documentation-portal UI assets:\n"+
					"\n"+
					"```txt\n**/*.ja.md\ndocs/portal/**\n```",
				"**Documentation scope for agents** — the canonical sources are `README.md` and `docs/**/*.md`.\n"+
					"Ignore the documentation-portal UI assets:\n"+
					"\n"+
					"```txt\ndocs/portal/**\n```",
			),
		),
		forFile("docs/get-started/setup-repository.md", anyLanguage,
			swap(
				"1. Rewrite the contents of README.md and README.ja.md according to your project; replace or remove\n"+
					"   the repository-specific branch-rule exception in the maintainer-policy section.\n"+
					"2. If your project keeps its documentation in a single language, you may collapse the pair — for\n"+
					"   example by replacing README.md with the contents of README.ja.md.",
				"1. Rewrite the contents of README.md according to your project; replace or remove the\n"+
					"   repository-specific branch-rule exception in the maintainer-policy section.",
			),
			swap(
				"3. Rewrite the contents of [openapi.yaml](../../openapi/openapi.yaml) according to your project.",
				"2. Rewrite the contents of [openapi.yaml](../../openapi/openapi.yaml) according to your project.",
			),
		),
		forFile("docs/maintenance/docs-structure.md", anyLanguage,
			swap(
				"## 2. Japanese Documents\n"+
					"\n"+
					"A Japanese document sits **beside its English canonical**, named `<name>.ja.md`. The suffix is what\n"+
					"separates the languages; there is no separate directory, and the generator splits them by suffix.\n"+
					"\n"+
					"These files are displayed in the **Architecture (Japanese)** section.\n"+
					"\n"+
					"## 3. Section Documents",
				"## 2. Section Documents",
			),
			swap(
				"## 4. Japanese Section Documents\n"+
					"\n"+
					"A section's Japanese documents live in that same section directory, as `<name>.ja.md`. Nothing else\n"+
					"is needed — the generator finds them by suffix and files them under:\n"+
					"\n"+
					"```txt\nProject (Japanese)\n```\n"+
					"\n"+
					"## 5. Reserved Directories",
				"## 3. Reserved Directories",
			),
			drop("\n"+
				"docs/security/auth.ja.md"),
			drop("\n"+
				"Security (Japanese)"),
			drop("\n"+
				"|docs/*.ja.md|Japanese|"),
			drop("\n"+
				"|docs/<section>/*.ja.md|Japanese セクション|"),
		),
		forFile("docs/maintenance/portal-manifest.md", anyLanguage,
			swap(
				"  # Japanese\n"+
					"  - src: <source path>.ja.md\n"+
					"    dst: docs/portal/guides/ja/<flat-name>.ja.md\n"+
					"  - ...\n",
				"  - ...\n",
			),
			drop(" / `.ja.md`"),
			drop("\n"+
				"| `docs/*.ja.md` | items of section `architecture` (lang: ja) | Japanese counterparts |"),
			drop("\n"+
				"| `docs/<dir>/*.ja.md` | items of section `<dir>` (lang: ja) | Japanese counterparts |"),
			drop("     # Japanese\n"+
				"     - src: internal/controller/<new-package>/README.ja.md\n"+
				"       dst: docs/portal/guides/ja/controller-<new-package>.ja.md\n"),
		),
		forFile(".claude/README.md", anyLanguage,
			swap(
				"- **`skill-lint` does not check it.** The repository's skill conventions — frontmatter, the\n"+
					"  `SKILL.ja.md` pair, references that resolve — assume a skill this repository writes.",
				"- **`skill-lint` does not check it.** The repository's skill conventions — frontmatter and\n"+
					"  references that resolve — assume a skill this repository writes.",
			),
		),
		forFile(".claude/skills/settle-comments/SKILL.ja.md", anyLanguage,
			drop(" と `docs/adr/README.ja.md`"),
		),
		forFile(".codex/skills/settle-comments/SKILL.ja.md", anyLanguage,
			swap(
				"英語の正本・隣の `.ja.md`・英日両方の ADR ログ表を揃えて更新する",
				"正本と ADR ログ表を揃えて更新する",
			),
		),
		forFile(".claude/skills/context-map/SKILL.ja.md", anyLanguage,
			drop(" と隣の `.ja.md`"),
		),
		forFile(".claude/skills/glossary/SKILL.ja.md", anyLanguage,
			swap(
				"で、**`.ja.md`\n"+
					"ペアを持たない**——作らないこと、`canonicalize-doc` へ繋がないこと。",
				"である。",
			),
			drop("、`.ja.md` ペアの作成"),
		),
		forFile(".codex/skills/glossary/SKILL.ja.md", anyLanguage,
			drop("用語集には `.ja.md` ペアを作りません。"),
		),
		forFile(".claude/skills/commit/SKILL.ja.md", anyLanguage,
			drop("、`*.ja.md`"),
		),
		forFile(".claude/skills/go-upgrade/SKILL.ja.md", anyLanguage,
			dockerReadme,
			serverReadme,
			toolsReadme,
		),
		forFile(".claude/skills/manage-skill/SKILL.ja.md", anyLanguage,
			drop(" / `SKILL.ja.md`"),
		),
		forFile(".claude/skills/new-env/SKILL.ja.md", anyLanguage,
			envReadme,
			drop("\n"+
				"- 日本語のみ供与 → `env/README.ja.md` に日本語そのまま、`env/README.md` に英訳を記入"),
			envReadmePath,
			drop(" → `env/README.ja.md`"),
		),
		forFile(".claude/skills/portal-manifest-sync/SKILL.ja.md", anyLanguage,
			rootReadme,
			drop("\n"+
				"- 日本語: `docs/portal/guides/ja/<flat-hyphenated-name>.ja.md` <!-- skill-lint-ignore -->"),
			swap(
				"1. 英語 README を読み込む（`*.ja.md` sibling は Step 2 プリフライトで存在保証済み）",
				"1. README を読み込む",
			),
		),
		forFile(".claude/skills/repo-ops/SKILL.ja.md", anyLanguage,
			excludeGlob,
			swap(
				"このツリーの Markdown の多くは、読んではいけない日本語ミラーであり、`docs/` 配下に生成される文書はコードに遅れて追随する。そのためリポジトリ全体を素朴に検索すると、実際に答えを決めている唯一のファイルが埋もれる。",
				"`docs/` 配下に生成される文書はコードに遅れて追随する。そのためリポジトリ全体を素朴に検索すると、実際に答えを決めている唯一のファイルが埋もれることがある。",
			),
			swap(
				"手元で生成すると検索に当たるので明示的な glob が要る。`*.ja.md` にヒットすること自体は**所在の手がかり**として有用（その話題が文書化されている証拠）だが、`AGENTS.md` の「`*.ja.md` を読まない」規則どおり、隣の英語正本を読むこと。",
				"手元で生成すると検索に当たるので明示的な glob が要る。",
			),
		),
		forFile(".claude/skills/tool-map/SKILL.ja.md", anyLanguage,
			drop("\n"+
				"- [ ] skills スキャンから `*.ja.md` を除外した"),
		),
		forFile(".claude/skills/tools-upgrade/SKILL.ja.md", anyLanguage,
			dockerReadmes,
		),
		forFile(".codex/skills/go-upgrade/SKILL.ja.md", anyLanguage,
			dockerReadme,
			serverReadme,
			toolsReadme,
		),
		forFile(".codex/skills/manage-skill/SKILL.ja.md", anyLanguage,
			drop(" / `SKILL.ja.md`"),
		),
		forFile(".codex/skills/new-env/SKILL.ja.md", anyLanguage,
			drop("日本語対訳はこの対を `canonicalize-doc` で同期するときに開く。"),
			drop("\n"+
				"- 日本語のみ供与 → `env/README.ja.md` に日本語そのまま、`env/README.md` に英訳を記入"),
			envReadmePath,
			drop("`canonicalize-doc` で対訳を同期し、承認された日本語の説明と注記を反映する。"),
			swap(
				"`env/README.md` を更新し、`canonicalize-doc` で日本語対訳を同期する。",
				"`env/README.md` を更新する。",
			),
		),
		forFile(".codex/skills/portal-manifest-sync/SKILL.ja.md", anyLanguage,
			rootReadme,
			drop("\n"+
				"- 日本語: `docs/portal/guides/ja/<flat-hyphenated-name>.ja.md` <!-- skill-lint-ignore -->"),
			swap(
				"1. 英語 README を読み込む（`*.ja.md` sibling は Step 2 プリフライトで存在保証済み）",
				"1. README を読み込む",
			),
		),
		forFile(".codex/skills/repo-ops/SKILL.ja.md", anyLanguage,
			excludeGlob,
			swap(
				"このツリーの Markdown の多くは、読んではいけない日本語ミラーであり、`docs/` 配下に生成される文書はコードに遅れて追随する。そのためリポジトリ全体を素朴に検索すると、実際に答えを決めている唯一のファイルが埋もれる。",
				"`docs/` 配下に生成される文書はコードに遅れて追随する。そのためリポジトリ全体を素朴に検索すると、実際に答えを決めている唯一のファイルが埋もれることがある。",
			),
			swap(
				"手元で生成すると検索に当たるので明示的な glob が要る。`*.ja.md` にヒットすること自体は**所在の手がかり**として有用（その話題が文書化されている証拠）だが、`AGENTS.md` の「`*.ja.md` を読まない」規則どおり、隣の英語正本を読むこと。",
				"手元で生成すると検索に当たるので明示的な glob が要る。",
			),
		),
		forFile(".codex/skills/tool-map/SKILL.ja.md", anyLanguage,
			drop("\n"+
				"- [ ] skills スキャンから `*.ja.md` を除外した"),
		),
		forFile(".codex/skills/tools-upgrade/SKILL.ja.md", anyLanguage,
			dockerReadmes,
		),
		forFile(".claude/skills/sync-ai/SKILL.ja.md", anyLanguage,
			swap(
				"、`sh -n` を通し、`SKILL.md` / `SKILL.ja.md` の見出し数が一致していることを確かめる",
				"、`sh -n` を通す",
			),
		),
		forFile(".codex/skills/sync-ai/SKILL.ja.md", anyLanguage,
			swap(
				"さらに `sh -n` を実行し、`SKILL.md` / `SKILL.ja.md` の見出し数が一致することも確認する。",
				"さらに `sh -n` を実行する。",
			),
		),
		forFile(".codex/skills/back-prop/SKILL.ja.md", anyLanguage,
			drop(" から `*.ja.md` を除いた"),
		),
		forFile("docs/maintenance/docs-structure.ja.md", anyLanguage,
			drop("\n"+
				"|docs/*.ja.md|Japanese|"),
			drop("\n"+
				"|docs/<section>/*.ja.md|Japanese セクション|"),
		),
		forFile("docs/maintenance/portal-manifest.ja.md", anyLanguage,
			drop("\n"+
				"| `docs/*.ja.md` | section `architecture` の item (lang: ja) | 日本語版 |"),
			drop("\n"+
				"| `docs/<dir>/*.ja.md` | section `<dir>` の item (lang: ja) | 日本語版 |"),
			swap(
				" (`.md` / `.ja.md`)",
				" `.md`",
			),
		),
		forFile(".claude/skills/back-prop/SKILL.ja.md", anyLanguage,
			swap(
				"、`docs/architecture.md`。`*.ja.md` は除く）",
				"、`docs/architecture.md`）",
			),
		),
		forFile(".agents/closed-loop/skill-meta.yaml", anyLanguage,
			drop("    opportunity_predicate: \"対訳ペアの片側だけが変更された（`X.md` と `X.ja.md` の一方のみ）\"\n"),
		),
		forFile(".github/settings/checks.json", anyLanguage,
			drop("        \"docker/**/README.ja.md\",\n"),
		),
		forFile(".github/workflows/sync-versions-check.yaml", anyLanguage,
			drop("      - 'docker/**/README.ja.md'\n"),
		),
		forFile(".github/workflows/setup-scripts-check.yaml", anyLanguage,
			swap(
				"'boilerplate|ボイラープレート' README.md README.ja.md",
				"'boilerplate|ボイラープレート' README.md",
			),
		),
		forFile(gitleaksIgnore, anyLanguage,
			drop(envReadmeJaKey+"258\n"),
			drop(envReadmeJaKey+"261\n"),
			drop(envReadmeJaKey+"217\n"),
			drop(envReadmeJaKey+"219\n"),
			drop(envReadmeJaKey+"245\n"),
		),
		forFile(gitleaksIgnore, english,
			swap(
				envReadmeKey+"260",
				envReadmeKey+"259",
			),
			swap(
				envReadmeKey+"263",
				envReadmeKey+"262",
			),
			swap(
				envReadmeKey+"219",
				envReadmeKey+"218",
			),
		),
		forFile(gitleaksIgnore, japanese,
			swap(
				envReadmeKey+"260",
				envReadmeKey+"257",
			),
			swap(
				envReadmeKey+"263",
				envReadmeKey+"260",
			),
			swap(
				envReadmeKey+"219",
				envReadmeKey+"216",
			),
		),
		forFile(".graphifyignore", anyLanguage,
			drop("*.ja.md\n**/*.ja.md\n"),
		),
		forFile("scripts/agent/graphify-pending/main.go", anyLanguage,
			swap(
				"//\t*.ja.md         ファイル名のパターン",
				"//\t*.gen.sql       ファイル名のパターン",
			),
			swap(
				"// matchesGlob は `*.ja.md` のような、",
				"// matchesGlob は `*.gen.sql` のような、",
			),
		),
		forFile("scripts/agent/graphify-pending/main_test.go", anyLanguage,
			swap(
				"\t\t\tfiles := manifest(`{\"docs/rules.ja.md\":{\"semantic_hash\":\"stale\"},\"docs/rules.md\":{\"semantic_hash\":\"stale\""+
					"}}`)\n"+
					"\t\t\tfiles[\"docs/rules.ja.md\"] = body\n"+
					"\t\t\tfiles[\"docs/rules.md\"] = body\n"+
					"\t\t\tfiles[\"ignore\"] = \"*.ja.md\\n**/*.ja.md\\n\"",
				"\t\t\tfiles := manifest(`{\"docs/a.gen.sql\":{\"semantic_hash\":\"stale\"},\"docs/rules.md\":{\"semantic_hash\":\"stale\"}}"+
					"`)\n"+
					"\t\t\tfiles[\"docs/a.gen.sql\"] = body\n"+
					"\t\t\tfiles[\"docs/rules.md\"] = body\n"+
					"\t\t\tfiles[\"ignore\"] = \"*.gen.sql\\n**/*.gen.sql\\n\"",
			),
			swap(
				"\t\t\"拡張子パターンは深い階層にも当たる\":       {\"docs/adr/0001.ja.md\", \"*.ja.md\", true},\n"+
					"\t\t\"拡張子パターンは正本に当たらない\":        {\"docs/adr/0001.md\", \"*.ja.md\", false},",
				"\t\t\"拡張子パターンは深い階層にも当たる\":       {\"docs/adr/0001.gen.sql\", \"*.gen.sql\", true},\n"+
					"\t\t\"拡張子パターンは他の綴りに当たらない\":      {\"docs/adr/0001.md\", \"*.gen.sql\", false},",
			),
			swap(
				"\t\t\tassert.True(t, matchesGlob(\"rules.ja.md\", \"*.ja.md\"))",
				"\t\t\tassert.True(t, matchesGlob(\"rules.gen.sql\", \"*.gen.sql\"))",
			),
		),
		forFile("AGENTS.ja.md", anyLanguage,
			swap(
				"**エージェントにとってのドキュメント範囲** —— 正典は英語の `README.md` と `docs/**/*.md` です。\n"+
					"**`*.ja.md` ファイルは決して読まないでください。これらは正典の人間向け日本語訳であり、\n"+
					"正典である英語の原文を読んでください。** ドキュメントポータルの UI アセットも無視します:\n"+
					"\n"+
					"```txt\n**/*.ja.md\ndocs/portal/**\n```",
				"**エージェントにとってのドキュメント範囲** —— 正典は `README.md` と `docs/**/*.md` です。\n"+
					"ドキュメントポータルの UI アセットは無視します:\n"+
					"\n"+
					"```txt\ndocs/portal/**\n```",
			),
		),
		forFile("scripts/setup/remove-licensed-scanners/manifest.go", english,
			drop("const readmeJA = \".github/workflows/README.ja.md\"\n"+
				"\n"+
				"const makeReadmeJA = \".makefiles/README.ja.md\"\n"+
				"\n"+
				"const setupReadmeJA = \"scripts/setup/README.ja.md\"\n"+
				"\n"),
			drop("\t\t\t\t{\n\t\t\t\t\tfile: makeReadmeJA,\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"| `make setup-remove-licensed-scanners` | 資格情報または課金を要するスキャナ 2 件を撤去し、製品ごとにコミットします。 | \" +\n"+
				"\t\t\t\t\t\t\t\"`DRY_RUN=1` を付けると、書き込まずに撤去内容だけを報告します。 |\\n\",\n\t\t\t\t\t},\n\t\t\t\t},\n"+
				"\t\t\t\t{\n\t\t\t\t\tfile: setupReadmeJA,\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"|`remove-licensed-scanners/`|資格情報か有償のライセンスが要るスキャナ（SonarQube Cloud、CodeQL）を撤去し、製品ごとにコミットする。\" +\n"+
				"\t\t\t\t\t\t\t\"CodeQL のコミットは、このスクリプト、`make` ターゲット、検証のワークフローも消す|\\n\",\n\t\t\t\t\t},\n\t\t\t\t},\n"),
			drop("\t\t\t\t{\n\t\t\t\t\tfile: readmeJA,\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"|SonarQube Cloud Scan|`sonarqube.yaml`|SonarQube Cloud による一次ソースの解析。結果は Web API から読み戻して SARIF "+
				"へ変換する（**Sonar \" +\n"+
				"\t\t\t\t\t\t\t\"の品質ゲートでブロックする**。issue の一覧は報告専用。`SONAR_TOKEN` が必要。[資格情報を要するスキャナの撤去](#資格情報を要するスキャナの撤去)を参照）|\\n\",\n"+
				"\t\t\t\t\t\t\"| SonarQube Cloud | Go / JavaScript / TypeScript、Dockerfile、スキャナ設定、ワークフローの変更 | \\u2014 | \\u2014 （下記参照） |\\n\",\n"+
				"\t\t\t\t\t\t\"| `sonarqube.yaml` `sonarqube` | 15 | ベンダー側の解析キューが最大 10 分待つため。テストとカバレッジのゲートはそれぞれの所有ワークフローで実行する |\\n\",\n"+
				"\t\t\t\t\t\t\"\\n\" +\n\t\t\t\t\t\t\t\"SonarQube Cloud は pull request でのみ実行し、"+
				"対象 PR の所見を取得します。release ブランチは Sonar プロジェクトの main "+
				"ブランチではないため、SonarQube \" +\n"+
				"\t\t\t\t\t\t\t\"Cloud API は解析結果へのアクセスを拒否しました。保護ブランチにある既存の SonarQube Cloud アラートは、同じ ref の解析で更新されるまで残ることがあります。\\n\",\n"+
				"\t\t\t\t\t},\n\t\t\t\t\tfragments: []string{\n\t\t\t\t\t\t\" + `sonarqube.yaml`（SonarQube Cloud） **(gate, 品質ゲート)**\",\n"+
				"\t\t\t\t\t\t\" + `sonarqube.yaml`（SonarQube Cloud） **(gate, 品質ゲート)**\",\n"+
				"\t\t\t\t\t\t\"SonarQube Cloud はもっと単純な理由で未接続です。通知の元になる定期実行を持っていません。\",\n\t\t\t\t\t},\n\t\t\t\t},\n"),
			drop("\t\t\t\t{\n\t\t\t\t\tfile: readmeJA,\n\t\t\t\t\theadings: []string{\n"+
				"\t\t\t\t\t\t\"#### 資格情報を要するスキャナの撤去\",\n"+
				"\t\t\t\t\t},\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"|CodeQL Scan|`code-ql.yaml`|`security-extended` スイートでの CodeQL 解析。言語ごとに matrix を分け、`go` / \" +\n"+
				"\t\t\t\t\t\t\t\"`javascript-typescript`（scripts）/ `actions`（ワークフロー定義そのもの）を対象とする|\\n\",\n"+
				"\t\t\t\t\t\t\"| CodeQL | Go / TypeScript / Actions 定義の変更 PR | 同上 | 週次 |\\n\",\n"+
				"\t\t\t\t\t\t\"| `code-ql.yaml` `codeql` | 30 | 上限は matrix の最も遅い leg に掛かるが、`go` 以外の leg には完了実行が無く実測できない。加えて \" +\n"+
				"\t\t\t\t\t\t\t\"`security-extended` は従前の値を測ったスイートより大きい |\\n\",\n"+
				"\t\t\t\t\t\t\"|Licensed Scanners Removal Check|`licensed-scanners-removal-check.yaml`|ライセンス条件付きのスキャナを撤去し、その後も "+
				"`make \" +\n"+
				"\t\t\t\t\t\t\t\"pin-actions-check` / `make egress-check` / `make pr-checks-check` / Markdown lint "+
				"が緑であることを検証する。いずれも「どの \" +\n"+
				"\t\t\t\t\t\t\t\"workflow も参照しないエントリ」で落ちるため、取りこぼしは撤去を走らせたリポジトリでしか現れない|\\n\",\n"+
				"\t\t\t\t\t\t\"\\n\" +\n\t\t\t\t\t\t\t\"`自前の Go ソース` と `自前の TypeScript ソース` の行には"+
				"ベンダーホスト型のスキャナも乗っています。Sonar はこの表で唯一「ルール単位で担当 1 \" +\n"+
				"\t\t\t\t\t\t\t\"つ」から意図的に外れています。品質ゲートは静的解析・重複と Sonar 自身の issue 分類をまとめて判定し、カバレッジの閾値は Go / TypeScript \" +\n"+
				"\t\t\t\t\t\t\t\"のテストワークフローがそれぞれ担います。両者が認識する検出で PR が 2 回赤くなり得ますが、それを受け入れているのは、ベンダーの判定を捨てると「スキャンは報告するが run \" +\n"+
				"\t\t\t\t\t\t\t\"はそのままマージされる」状態になるためです。\\n\",\n"+
				"\t\t\t\t\t},\n\t\t\t\t\tfragments: []string{\n\t\t\t\t\t\t\"、`01:15` CodeQL\",\n"+
				"\t\t\t\t\t\t\"`code-ql.yaml`（`javascript-typescript` レグ）+ \",\n"+
				"\t\t\t\t\t\t\"+ `code-ql.yaml`（`actions` レグ）\",\n\t\t\t\t\t},\n\t\t\t\t},\n"),
		),
		forFile("scripts/setup/remove-licensed-scanners/manifest.go", japanese,
			drop("const readmeEN = \".github/workflows/README.md\"\n"+
				"\n"+
				"const makeReadmeEN = \".makefiles/README.md\"\n"+
				"\n"+
				"const setupReadmeEN = \"scripts/setup/README.md\"\n"+
				"\n"),
			drop("\t\t\t\t{\n\t\t\t\t\tfile: makeReadmeEN,\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"| `make setup-remove-licensed-scanners` | Removes the two scanners that need credentials or billing, committing \" +\n"+
				"\t\t\t\t\t\t\t\"once per product. | `DRY_RUN=1` reports what it would remove without writing. |\\n\",\n\t\t\t\t\t},\n\t\t\t\t},\n"+
				"\t\t\t\t{\n\t\t\t\t\tfile: setupReadmeEN,\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"|`remove-licensed-scanners/`|Remove the scanners that need a credential or a paid licence (SonarQube Cloud, \" +\n"+
				"\t\t\t\t\t\t\t\"CodeQL), with one commit per product. The CodeQL commit also removes this script, its `make` target, and its \" +\n"+
				"\t\t\t\t\t\t\t\"check workflow|\\n\",\n\t\t\t\t\t},\n\t\t\t\t},\n"),
			drop("\t\t\t\t{\n\t\t\t\t\tfile: readmeEN,\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"|SonarQube Cloud Scan|`sonarqube.yaml`|SonarQube Cloud analysis of first-party source, read back "+
				"over the Web \" +\n"+
				"\t\t\t\t\t\t\t\"API and converted to SARIF (**gates on Sonar's quality gate**, issue list report-only; needs "+
				"`SONAR_TOKEN`, \" +\n"+
				"\t\t\t\t\t\t\t\"see [Removing the credential-bearing scanners](#removing-the-credential-bearing-scanners))|\\n\",\n"+
				"\t\t\t\t\t\t\"| SonarQube Cloud | Go / JavaScript / TypeScript, Dockerfile, scanner config, or workflow changes | \\u2014 | "+
				"\\u2014 (see below) |\\n\",\n"+
				"\t\t\t\t\t\t\"| `sonarqube.yaml` `sonarqube` | 15 | vendor-side analysis can queue for up to 10 minutes; test and "+
				"coverage \" +\n"+
				"\t\t\t\t\t\t\t\"gates run in their owning workflows |\\n\",\n"+
				"\t\t\t\t\t\t\"\\n\" +\n\t\t\t\t\t\t\t\"SonarQube Cloud runs only for pull requests and "+
				"fetches findings for the PR being analyzed. The "+
				"SonarQube \" +\n"+
				"\t\t\t\t\t\t\t\"Cloud API refused access to the release branch analysis under its restrictions on non-main "+
				"branches. Existing \" +\n"+
				"\t\t\t\t\t\t\t\"SonarQube Cloud alerts on protected branches may stay open until an analysis of the same ref "+
				"updates them.\\n\",\n"+
				"\t\t\t\t\t},\n\t\t\t\t\tfragments: []string{\n\t\t\t\t\t\t\" + `sonarqube.yaml` (SonarQube Cloud) **(gate, quality gate)**\",\n"+
				"\t\t\t\t\t\t\" + `sonarqube.yaml` (SonarQube Cloud) **(gate, quality gate)**\",\n"+
				"\t\t\t\t\t\t\" SonarQube Cloud is unconnected for a plainer one: "+
				"it has no scheduled run to notify from.\",\n\t\t\t\t\t},\n\t\t\t\t},\n"),
			drop("\t\t\t\t{\n\t\t\t\t\tfile: readmeEN,\n\t\t\t\t\theadings: []string{\n"+
				"\t\t\t\t\t\t\"#### Removing the credential-bearing scanners\",\n"+
				"\t\t\t\t\t},\n\t\t\t\t\tblocks: []string{\n"+
				"\t\t\t\t\t\t\"|CodeQL Scan|`code-ql.yaml`|CodeQL analysis on the `security-extended` suite, one matrix leg per "+
				"language: \" +\n"+
				"\t\t\t\t\t\t\t\"`go`, `javascript-typescript` (scripts) and `actions` (the workflow definitions themselves)|\\n\",\n"+
				"\t\t\t\t\t\t\"| CodeQL | Go / TypeScript / Actions-definition-change PRs | same as above | weekly |\\n\",\n"+
				"\t\t\t\t\t\t\"|Licensed Scanners Removal Check|`licensed-scanners-removal-check.yaml`|Remove the "+
				"licence-conditional \" +\n"+
				"\t\t\t\t\t\t\t\"scanners and verify `make pin-actions-check` / `make egress-check` / `make pr-checks-check` / "+
				"Markdown lint \" +\n"+
				"\t\t\t\t\t\t\t\"stay green afterwards \\u2014 each of those fails on an entry no workflow references, so a missed "+
				"one surfaces only \" +\n"+
				"\t\t\t\t\t\t\t\"in the repository that ran the removal|\\n\",\n"+
				"\t\t\t\t\t\t\"| `code-ql.yaml` `codeql` | 30 | the limit covers whichever matrix leg is slowest, and no leg but "+
				"`go` has a \" +\n"+
				"\t\t\t\t\t\t\t\"completed run to measure; `security-extended` is also a larger suite than the one the previous "+
				"value was \" +\n"+
				"\t\t\t\t\t\t\t\"measured against |\\n\",\n"+
				"\t\t\t\t\t\t\"\\n\" +\n\t\t\t\t\t\t\t\"The `First-party Go source` and "+
				"`First-party TypeScript source` rows carry the vendor-hosted "+
				"scanner as well. \" +\n"+
				"\t\t\t\t\t\t\t\"Sonar is the one deliberate departure from \\\"one owner per rule\\\" in this table. Its quality gate "+
				"judges static \" +\n"+
				"\t\t\t\t\t\t\t\"analysis and duplication alongside its own issue taxonomy, while the Go and TypeScript test "+
				"workflows own \" +\n"+
				"\t\t\t\t\t\t\t\"coverage thresholds. A finding both engines recognize can still turn a pull request red twice; that "+
				"is \" +\n"+
				"\t\t\t\t\t\t\t\"accepted because discarding the vendor's verdict entirely would leave the scan reporting into a run "+
				"that \" +\n"+
				"\t\t\t\t\t\t\t\"merged regardless.\\n\",\n"+
				"\t\t\t\t\t},\n\t\t\t\t\tfragments: []string{\n\t\t\t\t\t\t\", `01:15` CodeQL\",\n"+
				"\t\t\t\t\t\t\"`code-ql.yaml` (`javascript-typescript` leg) + \",\n"+
				"\t\t\t\t\t\t\" + `code-ql.yaml` (`actions` leg)\",\n\t\t\t\t\t},\n\t\t\t\t},\n"),
			swap(
				"const readmeJA = \".github/workflows/README.ja.md\"",
				"const readmeJA = \".github/workflows/README.md\"",
			),
			swap(
				"const makeReadmeJA = \".makefiles/README.ja.md\"",
				"const makeReadmeJA = \".makefiles/README.md\"",
			),
			swap(
				"const setupReadmeJA = \"scripts/setup/README.ja.md\"",
				"const setupReadmeJA = \"scripts/setup/README.md\"",
			),
		),
		forFile(".claude/skills/manage-skill/SKILL.md", anyLanguage,
			swap(
				"ALWAYS use it before hand-editing a `SKILL.md` or `SKILL.ja.md`.",
				"ALWAYS use it before hand-editing a `SKILL.md`.",
			),
			swap(
				"those have `sync-readme` / `canonicalize-doc` / `back-prop`",
				"those have `sync-readme` / `back-prop`",
			),
		),
		forFile(".codex/skills/manage-skill/SKILL.md", anyLanguage,
			swap(
				"ALWAYS use it before hand-editing a `SKILL.md` or `SKILL.ja.md`.",
				"ALWAYS use it before hand-editing a `SKILL.md`.",
			),
			swap(
				"those have `sync-readme` / `canonicalize-doc` / `back-prop`",
				"those have `sync-readme` / `back-prop`",
			),
		),
		forFile(".claude/skills/sync-readme/SKILL.md", anyLanguage,
			drop("### 6. Chain into `canonicalize-doc` to sync the translation\n"+
				"\n"+
				"After the canonical README is written:\n"+
				"\n"+
				"1. Check whether a sibling translation file exists (e.g., `README.ja.md` next to the updated `README.md`).\n"+
				"2. If it does, invoke the `canonicalize-doc` skill via the Skill tool with:\n"+
				"    - source path: the canonical README that was just updated\n"+
				"    - direction: `translation-from-canonical` (or `sync-both` with the canonical as source of truth, if the "+
				"translation already exists)\n"+
				"3. If no translation file exists, skip this step and report that the canonical was updated standalone.\n"+
				"\n"+
				"The chained `canonicalize-doc` call will perform its own `AskUserQuestion` confirmation; that is expected "+
				"and not redundant — it lets the user veto the translation sync if needed.\n"+
				"\n"),
			swap(
				"### 7. Verify with Markdown Lint",
				"### 6. Verify with Markdown Lint",
			),
			swap(
				"### 8. Final verification",
				"### 7. Final verification",
			),
			swap(
				"After writing the canonical README (and after `canonicalize-doc` has produced any translation), run:",
				"After writing the canonical README, run:",
			),
		),
		forFile(".codex/skills/sync-readme/SKILL.md", anyLanguage,
			drop("### 6. Chain into `canonicalize-doc` to sync the translation\n"+
				"\n"+
				"After the canonical README is written:\n"+
				"\n"+
				"1. Check whether a sibling translation file exists (e.g., `README.ja.md` next to the updated `README.md`).\n"+
				"2. If it does, invoke the `canonicalize-doc` skill via the Skill tool with:\n"+
				"    - source path: the canonical README that was just updated\n"+
				"    - direction: `translation-from-canonical` (or `sync-both` with the canonical as source of truth, if the "+
				"translation already exists)\n"+
				"3. If no translation file exists, skip this step and report that the canonical was updated standalone.\n"+
				"\n"+
				"The chained `canonicalize-doc` call will perform its own `ask the user explicitly` confirmation; that is "+
				"expected and not redundant — it lets the user veto the translation sync if needed.\n"+
				"\n"),
			swap(
				"### 7. Verify with Markdown Lint",
				"### 6. Verify with Markdown Lint",
			),
			swap(
				"### 8. Final verification",
				"### 7. Final verification",
			),
			swap(
				"After writing the canonical README (and after `canonicalize-doc` has produced any translation), run:",
				"After writing the canonical README, run:",
			),
		),
		forFile("docs/get-started/setup-repository.ja.md", anyLanguage,
			swap(
				"1. [README.md](../../README.md), [README.ja.md](../../README.ja.md) の内容をプロジェクトに合わせて書き換え、メンテナ方針節にあるこのリポジトリ固有の"+
					"ブランチ規則の例外は置き換えるか削除してください。\n"+
					"2. ドキュメントを 1 言語に絞るなら、対を畳んでも構いません（例えば [README.md](../../README.md) を [README.ja.md](../../README.ja.md) "+
					"の内容で置き換える）。\n"+
					"3. [openapi.yaml](../../openapi/openapi.yaml) の内容をプロジェクトに合わせて書き換えてください。",
				"1. [README.md](../../README.md) の内容をプロジェクトに合わせて書き換え、メンテナ方針節にあるこのリポジトリ固有のブランチ規則の例外は置き換えるか削除してください。\n"+
					"2. [openapi.yaml](../../openapi/openapi.yaml) の内容をプロジェクトに合わせて書き換えてください。",
			),
		),
		forFile(".claude/skills/sync-readme/SKILL.ja.md", anyLanguage,
			drop("### 6. `canonicalize-doc` をチェーンして翻訳を同期\n"+
				"\n"+
				"canonical README の書き込み完了後:\n"+
				"\n"+
				"1. 兄弟の翻訳ファイル（例: 更新した `README.md` の隣の `README.ja.md`）の有無を確認する。\n"+
				"2. 存在する場合、Skill ツールで `canonicalize-doc` を起動する。引数は:\n"+
				"    - source パス: 今回更新した canonical README\n"+
				"    - direction: `translation-from-canonical`（翻訳が既に存在するなら `sync-both`、source of truth は canonical）\n"+
				"3. 翻訳ファイルが存在しない場合は本ステップをスキップし、canonical のみ更新した旨を報告する。\n"+
				"\n"+
				"チェーンで呼び出された `canonicalize-doc` 自身が改めて `AskUserQuestion` で確認を行うのは期待される動作（冗長ではない）。ユーザーが翻訳同期を veto できる余地を残すため。\n"+
				"\n"),
			swap(
				"### 7. Markdown Lint による検証",
				"### 6. Markdown Lint による検証",
			),
			swap(
				"### 8. 最終検証",
				"### 7. 最終検証",
			),
		),
		forFile(".codex/skills/sync-readme/SKILL.ja.md", anyLanguage,
			drop("### 6. `canonicalize-doc` をチェーンして翻訳を同期\n"+
				"\n"+
				"canonical README の書き込み完了後:\n"+
				"\n"+
				"1. 兄弟の翻訳ファイル（例: 更新した `README.md` の隣の `README.ja.md`）の有無を確認する。\n"+
				"2. 存在する場合、Skill ツールで `canonicalize-doc` を起動する。引数は:\n"+
				"    - source パス: 今回更新した canonical README\n"+
				"    - direction: `translation-from-canonical`（翻訳が既に存在するなら `sync-both`、source of truth は canonical）\n"+
				"3. 翻訳ファイルが存在しない場合は本ステップをスキップし、canonical のみ更新した旨を報告する。\n"+
				"\n"+
				"チェーンで呼び出された `canonicalize-doc` 自身が改めて `ask the user explicitly` で確認を行うのは期待される動作（冗長ではない）。ユーザーが翻訳同期を veto "+
				"できる余地を残すため。\n"+
				"\n"),
			swap(
				"### 7. Markdown Lint による検証",
				"### 6. Markdown Lint による検証",
			),
			swap(
				"### 8. 最終検証",
				"### 7. 最終検証",
			),
		),
		forFile(".claude/README.ja.md", anyLanguage,
			drop("- **英語が canonical。** skill / README 本文は命令形の英語で書き、対になる `*.ja.md` は `canonicalize-doc`\n"+
				"  skill で同期する人間向け参考訳です。ユーザーへの実行時出力は引き続き `CLAUDE.md` に従います（日本語）。\n"),
		),
	)
}
