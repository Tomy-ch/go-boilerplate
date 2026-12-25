import { createHash } from "node:crypto";
import path from "node:path";

import type { Finding } from "./rules";

// クラスタの 3 スキルのうち、ほかのリポジトリと同じ字面で持つ正本（共通の本文）が、宣言した
// ハッシュと一致することを検査する。写した先だけを直しても、ほかの検査は何も赤くならない。

/** 共通の本文の宣言。 */
export const CORE_DECLARATION = ".agents/cluster/core.toml";

/** 共通の本文を持つスキル。 */
export const CORE_SKILLS: readonly string[] = ["cluster-bootstrap", "cluster-lead", "cluster-worker"];

const RULE = "cluster-core";
const FENCE = "---";
const DECLARATION_LINE_RE = /^"([^"\\]+)"\s*=\s*"([0-9a-f]{64})"$/;

/** 共通の本文に数える文書か。訳と、このリポジトリに固有の `local.md` / `local-*.md` は数えない。 */
export function isCoreDocument(file: string): boolean {
  const name = path.posix.basename(file);
  if (name.endsWith(".ja.md")) return false; // doc-pair:line

  return name.endsWith(".md") && name !== "local.md" && !name.startsWith("local-");
}

/**
 * 改行を LF に揃えた本文の SHA-256（小文字の 16 進）。
 *
 * @remarks
 * スキルの直下の `SKILL.md` だけは、先頭の frontmatter を除きます。description の長さの上限が
 * リポジトリごとに違うためです。
 */
export function coreHash(file: string, content: Buffer): string {
  // latin1 は 1 バイトを 1 文字に写す。utf8 で読むと、壊れたバイト列の違いが同じ置換文字に潰れる。
  const text = content.toString("latin1").replaceAll("\r\n", "\n");
  const lines = text.split("\n");
  const isEntry = CORE_SKILLS.some((skill) => file.endsWith(`/skills/${skill}/SKILL.md`));
  const end = isEntry && lines[0] === FENCE ? lines.indexOf(FENCE, 1) : -1;
  const body = end === -1 ? text : lines.slice(end + 1).join("\n");

  return createHash("sha256").update(body, "latin1").digest("hex");
}

/**
 * 宣言を 1 行ずつ読み、文書のパスからハッシュへの対応と、読めない行の違反を返す。
 *
 * @remarks
 * 読むのは、空行・`#` で始まる行・`"パス" = "ハッシュ"` の行だけです。TOML として正しくても、
 * ほかの形の行は違反にします。読み飛ばすと、そこに書いた宣言が照らされないまま緑になります。
 */
export function parseCoreDeclaration(content: string): { declared: Map<string, string>; findings: Finding[] } {
  const declared = new Map<string, string>();
  const findings: Finding[] = [];
  const add = (line: number, message: string) => findings.push({ file: CORE_DECLARATION, line, rule: RULE, message });

  for (const [index, raw] of content.split("\n").entries()) {
    const line = raw.trim();
    if (line === "" || line.startsWith("#")) continue;

    const matched = DECLARATION_LINE_RE.exec(line);
    if (matched === null) {
      add(index + 1, '`"パス" = "SHA-256 の 16 進（小文字 64 桁）"` の形ではありません');
      continue;
    }

    const [, file, hash] = matched;
    if (declared.has(file)) add(index + 1, `${file} は 2 回目の宣言です`);
    else declared.set(file, hash);
  }

  if (declared.size === 0 && findings.length === 0) add(1, "共通の本文の宣言が 1 件もありません");

  return { declared, findings };
}

/**
 * 共通の本文を宣言と照らす。
 *
 * @remarks
 * 本文か宣言が 0 件でも違反にします。置き場所の綴りが動いた日に、何も照らさずに緑になるためです。
 *
 * @param documents 共通の本文の、リポジトリ相対パスから内容への対応。
 * @param declaration 宣言の内容。無ければ `null`。
 */
export function checkCore(documents: ReadonlyMap<string, Buffer>, declaration: string | null): Finding[] {
  const findings: Finding[] = [];
  const add = (file: string, message: string) => findings.push({ file, line: 1, rule: RULE, message });

  if (documents.size === 0) add(CORE_DECLARATION, `共通の本文が 1 件もありません（${CORE_SKILLS.join(" / ")}）`);
  if (declaration === null) {
    add(CORE_DECLARATION, "共通の本文の宣言がありません");
    return findings;
  }

  const parsed = parseCoreDeclaration(declaration);
  if (parsed.findings.length > 0) return [...findings, ...parsed.findings];

  for (const [file, content] of documents) {
    const actual = coreHash(file, content);
    const expected = parsed.declared.get(file);
    if (expected === undefined) {
      add(file, `共通の本文なのに ${CORE_DECLARATION} にありません。固有の文書なら名前を local- で始め、共通なら \`"${file}" = "${actual}"\` を足してください`);
    } else if (expected !== actual) {
      add(file, `共通の本文が ${CORE_DECLARATION} のハッシュと違います。写した本文なら元に戻し、意図した変更ならハッシュを ${actual} に更新してください`);
    }
  }
  for (const file of parsed.declared.keys()) {
    if (!documents.has(file)) add(CORE_DECLARATION, `${file} は共通の本文として存在しません`);
  }

  return findings;
}
