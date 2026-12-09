import type { DocGroup, DocItem, DocsJson } from "./docs-json";

type Language = "en" | "ja";

function escapeHtml(value: string): string {
  return value.replace(/[&<>"']/g, (character) => {
    const replacements: Record<string, string> = {
      "&": "&amp;",
      "<": "&lt;",
      ">": "&gt;",
      '"': "&quot;",
      "'": "&#39;",
    };

    return replacements[character];
  });
}

function sourceUrl(repository: string, revision: string, source: string): string {
  if (!/^[\w.-]+\/[\w.-]+$/.test(repository)) throw new Error(`Invalid repository: ${repository}`);
  if (!/^[\da-f]{40}$/.test(revision)) throw new Error(`Invalid revision: ${revision}`);
  if (!source.endsWith(".md") ||
      source.split("/").some((part) => part === ".." || part === "." || !part || /[\\\x00-\x1f]/.test(part))) {
    throw new Error(`Invalid source path: ${source}`);
  }

  const path = source.split("/").map(encodeURIComponent).join("/");

  return `https://github.com/${repository}/blob/${revision}/${path}`;
}

function referenceUrl(path: string): string {
  const parts = path.split("/");
  if (parts[0] !== ".." || parts.length < 2 ||
      parts.slice(1).some((part) => part === ".." || part === "." || !part || /[\\\x00-\x1f]/.test(part)) ||
      !path.endsWith(".html")) throw new Error(`Invalid reference path: ${path}`);

  return `../${parts.slice(1).map(encodeURIComponent).join("/")}`;
}

function itemUrl(item: Pick<DocItem, "source" | "path">, repository: string, revision: string): string {
  if (item.source.endsWith(".md")) return sourceUrl(repository, revision, item.source);

  return referenceUrl(item.path);
}

function itemLanguage(item: DocItem): Language | "all" {
  if (!("lang" in item)) return "all";

  return item.lang as Language | "all";
}

function renderItems(items: readonly DocItem[], repository: string, revision: string): string {
  const entries = items.map((item) => {
    const language = itemLanguage(item);
    const languageLabel = language === "all" ? "" : ` <small>${language.toUpperCase()}</small>`;
    const href = escapeHtml(itemUrl(item, repository, revision));

    return `<li><a href="${href}">${escapeHtml(item.name)}</a>${languageLabel}</li>`;
  });

  return `<ul>${entries.join("")}</ul>`;
}

function visibleItems(items: readonly DocItem[], language: Language): DocItem[] {
  return items.filter((item) => itemLanguage(item) === language || itemLanguage(item) === "all");
}

function renderGroup(group: DocGroup, language: Language, repository: string, revision: string): string {
  const sections = group.sections.flatMap((section) => {
    const items = visibleItems(section.items, language);
    if (items.length === 0) return [];

    const subgroups = section.subgroups?.flatMap((subgroup) => {
      const entries = visibleItems(subgroup.items, language);
      return entries.length === 0 ? [] : [`<h4>${escapeHtml(subgroup.title)}</h4>${renderItems(entries, repository, revision)}`];
    });
    const content = subgroups?.length ? subgroups.join("") : renderItems(items, repository, revision);
    const id = `section-${language}-${group.slug}-${section.slug}`;

    return [`<section id="${escapeHtml(id)}"><h3>${escapeHtml(section.title)}</h3>${content}</section>`];
  });

  if (sections.length === 0) return "";

  return `<section id="group-${language}-${escapeHtml(group.slug)}"><h2>${escapeHtml(group.title)}</h2>${sections.join("")}</section>`;
}

export function renderStaticIndex(docs: DocsJson, repository: string, revision: string): string {
  const languages: Language[] = [docs.language ?? "en"];
  if (!docs.language && docs.groups.some((group) => group.sections.some((section) =>
    section.items.some((item) => itemLanguage(item) === "ja")))) {
    languages.push("ja");
  }

  const pages = languages.map((language) => {
    const title = language === "en" ? "English" : "日本語";
    const groups = docs.groups.map((group) => renderGroup(group, language, repository, revision)).join("");
    const references = docs.referenceLinks.map((link) =>
      `<li><a href="${escapeHtml(itemUrl(link, repository, revision))}">${escapeHtml(link.title)}</a></li>`).join("");

    return `<section id="${language}" lang="${language}"><h1>${title}</h1>${groups}<section><h2>${language === "en" ? "References" : "参考資料"}</h2><ul>${references}</ul></section></section>`;
  }).join("");

  return String.raw`<!doctype html>
<html lang="${languages[0]}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${escapeHtml(docs.title)}</title>
<style>body{font:1rem/1.6 system-ui,sans-serif;max-width:70rem;margin:auto;padding:1.5rem;color:#17212b}a{color:#0757a3}a:focus-visible{outline:3px solid #0757a3}section{scroll-margin-top:1rem}body>nav{display:flex;gap:1rem}body>section{margin-block:2rem 4rem}body>section>section{border-top:1px solid #bbb;padding-block:1rem}ul{columns:2;list-style:disc;padding-left:1.5rem}li{break-inside:avoid;margin-block:.3rem}small{color:#555}@media(max-width:40rem){ul{columns:1}}@media(prefers-color-scheme:dark){body{background:#17212b;color:#eee}a{color:#9ccaff}small{color:#bbb}}</style>
</head>
<body>
<nav aria-label="Language">${languages.map((language) => `<a href="#${language}">${language === "en" ? "English" : "日本語"}</a>`).join("")}</nav>
${pages}
<script>function route(){const match=location.hash.match(/^#\/?([a-z0-9-]+)(?:\/([a-z0-9-]+))?$/);if(!match)return;const group=match[1]==="get-started"?"setup":match[1];const lang="${languages[0]}";const id=match[2]?"section-"+lang+"-"+group+"-"+match[2]:"group-"+lang+"-"+group;document.getElementById(id)?.scrollIntoView()}addEventListener("hashchange",route);route()</script>
</body>
</html>
`;
}
