# リポジトリ設定

このディレクトリには、リポジトリ単位の GitHub 設定を JSON で格納しています（ブランチルールセットとラベル定義）。このボイラープレートから派生したリポジトリを、Web UI をクリックして回るのではなく再現可能な形で構成するためのものです。このほかに、GitHub へは送らない `checks.json` も置いています。

## ルールセットとラベルは意図の宣言であり、実態の写しではない

`branch-protection.json` と `labels.json` は一方向の適用に渡す入力であって、GitHub が現在強制している内容のミラーではありません。

- `make apply-branch-protection` は `branch-protection.json` の各ルールセットを名前で作成・更新します。
  `make create-default-labels` は `labels.json` を適用します。両方とも派生リポジトリの初期化時に
  `make setup-repo` から一度だけ実行します。
- 以後これらを再実行する仕組みも、実態と突き合わせる仕組みもありません。Web UI からルールが外された場合も、JSON を変更したまま適用を走らせなかった場合も、宣言と実態は何の兆候も無いままずれます。

したがってこの 2 つのファイルが答えるのは「このリポジトリが何を強制するつもりか」であって、「このリポジトリが何を強制しているか」ではありません。後者は GitHub に直接問い合わせてください。

```sh
gh api /repos/{owner}/{repo}/rulesets
gh api /repos/{owner}/{repo}/rulesets/{ruleset_id}
```

いずれもリポジトリの通常の read 権限で参照でき、public リポジトリなら未認証でも参照できます。実態の確認に管理者権限のトークンは要りません。

## branch-protection.json

JSON 配列には、ブランチの種類ごとに独立した ruleset が 1 つずつあり、名前は種類と同じです。
いまは同じルールを宣言しているものもありますが、ほかの種類に影響を与えずに 1 つの種類だけを
調整したり、新しい種類を足したりできるように分けています。GitHub は PR の要件をマージ先の
ブランチに適用します。

| Ruleset | 対象 | 保護 |
| --- | --- | --- |
| `feature` | `feature/**/*` | 強制 push を拒否します。通常の push とブランチ削除は許可します。 |
| `fix` | `fix/**/*` | 強制 push を拒否します。通常の push とブランチ削除は許可します。 |
| `release` | `release/**/*` | レビュー要件と `ci-gate` を適用します。 |
| `hotfix` | `hotfix/**/*` | レビュー要件と `ci-gate` を適用します。 |
| `develop` | `develop` | レビュー要件と `ci-gate` を適用し、昇格時の2つのスキャンも確認します。 |
| `staging` | `staging` | レビュー要件と `ci-gate` を適用し、昇格時の2つのスキャンも確認します。 |
| `production` | `production` | レビュー要件と `ci-gate` を適用し、昇格時の2つのスキャンも確認します。 |

`feature` と `fix` を除くすべての ruleset は、次のルールを宣言します。

| ルール | 宣言している内容 |
| --- | --- |
| `deletion` | 対象ブランチを削除できない。 |
| `non_fast_forward` | 対象ブランチへの force-push を拒否する。 |
| `pull_request` | 対象ブランチへの変更は PR 経由に限る。承認 1 件、push 時に既存の承認を破棄、最終 push 後の再承認、全レビュースレッドの解決、CODEOWNERS レビュー、マージ方法は merge commit か squash に限定（rebase merge を除外）。 |
| `copilot_code_review` | Copilot が各 PR を自動レビューする。push のたび、および draft に対しても実行する。 |
| `code_quality` | GitHub の code quality ルールを `errors` 深刻度でブロックする。 |
| `required_status_checks` | `ci-gate` の成功をマージの条件とする。 |

### 単独メンテナのリポジトリに `pull_request` を適用する場合

GitHub では自分の PR を自分で承認できません。`required_approving_review_count: 1` かつ `bypass_actors` が空の場合、参加者がオーナー 1 人だけのリポジトリではこのルールを満たせる人間が存在せず、保護ブランチ向けの PR がすべて恒久的にマージ不能になります。そうしたリポジトリへ適用する前に、メンテナを `bypass_actors` に列挙するか、承認を要求するパラメータを両方とも下ろしてください（`required_approving_review_count: 0` と `require_last_push_approval: false`）。スレッド解決とマージ方法の制限はそれ単体でも効きます。

### `code_quality` は裏側の機能が先に報告している必要がある

GitHub の案内は、ruleset に Code Quality の閾値を宣言する**前に** Code Quality のワークフローが動作し PR へ結果を報告していることを確認せよ、というものです。確認しないまま宣言すると、このルールが全 PR のマージをブロックし得ます。機能の有効化はこのディレクトリの外にあるリポジトリ単位の操作なので、機能が無効なら無害だと仮定せず、適用前に確認してください。

### 既存リポジトリを CI Gate に移行する

適用コマンドは、別名の ruleset を残します。旧 `branch-protection`、`work-branches`、
`release-branches`、`environment-branches` も残ります。GitHub は同じブランチを対象とする
ruleset を重ねるため、旧 `branch-protection` が有効な間は旧チェック名も必須のままです。
ほかの旧 ruleset も、対応する新しい ruleset を緩めた後まで、元のルールを効かせ続けます。

1. 移行 PR の現在のコミットと対象ブランチで `ci-gate` が報告され、必須にする場合は
   GitHub Code Quality も結果を報告していることを確認します。
2. 旧 ruleset を GitHub から 1 つずつ読み、残したい設定（緩めたレビュー要件や `bypass_actors` など）を
   `branch-protection.json` の対応する項目へ写します。適用コマンドは、このファイルだけを見て
   新 ruleset を作ります。
3. 新 ruleset を適用し、GitHub 上の 1 つずつを、ファイルの項目と比べます（対象、有効の状態、ルール、
   bypass）。旧 ruleset が有効な間は、新 ruleset が欠けていても隠れるので、ブランチに効いている
   保護ではまだ判断しません。
4. 新ゲートの報告と、新 ruleset がファイルと一致することを確認してから、旧 ruleset をすべて
   無効にし、ブランチの種類ごとに、効いている保護を確認します。旧ワークフローを使うオープン中の
   PR は更新します。

判定対象とスキップの扱いは[ワークフローの説明](../workflows/README.ja.md#required-check-は全-pull-request-で報告される)を参照してください。

## checks.json

pull request の各検査がいつ起動するかの宣言です。`ci-gate` はこれを読んで待つ検査を決め、`make pr-checks-apply` は
ここから各 workflow のトリガーを生成します。ほかの 2 つと違い、宣言した相手との照合があります。
`make pr-checks-check` が各 workflow と比べます。キーの意味は
[pull request の起動条件](../workflows/README.ja.md#pull-request-の起動条件)にあります。

## labels.json

`make create-default-labels` が作成するラベル定義（`name` / `description` / `color`）です。`make setup-repo` は先に `make delete-all-labels` を実行するため、このファイルは GitHub が既定で作るラベルへの追加分ではなく、意図するラベル集合そのものです。
