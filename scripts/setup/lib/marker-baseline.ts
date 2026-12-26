/**
 * 撤去マーカーの分布の走査と、固定したベースラインの読み書き。
 *
 * @remarks
 * 照合する側（`scripts/lint/marker-baseline/`）ではなくここに置くのは、照合が先に消えることがあるためです。
 * 後から走る撤去ツールが照合側の部品に頼ると、起動できなくなります。
 */

import fs from "node:fs";
import path from "node:path";

import { toAbsolutePath, toRelativePath } from "./file-utils";
import { ROOT_DIR } from "./runtime";

/** ベースラインの、リポジトリルートからの相対パス。 */
export const BASELINE_FILE = "scripts/lint/marker-baseline/baseline.json";

/** 撤去マーカーの行。 */
const MARKER_LINE =
  /(?:\/\/|#|%%|<!--)\s*(?:boilerplate-only|sample-api|doc-pair|lang-choice):(?:begin|end|line|replace-begin|replace-with|replace-end)\b/;

/** 走査から外すディレクトリ名。依存の取得物と VCS の内部。 */
export const EXCLUDED_DIRECTORIES: ReadonlySet<string> = new Set([
  ".git",
  "node_modules",
  "vendor",
]);

/** 走査から外す相対パス接頭辞。生成物は再生成で戻るので、固定しても差分が出るだけになる。 */
export const EXCLUDED_PATH_PREFIXES: readonly string[] = [
  "docs/portal/guides/",
  "docs/coverage/",
  "docs/db-schema/",
  "docs/godoc/",
  "graphify-out/",
  "tmp/",
];

/** ファイルごとのマーカー行数。値が 0 の項目は持たない（持つと「無い」の表現が 2 通りになる）。 */
export type Baseline = Readonly<Record<string, number>>;

/** 走査対象か。ディレクトリ名の除外は列挙側が行うため、ここは接頭辞だけを見る。 */
export function isBaselineTarget(relativePath: string): boolean {
  const normalized = relativePath.replaceAll("\\", "/");

  return !EXCLUDED_PATH_PREFIXES.some((prefix) => normalized.startsWith(prefix));
}

/** 本文が含むマーカー行の数。 */
export function countMarkerLines(content: string): number {
  return content.split("\n").filter((line) => MARKER_LINE.test(line)).length;
}

/** 走査対象の相対パスを列挙する。対象外のディレクトリには降りない。 */
function listTargets(dir: string): string[] {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const full = path.join(dir, entry.name);
    const rel = toRelativePath(full).split(path.sep).join("/");

    if (entry.isDirectory()) {
      return EXCLUDED_DIRECTORIES.has(entry.name) || !isBaselineTarget(`${rel}/`)
        ? []
        : listTargets(full);
    }

    return entry.isFile() && isBaselineTarget(rel) ? [rel] : [];
  });
}

/**
 * 実ツリーのマーカー行分布。キーは相対パスのバイト順。
 *
 * @throws 読めないファイルがある場合。飛ばすと「0 行」と記録するのと同じになり、見落としに気づけない。
 */
export function scanRepository(): Baseline {
  const found: Array<[string, number]> = [];

  for (const rel of listTargets(ROOT_DIR)) {
    const count = countMarkerLines(fs.readFileSync(toAbsolutePath(rel), "utf8"));

    if (count > 0) found.push([rel, count]);
  }

  return Object.fromEntries(found.toSorted(([a], [b]) => Buffer.compare(Buffer.from(a), Buffer.from(b))));
}

function isBaseline(value: unknown): value is Baseline {
  return (
    typeof value === "object" &&
    value !== null &&
    !Array.isArray(value) &&
    Object.values(value).every((count) => Number.isInteger(count) && count > 0)
  );
}

/**
 * 固定したベースラインを読む。照合ごと撤去されていてファイルが無ければ `null` を返す。
 *
 * @throws ファイルは在るのに読めない、または中身がベースラインの形をしていない場合。
 */
export function readBaseline(filePath: string = toAbsolutePath(BASELINE_FILE)): Baseline | null {
  let content: string;
  try {
    content = fs.readFileSync(filePath, "utf8");
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return null;
    throw error;
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(content);
  } catch (error) {
    throw new Error(`${filePath} を JSON として読めません: ${(error as Error).message}`);
  }

  if (!isBaseline(parsed)) {
    throw new Error(`${filePath} がベースラインの形（パス → 1 以上の行数）をしていません。`);
  }

  return parsed;
}

/** ベースラインを書き出す。 */
export function writeBaseline(
  baseline: Baseline,
  filePath: string = toAbsolutePath(BASELINE_FILE),
): void {
  fs.writeFileSync(filePath, `${JSON.stringify(baseline, null, 2)}\n`);
}
