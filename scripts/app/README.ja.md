# scripts/app

動いているアプリケーションやその DB への検査と操作。

## ローカル環境のリセット（破壊的・emulator 専用）

ここに置くツールは、**その checkout の設定が名指しする資源を削除する**。下の検証用ツールと同じローカル
スタックを相手にするが、取り去ることができるのは一方だけなので、並べずに分けてある。

同じ資源の作成側をアプリケーションが既に持っていても、削除側はここに残る —— `realtime-init` は
Realtime Delivery の table を `cmd/` のサブコマンドとして作り（[`internal/cli/README.md`](../../internal/cli/README.md)）、
`realtime-reset` はそれをここから削除する。この非対称は配置規則の見落としではなく、意図的で、かつ効いて
いる。作成側は runtime イメージに同梱されるので、IaC がこれらの資源を用意しない環境は `migrate-up` と
同じく one-shot として実行できる。IaC が用意する環境では IaC が持ち主である。削除側はどの環境の操作でも
なく、
アプリケーションのバイナリの外に置いてあることが、実 AWS が拒む資格情報で署名できる理由になっている
—— endpoint の検査の背後にある、独立した 2 つ目の防御である。`cmd/` へ寄せると app の `REALTIME_*`
資格情報が渡り、打ち間違えた flag と本番 table の間に立つのは `validateEndpoint` だけになる。

|スクリプト|説明|実行元|
|---|---|---|
|`realtime-reset/`|この checkout の Realtime Delivery の 3 table を削除し、消え切るまで待つ。スロットの PostgreSQL と DynamoDB EventLog を一緒に作り直すためである。`slot-acquire` が PostgreSQL しか作り直さない穴を埋める: 採番が 1 から再開する一方 EventLog には同じ位置の item が残っており、条件付き書き込みはその衝突を — 正しく — 拒否するので、relay の head-of-line blocking の裏で stream が止まったままになる。table 名は app が読むのと同じ `REALTIME_TABLE_SUFFIX` から取るため、serve が使う名前とずれようがない。作成は `realtime-init` の担当のままで、こちらは削除だけを行い、無い table は成功として数える。本番 DynamoDB へ届かせない制御は独立に 2 つある。`-endpoint` は emulator を名指すこと（host を持たない値は設定ミスとして拒否し、AWS の host は正面から拒否する。自前ホストの emulator を使う構成があるので loopback には限定しない）と、実 AWS が拒むダミー鍵で署名すること —— したがって app の `REALTIME_*` 資格情報へ寄せてはならず、寄せると endpoint の検査だけが唯一の防御になる。そのダミー鍵で app の table が見えるのは `dynamodb_local` が `-sharedDb` で動くためである。消えるまで待つのは、後続の `realtime-init` が `ResourceInUseException` を踏まないようにするためである。|`make realtime-reset` / `make slot-acquire`|

## ローカル環境の検証

|スクリプト|説明|実行元|
|---|---|---|
|`realtime-smoke/`|Realtime Delivery が production で行う呼び出し — DynamoDB の conditional put / `ConsistentRead` query / pagination / TTL、SNS topic → N 個の SQS queue への `RawMessageDelivery` 配送と queue policy — を AWS SDK Go v2 で DynamoDB Local と GoAWS に投げ、呼び出しごとに 互換（受理され事後条件も成立）/ 非互換（受理されたが事後条件が不成立、または拒否）/ 未対応（エミュレータが未実装を明示）/ 検証不能（transport 失敗、または先行検査の失敗）を表にする。local compatibility implementation の範囲になるのは 非互換 / 未対応 の行だけで、末尾の要約はそれだけを列挙する。resource は実行ごとの乱数名で作り終了時に削除する（`-keep` で残せる）。検証不能が 1 件でもあれば非 0 で終了し（何も見ていない実行がクリーンに読めてはならない）、`-strict` は CI 向けにそれを 非互換 / 未対応 へ広げる。wire protocol の probe（AWS JSON 1.0 での `ListQueues`）を最初に置くのは後続の全呼び出しがそれに依存するためで、先行検査の失敗は依存する行を落とさず 検証不能 として表に残す。|`make realtime-smoke`|
|`withdrawal-archive-journey/`|退会イベントが配送され、再配信の後も証跡が正しいことを照合する|`make withdrawal-archive-journey-ci` <!-- sample-api:line -->|
|`app-boot-check/`|サーバーをビルドして起動し、`GET /ready` が 200 を返すことを確かめる|`app-di-startup-check.yaml` / `entrypoint-boot-check.yaml` / `sample-removal-check.yaml`|
|`entrypoint-boot-check/`|`job` か `worker` の入口を存在しない名前で起動し、その名前を拒否する所まで進むことを確かめる|`job-boot-check.yaml` / `worker-boot-check.yaml` / `entrypoint-boot-check.yaml`|
|`bounded-run/`|コマンドを時間の上限つきで走らせ、終わったときも上限を過ぎたときも、そのプロセスグループを残さない|`entrypoint-boot-check.yaml`|
|`relay-boot-check/`|1 つのチャネルで outbox relay を起動し、起動を終えるのを待って SIGTERM を送り、fx のライフサイクルを経て終了コード 0 で止まることを確かめる|`entrypoint-boot-check.yaml`|
|`gormgen/`|DB の設定を読み込み、`GORMPOC_DB_TEST` と `GORMPOC_DB_NAME_TEST` が指す test データベースから、GORM Gen の PoC（[`gormpoc`](../../internal/infrastructure/rdb/gormpoc/README.md)）の model と DAO を生成し直す|`make gen-gormpoc` / `make gen-gormpoc-ci`|
|`dao-gen/`|DB の設定を読み込み、すべての表の GORM Gen の model と DAO（[`rdb`](../../internal/infrastructure/rdb/README.ja.md#dao)）を作り直す。生成物がビルドできないときも動くように、入口を分けている|`make gen-dao` / `make gen-dao-ci`|
