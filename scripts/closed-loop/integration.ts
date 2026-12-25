/**
 * 窓ごとの Feedback Issue を、関心ごとの Integration Issue へ畳む。
 *
 * @remarks
 * 窓は観測の単位であって、行動の単位ではありません。1 本のブランチが無関係な関心を 3 つ生む
 * ことも、3 本のブランチが同じ関心を指すこともあります。レトロが着手するのは関心のほうなので、
 * そこへ寄せ直します。ADR-0010 が「several windows may belong to one issue」と言う "issue" は
 * この単位です。
 *
 * 畳んだ大元は閉じますが、**着地とは区別します**。`reevaluations` は「`completed` のクローズ＝改善が着地した」
 * を合図に使っており、集計しただけの Issue が着地に見えると測り直しが空振りするためです。
 * 区別は GitHub の close reason で付けます——畳んだ側は `duplicate`、人が片付けたと宣言した
 * 側だけが `completed`。
 */

import { BODY_SECTIONS, IMPROVEMENT_SECTION, type Observation } from "./issue";
import type { FindingKind } from "./score";

/** 統合 Issue に付けるラベル。`feedback` と混ざらないよう別名にする。 */
export const INTEGRATION_LABEL = "feedback-integration";

/** 畳んだ大元を閉じるときの理由。着地（`completed`）と区別する。 */
export const ROLLED_UP_REASON = "duplicate";

/** 畳む対象になった 1 件。 */
export type RollupSource = {
  readonly number: number;
  readonly kinds: readonly FindingKind[];
  readonly observation: Observation;
  readonly sections: Readonly<Record<string, string>>;
};

/** モデルが切り出した関心 1 つ。 */
export type Concern = {
  readonly title: string;
  readonly body: string;
  /** この関心の根拠になった Feedback Issue の番号。 */
  readonly sources: readonly number[];
  /** この関心の分類。根拠の Feedback Issue のどれかが持つものに限る。 */
  readonly kinds: readonly FindingKind[];
};

const SOURCES_LINE = /^sources:\s*(.*)$/;
const KINDS_LINE = /^kinds:\s*(.*)$/;
const EVIDENCE_HEADING = "## 根拠";

export function hasFinding(text: string | undefined): text is string {
  return text !== undefined && text !== "" && !text.startsWith("該当なし");
}

/** 改善提案があり、空文字でも「該当なし」で始まる文でもない Feedback Issue を、分類の有無で分ける。 */
export function rollupTargets(sources: readonly RollupSource[]): {
  readonly targets: RollupSource[];
  readonly unclassified: RollupSource[];
} {
  const found = sources.filter((s) => hasFinding(s.sections[IMPROVEMENT_SECTION]));
  return {
    targets: found.filter((s) => s.kinds.length > 0),
    unclassified: found.filter((s) => s.kinds.length === 0),
  };
}

/**
 * 関心への分解をモデルへ求める問いを組み立てる。
 *
 * @remarks
 * 分解の軸を「窓」でも「ブランチ」でもなく関心に置くことを明示します。ブランチで切ると、
 * 同じ関心が別のブランチに現れたときに別々の課題として並び、レトロが同じ議論を 2 回します。
 */
export function buildConcernPrompt(targets: readonly RollupSource[]): string {
  const lines: string[] = [
    "以下は、AI 開発セッションごとに記録された Feedback Issue です。",
    "これらを**関心ごと**にまとめ直してください。",
    "",
    "まとめる軸は「どのブランチで起きたか」ではなく「何が問題か」です。同じ問題が別の",
    "ブランチに現れているなら 1 つにまとめ、1 つのブランチから別々の問題が出ているなら分けます。",
    "",
  ];
  for (const t of targets) {
    lines.push(`## Feedback #${t.number}`, `分類: ${t.kinds.join(", ")}`);
    if (t.observation.branch !== undefined) lines.push(`ブランチ: ${t.observation.branch}`);
    for (const name of BODY_SECTIONS) {
      const text = t.sections[name];
      if (!hasFinding(text)) continue;
      lines.push(`### ${name}`, text);
    }
    lines.push("");
  }

  lines.push(
    "## 出力",
    "",
    "関心ごとに次の形で並べてください。関心の数は決めうちせず、材料から素直に切れる数にします。",
    "",
    "## <関心を一行で言い表した見出し>",
    "sources: <根拠にした Feedback Issue の番号をカンマ区切りで>",
    "kinds: <その関心の分類をカンマ区切りで。根拠にした Issue の「分類」にあるものから 1 つ以上>",
    "<その関心の説明と、取りうる対応。日本語で>",
    "",
    "書き方:",
    "- 見出しは対象（skill / rule / doc / ci / tool）が分かる言い方にする。",
    "- 材料から読み取れないことは書かない。1 件の Issue にしか根拠が無い関心も、それはそれで 1 つ。",
    "- 無理にまとめない。関係の無いものを 1 つにすると、レトロがどちらにも着手できなくなる。",
  );
  return lines.join("\n");
}

/**
 * モデルの出力を関心の一覧として読む。
 *
 * @remarks
 * `sources` を持たない見出しは捨てます。根拠の無い関心は、後から「なぜこれが挙がったか」を
 * 辿れず、大元を閉じる根拠にもなりません。既知の番号だけを残すのも同じ理由です。
 *
 * 根拠が裏付ける分類の無い関心は、捨てずに全体を失敗させます。捨てると、根拠を共有する別の関心が
 * その大元を閉じ、捨てた関心がどこにも残らないためです。
 */
export function parseConcerns(output: string, known: readonly Pick<RollupSource, "number" | "kinds">[]): Concern[] {
  const valid = new Set(known.map(({ number }) => number));
  const concerns: Concern[] = [];
  let title: string | undefined;
  let sources: number[] = [];
  let named: string[] = [];
  let buffer: string[] = [];

  const flush = () => {
    const body = buffer.join("\n").trim();
    const kept = sources.filter((n) => valid.has(n));
    if (title !== undefined && kept.length > 0) {
      const supported = known.filter(({ number }) => kept.includes(number)).flatMap(({ kinds }) => kinds);
      const kinds = [...new Set(supported)].filter((kind) => named.includes(kind));
      if (kinds.length === 0) throw new Error(`統合: 根拠が裏付ける分類の無い関心があります: ${title}`);
      concerns.push({ title, body, sources: kept, kinds });
    }
    title = undefined;
    sources = [];
    named = [];
    buffer = [];
  };

  for (const raw of output.split("\n")) {
    const line = raw.replace(/\s+$/, "");
    const heading = /^##(?!#)\s*(.+?)\s*$/.exec(line);
    if (heading !== null) {
      flush();
      title = heading[1] as string;
      continue;
    }
    const src = SOURCES_LINE.exec(line.trim());
    if (src !== null && title !== undefined) {
      sources = (src[1] as string)
        .split(",")
        .map((s) => Number(s.trim().replace(/^#/, "")))
        .filter((n) => Number.isInteger(n));
      continue;
    }
    const kind = KINDS_LINE.exec(line.trim());
    if (kind !== null && title !== undefined) {
      named = (kind[1] as string).split(",").map((s) => s.trim());
      continue;
    }
    if (title !== undefined) buffer.push(line);
  }
  flush();

  return concerns;
}

/** 統合 Issue の本文を組み立て、末尾に根拠の Feedback Issue を列挙する。 */
export function renderIntegrationBody(concern: Concern): string {
  return [
    "<!-- 週次の統合機構が作成しました。根拠は下の Feedback Issue です -->",
    "",
    concern.body,
    "",
    EVIDENCE_HEADING,
    "",
    ...concern.sources.map((n) => `- #${n}`),
  ].join("\n");
}

export function integrationSourceNumbers(body: string): number[] {
  const lines = body.split(/\r?\n/);
  const heading = lines.lastIndexOf(EVIDENCE_HEADING);
  if (heading < 0) return [];
  const sources: number[] = [];
  for (const line of lines.slice(heading + 1)) {
    if (line.startsWith("#")) break;
    const match = /^- #(\d+)\s*$/.exec(line);
    if (match !== null) sources.push(Number(match[1]));
  }
  return sources;
}

/**
 * 大元へ残すコメント。どこへ畳まれたかを、閉じられた側から辿れるようにする。
 *
 * @remarks
 * 畳み先は 1 つとは限りません。1 つの窓が別々の関心を同時に含むことは普通にあり、そのとき
 * 根拠として複数の関心から参照されます。1 つだけ書くと、残りの関心へ辿れなくなります。
 */
export function renderRollupComment(integrationIssues: readonly number[]): string {
  const refs = integrationIssues.map((n) => `#${n}`).join(" ");
  return `週次の統合で ${refs} へ畳みました。この Issue の観測はそこで扱います。`;
}

/**
 * どの大元が、どの関心へ畳まれたかを引けるようにする。
 *
 * @remarks
 * 関心ごとに閉じると、複数の関心が同じ大元を指したとき 2 回目以降が「既に閉じている」に
 * なります。実害は無いものの、コメントも 1 本ずつ増えて辿り先が散らばるので、大元を鍵に
 * 反転させてから 1 回だけ閉じます。
 */
export function rollupDestinations(
  created: readonly { readonly issue: number; readonly sources: readonly number[] }[],
): Map<number, number[]> {
  const bySource = new Map<number, number[]>();
  for (const c of created) {
    for (const n of c.sources) bySource.set(n, [...(bySource.get(n) ?? []), c.issue]);
  }
  return bySource;
}
