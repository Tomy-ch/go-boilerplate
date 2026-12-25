> 英語版の [0116-declared-ci-gate.md](0116-declared-ci-gate.md) が正本です。

# ADR-0116: pull request に必要な検査を宣言から決める

## 状態

accepted

## 背景

ブランチ保護が必須にしている検査は `ci-gate` の 1 つだけで、ほかのすべての検査の結果をこれが代表して
報告します。多くの検査は、自分が読むパスを pull request が変えたときにだけ起動します。そのため、
起動しなかった検査があっても、たいていは正しい状態です。

head commit に現れた run を待つだけの gate は、不要だった検査と、起動すべきなのに起動しなかった検査を
区別できません。後者があっても、その pull request は何も失敗と報告されないまま merge されます。

## 決定

各検査がいつ起動するかを `.github/pr-checks.toml` に宣言します。各 workflow の `on.pull_request` を
そこから生成し、`ci-gate` も同じ宣言から、待つべき検査を割り出します。

**必要な検査。** gate は merge commit を読みます。base の宣言に、merge 後の木が宣言する検査を足し、
両方を変更されたファイルに当てはめます。base に宣言が無いときは、merge 後の木の宣言だけを使います。
読めない宣言があれば、gate は失敗します。

**合格の条件。** 必要な検査のそれぞれについて、最新の workflow run の結論が `success` でなければ
なりません。必要とされていないのに起動した検査も、成功しなければなりません。gate の開始から 5 分
たっても run が無い必要な検査は、名指しで失敗にします。gate が読むのは workflow run だけです。
commit status と check run は、push できる人なら誰でも書けるためです。

**検査を外す。** pull request は、base が必要としている検査を外せません。例外は、base がすでに
`removable` の印を付けている検査で、その workflow を pull request が削除する場合です。このとき gate は、
その検査を警告で名指しします。プロジェクトが初期設定で外すと見込まれる検査には、最初から印を付けて
おきます。それ以外の削除と改名には、pull request が 2 本要ります。

**base を変える。** base を手動で変えると、その変更より前に作られた run は無効になります。積み重ねた
pull request の親が merge されて GitHub が base を自動で変えたときは、それまでの run を引き続き数えます。

## 結果

### 利点

- 起動すべきなのに起動しなかった検査が merge を止め、gate がその名前を示します。
- 起動条件と gate は、どちらも 1 つのファイルから作られるため、食い違いません。
- 検査を外すことが、効力を持つ前にレビューで見えます。

### 欠点

- base を手動で変えた pull request は、閉じて開き直すか push するまで、gate を通れません。
- GitHub が `paths` を評価する変更ファイルの数には上限があります。3,000 ファイルを超える pull request
  では、起動しない検査が残ることがあり、gate はその pull request を失敗にします。その場合は、管理者が
  `ci-gate` の必須指定を外して merge します。必須指定を戻すまでは、ほかのすべての pull request も
  gate なしで merge できます。
- gate には checkout と Go のツールチェーンが要ります。

### gate が捕まえないもの

- **狭すぎる宣言。** gate が待つのは宣言されたものだけです。その後にリリース線ですべての検査を走らせる
  ものはありません。
- **gate を変える pull request。** workflow とそのコードは pull request のものが使われます。
- **base の自動の変更。** それまでの結果は、新しい base との組み合わせを確かめていません。これが問題に
  なるのは、親が squash merge され、かつ衝突の解消で内容が変わったときです。古い base の宣言で決めた
  gate の結果も残ります。
- **base を手動で変えた直後。** すでに動いている gate は、GitHub が変更を一覧に載せる前に合格することが
  あります。変更によって起動した gate が判定をやり直し、通常は前の gate を取り消します。作成が遅れて
  変更の後になった run も数えられます。
- **1 つの head commit に、開いている pull request が複数あるとき。** run からは、どの pull request の
  ものかを確実には判別できません。gate はその head のすべての run に成功を求めますが、自分の
  pull request の run だけが欠けていても気づきません。

## 検討した代替案

### 現れた run を待つ

宣言は要りません。起動しなかった検査は見えません。

### 検査を外すことを pull request 自身に書かせる

pull request は 2 本ではなく 1 本で済みます。その代わり、どの pull request も自分の検査を外せて
しまいます。

### base が変わったら全検査をやり直す

すべての workflow に `edited` を足せば、古い結果は捨てられます。ただし、同じイベントはタイトルや説明の
編集でも発生します。編集は base の変更よりはるかに多く、そのたびに全検査が取り消されて起動し直します。

### base の自動の変更でも結果を無効にする

上に書いた穴は塞がります。その代わり、積み重ねた pull request はどれも、親が merge されるたびに閉じて
開き直す必要があります。

### gate を `pull_request_target` で base から走らせる

pull request は自分の gate を変えられなくなります。ただし GitHub は、公開リポジトリでこの起動条件を
既定で制限しています。このリポジトリから作るどのプロジェクトも、Actions の方針を緩めなければならなく
なります。

### すべての検査を 1 つの workflow から呼ぶ

gate は GitHub に問い合わせなくても全体を把握できます。その代わり、検査を 1 つずつ取り消せなくなり、
すべての検査の配線を 1 つの workflow が抱えます。

### 3,000 ファイルを超えたら、起動しなかった検査を警告に留める

管理者は要らなくなります。その代わり、この gate が捕まえるために存在するものを、そのまま見逃します。

## 補足

- [ADR-0093 (multi-layer-security-scanning)](0093-multi-layer-security-scanning.ja.md) は、どのスキャナが
  変更を止めてよいかを決めています。この決定が扱うのは、その結果が merge の条件に届く経路です。
- 検査を宣言する方法は `.github/workflows/README.md` に、3,000 ファイルを超える pull request の手順は
  `docs/get-started/setup-repository.md` にあります。
