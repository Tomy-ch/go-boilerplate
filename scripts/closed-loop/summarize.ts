/**
 * 観測と読解候補から読解を求める問いを組み立て、返ってきた本文を節ごとに読み分ける。
 *
 * @remarks
 * モデルの呼び出しは入口が担います。
 */

import { looksSecret, type Candidate } from "./candidates";
import { BODY_SECTIONS, parseSections, type Observation } from "./issue";
import { FINDING_KINDS, type FindingKind } from "./score";

export const LOCAL_CANDIDATE_LIMIT = 40;
export const LOCAL_EXCERPT_CHARS = 600;

/** モデルが返した読解。節名は `BODY_SECTIONS` のもの。 */
export type Summary = {
  readonly sections: Readonly<Record<string, string>>;
  readonly kinds: readonly FindingKind[];
};

const KINDS_LINE = /^kinds:\s*(.*)$/;

/** 観測・読解候補・出力形式から読解の問いを組み立てる。 */
export function buildPrompt(observation: Observation, candidates: readonly Candidate[]): string {
  const lines: string[] = [
    "あなたは開発セッションの記録を読み、そこで何が摩擦になったかを言葉にする担当です。",
    "",
    "## 観測（決定論的に数えた値）",
    "",
    `窓 ID: ${observation.windowId}`,
    `クライアント: ${observation.client}`,
  ];
  if (observation.branch !== undefined) lines.push(`ブランチ: ${observation.branch}`);
  if (observation.pr !== undefined) lines.push(`PR: #${observation.pr}`);
  if (observation.prompts !== undefined) lines.push(`人の発話: ${observation.prompts}`);
  if (observation.toolCalls !== undefined) lines.push(`ツール呼び出し: ${observation.toolCalls}`);
  if (observation.toolFailures !== undefined) lines.push(`ツール失敗: ${observation.toolFailures}`);
  if (observation.interrupts !== undefined) lines.push(`中断: ${observation.interrupts}`);
  const skills = Object.entries(observation.skills ?? {});
  if (skills.length > 0) lines.push(`スキル呼び出し: ${skills.map(([name, count]) => `${name} ${count}`).join(", ")}`);
  for (const p of observation.phases) lines.push(`フェーズ ${p.from} → ${p.to}: ${p.sec} 秒`);

  lines.push("", "## 読解候補（機械が選んだ逐語の抜粋）", "");
  if (candidates.length === 0) {
    lines.push("該当したターンはありません。");
  } else {
    for (const c of candidates) {
      lines.push(`- \`${c.reason}\``);
      lines.push(`  > ${c.text}`);
    }
  }

  lines.push(
    "",
    "## 出力",
    "",
    "次の見出しをこの順で出力し、各節を日本語で埋めてください。見出し以外の前置きや後書きは書かないこと。",
    "",
    ...BODY_SECTIONS.map((s) => `## ${s}`),
    "",
    "書き方:",
    "- `around-skill` はスキル呼び出しの前後の発話、`conversation` は選別の条件に当たらない通常の発話で、それ自体は摩擦の証拠ではない。",
    "- 読み取れないことは書かない。候補に根拠が無い節は「該当なし」とだけ書く。",
    "- どの節でも候補を逐語で引用せず、要旨を自分の言葉で書く。引用を含む節は破棄される。",
    "- Evidence には根拠の要旨か、このリポジトリの PR / コミットへの参照を置く。",
    "- Suggested Improvement は、対象（skill / rule / doc / ci / tool）が特定できる場合だけ書く。",
    "",
    "最後の行に、該当する分類をカンマ区切りで 1 行だけ出力してください。該当が無ければ空にすること。",
    `  kinds: ${FINDING_KINDS.join(" / ")} のうち該当するもの`,
  );

  return lines.join("\n");
}

/**
 * モデルの出力を節ごとに読み分ける。
 *
 * @remarks
 * 知らない見出しと `kinds` の未知の値は捨てます。ここが緩いと、モデルが見出しを言い換えた
 * だけで本文が丸ごと欠けたことに気づけません。既知の節が 1 つも取れなければ `undefined` を
 * 返し、呼び出し側は読解が無かったものとして扱います。
 */
export function parseSummary(output: string): Summary | undefined {
  const lines = output.split("\n");

  // 分類は最終行にだけ現れる約束なので、末尾の非空行 1 本しか見ない。行頭一致で全行を掃くと、
  // Evidence に引用した逐語がたまたま `kinds:` で始まっていた場合に、その行が本文から抜かれる。
  const lastIndex = lines.map((l) => l.trim()).findLastIndex((l) => l !== "");
  const lastLine = lastIndex < 0 ? "" : (lines[lastIndex] as string).trim();
  const kindSet = new Set<string>(FINDING_KINDS);
  const listed = (KINDS_LINE.exec(lastLine)?.[1] ?? lastLine).split(",").map((s) => s.trim());
  const kinds: FindingKind[] = [];
  // 接頭辞を省いて分類名だけを並べた行も分類として読む。本文に残すと、分類の無い窓として数えられる。
  if (KINDS_LINE.test(lastLine) || listed.every((k) => kindSet.has(k))) {
    for (const k of listed) {
      if (kindSet.has(k) && !kinds.includes(k as FindingKind)) kinds.push(k as FindingKind);
    }
    lines.splice(lastIndex, 1);
  }

  const { sections } = dropSecretSections(parseSections(lines.join("\n")));
  return Object.keys(sections).length === 0 ? undefined : { sections, kinds };
}

/** 秘密らしき形を含む節を除く（`docs/design/security.md`「Secrets」）。 */
export function dropSecretSections(sections: Readonly<Record<string, string>>): {
  sections: Record<string, string>;
  dropped: string[];
} {
  const kept: Record<string, string> = {};
  const dropped: string[] = [];
  for (const [name, text] of Object.entries(sections)) {
    if (looksSecret(text)) dropped.push(name);
    else kept[name] = text;
  }
  return { sections: kept, dropped };
}
