// マーカー行の分布を固定するための判定。
//
// 撤去マーカー（`boilerplate-only` / `sample-api`）は、本物として発火してほしい行と、規約を
// 説明するための例示とが、**同じ形**をしている。位置でも構文でも区別できない——`internal/
// controller/job/README.md` の ```go フェンス内マーカーは発火してほしい本物であり、
// `scripts/setup/lib/markers.test.ts` の同じ形は例示である。
//
// 区別できるのは書き手の意図だけなので、除去側は「例示だ」という宣言（各撤去ツールの
// `MARKER_LITERAL_FILES`）を持つ。問題はその宣言を**忘れたとき**で、
//
// - 対応の取れないマーカーになる場合 → 除去が中断する（声が出る）
// - 対応が取れている場合           → その区域が黙って消える（声が出ない）
//
// 後者が本題である。均衡した `begin` 〜 `end` こそ、規約を説明するときに人が自然に書く形で、
// markdownlint は空フェンスを valid と見なすため、撤去後のツリーを検査しても何も鳴らない。
//
// 見張るのは「マーカー行が増えたこと」だけでよい。例示を書けば必ず増えるからである。行数は
// マーカーを足した / 消した瞬間にしか動かないので、区域内の散文を直しても差分は出ない。

import type { Baseline } from "../setup/lib/marker-baseline";

/**
 * 実際とベースラインの食い違い。人が読んで判断できる文にする。
 *
 * @remarks
 * 増えた側だけでなく減った側も出します。マーカーが移動・削除されたのに宣言が古いままだと、
 * 次に増えたときの基準がずれ、検査は在るのに何も守っていない状態になります。
 */
export function diffBaseline(actual: Baseline, expected: Baseline): string[] {
  const failures: string[] = [];

  for (const [file, count] of Object.entries(actual)) {
    const before = expected[file];

    if (before === undefined) {
      failures.push(
        `マーカー行が現れました: ${file}（${count} 行）` +
          " — 本物のマーカーならベースラインへ、規約の例示なら撤去ツールの MARKER_LITERAL_FILES へ",
      );
      continue;
    }
    if (before !== count) {
      failures.push(`マーカー行数が変わりました: ${file}（${before} → ${count} 行）`);
    }
  }

  for (const file of Object.keys(expected)) {
    if (actual[file] === undefined) {
      failures.push(`マーカー行が無くなりました: ${file} — ベースラインのほうが古い`);
    }
  }

  return failures.sort();
}
