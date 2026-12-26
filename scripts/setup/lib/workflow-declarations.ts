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

const EGRESS_FILE = ".github/egress.toml";
const CHECKS_FILE = ".github/settings/checks.json";

/** workflow のファイル名で宣言を引く SSOT。 */
export const WORKFLOW_DECLARATION_FILES: readonly string[] = [EGRESS_FILE, CHECKS_FILE];

const SECTION = /^\[job\."([^":]+):[^"]+"\]$/;

type CheckDeclarations = {
  checks: { workflow: string }[];
};

function workflowNames(removedPaths: readonly string[]): ReadonlySet<string> {
  return new Set(
    removedPaths
      .filter((removed) => path.posix.dirname(removed) === WORKFLOW_DIR)
      .map((removed) => path.posix.basename(removed)),
  );
}

/**
 * 消すパスのうち workflow に当たるもののジョブの節を、本文ごと落とす。
 *
 * @remarks
 * 節の最後の値より後ろにある行頭のコメントは残します。撤去マーカーを巻き込むと、対の片方が
 * 失われて後続の撤去が止まります。
 */
export function removeJobDeclarations(content: string, removedPaths: readonly string[]): string {
  const workflows = workflowNames(removedPaths);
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

/** 消すパスのうち workflow に当たるものの検査を落とす。該当が無ければ本文をそのまま返す。 */
export function removeCheckDeclarations(content: string, removedPaths: readonly string[]): string {
  const workflows = workflowNames(removedPaths);
  const declared = JSON.parse(content) as CheckDeclarations;
  const checks = declared.checks.filter((check) => !workflows.has(check.workflow));

  if (checks.length === declared.checks.length) {
    return content;
  }

  return `${JSON.stringify({ ...declared, checks }, null, 2)}\n`;
}

/** 消すパスの宣言を SSOT から落とし、書き換えたファイルの相対パスを返す。 */
export function dropWorkflowDeclarations(
  removedPaths: readonly string[],
  dryRun: boolean,
): string[] {
  return [
    updateFile(EGRESS_FILE, (content) => removeJobDeclarations(content, removedPaths), dryRun),
    updateFile(CHECKS_FILE, (content) => removeCheckDeclarations(content, removedPaths), dryRun),
  ].filter((file) => file !== null);
}
