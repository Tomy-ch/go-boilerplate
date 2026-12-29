# scripts/repo

ホスティング先のリポジトリの設定。

|スクリプト|説明|
|---|---|
|`repo-setup/`|boilerplate を自分のリポジトリとして初期化する際の git / gh 側の手順。`preflight` は、次のどれかなら中止する: `v0.0.0` タグがある、`ci-gate.yaml` が結果を読まずに成功する設定のまま、merge や rebase の途中、git のコミッターの情報が無い、手元の `develop` / `staging` / `production` が `HEAD` と違うコミットを指しているか作れない、別の worktree が `production` か今いるリリースブランチを使っている、`origin` のほかに remote がある、`gh` の操作の相手が `origin` 以外のリポジトリになるおそれがある、`origin` の読み取り先と push 先が違うリポジトリである。`bootstrap` は、`origin` の在るホストを `gh` に聞き、`origin` の push 先のホストと、そこに在るものを順に確かめてから、`preflight` と同じ確認とホストの確認をもう一度行い、確認に当たるか、`origin` か、その push 先のどれかのホストが github.com でないか（push 先は `ssh.github.com` も認める。手元のパスは、`origin` の読み取り先が、同じ書き方の同じパスのときだけ認める）、push 先に git の URL の書き換えが二重に掛かるか、push 先を読めないか、push 先が `v0.0.0` か 3 本のブランチのどれかを拒む状態なら、リポジトリを何も変えずに止まる。その後、タグを作り直して develop / staging / production を用意しデフォルトブランチを移し、`prune-release-notes` は `v0.0.0.md` 以外のリリースノートを削除する。ラベル・ルールセット・ワークフローの有効化は全体の連鎖を持つ `setup-repository.mk` に残る。ここも Go なのは、タグの一括削除やデフォルトブランチの移動が、実物のリポジトリを壊さずには試せないためである。|
