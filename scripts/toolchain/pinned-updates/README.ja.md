> 正本は英語の [README.md](README.md) です。

# 固定依存の更新

[Pinned Dependency Updates ワークフロー](../../../.github/workflows/pinned-dependency-updates.yaml)
は Actions の SHA と Docker の digest の変更候補を週次で調べます。現在と同じメジャー、
タグ形式、イメージのサフィックスを持つ新しい数値タグを探します。使用中のタグが
新しい固定値を指す場合も候補にします。参照先は GitHub のタグ、Docker Hub の最近のタグの
最初のページと GHCR のタグの最初のページです。候補には cooldown 照合前の固定値が入ります。

1. 実行結果から `pinned-update-candidates` を取得します。入力なしで手動実行すると最新の候補を取得できます。
   タグと SHA または digest を確認して、採用する候補だけを残します。
2. 現行の既定リリースブランチで手動実行し、選んだ JSON 配列を `plan` に渡します。
   `publish` をオフにすると検証済みパッチを取得でき、オンにすると一式を載せた PR が一つ作られます。
3. PR とその CI の結果を確認してマージします。

既存の両台帳を検査してから、選んだ参照を再解決し、計画に記録した固定値と14日の cooldown を
照合して、更新後の参照と両台帳を再検査します。準備中にリリースブランチが進んだ場合は
新しい HEAD から再実行します。Go・Node・Python のバージョン変更は `mise.toml` から始める
[`sync-versions` の既存手順](../../../.makefiles/README.md)を使います。
同じタグの再ビルドによる digest 更新は、このワークフローで扱えます。

公開ジョブにはリポジトリ専用の GitHub App を使います。対象リポジトリのみにインストールし、
**Contents**、**Pull requests**、**Workflows** の読み書きを許可します。
`pinned-dependency-publish` 環境を作り、保護されたリリースブランチからだけデプロイを許可します。
その環境のシークレットに `PIN_UPDATE_APP_ID` と `PIN_UPDATE_APP_PRIVATE_KEY` を設定します。
認証情報は、検証済みパッチのパスとベースを照合した後に使用します。まず読み取り経路を試し、
App が開いた PR で必須チェックが走ることを確認します。切り替えるときは
[Dependabot](../../../.github/dependabot.yml) の `docker` と `github-actions` の
`open-pull-requests-limit` を `0` にして通常更新の重複起票を止めます。
Go、npm、GitHub のセキュリティ更新設定は独立しています。
