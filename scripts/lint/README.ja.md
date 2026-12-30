# scripts/lint

文書、規約、マイグレーション、カバレッジの検査。

|スクリプト|説明|実行元|
|---|---|---|
|`mermaid-lint/`|リポジトリ内 Markdown の ` ```mermaid ` フェンスを全抽出し（除外範囲は `markdownlint-cli2` と同一）、実 `mermaid.parse` で構文検証する（DOM は `linkedom` で供給）。壊れた図が 1 つでもあれば非 0 で終了。`markdownlint` は Markdown の体裁しか見ず図の文法を見ない、その穴を塞ぐ。|`make md-lint` / `make md-mermaid-lint`|
|`markdown-format-needed/`|PR のマージコミットが、Markdown の書式の検査が読むものを変えたかを判定し、変えていなければ `skip` を出力する|`md-lint.yaml`|
|`skill-lint/`|`.claude/**` のスキル / エージェント定義を意味的に検査する: frontmatter（`name` がディレクトリ / ファイル名と一致、`name` + `description` の存在）、対訳ペア（`SKILL.ja.md` の存在・frontmatter 不在・冒頭の翻訳注記・見出しレベル列が `SKILL.md` と一致）、参照の実在性（本文の `` `make <target>` `` が `Makefile` / `.makefiles/**` に実在、インラインコード中のリポジトリルート相対パスが実在）、スキル横断の節番号参照（`` `repo-ops` §19 `` が `repo-ops/SKILL.md` の実際に宣言する番号付き節に解決する。この検査だけは `.codex/**` も読む）。あわせて各 skill / agent が `.codex/**` にも存在することと、両方の環境が禁止する make ターゲットが同じことを検査する。スキル定義はエージェントの指示書でありながら、記述と実態の一致を誰も検査しておらず、片側の AI 環境にだけ入った skill にも誰も気づかない — その穴を塞ぐ。検査範囲と ignore ディレクティブは [Skill Lint](#skill-lint) を参照。|`make md-lint` / `make md-skill-lint`|
|`doc-ref-lint/`|ADR のファイル名 / H1 / 参照の整合と、英日ドキュメント対の存在を検査する。ADR 参照は番号と併せてファイル名の slug を持つため、再採番が黙って別の ADR を指すことはない。`docs/spec/**` は日本語版の spec 一式が入るまで対訳存在チェックから意図的に除外している。|`make md-lint` / `make md-doc-ref-lint`|
|`premise-lint/`|[docs/rules.md](../../docs/rules.md) の *No premise the document will outlive* を機械化したもの。テンプレート作成後も残る Markdown（`docs/adr/**` / `docs/design/**` / `docs/rules.md` / 各層 README …）をマーカー除去後の姿で読み、テンプレートから作成した瞬間に真でなくなる自己参照があれば落とす。前提を書いてよいのは、セットアップが書き換え・削除する `README*` / `docs/get-started/**` と、`boilerplate-only` / `sample-api` マーカーで囲った領域だけ。同じ語の別語義は `allowances.go` へ理由付きで宣言する。|`make md-premise-lint` <!-- boilerplate-only:line -->|
|`marker-baseline/`|撤去マーカー（`boilerplate-only` / `sample-api` / `doc-pair` / `lang-choice`）の行数をファイルごとに `baseline.json` へ固定し、動いたら落とす。発火する本物のマーカーと、規約を説明する例示とは同じ形をしているため、除去側は後者を `markerLiteralFiles` で宣言する。宣言し忘れると、除去が中断する（声が出る）か、例示した区域が黙って消える（空フェンスは valid な Markdown なので誰も鳴らない）。どちらの経路でも唯一の手がかりは「マーカー行が増えたこと」なので、そこを判断の場にする——ベースラインを更新するか、ファイルを宣言するか。再生成は `go run ./scripts/lint/marker-baseline --write`。|`md-lint.yaml`, `make go-test-scripts` <!-- boilerplate-only:line -->|
|`migration-lint/`|`database/migrations` の連番について、重複（`-check duplicate`）と欠番（`-check gap`）を検査する。読むのは `<連番>_<名前>.<kind>.sql` の最初の `_` より前で、up / down は `-kind` で切り替える。判定がシェルのレシピではなく Go に在るのは、この検査の壊れ方が「何も検査しなくなる」方向に出るためで、そこはテストで固定できるがシェルのパイプラインでは固定できない。|`make check-migration-up-version` / `check-migration-down-version` / `check-migration-up-gap` / `check-migration-down-gap`|
|`compose-lint/`|`docker-compose.yaml` のサービス宣言を、compose 自身のスキーマではなくこのリポジトリが守りたい規則に照らして検査する。規則は 2 つある。compose は後の文書も重ねて読むので、どちらのファイルも YAML の文書は 1 つだけにする。1 つ目は、app 層として起動されるサービスが `healthcheck` を宣言していること。その一覧はここに書き写さず [`.makefiles/docker/compose.mk`](../../.makefiles/docker/compose.mk) の `APP_SERVICES` から読むので、両者がずれようがない。2 つ目は、同じファイルの `TOOL_RUNNERS` に挙がるツールランナーについてである。どれも、リポジトリの直下を context にして `docker/tools/Dockerfile` から組む。イメージの名前が、組み立ての読む物を表すようにするためである。override [`docker/tools/compose.yaml`](../../docker/tools/compose.yaml) は、手元のイメージの名前、`pull_policy: never`、`build: !reset null` だけを決める。`pin-images` がこのファイルを読まないためである。これらのファイルを判定するものが何も無かった穴を埋める —— `shell-lint` は `*.sh` しか読まず、`trivy config` は compose のチェックを持たず（[`trivy-config.yaml`](../../.github/workflows/trivy-config.yaml) 自身がそう述べている）、`pin-images-check` が見るのは image の digest 固定だけで、app 層を起動する CI ジョブは無い。`APP_SERVICES` に挙がっているのに compose に無いサービスは合格ではなくエラーにする。読めないファイルとサービスを 1 つも宣言しないファイルも同じで、何も見ていない実行がクリーンに読めてはならない。構文と補間は docker compose 自身の担当。|`make compose-lint` / CI `compose-lint.yaml`|
|`cover-gate/`|プロファイルの文の数から総カバレッジを計算し、`-threshold` の値を下回れば非 0 で終了する。比べるのは丸める前の値である。`go tool cover -func` の `total:` 行は小数第 1 位に丸めてあり、下限が 95 でも 94.95% を通してしまう。重複して載るブロックは、`go tool cover` と同じく 1 回だけ数える。プロファイルに載る文はすべて数えるので、`go tool cover -func` が合計に入れない、パッケージ直下の関数リテラルの文も入る。壊れたプロファイル、空のプロファイル、文の数が 2,147,483,647 を超えるプロファイルは、カバレッジ不足ではなくツールの失敗として落ちる。|`make cover-gate` / `make cover-scripts`|
|`dao-typecheck/`|Go のコードが、生成された GORM Gen の DAO を許した形だけで使っているかを、型まで調べる。`go list -export -deps -test -json ./...` の出力を読み、列の PostgreSQL の型を生成されたモデルの `type:` タグから取る。それ以外の使い方（uuid の列と numeric の列の比較、変数を通した列の受け渡し、列を 1 つも更新しない更新など）はすべて違反にする。一覧に載ったファイルを読めない、タグの無い列がある、schema を読めない場合は、合格ではなくツールのエラーになる。GORM に依存する自分のモジュールのパッケージを、`-skip` で挙げたものとその下を除き、テストも含めてすべて調べる。[`rdb` の README](../../internal/infrastructure/rdb/README.ja.md#dao) に挙げた規則も加え、列の既定値はダンプした schema から読む。手で書いた SQL は、パッケージの `fixed_sql.yaml` と照らし合わせる。読めない台帳と、`internal/infrastructure/rdb/` の下にあって調べるパッケージの外にある台帳は、ツールのエラーになる。|`make go-dao-typecheck-ci` / `go-lint.yaml`|

## Skill Lint

`skill-lint/` は、Makefile のターゲット一覧・ファイルシステム・見出し抽出から機械的に導出できることだけを主張する（文面の良し悪しは判断しない）。参照検査が読むのは**コードフェンス外のインラインコードスパン**に限る（フェンス内は例示・出力サンプルであり実在性を保証しない）。

パス参照は、パスであることが一意に決まるときだけ検査する: 先頭セグメントがリポジトリルート直下の実在エントリであり、かつ末尾が `/` か basename にドットを含むもの。これにより Go の import パス（`database/sql`）、パッケージ修飾シンボル（`pkg/ptr.Copy`）、省略記法（`internal/controller/handler/...`）、文脈相対のファイル名（`SKILL.md`）は意図的に対象外となる — いずれも解決先が一意に決まらない。`<placeholder>` / `*` / `**` / `{a,b}` はパターンとして解決し、パスは参照元ファイルからの相対でも解決を試みる（スキルが同梱する `scripts/` を指せるようにするため）。

仮定の例示・任意配置・対向 AI ツール側リポジトリのファイルなど、意図的に不在な参照には、その行のどこかに ignore ディレクティブを置く:

```markdown
- `internal/controller/handler/debug/README.md` → `docs/portal/guides/controller-handler-debug.md` (if it were added) <!-- skill-lint-ignore -->
```

**スキル横断の節番号参照** —— `` `repo-ops` §19 ``、`` `repo-ops` section 19 ``、`` `repo-ops` の §19 ``
—— は、そのスキルの `SKILL.md` が宣言する番号付き見出し `## N.` に照らして解決する。この検査だけは
`.claude/**` に加えて `.codex/**` も読み、索引はツリーごとに別で作る。Codex 側の文書の参照は Codex 側の
写しを指すので、Claude 側の採番で判定すると、同期途中に実在する節を「無い」と報告してしまう。

make ターゲットやパスと違い、採番し直された節は参照を構文として壊さない —— 別の場所を指すだけであり、
それは「エージェントが誤った手順を実行する」形で表に出る。意図的に**判定しない**ケースが 2 つある:
インストール済みスキルでない名前（code span 中の無関係な語かもしれない）と、番号付き節を 1 つも宣言して
いないスキル（別の見出し規約かもしれない）。スキル名が code span に入っていることを要求しているのが、
`RFC 7235 section 3` を巻き込まない仕掛けである。

2 つの AI 環境の定義をまたぐ検査は**存在のみ**に限る: `.claude/skills/<name>/` には `.codex/skills/<name>/` があり（逆も同様）、`.claude/agents/<name>.md` には `.codex/agents/<name>.toml` があり（逆も同様）、Codex の各スキルは README が定める `SKILL.md` + `agents/openai.yaml` を持つこと。Codex のスキルには `SKILL.ja.md` も必須で、対訳ペアとして検査する。

本文の追随は意図的に検査しない。`sync-ai` は逐語コピーではなく意味ポートであり、`CLAUDE.md` ↔ `AGENTS.md` の言い換え・Claude 固有機構の適応・凝縮スタイルへの書き下ろしといった意図的な差分が恒久的に残る（共通スキルのうち少なからぬ数は、見出し集合がまったく重ならない）。存在の対応であれば例外は宣言可能な件数に収まり、それでいて肝心の事故 — 片側の環境にだけマージされた skill — は捕まえられる。

意図的に片側の環境だけへ置く skill は、`skill-lint/allowlist.go` の `platformOnlySkills` へ**理由付きで**登録する。理由が空の登録は落ち、両環境に揃った（あるいはどちらにも無くなった）skill の登録も落ちるので、例外リストが例外より長生きすることはない。**この仕組みの正典はここで、他のドキュメントは再掲せずここへリンクする。**

エージェント役割にはこの逃げ道が無く、対応は無条件に要求される。意図的に片側だけへ置いたエージェントはこれまで無く、例外の表を用意してもエントリが 0 件になる — 例外機構は実際の事例が出てから足す。

`.claude/settings.json` が拒む make ターゲットと、`.codex/rules/*.rules` が禁止する make ターゲットは、同じでなければならない。**片方を変えるときは、両方を一緒に変える**。Makefile が宣言する全部のターゲットを、そのままの名前と `ai-` の付いた名前の両方で比べる。`-%` のターゲットは、`%` のどの値も止める規則が在るときだけ、禁止と数える。意図した差は、`skill-lint/allowlist.go` の `oneSidedDenies` へ、禁止している側と理由を付けて登録する。理由が空の登録、差が無くなった登録、ターゲットが存在しない登録は落ちる。`setup-` のターゲットは無くてもよい。`make setup-verify` が初期化のターゲットを消すためである。

比べるのは `make <target>` だけの形である。どちらも禁止していないターゲット、確認を求める Codex の規則、`make -s <target>` のようにターゲットの前に置いた語は見ない。Codex の規則は先頭からの語の並びで照合し、この形を書けないためである。`prefix_rule` に文字列と並びをそのまま渡す形のほかを使った Codex の規則のファイルは、飛ばさずに落とす。

本リポジトリが書いていない skill は、`skill-lint/allowlist.go` の `externalSkills` へやはり理由付きで登録して、上の全検査から外す。それらは [`.claude/scripts/bootstrap-external-skills.sh`](../../.claude/README.ja.md) が pin 済みのパッケージから展開するもので gitignore されており、frontmatter も対訳も参照するパスも upstream が決める — 参照先の多くは実行後にしか存在しない成果物である。検査してもここでは誰も対応できない指摘が出るだけで、対応できない指摘を出すゲートは読まれなくなる。チェックアウトに存在しないことがこれらの登録では正常なので、腐り検査は持たせない。着地先ディレクトリ*への*パス参照は、存在しないではなく存在するものとして解決する — この仕組みを説明する文書はいずれもそのディレクトリ名を書くことになり、実在を要求する検査はどれも通せないため。解決するのは宣言済みの名前だけなので、綴り違いは従来どおり落ちる。
