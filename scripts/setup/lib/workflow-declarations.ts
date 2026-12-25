/**
 * workflow ごとの宣言を持つ SSOT を書き換える判定。
 *
 * @remarks
 * 撤去ツールをまたいでここに置いています。自消滅するツールは自分の workflow を消すときその宣言も
 * 道連れにしなければならないため、先に消えたツールのディレクトリに置くと、後から走るツールが
 * 同じ判定を失います。
 */

import path from "node:path";

import { updateFile } from "./file-utils";

const WORKFLOW_DIR = ".github/workflows";

/** workflow のファイル名で節を引く SSOT。 */
export const WORKFLOW_DECLARATION_FILES: readonly string[] = [
  ".github/egress.toml",
  ".github/pr-checks.toml",
];

const SECTION = /^\[(?:job|check)\."([^":]+)(?::[^"]+)?"\]$/;

/**
 * 消すパスのうち workflow に当たるものの節を、本文ごと落とす。
 *
 * @remarks
 * 節の最後の値より後ろにある行頭のコメントは残します。撤去マーカーを巻き込むと、対の片方が
 * 失われて後続の撤去が止まります。
 */
export function removeWorkflowDeclarations(
  content: string,
  removedPaths: readonly string[],
): string {
  const workflows = new Set(
    removedPaths
      .filter((removed) => path.posix.dirname(removed) === WORKFLOW_DIR)
      .map((removed) => path.posix.basename(removed)),
  );
  const kept: string[] = [];
  let trailing: string[] = [];
  let dropping = false;

  for (const line of content.split("\n")) {
    if (line.startsWith("[")) {
      kept.push(...trailing);
      trailing = [];
      dropping = workflows.has(SECTION.exec(line.trim())?.[1] ?? "");
    }

    if (!dropping) {
      kept.push(line);
    } else if (line.startsWith("#") || (line === "" && trailing.length > 0)) {
      trailing.push(line);
    } else {
      trailing = [];
    }
  }

  return [...kept, ...trailing].join("\n");
}

/** 消すパスの宣言を SSOT から落とし、書き換えたファイルの相対パスを返す。 */
export function dropWorkflowDeclarations(
  removedPaths: readonly string[],
  dryRun: boolean,
): string[] {
  return WORKFLOW_DECLARATION_FILES.map((file) =>
    updateFile(file, (content) => removeWorkflowDeclarations(content, removedPaths), dryRun),
  ).filter((file) => file !== null);
}
