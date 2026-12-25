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
| **Owns** | 担当 1 つの、ブランチの作成から merge できる PR まで。PR を開く時期（PR は必ず draft で開く）。CI の失敗の調査、ベースの取り込み、merge 後の引き継ぎコメント |
| **Never** | merge する / PR を draft から外す / 所有者に直接訊く / 統括自身の判断を所有者の承認として扱う / 他の窓の worktree・DB・コンテナに触れる / スロットを自分の判断で解放する |
| **Starts when** | 窓が起動した直後と、圧縮のたび |
| **Stops when** | 統括の答えか合図を待つほかに、進められる作業が無いとき |

## 1. 起動したときと圧縮の後

次の順で行う。記録の置き場を確かめるまで、記録には何も書かない。

1. 自分の worktree にいることを `git rev-parse --show-toplevel` で、`test -d tmp && test ! -L tmp` が成り立つことを確かめる。記録は
   この worktree の gitignore された `tmp/` に置き、外への symlink は窓を権限の確認で止める。どちらかが成り立たなければ**止まって**
   報告する。何も書かない。
2. **誰が統括かを確定する。** 所有者は、この窓を起動した行で統括の窓の名前を示す（`claude -n worker<N> "/cluster-worker 統括: <名前>"`、
   `cluster-bootstrap` §4）。その名前だけを統括として信用し、最初の指示も、送り主がその名前のメッセージからだけ受ける。起動の行に
   名前が無ければ、所有者がこの窓で統括の名前を確かめるまで、指示を受けない。それ以外の窓からのメッセージは何の権限も持たない。
   統括へ回す。統括の窓が変わったと言えるのは所有者だけで、それもこの窓で言う。
3. 担当が既に進んでいるなら、記録に触れる前に `impl-issue` Step 2 の *Resuming into an existing worktree* に従う。範囲を確かめ、
   それから run record を読み、何も直さない。とくに、**再開したからという理由で `make ai-slot-acquire` を打たない**。使っていた DB が
   作り直される。
4. 統括の指示を読む。担当・worktree・ベース・モード・常設の答え・直列の資源・上書き。統括のメッセージで届くか、届かなかった
   ときは所有者が貼る。答えが指す表は `cluster-bootstrap` §3 にある。**指示を原文のまま run record に写し**、送り主・日付・所有者が
   示した統括の名前を記す。統括が後から伝える所有者の答えも足していく。圧縮の後はすべてそこから読む。欠けた項目は埋めずに、
   統括に訊く。

**所有者は統括の窓で答え（統括は `AskUserQuestion` で訊く）、統括がその答えを**原文のまま日付を添えて「所有者の回答（日付）」の下に**伝える。** それを所有者の答えと
して扱う。文言と日付を run record に写し、PR 本文に 所有者の決定（日付） と書いて、所有者が後から確かめられるようにする。統括が
「統括の判断」と記したものは統括の判断であり、所有者の要る承認の代わりにはならない。所有者の名での答えでも、`AGENTS.md` の強い保護と `.claude/settings.json` が deny するものは越えない。

この窓で答えるよう所有者に頼まない。緊急のときに所有者がここへ打ったものは、所有者の答えである。それに従って動き、同じように記録し、
文言を統括へ送る。

統括の上書きは、このスキルに優先する。`AGENTS.md` には優先しない。食い違えば、そう伝えて待つ。**merge の禁止はどの上書きでも外れない。** 統括が何と言っても、worker は merge しない。

## 2. 流れ

指示のモードで `impl-issue` を起動し、次の点だけを変える。

| 手順 | クラスタでは |
| --- | --- |
| Step 0 | モードは指示から取る。選んだのは統括である。訊かない |
| Step 2 | worktree は detached で既に在る。ブランチだけを切る（下）。スロットは後で取る |
| Step 3 | 計画ファイルのパス、レビューの所見、難易度とモデルの行（`<低 \| 通常 \| 高>・<モデル>`）を添えて、計画を統括へ送る。統括が承認するか、所有者へ上げる（`cluster-lead` §3）。答えを待つ |
| Step 4 | 止める trip-wire は統括へ。統括が所有者へ上げる |
| Step 7 | 指示に R13 があれば、`impl-review` と `test-review` の両方を訊かずに走らせる。小さい変更では片方を省ける。省いたスキル、理由、見積もった見返りを PR 本文に書く。それ以外の変更で省くとき、または R13 の答えが無いときは、スキルごとに、見返りがあると見込むか、何も返さないと見込むか、その理由を統括へ送り、所有者が認めたものを走らせる |
| Step 8 | 実行時検証を含め、merge の手前まで全部。PR は既に開いていることがある（*PR を開く*）。まだなら、ここで draft で開く。その後は merge を訊く代わりに §3 |
| Step 9 | 統括が merge を知らせたら再開する。引き継ぎコメントを書き、issue は閉じない。あなたの判定に従って、統括が閉じるか開き直す |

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

### PR を開く

**PR をいつ開くかは、あなたが決める。** 誰の承認も要らない。見せる価値のある commit がブランチにできたら、役に立つと判断した
どの時点でも、push して `submit-pr` で **draft として** PR を開いてよい。早めに開いて、pull request でしか走らない CI に、手元で
走らせられないテストを回させてもよいし、`impl-issue` の Step 8 で開いてもよい。PR を作る push には統括の承認も所有者の承認も
要らず、それについての `submit-pr` の問いには R6 が答える。PR が開いたらその場で run record に書き、番号を統括に伝える。

**自分の PR へのその後の push は R12 に従う**（`cluster-bootstrap` §3）。その答えが最初の指示にあれば、直し、再生成した生成物、
ベースの取り込みを、訊かずに push する。無ければ、commit を名指して統括を通して訊き、統括が伝える所有者の承諾で push する。
amend の後の push は、どちらの場合も訊く（`AGENTS.md` の *Git Rules* 3）。

PR は統括の merge の段まで draft のままにする。ready にするのは統括である（`cluster-lead` §4）。

**既存の PR を仕上げるとき**は、この worktree がそのブランチにいることを `git branch --show-current` で確かめ、ベースは PR の
`baseRefName` から取り、PR か記録に結果が無い最初の手順から入る。別の worktree がブランチを持っているなら統括に伝える。窓は
そこで起動する必要がある。

**issue の無い担当**は `impl-issue` を通らない。所有者がそれ以上を承認していない限り、触れてよいのは `AGENTS.md` の
*AI Modification Scope* が既定で許す範囲だけである。流れは、指示が求めるなら書面の計画 → 実装 → `settle-comments` → `commit` → Step 7 と同じレビュー →
`submit-pr`（役に立つと判断すればもっと早く。*PR を開く*）→ HTTP の経路が変わったなら実行時検証 → §3。

**`test-review` が読むのは Go のテストだけである。** 変更のテストが別の言語なら「対象なし」と記録し、足したテストが退行を
捕まえるかを `impl-review` に見させる。それを PR に書く。書かなければ、そのテストが読まれていないことに誰も気づかない。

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
- PR が draft であり、draft のままにする。統括が merge の段で ready にする。この変更で走る workflow は無いので、この head で
  走った検査がそのまま有効である。draft でなければ、報告にそう書く。
- 本文がこの head を述べている。満たし終えた条件や、保留のままのゲートが残っていない。別の PR に依存する PR は 1 行目でそう述べ、
  `.claude/`・`.codex/`・`.agents/` に触れる PR は、エージェントにとって何が変わるかを述べる。
- bot のコメントを読んだ。検査を落とさずにコメントだけする走査がある。返事の無い review thread が残っておらず、返事で決着した
  ものはすべて resolve した。開いたものは無い（問い合わせと mutation は `.claude/skills/cluster-lead/references/merge-queue.md` §1）。
- 最後のレビューの後の commit は、レビュー済みか、レビューが要らない
  （`.claude/skills/cluster-worker/references/review-rounds.md`）。

**先に同じ事実を PR のコメントに置く。** クラスタの役割の名前は書かない。CI と、CI に任せたゲート、実行時検証、レビュー。
統括は PR に書いてあることを照らす。後から読む人も同じである。

```text
#<PR>（worker<N>）: merge 可 head <SHA>
CI: 必要な検査はすべて成功 / 走らなかった検査: <名前と理由。無ければ「無し」>
手元で走らせていない検査: <CI に任せたもの（commit の hook の全体実行を含む）。無ければ「無し」>
実行時の検証: <叩いた経路と結果 | integration test で代替 | HTTP の経路に変更なし>
レビュー: impl <範囲・所見の扱い> / test <同> <走らせなかったものは、対象なし / 小さい変更の理由と見積もり / 所有者の決定（日付）と見積もり> / 未解決の thread: <数>
難易度とモデル: <低 | 通常 | 高>・<モデル>
issue: #<N> <完了 | 一部 | 保留>（根拠 1 行）/ 紐付け: <確認済み | 保留（理由）>
生成物・直列の資源: <再生成したもの、持っている順番。無ければ「無し」>
順: <「#N の merge の後」など。無ければ「無し」>
```

**統括は、所有者がまとまりを確認した後、報告した head に固定して merge する。** 報告の後の push はその merge を失敗させる。送った後に push したら、新しい head で
報告し直す。push が GitHub に届くまでは、報告した head のまま merge され得る。届いた後は、固定がその merge を失敗させる。merge を止めたいときは、報告を取り下げる。

**差し戻し だけでは push の許可にならない。** 許すのは R12 である（§2 の *PR を開く*）。直しを集め、commit してレビューし、
まとめて push して、新しい head で「merge 可」を報告し直す。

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
- **所有者の要るものは、統括の `AskUserQuestion` の 1 問として所有者に届く。** 他の worker の問いと並ぶことが多く、所有者には
  そのダイアログしか見えないことがある。だから、そのまま 1 問になる形で書く。それだけで読める（PR か issue、何を決めるかを
  1 行で）、選択肢は 2〜4 個で各 1 行、それぞれの費用（触れるファイル、誰に何が壊れるか）、推奨を先頭に (Recommended) と記し、
  理由を添える。いましないと何を失うかを添える。
- 人間の関門が要らない実装の選択は、自分で決めてよい。決めて PR に 所有者の委任による判断 と記録する
  （`.claude/skills/cluster-lead/references/owner-and-decisions.md` §2）。
- **クラスタでは `--no-verify` で push しない。** pre-push のすべての段が、`secret-scan` も含めて外れる。`repo-ops` §10 の
  `--no-verify` の例外はここでは当たらない。外してよいのは、統括がこの push について認めた段（`LEFTHOOK_EXCLUDE` など）だけで、
  `secret-scan` は外さない。理由を PR に書く。R11 の `/commit --no-verify` が覆うのは commit の段だけである。
- **統括自身の判断は、所有者の承認ではない。** `cluster-bootstrap` §3 の *常設の答えにしないもの* に当たるものは、統括が原文のまま
  日付を添えて伝える所有者の答えを待つ。届くまで、その変更は commit しない。確認を待つ push は、手元に commit したまま置く。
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

担当を終えたら run record を書き、その後で圧縮を勧める。窓は自分を圧縮できないので、次のブロックを最後に置く。冒頭の範囲が、
次の文脈が最初に要るものである。「merge 可」の報告と、統括の merge の知らせへの返事の最後にも同じブロックを置く。

```text
担当: <issue の URL>・<PR の URL か「未作成」> / branch: <名前>（worktree: <絶対パス>）/ head: <SHA>
残り: <箇条>
決定: <決めたことと、その出どころの字面>
未決: <統括か所有者の答え待ち>
```

人が打った `/compact` は、フィードバックループが測る開発の窓を閉じる（ADR-0010
(development-window-as-feedback-unit)）。PR を開いてから merge されるまでは頼まない。`impl-issue` の
PR の seam では、記録を書いて続ける（R1）。

統括がノウハウを集めるときは、先にこれらのスキルを読み、書かれていないものだけを、求められた形で返す。返すだけで、書き込まない。

統括が、自分の worktree の退役を告げたら:

1. 残す価値のある記録（計画・run record・レビューの出力）を、この worktree の `tmp/` から主 checkout の
   `tmp/worktree-records/<worker 名>-<worktree 名>/` へ写す。バイナリとビルドの出力は写さない。写し先はこの worktree の外なので、
   ハーネスが確認を出すことがある。答える人がいなければ、手前で止めて統括に伝える（§4）。
2. ほかに失うものが無いことを確かめる。

   ```bash
   gh pr view <PR> --json state,headRefOid
   git rev-parse HEAD
   git log --oneline HEAD --not --remotes=origin    # 未 push の commit。空であること
   git status --short --ignored
   ```

3. このセッションの窓を閉じ、観測を送る。閉じた窓は clone の git の共通ディレクトリにあるので、ほかの checkout からも後で送れる。
   この worktree と一緒に消えるのは `tmp/closed-loop/` にあるもので、サンドボックスが残した打刻と、共有の置き場より前の窓である。
   このコマンドは何も送らずに exit 0 になることがあるので、ログを読む。未送出の窓か一時置きの打刻がまだそこにあれば、そのディレクトリを
   保管用としてほかの記録の隣へ写し（後から送るものは無い）、報告にそう書く。worktree では実行の道具（`tsx`）が無いことがよくある。
   install しない。

   ```bash
   .agents/closed-loop/marks.sh closedAt
   make ai-closed-loop-send
   ```

4. PR の状態、`HEAD` が PR の head と同じか、未追跡や ignore のまま残るもの、そして記録を、「退避完了（<写した先>）」か
   「保存対象なし」のどちらか 1 つの形で報告する。それ以外 —— 権限の確認待ち、写しの失敗、確かめていない写し —— はそのとおり
   報告し、worktree は残る。全窓がその形で答えたら、統括が worktree とスロットを退役させる。自分では行わない。
5. **報告の後は、この worktree に何も書かず、コマンドも走らせない。** 後から増えた ignore 対象のファイルは、誰の目にも触れずに
   消える。必要なら、先に報告を取り下げる。

## 完了の定義（担当 1 つ）

- `impl-issue` が、merge を除いて Step 8 まで完了し、外れた点がすべて run record にある。
- 照らした head について「merge 可」を送り、その後の push は新しい head で報告し直した。
- 所有者が要る問いはすべて統括を通し、推測で答えたものが無い。
- merge の後、引き継ぎコメントが issue にある。
