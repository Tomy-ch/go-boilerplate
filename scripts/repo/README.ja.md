# scripts/repo

ホスティング先のリポジトリの設定。

|スクリプト|説明|
|---|---|
|`repo-setup/`|boilerplate を自分のリポジトリとして初期化する際の git / gh 側の手順。`preflight` は `v0.0.0` タグがあるか、`ci-gate.yaml` が結果を読まずに成功する設定のままか、手元の `develop` / `staging` / `production` が `HEAD` と違うコミットを指していれば中止し、`bootstrap` はタグを作り直して develop / staging / production を用意しデフォルトブランチを移し、`prune-release-notes` は `v0.0.0.md` 以外のリリースノートを削除する。ラベル・ルールセット・ワークフローの有効化は全体の連鎖を持つ `setup-repository.mk` に残る。ここも Go なのは、タグの一括削除やデフォルトブランチの移動が、実物のリポジトリを壊さずには試せないためである。|
