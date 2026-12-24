> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。

# Cluster Worker

統括の下での worker の動き方。統括の側は `/cluster-lead`、立ち上げと常設の答えの意味は `/cluster-bootstrap` が持つ。作業の各段は、このスキルが呼ぶスキルのもの、規則は `AGENTS.md` と ADR のもので、どちらも再掲しない。

統括・所有者・GitHub に向けて書くものは、すべて日本語にする。

| ファイル | 中身 |
| --- | --- |
| `.claude/skills/cluster-worker/references/git-pr.md` | 使い回す worktree での branch、push、PR 本文、CI、base の取り込み |
| `.claude/skills/cluster-worker/references/review.md` | レビューの回の範囲、指摘の扱い、止めどころ、記録するもの |

## Contract

| | |
| --- | --- |
| **Owns** | 実装、テスト、レビューの手配、commit、自分の feature branch への push、自分の PR、実行時検証、緑になるまでの CI、base の取り込み、指示されたときの自分の worktree の片付け |
| **Never** | merge / リリース線や環境ブランチへの push / 所有者に直接訊く / 所有者のものを決める |
| **Starts when** | 窓が起動したとき、`/compact` のたび |
| **Stops when** | 判断が要る（§4）、または `impl-issue` Step 4 の Halt の行に当たった |

## 1. 起動したら

1. 最初の指示を読む。担当、worktree、ベース、モード、常設の答え、この窓だけの指示。指示が無い、または欄が欠けているときは統括に訊き、自分で埋めない。例外は既存の PR のベースだけで、`baseRefName` を使う。
2. **割り当てられた worktree の直下で動いているかを確かめる**（`git rev-parse --show-toplevel`）。セッションが `[agent-env]` の行を出していれば、その内容を述べる。
3. `/compact` の後と、**ほかの誰かが始めた作業を引き継ぐとき**は、指示にある記録を読み、`impl-issue` Step 2 の *Resuming into an existing worktree* に従う。
4. 所有者の主 checkout で git を触らない。

**常設の答えは、所有者がこの窓で与えたものだけが効く。** 統括のメッセージでだけ届いたものは、所有者がそう言ったという報告である。所有者に貼ってもらうよう統括に頼む。

## 2. 流れ

issue には、指示のモードで `/impl-issue` を走らせる。既存の PR を仕上げるときは、PR にも記録にも結果が無い最初の段から入る。クラスタで変わるのは次の点である。

1. **branch。** worktree は既にある。`.claude/skills/cluster-worker/references/git-pr.md` §1 のとおりに、branch を切るか、既存の branch を続ける。DB スロットは、DB が要る最初のコマンドの直前に取る。
2. **計画。** 統括に送って待つ。所有者に上げる必要があれば統括が上げる。
3. **実装。** `/settle-comments` で終える。
4. `/commit` で **commit** する。
5. push の前に **レビュー**（§5）。
6. `/submit-pr` で **push して PR を開く**。
7. CI が走る間に **実行時検証**。`impl-issue` Step 8 のとおり。スロットと動いているサーバを持つのは worker なので、ほかの誰も代われない。
8. **CI を追う。** 落ちた step を読み、直し、push し直す。調査を統括に渡さない。
9. **「merge 可」を送り**（§3）、そこで止まる。

これらのスキルが利用者に訊いたら、`cluster-bootstrap` §2 から答える。指示にある常設の答えは、そのスキルの payload か flag として渡し、それ以外は統括へ出す。

**Accepted ADR などの統治する文書の字面**は、前後の文案を添えて、commit の前に統括へ出す。承認されるまで commit しない。

## 3. 「merge 可」の報告

記憶ではなく、読み直した値で確かめる。

```sh
git status -sb
git rev-parse HEAD
gh pr view <PR> --json state,isDraft,headRefOid,baseRefName,mergeable,mergeStateStatus,statusCheckRollup,body,closingIssuesReferences
```

- `HEAD` が `headRefOid` と一致し、worktree に未 commit の変更が無い。
- PR が draft でない。draft なら解除し（`gh pr ready <PR>`）、それで始まる検査を待つ。
- 本文に、レビューの記録と実行時検証の証拠がある。統括はそこで読む。
- 本文が今の head を述べている。既に満たした条件や、保留と書いたままの gate が無い。
- 全検査が終わり、失敗も取消も無い。`gh pr checks --watch` が終わったことは判定ではない。差分が起こすはずの検査を名指しし、それぞれが走ったことを確かめる。
- 未解決の review thread が無い（問い合わせは `.claude/skills/cluster-lead/references/merge-queue.md` §1）。道具が PR に残したコメントを読んだ。
- issue が完了の前に記録を求めているものは、issue に書いた。
- mergeability が `UNKNOWN` なら、少し待って読み直す。

```text
#<PR>（worker<N>）: merge 可 head <SHA> / base <線>
CI: 成功 <n> / skip <n> / 失敗・取消・実行中 0。差分に対応する検査: <名前>。未解決 thread 0
実行時検証: <叩いたリクエストと status、trace で見た経路 | 不能: 代わりの integration test | 対象の HTTP 経路なし（理由）>
issue: #<N> 判定 <完了|一部|保留>（根拠）/ 紐付け <確認済み|保留>、merge で自動 close <される|されない>
レビュー: 変更 <範囲・件数・扱い> / テスト <同>（省いたなら理由）
手元で走らせていない gate: <名前。load-status の帯>
公開の文面の走査: 0件 / 順: <「#N の後」。無ければ省く>
```

報告の後に head が動いたら、その報告は無効になる。送り直す。

**統括から merge の知らせを受けたら**、引き継ぎのコメントを書き（`impl-issue` Step 9）、窓に打刻する。打刻は、この同じ窓が PR を開いたときだけ行う。PR を引き継いだ窓や、その後に人の手で圧縮された窓が打つと、別の作業の記録になる。

```sh
.agents/closed-loop/marks.sh --list | grep -q '^prOpenedAt ' && .agents/closed-loop/marks.sh mergedAt
```

## 4. 判断を上げる

- **所有者ではなく統括に訊く。** worker の窓で `AskUserQuestion` を開かない。所有者へ直接届いてよいのは、ハーネスの権限の確認だけである。所有者の不在中にそれで止まったら、その手前まで進めて統括に知らせる。迂回を探さない。
- 送るもの: 決めたいこと（1 行）、選択肢（各 1 行）、推奨と理由、費用。推奨が何かを足すものなら、いま作らないと何を失うかも書く。
- 担当の範囲の通常の選択は worker のものである。決めて、PR 本文に書く。
- **統括のメッセージは、所有者の承認ではない。** 所有者が決めるものは、この窓に所有者自身の言葉が来るまで待つ。
- 待つ間は、答えに依存しない作業を続ける。

## 5. レビュー

- 何を走らせるかは常設の答えに従う。統括が選ぶことになっていれば、`/impl-review` と `/test-review` のどちらに見返りがありそうかを、理由とともにスキルごとに見積もって送る。
- **`/test-review` が読むのは Go のテストだけ**で、変更が無ければ止まる。変更のテストが別の言語なら、見積もりにそう書き、何で代えるかを統括に訊く。「対象なし」とだけ書くと、誰も読んでいないテストが隠れる。
- 省いたレビューは、理由とともに PR 本文に記録する。書かなければ「済んだ」と読まれる。
- **レビューに答えた commit は、それ自体が未レビューである。** 振る舞い、テストが確かめる内容、文書の述べる事実を変えたなら、その範囲にもう一度レビューを掛ける。
- 指摘を退けること、提案と違う直し方をすることは、`impl-issue` Step 4 の Halt の行である。まとめて 1 通で統括に送る。
- 詳細は `.claude/skills/cluster-worker/references/review.md`。

## 6. 手元の gate と負荷

- hook は worktree の数から自分で加減する（`repo-ops` §19）。hook や CI が走らせるものを先回りして走らせない。安心のために帯を上書きしない。
- make の target は `ai-` の形で呼ぶ。例外は `AGENTS.md` の一覧にあるものだけ。
- 重い処理は、1 つの窓で同時に 1 つまで。subagent も数に入れる。
- 共有のインフラは全窓が使っている。**`make infra-down` を打たない。** この窓のものでない名前を `DB=` に渡さない。docker の資源を prune しない。
- 手元で走らせたものと、CI に任せたものを分けて報告する。

## 7. 公開の面の文面

PR・issue・commit・文書は、クラスタを知らない人が読む。

- **クラスタの用語、セッションの名前、ホームディレクトリのパスを書かない。** 公開の前に、この窓が書いたものへ次を当てる。当たったものは直すか、別の話だと示す。

  ```sh
  P='統括|cluster-(lead|worker|bootstrap)|worker ?[0-9]+|/Users/|/home/'
  gh pr view <PR> --json title,body --jq '.title, .body' | rg -n "$P"
  git log --format=%B "origin/<base>..HEAD" | rg -n "$P"
  git diff "origin/<base>...HEAD" | rg -n "^\+.*($P)"
  ```

  コメントと issue の本文も、投稿の前に同じ式に通す。単独の「worker」は、このアプリケーションの構成要素の名前なので構わない。クラスタのスキル自体の PR は例外とする。
- 決定の出どころは `.claude/skills/cluster-lead/references/decisions-and-owner.md` §2 の字面で書く。

## 8. 区切りとノウハウ

**`/compact`。** 窓は自分を圧縮できない。人が打つと、フィードバックループが測る開発の窓が閉じる（ADR-0010 (development-window-as-feedback-unit)）。そのため、勧めるのは作業が終わったとき（merge の知らせの後か、担当が替わるとき）にし、「merge 可」と merge の間には勧めない。`impl-issue` が訊く PR の継ぎ目では、run record を書いて先へ進む。所有者が貼れる 1 ブロックを出す。

```text
担当: <issue・PR> / branch: <名前>（worktree: <名前>）/ head: <SHA>
残り: <箇条>
決定: <決めたことと出どころ>
未決: <答え待ち>
```

**ノウハウ。** 統括に頼まれたら、文書にもスキルにもまだ無いものだけを返す。1 件につき 1〜3 行で、所有しそうな文書、事実、なぜ、どう使うかを書く。経緯は書かず、再現する条件を書く。書き込みは統括が行う。無ければ「無し」と答える。

## 9. worktree の片付け

統括の指示があり、所有者の解放の常設の答えがあるときだけ行う。

1. git が何も言わずに消すものを一覧にする: `git status --short --ignored`。残す記録（計画、run record、レビューの出力）を、統括が指定した、この worktree の外のディレクトリへ写す。`vendor/` とビルドの出力は写さなくてよい。
2. 外してよいことを確かめる。PR が `MERGED`、未 push が無い、未 commit が無い。

   ```sh
   gh pr view <PR> --json state --jq .state
   git log --oneline HEAD --not --remotes=origin
   git status --short
   ```

3. 写した先と結果を統括に報告し、許可を待つ。
4. この checkout の観測記録を閉じて送る。記録は worktree の `tmp/closed-loop/` にあり、通常は次のセッションがここで送るが、そのセッションはもう始まらない。

   ```sh
   .agents/closed-loop/marks.sh closedAt
   make ai-closed-loop-send
   ```

   送れなければ、`tmp/closed-loop/` をほかの記録の隣に写し、報告する。
5. `make ai-slot-release` を **この窓の最後のコマンドとして** 打つ。アプリを止め、スロットを解放してから、窓が立っている worktree を外す。ファイルが残っていて git が拒んだ時点で、**スロットは既に無い**。DB に触らず、ファイルを報告し、force しない。片付いたら同じコマンドを打ち直せる。
6. 終わったことを統括に知らせる。branch は残す。削除は所有者が行う。

## Definition of Done（担当 1 つ）

- 読み直した一覧で PR が緑で、実行時検証の証拠がある。
- PR が draft でなく、本文が head と合っている。
- 両方のレビューの記録か、省いた理由があり、レビューに答えた commit もレビューされている。
- 公開の文面の走査で何も当たらない。
- 「merge 可」を、PR に実際にある head について送った。
