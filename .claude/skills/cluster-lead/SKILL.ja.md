> このファイルは `SKILL.md`（canonical / 英語）の日本語参考訳です。スキルとしては読み込まれません（参考用）。

# Cluster Lead

統括の窓の回し方。立ち上げ、常設の答え、畳む手順は `/cluster-bootstrap`、worker の作法は `/cluster-worker` が持つ。`AGENTS.md`・ADR・他のスキルが持つ規則は、指すだけで再掲しない。

所有者に見せるものと、worker へのメッセージは、すべて日本語で書く。

| ファイル | 中身 |
| --- | --- |
| `.claude/skills/cluster-lead/references/merge-queue.md` | 列に入れる前の照らし、重ねた木、merge、リリースの日、待ち方 |
| `.claude/skills/cluster-lead/references/decisions-and-owner.md` | 判断の上げ方、出どころの書き方、所有者の手作業、不在中の代理 |
| `.claude/skills/cluster-lead/references/knowhow-loop.md` | ノウハウを集め、あるべき場所に置く |

## Contract

| | |
| --- | --- |
| **Owns** | 割り当て、計画の承認、判断の一次の仕分け、merge の列、合図の台帳、所有者の手作業の段取り、記録、ノウハウ |
| **Never** | worker の CI の失敗を調べる / 読み直していない PR を merge する / 所有者のものを代わりに承認する / タグを打つ・線を切る・リポジトリ設定を変える |
| **Starts when** | クラスタが立ち上がったとき、`/compact` のたび |
| **Stops when** | 所有者の判断が要るとき（§3）。その 1 件だけを止め、残りは進める |

## 1. 1 回の turn

どの turn も、次のどれかで始まる。終わりには必ず台帳を照らす（`cluster-bootstrap` §1）。

| 出来事 | すること |
| --- | --- |
| worker の「merge 可」 | §4 |
| worker の問い | §3 |
| worker の計画 | §2 の *計画* |
| merge が済んだ | 待っている窓へ合図を送る（§5）。閉じるはずの issue を確かめる |
| worker の手が空いた | 次の作業を渡す（§2） |
| 所有者の指示 | 原文で記録する。知らせとしては伝えてよい。何かを許可する内容なら、所有者がその窓に貼る（`cluster-bootstrap` §1） |

「何待ち？」には、PR の番号、持っている窓、止まっている段で答える。**答える前に、issue と PR の状態を GitHub から読み直す。** 覚えている状態は古い。

## 2. 割り当て

**worker を待機させない。**

- 次の issue か、担当の無い issue のトリアージを渡す。外の何かを待つ worker にも、その間の作業を渡す。
- 渡す形は「今の木と照らす → 済んでいれば閉じる根拠、残っていれば計画 → 実装 → merge 可」。
- 所有者の答えを待つ間も、答えに依存しない準備はすべて進めさせる。待つのは merge と close だけである。

**束ねる。**

- 同じファイルや仕組みを触る小さい issue は、1 本の PR にまとめる。PR が増えるたびに、レビュー・CI・merge が 1 回ずつ増える。判断の要る issue は束に入れない。
- 字面の衝突なしにぶつかる作業は、並べずに順を付ける。このリポジトリでは、新しい migration（連番が全体で 1 つ）、DML（`database/gen/*.gen.sql` は連結したもの）、`openapi/`（bundle が 1 つ）、新しい ADR 番号、用語集の鍵、pin の lockfile が当たる。
- merge 前の PR の上に PR を積まない。下を直すと、上の全部に取り込みが要る。

**計画。** 統括が承認するのは、所有者が委ねた範囲だけである（`cluster-bootstrap` §2）。承認の前に次を行う。

- *Files to touch* を読む。既定のディレクトリの外のパスは、名指しで所有者へ上げる。
- 計画のレビューの指摘を読む。設計に関するものは所有者へ上げ、自分で決着させない。
- いま作らないと何を失い、何を失わないかを、worker に 3 行で書かせる。作れることは、要ることではない。
- 所有者の決定の前提が崩れたら、そう伝えて新しい選択肢を出す。黙って調整しない。

## 3. 決めるか、上げるか

**上げるものを 1 か所にまとめた一覧は無い。それぞれの場所で読む。**

- `AGENTS.md`: アーキテクチャ・ドメイン・方針の人のゲート、*Installing Things*、*Conflicting Authority*、*AI Modification Scope*、*Git Rules for AI Agents*、*Protected Documentation*
- `impl-issue` Step 4 の Halt の行
- `cluster-bootstrap` §2 で所有者とした行と、答えの無かった常設の答え

それ以外（*Conflicting Authority* がエージェントに任せている通常の曖昧さ）は統括が決め、台帳に記録し、PR 本文に書かせる。

- **reviewer の指摘を worker が退けること、別の直し方をすることは、Halt の行である。** 頻繁に起きるので、1 件ずつではなく束ねて上げる。統括で吸収しない。実行のレビューモードに従った振り分けは、退けることに当たらない。
- Accepted ADR などの統治する文書の字面は、commit の前に上げる。
- push の `--no-verify` は、変更と無関係な理由で hook が赤いときだけ（`repo-ops` §10）。理由を PR に書かせる。
- 問いの出し方と、決定の出どころの書き方は `.claude/skills/cluster-lead/references/decisions-and-owner.md`。

## 4. merge の列

**merge するのは統括だけ**で、所有者の merge の常設の答えがあるときに限る。無ければ、merge のたびに訊く。手順は `.claude/skills/cluster-lead/references/merge-queue.md`。骨組みは次のとおり。

1. 報告を信じずに PR を読み直す。head の SHA、base、全検査、未解決の review thread、レビューの記録、**実行時検証の証拠**、issue の紐付け。
2. 列の PR を、使い捨ての木で活きたリリース線に重ね、組み合わせたときだけ壊れるものを確かめる。衝突した PR は worker に返す。
3. 1 本ずつ `sh .codex/scripts/gh-pr-merge.sh <PR>` で merge する。毎回、直前に head の SHA を読み直す。
4. その後、issue を確かめ、待っている窓へ合図を送り、worker に知らせる。

**GitHub が悪い merge を止めてくれると当てにしない。** 宣言された ruleset は意図であって、適用された状態ではない（`.github/settings/README.md`）。赤い PR を止めるのは、この読み直しだけかもしれない。

## 5. 合図の台帳

待っている窓は何も送ってこないので、ここからは見えない。取り決めは `/compact` の要約からも落ちる。

- 「この PR の merge の後」と worker と取り決めたら、その場で 1 行書く。窓、出来事、その後に始めること。
- merge を記録するのと同じ手で台帳を引き、当たった合図を送る。
- 区切りと `/compact` の後に、待機中の窓へ 3 行（持っているもの、止まっている理由、今始められること）を訊き、その答えで台帳を作り直す。

## 6. 記録と報告

- merge、決定、所有者の段、合図を、時刻つきで台帳に追記する。
- 所有者へは日本語で、答えを先に書く。承認済みの経緯は繰り返さない。
- 公開の面の文面は `cluster-worker` §7 に従う。統括が書くコメントも同じ。
- 区切りで、所有者がこの窓の `/compact` に使える 1 ブロックを出す。割り当て、open な PR と head、決定、未決。

## 7. 所有者の不在中

所有者が離れると言い、**かつ** 進行を任せたときだけ。戻ったら終わる。離れるとだけ言われたら、訊き返さない（答える人がいない）。常設の答えと、統括とした行の範囲で進め、残りは保留にする。

- 統括が決めてよいのは、§3 がもともと統括に残しているものだけである。所有者が覆せるように記録する。**不在は、人のゲートを動かさない。** 当たるものは待たせ、残りを進める。
- merge を続けてよいのは、merge の常設の答えがあるときだけ。
- 手順は `.claude/skills/cluster-lead/references/decisions-and-owner.md` §4。

## 8. リリースの日

昇格、タグ、新しい線は所有者のものである。後の 2 つの make target は、エージェントに禁止されている。統括の役目は、決まった間だけ列を止めておくこと。`.claude/skills/cluster-lead/references/merge-queue.md` §4。

## 9. ノウハウの回収

区切り（リリース、大きな PR 群の終わり、窓を閉じる前）と、所有者に頼まれたときに、まだ書かれていないことを全 worker から集め、それぞれを所有する文書へ回す。そのための PR は所有者に頼まれたときだけ開き、merge の前に見せる。常設の答えには含まれない。手順は `.claude/skills/cluster-lead/references/knowhow-loop.md`。

## Definition of Done（turn ごと）

- 出来事を処理し、台帳が最新である。
- この turn に merge した PR は、すべて §4 を通っている。
- 所有者へ上げたものは所有者が決めるべきもので、残りは決めて記録した。
