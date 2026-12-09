#!/usr/bin/env -S tsx
// docs/ の走査結果と manifest の meta から静的目次が読む docs/portal/docs.json を生成する。

import { existsSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import yaml from "js-yaml";

import {
  buildDocsJson,
  type DiscoveredDirectory,
  type DiscoveredDocs,
  isMarkdownFile,
  isSectionDirectory,
  sortSectionNames,
} from "./docs-json";

const DOCS_DIR = process.env.PORTAL_DOCS_DIR ?? "docs";
const MANIFEST_PATH = join(DOCS_DIR, "portal", "manifest.yaml");
const OUTPUT_PATH = join(DOCS_DIR, "portal", "docs.json");

function markdownIn(directory: string, recursive = false): string[] {
  if (!existsSync(directory)) return [];

  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    if (entry.isFile() && isMarkdownFile(entry.name)) return [entry.name];
    if (!recursive || !entry.isDirectory()) return [];

    return markdownIn(join(directory, entry.name), true).map((file) => `${entry.name}/${file}`);
  }).sort();
}

// doc-pair:replace-begin
/** 対訳は正本と同じディレクトリに居る。分けるのは接尾辞であって置き場所ではない。 */
function markdownByLanguage(directory: string, recursive = false): { en: string[]; ja: string[] } {
  const files = markdownIn(directory, recursive);

  return { en: files.filter((file) => !file.endsWith(".ja.md")), ja: files.filter((file) => file.endsWith(".ja.md")) };
}
// doc-pair:replace-with
// =
// doc-pair:replace-end

function discover(): DiscoveredDocs {
  const sectionNames = readdirSync(DOCS_DIR, { withFileTypes: true })
    .filter((entry) => entry.isDirectory() && isSectionDirectory(entry.name))
    .map((entry) => entry.name);
  const specSections = ["spec/domain", "spec/usecase"].filter((name) =>
    existsSync(join(DOCS_DIR, name))
  );

  const directories: DiscoveredDirectory[] = sortSectionNames([...sectionNames, ...specSections]).map((name) => {
// doc-pair:replace-begin
    const byLanguage = markdownByLanguage(join(DOCS_DIR, name), specSections.includes(name));

    return {
      name,
      hasIndexHtml: existsSync(join(DOCS_DIR, name, "index.html")),
      enFiles: byLanguage.en,
      jaFiles: byLanguage.ja,
    };
  });
  const root = markdownByLanguage(DOCS_DIR);

  return { directories, rootEnFiles: root.en, rootJaFiles: root.ja };
// doc-pair:replace-with
// =     return {
// =       name,
// =       hasIndexHtml: existsSync(join(DOCS_DIR, name, "index.html")),
// =       files: markdownIn(join(DOCS_DIR, name), specSections.includes(name)),
// =     };
// =   });
// =
// =   return { directories, rootFiles: markdownIn(DOCS_DIR) };
// doc-pair:replace-end
}

function main(): void {
  const manifest = existsSync(MANIFEST_PATH) ? yaml.load(readFileSync(MANIFEST_PATH, "utf8")) : {};
  const { docs, warnings } = buildDocsJson(manifest, discover());

  for (const warning of warnings) {
    console.warn(`⚠ ${warning}`);
  }

  writeFileSync(OUTPUT_PATH, `${JSON.stringify(docs, null, 2)}\n`);

  console.log(`✅ ${OUTPUT_PATH} を生成しました（group ${docs.groups.length} 件）`);
}

try {
  main();
} catch (e) {
  console.error(`❌ ${e instanceof Error ? e.message : String(e)}`);
  process.exit(1);
}
