> このファイルは英語の正本 `SKILL.md` から同期した日本語参考訳です。単独で編集しないでください。

# 全バージョン更新

このスキルはリポジトリ全体のバージョン判断を統合する。ユーザー向けの質問、計画、報告はすべて日本語にする。選択肢は番号付きで表示し、推奨案を先頭の `1. (推奨) ...` とする。

## 権限と対象範囲

計画前に `AGENTS.md`、`docs/rules.md`、`docs/design/security.md`、ADR-0095、担当スキル、現在の宣言を読む。出力を得る例外コマンド `make -s base-branch` で origin の最新の数値順 release 系列を解決し、専用 feature worktree を作る。その他の CLI と `ai-<target>` の規則に従う。冷却期間は実際のゲートと lockfile 設定を正とする。ホストへのツール導入や冷却ポリシーの変更を自発的に行わない。

承認済みの対象に限り、`mise.toml`、`mise.tool.toml`、`python/*.in` と生成される `python/*.txt`、`go.mod` / `go.sum` / `vendor/`、各 `package.json` / `pnpm-lock.yaml` と正確な例外に必要な `pnpm-workspace.yaml`、Dockerfile / Compose の image 参照と `docker/images-pin.toml`、外部 Action のタグコメントと `.github/actions-pin.toml` を変更できる。担当スキルの範囲はさらに狭い。生成ソース、Python のハッシュ lock、SHA/digest lock を手で編集しない。`AGENTS.md` と既存 migration は変更しない。バージョン更新を通すためだけにアプリの挙動、workflow 入力、コンテナ設定を変えず、別の判断として提示する。

## 1. 直接 pin をすべて棚卸しする

上流への照会前に、現行の正確な版と宣言場所を記録する。

| 対象 | 直接宣言 | resolver / 担当 |
| --- | --- | --- |
| ツールとランタイム | `mise.toml` と `mise.tool.toml` の `[tools]`、`python/*.in` | `tools-upgrade`、Go ランタイムは `go-upgrade` |
| Go モジュール | `go.mod` の直接 `require` | Go のツールと `go-cooldown` |
| Node パッケージ | リポジトリ内の各 `package.json` importer と対応する `pnpm-workspace.yaml` / lockfile | pnpm のみ |
| Docker | 管理対象の全 Dockerfile `FROM`、Compose `image:`、workflow の `docker://` と service image。タグと digest を別々に扱う | タグの所有元、digest は `images-pin` |
| Actions | すべての外部 `uses:`。タグコメントと lockfile SHA を別々に扱う | `actions-pin` |

対象場所は固定一覧ではなく現在のツリーと pinner の走査から見つける。`vendor/`、`pnpm-lock.yaml` の package / snapshot、Python hash lock の間接依存を個別の承認候補にしない。これらは後で監査する解決結果である。意図的に固定された semver 以外のタグは保持し、解析や確認ができない版は「最新」とせず未解決にする。

各直接 pin について、上流の最新安定版と公開日時、および適用可能な冷却期間を満たす最新安定版を調べる。プレリリースを除外し、文字列順ではなく数値で比較し、ダウングレードしない。日付がない、または registry 照会に失敗した場合は未解決として据え置く。Actions は release 日と解決先 commit 日の新しい方、複数 platform image は pinner の最も保守的な config `created` 日を使う。SHA/digest は実際に解決して記録する。可変タグだけでは早期採用を承認できない。この時点で**変更しないファイルも含む**全 Go・pnpm・Python・image lockfile の既知の脆弱性を棚卸しし、差分だけでなくベースラインを計画に含める。

実際の冷却期間の根拠として、pnpm workspace と期限付き bypass、Go モジュールのゲートと期限付き bypass、ツールの backend ゲート、Actions/image の pinner を読む。ADR-0095 により言語ランタイムの `go`、`node`、`python` 自体は公開後の冷却期間が免除される。依存パッケージと image digest は免除されない。Dependabot の遅延は PR 作成時期を制御するもので、このスキルの採用期間ではない。

## 2. 分類し、新しい候補のトリアージ希望を聞く

現行版、最新安定版、最新の採用可能版、公開日、採用可能日、適用ゲート、情報源、状態（`eligible`、`fresh`、`current`、`unresolved`、`held`）を日本語の一つの棚卸しにまとめる。据え置きには理由を添える。新しい候補が冷却期間内でも、古い採用可能版を隠さない。現行 pin に脆弱性がある場合は advisory と修正版の下限を示し、単純な最新版への更新ではなく `dep-vuln-upgrade` の最小安全版の規則を優先する。

冷却期間内の候補から**トリアージする対象**を一つの番号付き質問で選んでもらい、初期状態は未選択とする。選ばれた対象だけに `supply-chain-triage` を実行し、ecosystem、正確な artifact、候補、現行版、期間、公開日、該当 advisory を渡す。この読み取り専用の 0–12 点は根拠であり、採用許可ではない。選択がなければ新しい候補はすべて据え置く。一律 `days=0` や workspace の冷却期間短縮を黙って使わない。

## 3. 一つの統合採用判断を得る

確認可能な計画を gitignore 対象の `tmp/version-upgrade/` に作る。base と HEAD、観測日時、現行版と目標版、ファイル、公開根拠、ゲートと期限、選択した Action/image すべての正確な SHA/digest、トリアージ結果、互換性リスク、生成されるファイル、検証手順を含める。以下を分けて提示する。

1. 同じメジャー内で冷却期間を満たす更新は、明細付きの一つの選択可能な推奨グループとする。
2. メジャー更新、ランタイム系列変更、状態を持つ image のタグ変更は、冷却期間を満たしていても個別選択とする。
3. 冷却期間内の更新はトリアージ済みのものだけを個別に載せ、初期状態は未選択とし、正確な例外と点数を示す。未トリアージ品は計画に入れない。

選ばれた正確な計画について一度だけ明示的な承認を求める。数字の回答は画面に表示した番号付き選択肢にだけ対応させ、以前の質問の番号から推測しない。回答がなければ書き込まない。承認後に候補、タグの指す先、SHA/digest、公開根拠、宣言、base のいずれかが変わったら、その項目を止めて棚卸しと判断をやり直す。承認は別の候補や未記載の間接依存へ移らない。セキュリティ advisory を早期採用の黙示許可としない。

## 4. 承認済み計画を適用する

正確な対象を各担当スキルの**統合計画モード**に渡す。担当スキルは同じユーザーの明示的承認、現行宣言、正確な目標、自身の対象範囲を確認した場合だけ、重複する版・期間・対象確認を省略できる。単独起動では元の質問をすべて維持する。担当スキルがより広い変更を要する場合は計画を改めて提示する。

Go ランタイムは `go-upgrade`、その他の mise / Python tool pin と Node/Python ランタイムは `tools-upgrade`、承認済み Go モジュールと pnpm の直接依存は既存の保守手順を使う。ランタイム変更後は `make ai-sync-versions`、Go モジュール変更後は `make ai-tidy-lib`、Python pin 変更後は `make ai-py-lock`、各 Node importer にはリポジトリ固定の pnpm resolver を実行する。間接変更はすべてレビューし、生成 lock を手で編集しない。Go ランタイム更新時のモジュール更新レベル（`skip` も含む）は統合計画で明示する。

Docker タグはランタイムの伝播と Compose の宣言元を尊重し、選択された直接タグだけを更新する。その後 `images-pin` を一度だけ呼んで digest を解決・適用する。Actions は `actions-pin` で選択したタグコメントだけを変え、SHA を解決・適用する。正確な選択対象のキーを `PIN_IMAGES_ONLY='image:tag,...'` と `PIN_ACTIONS_ONLY='owner/repo@tag,...'` で resolve と apply の両方に渡す。pin ツールは未選択の参照について既存 lock とソース中の pin を維持する。選択した全対象の承認済み実体を `PIN_IMAGES_EXPECT='image:tag=sha256:...'` または `PIN_ACTIONS_EXPECT='owner/repo@tag=<40-hex>'` で渡す。通常の最小経過日数を維持し、承認済みの新しい対象だけ `PIN_IMAGES_ALLOW_FRESH='image:tag=sha256:...'` または `PIN_ACTIONS_ALLOW_FRESH='owner/repo@tag=<40-hex>'` を対応する `make ai-pin-*-resolve` に追加する。複数はカンマ区切り。resolver は変化した対象、未知の対象、隔離中の選択対象を lock 書き込み前に拒否する。選択適用後は全体の pin check を実行し、未選択参照と既存 lock の不一致は、承認なしに書き換えず報告する。混在更新に `MIN_AGE_DAYS=0` を渡さない。`go-upgrade` または `tools-upgrade` がランタイムタグを変更した場合、統合モードではイメージ再固定をこの一度の `images-pin` 呼び出しに戻し、各スキルの単独起動用の無選択コマンドは実行しない。

pnpm や Go の直接依存を早期採用する場合は、`docs/design/security.md` が指定する既存の正確な版・期限付き bypass だけを、承認された版に使う。実際の cooldown gate を再実行する。ワイルドカードや package 全体の除外は追加しない。lock の再解決で未承認の新しい間接依存が入る場合は止め、直接依存の承認を流用せず正確な結果を示す。

## 5. 解決結果全体を監査し検証する

再生成後は**変更しなかったものも含む**リポジトリ内の全 lockfile を既知の脆弱性と cooldown 違反について再検査する。書き換えた lockfile は、変更なしの間接依存も含め解決済みグラフ**全体**を確認する。advisory が付いた finding には `dep-vuln-upgrade` の lockfile / 残存 finding の手順を使う。最初と最後の棚卸しを比較し、継承された finding を新規導入と取り違えない。HIGH 以上の残存 finding、予期しない間接更新、新しい直接依存、ゲート失敗は解消するか提示し、黙って免除しない。lockfile の変更を承認済みの直接対象と照合し、間接変更の件数と重要点を報告する。

cooldown gate（Go モジュールの変更には `make ai-go-cooldown-gate BASE=origin/<approved-base>`、ツール pin の変更には `make ai-tool-cooldown-gate BASE=origin/<approved-base>`）、`pin-actions-check`、`pin-images-check`、版同期の差分検査、lockfile の frozen install / build 検証、関連する scripts / Markdown の検査を実行し、決定的な結果をそのまま報告する。高負荷の test / lint は checkout の CI 優先方針に従う。未実行の検査を成功と書かない。このスキル自体では stage、commit、push、PR 作成をしない。別途依頼があれば `commit` と `submit-pr` を使う。

最後に採用、据え置き、未解決、残存脆弱性を正確な版と理由付きの一つの日本語表で示す。lockfile と CI の状態、および冷却期間内の候補を採用可能日に再検討する次の行動を記す。
