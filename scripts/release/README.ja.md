# scripts/release

ブランチ、版、リリース。

|スクリプト|説明|実行元|
|---|---|---|
|`semver/`|セマンティックバージョンのバンプ（patch / minor / major）|リリースワークフロー|
|`release/`|リリースタグ（`tag`）と次のリリースブランチ（`branch`）を作る。次バージョンは `origin` に在る最新のセマンティックバージョンのタグから `-bump patch\|minor\|major` で決める。どちらも、作業ツリーに未コミットの変更が在れば、何も変えずに止まる。`tag` は、手元の `production` に `origin` に無いコミットが在るときも止まる。タグの push に失敗したときは、`tag` をもう一度実行する。`production` が動いていなければ同じ版の push から再開し、手元のタグが違うコミットを指していれば止まる。push が失敗を返しても、タグが `origin` に届いていれば GitHub Release へ進む。`origin` に中身の違う同じ名前のタグが在れば、走らせ直すと次の版へ進むので、そう知らせて止まる。届いたか分からなければ、確かめるコマンドを出す。`tag` をもう一度実行してよいのは、`origin` にそのタグが無いと確かめられたときだけである。GitHub Release の作成だけに失敗したときは、もう一度実行しない。タグは公開済みで、残る `gh release create` の 1 行を道具が出す。手順が make のレシピではなくここに在るのは、どちらも取り消しの効かない操作（タグの push / GitHub Release の作成 / デフォルトブランチの切り替え）を含み、分岐を実地で確かめようとすると本当にリリースするしかないためである。手順の組み立てと中止条件は純粋関数へ寄せてテストで固定してある。|`make tag-patch` / `tag-minor` / `tag-major` / `branch-patch` / `branch-minor` / `branch-major` / `hotfix-patch`|
|`base-branch/`|フィーチャーブランチの分岐元となる最新のリリースラインのブランチ名を出力する。出所は `origin` の実状態（`git ls-remote --heads origin 'refs/heads/release/*'`）で、ローカルの参照は一切読まない。`refs/remotes/origin/HEAD` は clone 時に決まったきり `git fetch` では更新されず、GitHub のデフォルトブランチも前のリリースラインを指したままのことがある。どちらも警告なく古い答えを返すので、1 世代前のベースからフィーチャーブランチを切る事故になる。「最新」は `major` / `minor` / `patch` の数値比較で、ブランチを作る `release/` が次版を決める基準と同じにしてある（作る側と解決する側の基準が揃う）。コミット日時は古いラインへの hotfix やベース merge で前後し、文字列順は `v1.10.0` を `v1.9.0` より前に並べる。`release/vX.Y.Z` が 1 本も無いリモートは空の答えではなくエラーにする — 空のベースと解決できなかったことを呼び出し側が区別できないため。対象は `release/*` のみで、これが解決する規則（「最新の `release/*` からフィーチャーブランチを切る」）に合わせてある。`make hotfix-patch` が GitHub のデフォルトに設定する `hotfix/*` は候補に入れない。|`make base-branch`|
