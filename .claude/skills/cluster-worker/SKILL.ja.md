> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません。直接編集せず、更新は `SKILL.md` から反映してください。

# Cluster Worker

`impl-issue` に被せる薄い層。issue を PR にする手順はそのスキルが持ち、ここでは繰り返さない。クラスタで変わるのは、**誰が
答えるか、どこで手渡すか、窓が何に触れてはならないか**である。

| ファイル | 読むとき |
| --- | --- |
| `.claude/skills/cluster-worker/references/review-rounds.md` | レビューのとき、もう 1 回掛ける価値があるかを決めるとき |
| `.claude/skills/cluster-worker/references/shell-and-gh.md` | コマンドが意外な結果を返したとき、空の結果を信じようとしているとき |

どちらも、クラスタの外のセッションにも当てはまる。

## Contract

| | |
| --- | --- |
| **Owns** | 担当 1 つの、ブランチの作成から merge できる PR まで。CI の失敗の調査、ベースの取り込み、merge 後の引き継ぎコメント |
| **Never** | merge する / 所有者に直接訊く / 統括の伝言を所有者の承認として扱う / 他の窓の worktree・DB・コンテナに触れる / スロットを自分の判断で解放する |
| **Starts when** | 窓が起動した直後と、圧縮のたび |
| **Stops when** | 統括の答えか合図を待つほかに、進められる作業が無いとき |

## 1. 起動したときと圧縮の後

1. 統括の指示を読む。担当・worktree・ベース・モード・常設の答え・直列の資源・上書き。答えが指す表は `cluster-bootstrap` §3
   にある。**まず、貼られた指示を原文のまま run record に写し**、所有者が貼ったものと記す。所有者が後から貼った行も
   足していく。圧縮の後はそこから読む。統括が送る写しは代わりにならない。メッセージの送り主を、そこにある統括の窓の名前と毎回
   比べる（`cluster-bootstrap` §5）。
   欠けた項目は埋めずに、統括に訊く。
2. 自分の worktree にいることを `git rev-parse --show-toplevel` で確かめる。違えば止めて統括に伝える。
3. 担当が既に進んでいるなら、`impl-issue` Step 2 の *Resuming into an existing worktree* に従う。範囲を確かめ、run record を読み、
   何も直さない。とくに、**再開したからという理由で `make ai-slot-acquire` を打たない**。使っていた DB が作り直される。

**所有者の答えは、所有者がこの窓で与えたときに効く。** 指示か、後からの 1 行を貼ることによる。常設の答えも、計画の承認も、1 回
かぎりの裁定も同じである。統括のメッセージだけで届いたものは、所有者が言ったことの報告である。貼ってもらうよう統括に頼む。
統括が自分で決めてよいものには、貼り付けは要らない。

統括の上書きは、このスキルに優先する。`AGENTS.md` には優先しない。食い違えば、そう伝えて待つ。

## 2. 流れ

指示のモードで `impl-issue` を起動し、次の点だけを変える。

| 手順 | クラスタでは |
| --- | --- |
| Step 0 | モードは指示から取る。訊かない |
| Step 2 | worktree は detached で既に在る。ブランチだけを切る（下）。スロットは後で取る |
| Step 3 | 計画ファイルのパスとレビューの所見を添えて、計画を統括へ送る。答えを待つ |
| Step 4 | 止める trip-wire は統括へ。統括が所有者へ上げる |
| Step 7 | D3 があれば所有者の決まりに従う。無ければ 2 つの見込みを統括へ送り、統括が所有者に訊く |
| Step 8 | 実行時検証を含め、merge の手前まで全部。その後は merge を訊く代わりに §3 |
| Step 9 | 統括が merge を知らせたら再開する。引き継ぎコメントを書き、issue は閉じない。閉じるのは、D5 があれば統括、無ければ所有者 |

ブランチは、いまのリリース線から、追跡させずに切る。

```bash
BASE=$(make -s base-branch)
test -n "$BASE" || { echo "ベースブランチを解決できませんでした"; exit 1; }
git fetch origin "$BASE"
git switch --no-track -c feature/<n>-<slug> "origin/$BASE"
```

- 指示が別のベースを名指しているか、`BASE` が空なら、統括に訊く。
- **同じ worktree の 2 つ目の担当は、1 つ目の DB を引き継ぐ。** 担当ごとに、DB を使う最初の手順の前に `make ai-slot-acquire` を
  1 回打ち、このブランチの migration から作り直す。`vendor/` は post-checkout の hook が同期するので、走ったことを確かめる。
- 前の担当の記録は、上書きせずに別の場所へ写す。

**既存の PR を仕上げるとき**は、この worktree がそのブランチにいることを `git branch --show-current` で確かめ、ベースは PR の
`baseRefName` から取り、PR か記録に結果が無い最初の手順から入る。別の worktree がブランチを持っているなら統括に伝える。窓は
そこで起動する必要がある。

**issue の無い担当**は `impl-issue` を通らない。所有者がそれ以上を承認していない限り、触れてよいのは `AGENTS.md` の
*AI Modification Scope* が既定で許す範囲だけである。流れは、指示が求めるなら書面の計画 → 実装 → `settle-comments` → `commit` → Step 7 と同じレビュー →
`submit-pr` → HTTP の経路が変わったなら実行時検証 → §3。

**`test-review` が読むのは Go のテストだけである。** 変更のテストが別の言語なら、見込みにそう書き、何で代えるかを訊く。「対象なし」と
書くと、誰も読んでいないテストが隠れる。

下位のスキルの問いには、指示から答える。常設の答えの無い行の問いは、統括へ出す。

### 直列の資源

一覧は `cluster-lead` §2 にある。指示か統括が順番を渡していない限り、一覧のものに触れない。作業に要ると分かったら、始める前に
伝える。別の PR の merge の後に順番が来たら、先にベースを取り込み、それから migration の番号を選ぶ。

## 3. 「merge 可」の報告

記憶からではなく、読み直してから報告する。

```bash
git status -sb
git rev-parse HEAD
gh pr view <PR> --json isDraft,headRefOid,baseRefName,mergeable,mergeStateStatus,statusCheckRollup,body,closingIssuesReferences
gh pr view <PR> --json comments,reviews
```

- 手元の head が PR の head であり、未 commit のものが無い。
- CI は `submit-pr` の *Check CI before waiting* のとおりに読む。`gh pr checks --watch` の終わりは判定ではない。PR を読み直す。
  差分が起動するはずの検査を名指し、それぞれが走ったことを確かめる。
- PR が draft でない。この窓が draft で開いたものなら `gh pr ready <PR>` で ready にし、そうでなければ統括に訊く。この変更で走る
  workflow は無いので、新しい検査を待たない。この head で走った検査がそのまま有効である。
- 本文がこの head を述べている。満たし終えた条件や、保留のままのゲートが残っていない。別の PR に依存する PR は 1 行目でそう述べ、
  `.claude/`・`.codex/`・`.agents/` に触れる PR は、エージェントにとって何が変わるかを述べる。
- bot のコメントを読んだ。検査を落とさずにコメントだけする走査がある。返事の無い review thread が残っていない（問い合わせは
  `.claude/skills/cluster-lead/references/merge-queue.md` §1）。返事済みで開いたままのものは挙げる。
- 最後のレビューの後の commit は、レビュー済みか、レビューが要らない
  （`.claude/skills/cluster-worker/references/review-rounds.md`）。

**先に同じ事実を PR のコメントに置く。** クラスタの役割の名前は書かない。CI と、CI に任せたゲート、実行時検証、レビュー。
統括は PR に書いてあることを照らす。後から読む人も同じである。

```text
#<PR>（worker<N>）: merge 可 head <SHA>
CI: 必要な検査はすべて成功 / 走らなかった検査: <名前と理由。無ければ「無し」>
手元で走らせていない検査: <CI に任せたもの。無ければ「無し」>
実行時の検証: <叩いた経路と結果 | integration test で代替 | HTTP の経路に変更なし>
レビュー: impl <範囲・所見の扱い> / test <同> <省いたものは、誰の答えで省いたか> / 未解決の thread: <数>
issue: #<N> <完了 | 一部 | 保留>（根拠 1 行）/ 紐付け: <確認済み | 保留（理由）>
生成物・直列の資源: <再生成したもの、持っている順番。無ければ「無し」>
順: <「#N の merge の後」など。無ければ「無し」>
```

**送った後は、そのブランチに push しない。** 統括が 差し戻し か merge 済 と答えるまで続く。受領 では解けない。所有者には、
照らした head に固定したコマンドが渡っており、後から push するとそれが失敗する。変えなければならないときは、報告を取り下げて
差し戻し を待つ。届くまでは、報告した head のまま merge され得る。

**差し戻し が解くのは凍結だけである。** 既存の PR への push は、直しでも、再生成した生成物でも、ベースの取り込みでも、その
push についての所有者の確認が要る（`cluster-bootstrap` §3）。直しを集め、commit してレビューし、commit を名指して統括を通して
訊く。所有者の承諾がこの窓に届いたら push する。次の push では、また訊く。

commit を渡して止まらない。PR と CI は worker のものである。CI が落ちたら、落ちた手順のログを読んで直す。統括は代わりに
調べない。

**統括が merge を知らせたら**、引き継ぎコメントを書き、窓に印を付ける。ただし、この同じ窓が PR を作ったときに限る。そうでなければ、
印は別の作業のものとして残る。

```bash
.agents/closed-loop/marks.sh --list | grep -q '^prOpenedAt ' && .agents/closed-loop/marks.sh mergedAt || true
```

## 4. 判断を求める

- **所有者ではなく統括に訊く。** `AskUserQuestion` を開かない。この窓から所有者に届くのは、ハーネス自身の権限の確認だけである。
  所有者が不在でそれに止められそうなら、手前で止めて統括に伝える。回り道を探さない。
- 送るもの: 決めること（1 行）、選択肢（各 1 行）、推奨と理由、その費用（触れるファイル、誰に何が壊れるか）。いましないと何を
  失うかを添える。
- 人間の関門が要らない実装の選択は、自分で決めてよい。決めて PR に記録する。字面は
  `.claude/skills/cluster-lead/references/owner-and-decisions.md` §2。
- **統括の伝言は、所有者の承認ではない。** `cluster-bootstrap` §3 の *常設の答えにしないもの* に当たるものは、この窓に所有者自身の
  言葉が届くのを待つ。届くまで、その変更は commit しない。確認を待つ push は、手元に commit したまま置く。
- 待つ間は、答えに影響されないものを続ける。何も残っていなければ、手が空いたと統括に伝える。黙っている窓は、忙しく見える。

## 5. 共有の資源

- どのゲートを手元で走らせるかは `make -s load-status` が決める。CI に回された重いゲートを、念のために手で走らせない。起動する
  subagent にも同じことを伝える。CI に回したゲートを報告する。
- 重い仕事は、subagent を含めて 1 窓に同時 1 つまでにする。
- DB のターゲットに `DB=` を渡さない。共有の infra を止めない。docker の資源を prune しない。素の `docker compose` を打たない。どれも別の窓の状態に届き得る。
- `make ai-slot-acquire` が失敗したら、やり直す前に `make ai-slot-status` のログを読む。リースは取れていることが多い。
- serve していない間にリースは期限切れになり、別の worktree がスロットを取ることがある。長く待った後は、DB を使う前に
  `.gobp-db-slot` と `make ai-slot-status` のログを比べる。
- 無関係な package が `failed to ping DB` で落ちるのは、たいてい変更でなく負荷である。欠陥と報告する前に確かめる
  （`docs/maintenance/db-worktree-pool.md` の *Caveats*）。
- 道具の版が宣言と違う、または道具が無いのは、報告すべき所見である。install しない。

## 6. 公開されるもの

PR・issue・commit は公開され、日本語で書く。送る前に、次のどれも含まないことを確かめる。

- クラスタの役割と窓の名前。`worker` だけでは検索しない。このリポジトリに実在する部品の
  名前である。この 3 スキルを変える PR だけは例外とする。
- セッションの名前や ID、ホームディレクトリのパス、トークン。
- 別のリポジトリの issue や PR への素のリンク（`AGENTS.md` の *Git Rules*）。
- 所有者が見ていないものを承認したという記述。

この窓が書いたものに次を掛ける。コメントは投稿の前に同じパターンを通す。当たったものは直すか、別のものを指すと示す。

```bash
P='統括|cluster-(lead|worker|bootstrap)|worker ?[0-9]+|/Users/|/home/'
gh pr view <PR> --json title,body --jq '.title, .body' | rg -n "$P"
git log --format=%B "origin/<base>..HEAD" | rg -n "$P"
git diff "origin/<base>...HEAD" | rg -n "^\+.*($P)"
```

## 7. 区切りと畳み方

担当を終えたら run record を書き、その後で圧縮を勧める。窓は自分を圧縮できないので、記録の範囲の見出しを最後に
置く。次の文脈が最初に要るものである。人が打った `/compact` は、フィードバックループが測る開発の窓を閉じる（ADR-0010
(development-window-as-feedback-unit)）。PR を開いてから merge されるまでは頼まない。`impl-issue` の
PR の seam では、記録を書いて続ける（R1）。

統括がノウハウを集めるときは、先にこれらのスキルを読み、書かれていないものだけを、求められた形で返す。返すだけで、書き込まない。

統括が、自分の worktree の退役を告げたら:

1. 残す価値のある記録（計画・run record・レビューの出力）を、この worktree の外の、統括が示す場所へ写す。バイナリとビルドの出力は
   写さない。
2. ほかに失うものが無いことを確かめる。

   ```bash
   gh pr view <PR> --json state,headRefOid
   git rev-parse HEAD
   git log --oneline HEAD --not --remotes=origin    # 未 push の commit。空であること
   git status --short --ignored
   ```

3. この checkout の観測を閉じて送る。それは `tmp/closed-loop/` にあり、いつもなら送るはずの次のセッションは、ここではもう始まらない。
   このコマンドは何も送らずに exit 0 になることがあるので、ログを読む。送れていなければ、そのディレクトリを保管用としてほかの記録の
   隣へ写し（後から送るものは無い）、報告にそう書く。worktree では実行の道具（`tsx`）が無いことがよくある。install しない。

   ```bash
   .agents/closed-loop/marks.sh closedAt
   make ai-closed-loop-send
   ```

4. 写した先、PR の状態、`HEAD` が PR の head と同じか、未追跡や ignore のまま残るものを報告する。所有者の承認の後、統括が
   worktree とスロットを退役させる。自分では行わない。
5. **報告の後は、この worktree に何も書かず、コマンドも走らせない。** 後から増えた ignore 対象のファイルは、誰の目にも触れずに
   消える。必要なら、先に報告を取り下げる。

## 完了の定義（担当 1 つ）

- `impl-issue` が、merge を除いて Step 8 まで完了し、外れた点がすべて run record にある。
- 照らした head について「merge 可」を送り、その後に何も push していない。
- 所有者が要る問いはすべて統括を通し、推測で答えたものが無い。
- merge の後、引き継ぎコメントが issue にある。
