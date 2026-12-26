> **このファイルは `SKILL.md` の日本語訳です。**
> 直接編集しないでください。内容の変更が必要な場合は canonical な `SKILL.md`（英語版）を更新し、その後この日本語訳を同期してください。
> Claude Code のスキルとしては `SKILL.md` のみが読み込まれます。このファイルはスキル本体ではなく、レビューや学習用の翻訳ドキュメントです。

# 全バージョン一括更新

このスキルはリポジトリ全体のバージョン判断を束ねる integrator である。判断はここで行い、書き込みは管掌スキルが行う。ユーザーに見える質問・計画・報告はすべて日本語。質問はすべて `AskUserQuestion` で行い、選択肢は番号付きで推奨を先頭に置く（`1. (推奨) ...`）。

## 権限と範囲

計画前に `AGENTS.md`、`docs/rules.md`、`docs/design/security.md`、`docs/adr/0095-malicious-package-detection-via-cooldown.md`、以下で名指しする管掌スキルすべての `SKILL.md`、現在の宣言を読む。作業は `make -s base-branch` が解決する、数値比較で最新の release base（既存 PR があればその `baseRefName`）から切った feature worktree で行う。`base-branch` は `ai-<target>` 規則の例外（出力そのものが成果物）なので素のまま呼ぶ。それ以外の make ターゲットは `ai-<target>` で呼び、`rg` / `fd` を使う。各 cooldown を決めるのはこのシートの要約ではなく、リポジトリ自身のゲートと lockfile 設定である。ホストツールのインストールや cooldown 方針の変更を自分の判断で行わない。

承認された範囲に限り書き込める対象: `mise.toml` と `mise.tool.toml`、`python/*.in` と生成物 `python/*.txt`、`go.mod` / `go.sum` / `vendor/`、各リポジトリの `package.json` / `pnpm-lock.yaml` / `pnpm-workspace.yaml`（最後は承認された exact 例外に限る）、Dockerfile と Compose の image 参照および `docker/images-pin.toml`、外部 Action の tag コメントおよび `.github/actions-pin.toml`、security 設計が定める日付付き bypass ファイル。管掌スキルの範囲はより狭く、狭い側が優先する。生成ソース・Python の hash lock・SHA / digest lock を手で編集しない。`AGENTS.md` と既存 migration は編集しない。バージョン更新を通すためだけにアプリの挙動・workflow の入力・コンテナ設定を変えない——それは別の判断として提示する。

## 1. 直接 pin をすべて棚卸しする

upstream に問い合わせる前に、すべての直接宣言の現行 exact バージョンと所在を記録する。

| 対象 | 直接宣言 | resolver / 管掌 |
| --- | --- | --- |
| ツールとランタイム | `mise.toml` と `mise.tool.toml` の `[tools]`、および `python/*.in`——各エントリに宣言元ファイルを記録する | `/tools-upgrade`。Go ランタイムは `/go-upgrade` |
| Go モジュール | `go.mod` の直接 `require` | Go モジュールツール、`make ai-go-cooldown-gate BASE=origin/<approved-base>` |
| Node パッケージ | 各リポジトリの `package.json` importer（それぞれの `pnpm-workspace.yaml` / lockfile 付き） | pnpm のみ |
| Docker | 管理対象 Dockerfile の `FROM`、Compose の `image:`、workflow の `docker://` / service image——tag と digest を別々に記録 | tag の管掌、続いて digest は `/images-pin` |
| Actions | 外部 `uses:` すべて——tag コメントと lockfile SHA を別々に記録 | `/actions-pin` |

所在は固定のパス一覧ではなく、現在のツリーと pinner 自身のスキャナ（`scripts/toolchain/pin-images`、`scripts/toolchain/pin-actions`）から見つける。`vendor/`、`pnpm-lock.yaml` の package / snapshot エントリ、Python hash lock の推移依存は承認候補ではなく、手順 5 で監査する解決結果である。意図的に pin された非 semver tag はそのまま保つ。解析できない／検証できないバージョンは `current` ではなく `unresolved` とする。

各直接 pin について (a) upstream 最新の安定候補とその公開時刻、(b) 適用される窓を既に通過した最新の安定候補を求める。prerelease は除外し、バージョンは数値で比較し、降格はしない。メタデータ欠落やレジストリ問い合わせ失敗は `unresolved` として保留する。Actions はリリース日と解決先 commit の日付を、マルチプラットフォーム image は pinner の最も保守的な config-created 日付を使う。exact な SHA / digest は解決後に記録する——可変 tag だけでは早期採用の承認に足りない。

この時点で**脆弱性のベースライン**も取る: リポジトリの Go・pnpm・Python・image の**すべての** lockfile を、今回触らないファイルも含めて既知の脆弱性について走査する。採用計画が差分だけでなく引き継いだ状態を見られるようにし、すべての修正を 1 回の統合判断で扱えるようにするためである。

実際の cooldown 設定源をそれぞれ読む: pnpm の workspace 設定と `.github/pnpm-cooldown-bypass.toml`、Go モジュールゲートとその日付付き bypass、ツール backend ゲート（`make ai-tool-cooldown-gate BASE=origin/<approved-base>`）と `.github/tool-cooldown-bypass.toml`、`.makefiles/docker/pin.mk` / `.makefiles/github/pin.mk` の最小経過日数。ADR-0095 は `go`・`node`・`python` の**言語ランタイム**を公開 cooldown から除外する。その依存と image digest は引き続きゲート対象である。Dependabot の遅延は PR を開く時期を決めるだけで、このスキルの採用窓ではない。

## 2. 分類し、triage する fresh 候補を尋ねる

日本語の棚卸し表を 1 つ示す: 現行、最新安定版、最新の採用可能版、公開日、採用可能日、適用ゲート、所在、判定（`eligible` / `fresh` / `current` / `unresolved` / `held`）。保留にはすべて理由を付ける。新しい fresh 候補があっても、それより古い採用可能候補を隠さない。現行 pin が既に脆弱なら advisory と修正版の下限を示し、盲目的な最新ではなく `/dep-vuln-upgrade` の規則で最小の安全な修正を優先する。

続いて `AskUserQuestion` を 1 回（`multiSelect: true`、全選択肢を既定で未選択）: **triage する fresh 候補**はどれか。選ばれたものに限り `/supply-chain-triage` を呼び、エコシステム・exact な成果物・候補・現行の基準版・窓・公開日・該当すれば advisory を渡す。triage は読み取り専用で、その 0-12 スコアは証拠であって採用の許可ではない。何も選ばれなければ fresh 候補はすべて保留のまま。全体に `days=0` を使ったり workspace の cooldown を下げたりして代替しない。

## 3. 採用判断を 1 回にまとめる

計画を `tmp/version-upgrade/plan-<timestamp>.md`（gitignore 対象）に書く: base ブランチと HEAD、観測時刻、exact な現行／目標バージョン、ファイル所在、リリース証拠、ゲートとその期限、選択したすべての Action / image の exact な SHA / digest（fresh override に限らない）、triage 結果、リスクと互換性の注記、生成されるはずのファイル、検証手順。次のように分ける:

1. 同一メジャー内で互換、かつ cooldown を通過した変更——項目を列挙した上で 1 グループとして選択可能にする。
2. メジャー更新、ランタイム系列の変更、ステートフルな image の tag 変更——窓を通過していても 1 件ずつ選択可能にする。
3. fresh な変更——triage 済みの成果物のみ、それぞれ個別に既定未選択で、exact な例外案とスコアを付ける。triage していない fresh 成果物は計画に入れられない。

Go ランタイムが計画に含まれるときは、`/go-upgrade` が本来尋ねるモジュール更新の選択（`latest minor` / `patch only` / `skip`）も計画に含める。

exact な計画の承認は**1 回だけ**、表示した番号付きグループ・項目に対応する選択肢を持つ単一の `AskUserQuestion` で得る。前の質問の番号から選択を推測しない。回答が無ければ書き込まない。承認した候補・tag の指す先・解決済み SHA / digest・公開証拠・関係する宣言・base が使用前に変わったら、その項目を止めて棚卸しを更新し、改めて尋ねる。承認は別の候補にも、計画に無い推移依存にも及ばない。セキュリティ advisory は暗黙の早期採用許可ではない。

## 4. 承認された計画を管掌スキル経由で適用する

各管掌スキルには承認された exact な項目だけを渡す:

- Go ランタイム → `/go-upgrade`、その他の `mise.toml` / `mise.tool.toml` / Python ツール pin と Node / Python ランタイム → `/tools-upgrade`（mise の項目は宣言元ファイル + キーで指定し、同じキーが両方の mise ファイルにあるときは、承認がどちらの宣言（または両方）を対象とするかを明示する）、Docker digest → `/images-pin`、Action SHA → `/actions-pin`。
- Go モジュールと pnpm の直接パッケージは、定常的な更新を担う管掌スキルが無いため、既存のメンテナンス手順にここで直接従う。

各管掌スキルは *Integrated-plan mode* で呼び、計画ファイルのパス・base / HEAD・exact な項目を渡す。管掌スキルが重複する target / 窓 / 対象集合の確認を省いてよいのは、承認・現在の宣言・exact な目標・自身の範囲を再確認した後に限る。**管掌スキルを単独で呼んだときは元の質問をすべて保つ**。このモードが唯一の例外である。

想定経路ではなく安全側のフォールバックとしてのみ: 引き渡す前に管掌スキルの `SKILL.md` を読み、*Integrated-plan mode* をもう宣言していなければ通常どおり呼び、管掌スキル自身の質問をさせる。それらの質問は承認済み計画の繰り返しであることを日本語で伝え、計画どおりの回答を推奨選択肢として示す。管掌スキルの質問にユーザーの代わりに答えない。

管掌スキルがより広い変更なしに計画を受け入れられないなら、修正した計画を持ってユーザーに戻る。

再生成はリポジトリの resolver で行う: ランタイム編集後は `make ai-sync-versions`、Go モジュール編集後は `make ai-tidy-lib`、Python pin 編集後は `make ai-py-lock`、変更した importer ごとにリポジトリが pin した pnpm。生成された lock を手で編集しない。

Docker: 承認された直接 tag だけを、ランタイムの伝播と Compose 宣言の管掌を尊重して更新し、digest の解決と適用は選択付きの**1 回**の `/images-pin` 呼び出しに任せる。Actions: 承認された tag コメントの更新と SHA の解決・適用は `/actions-pin` に任せる。選択を渡さないと pinner は経過済みの pin をすべて更新するので、resolve と apply の**両方**のターゲットに必ず承認された exact なキー — `PIN_IMAGES_ONLY='image:tag,...'` と `PIN_ACTIONS_ONLY='owner/repo@tag,...'` — を渡す。選択されていない現存参照はすべて旧 lock 値を保ち、ソース側の参照も触られず、置き換えられた旧 tag の孤立エントリは削除される。計画にある選択対象**すべて**の exact な識別子を `PIN_IMAGES_EXPECT='image:tag=sha256:<digest>,...'` / `PIN_ACTIONS_EXPECT='owner/repo@tag=<40-hex>,...'` として渡す。例外でない選択対象にも pinner の通常の最小経過日数が適用される。`*_ALLOW_FRESH` は別の、より小さい集合のままである: 承認された fresh の exact override だけを成果物ごとに、それぞれ選択と期待値マップにも含めたうえで渡し、複数ならカンマ区切りにする:

```bash
make ai-pin-images-resolve PIN_IMAGES_ONLY='image:tag' PIN_IMAGES_EXPECT='image:tag=sha256:<digest>' PIN_IMAGES_ALLOW_FRESH='image:tag=sha256:<digest>'
make ai-pin-images-apply PIN_IMAGES_ONLY='image:tag'
make ai-pin-actions-resolve PIN_ACTIONS_ONLY='owner/repo@tag' PIN_ACTIONS_EXPECT='owner/repo@tag=<40-hex>' PIN_ACTIONS_ALLOW_FRESH='owner/repo@tag=<40-hex>'
make ai-pin-actions-apply PIN_ACTIONS_ONLY='owner/repo@tag'
```

承認された fresh override が無ければ `*_ALLOW_FRESH` は省く。resolver は書き込む前に、期待した識別子から変わった・未知の・隔離中のままの選択候補、どの現存参照も使っていない選択キー、旧 lock 値の無い未選択参照、選択外の override を拒否する——その項目は止めてユーザーに戻る。混在したバッチに `MIN_AGE_DAYS=0` を渡さない。

選択付きの apply の後に、全体を対象とする `ai-pin-images-check` / `ai-pin-actions-check` を実行する。これらはすべての参照を見るので、この実行の前から lock と食い違っていた未選択の参照を報告することがある。それは既存のドリフトとして止めて報告し、別途の承認なしに未選択の参照を書き換えない。

*Integrated-plan mode* の `/go-upgrade` や `/tools-upgrade` がランタイムの image tag を変えたときは、image の再 pin はこのスキルに戻ってくる: そのキーを、期待 digest と承認された fresh 例外とともに、上記の選択付き 1 回の `/images-pin` 呼び出しにまとめる。統合実行の中で、管掌スキルの単独用・選択なしの `pin-images-resolve` / `pin-images-apply` 手順を実行しない。

pnpm や Go の直接バージョンを早期採用する承認があるときは、`docs/design/security.md` が定める exact バージョン・日付付きの bypass 機構だけを、そのバージョンに限って使い、実際のゲートを再実行する。ワイルドカードやパッケージ全体の除外は追加しない。resolver が承認されていない fresh な間接バージョンを持ち込むなら、止めて exact な検出内容を示す——直接の承認はそれに及ばない。

## 5. 解決後のグラフを監査・検証する

再生成後、リポジトリの**すべての** lockfile を、触っていないものも含めて既知の脆弱性と cooldown 違反について再走査する。書き換わった各 lockfile は**解決済みグラフ全体**——変更されていない間接エントリも含めて——を監査し、残存する検出には `/dep-vuln-upgrade` を lockfile モードで使う。最終走査を手順 1 のベースラインと比較し、引き継いだ検出を新たに持ち込んだものと、持ち込んだ検出を引き継いだものと取り違えない。残った HIGH 以上の検出、予期しない推移依存の更新、新しい直接依存、ゲート失敗は、解消するか提示するかであって、黙って見逃さない。lockfile の変動を承認された直接集合と突き合わせ、間接依存の件数と目立つ変更を報告する。

関係する決定的チェックを実行し、その出力をそのまま報告する: cooldown ゲート（Go モジュールを変えたときは `make ai-go-cooldown-gate BASE=origin/<approved-base>`——このターゲットは `BASE` に既定を持たず、無ければ実行を拒否する。`mise.toml` / `mise.tool.toml` / `python/*.in` を変えたときは同様に `make ai-tool-cooldown-gate BASE=origin/<approved-base>`。加えて `ai-pnpm-cooldown-check`）、`ai-pin-actions-check`、`ai-pin-images-check`、バージョン同期のドリフト、frozen-lockfile での install / build、関係するスクリプトと Markdown のチェック。重い lint とテストは checkout の CI 優先方針に従う。実行しなかったチェックは「未実行」と報告し、通ったとは書かない。

stage・commit・push・PR 作成は行わない。別途依頼されたときに `/commit` と `/submit-pr` が行う。

最後に、採用・保留・未解決・残存脆弱性の各項目を exact なバージョンと理由付きで並べた日本語の表を 1 つ示し、lockfile と CI の状態を述べ、保留した fresh 成果物ごとに採用可能日に取るべき次の行動を示す。
