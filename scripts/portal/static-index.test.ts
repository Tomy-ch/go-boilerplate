import { runInNewContext } from "node:vm";

import { parseHTML } from "linkedom";
import { describe, expect, it } from "vitest";

import type { DocItem, DocsJson } from "./docs-json";
import { renderStaticIndex } from "./static-index";

function docItem(item: Omit<DocItem, "lang">, lang?: "en" | "ja" | "all"): DocItem {
  return { ...item, ...(lang === undefined ? {} : { lang }) } as DocItem;
}

const revision = "a".repeat(40);
const docs: DocsJson = {
  title: "Documentation",
  subtitle: "Example",
  groups: [{
    title: "Start",
    slug: "start",
    sections: [{
      id: "guide",
      slug: "guide",
      title: "Guide",
      items: [
        docItem({ name: "Guide", path: "./guides/guide.md", source: "README.md", guideId: "guide" }, "en"),
        docItem({ name: "Guide", path: "./guides/guide.md", source: "README.md", guideId: "guide" }, "ja"),
        docItem({ name: "Guide", path: "./guides/ja/guide.ja.md", source: "README.ja.md", guideId: "guide" }, "ja"), // doc-pair:line
      ],
    }],
  }],
  referenceLinks: [{ sectionId: "openapi", title: "OpenAPI", path: "../openapi/index.html", source: "docs/openapi/index.html" }],
};

describe("renderStaticIndex", () => {
  describe("正常系", () => {
    it("各言語の正本と生成済みリファレンスへリンクする", () => {
      const html = renderStaticIndex(docs, "owner/project", revision);

      expect(html).toContain(`https://github.com/owner/project/blob/${revision}/README.md`);
      expect(html).toContain(`https://github.com/owner/project/blob/${revision}/README.ja.md`); // doc-pair:line
      expect(html).toContain('href="../openapi/index.html"');
      expect(html).toContain('id="section-en-start-guide"');
      expect(html).toContain('id="section-ja-start-guide"');
      expect(html).not.toContain('href="./guides/guide.md"');
    });
  });

  describe("異常系", () => {
    it("見出しをエスケープしリポジトリ外のパスを拒否する", () => {
      const unsafe: DocsJson = { ...docs, groups: [{ ...docs.groups[0], title: "<script>" }] };
      expect(renderStaticIndex(unsafe, "owner/project", revision)).toContain("&lt;script&gt;");

      const invalid: DocsJson = {
        ...docs,
        groups: [{ ...docs.groups[0], sections: [{ ...docs.groups[0].sections[0], items: [
          { ...docs.groups[0].sections[0].items[0], source: "../secret.md" },
        ] }] }],
      };
      expect(() => renderStaticIndex(invalid, "owner/project", revision)).toThrow("Invalid source path");
    });
  });

  describe("正常系", () => {
    it("小見出し順と共通 HTML を保ち空のセクションを省く", () => {
      const shared: DocsJson = {
        ...docs,
        groups: [
          { title: "Empty", slug: "empty", sections: [
            { id: "empty", slug: "empty", title: "Empty", items: [] },
          ] },
          { ...docs.groups[0], sections: [{
            ...docs.groups[0].sections[0],
            items: [
              ...docs.groups[0].sections[0].items,
              docItem({ name: "Reference", path: "../openapi/index.html", source: "docs/openapi/index.html", guideId: "reference" }, "all"),
            ],
            subgroups: [
              { title: "Unused", items: [] },
              { title: "Guides", items: docs.groups[0].sections[0].items },
              { title: "Reference", items: [
                docItem({ name: "Reference", path: "../openapi/index.html", source: "docs/openapi/index.html", guideId: "reference" }, "all"),
              ] },
            ],
          }] },
        ],
      };
      const html = renderStaticIndex(shared, "owner/project", revision);

      expect(html).not.toContain('id="group-en-empty"');
      expect(html).toContain("<h4>Guides</h4>");
      expect(html).not.toContain("<h4>Unused</h4>");
      expect(html).toContain('href="../openapi/index.html">Reference</a>');
      expect(html).toContain('id="section-ja-start-guide"');
    });
  });

  describe("異常系", () => {
    it("不正なリポジトリ名、コミット ID、参照 URL を拒否する", () => {
      expect(() => renderStaticIndex(docs, "owner", revision)).toThrow("Invalid repository");
      expect(() => renderStaticIndex(docs, "owner/project", "latest")).toThrow("Invalid revision");
      const invalid: DocsJson = { ...docs, referenceLinks: [{ ...docs.referenceLinks[0], path: "javascript:alert(1)" }] };
      expect(() => renderStaticIndex(invalid, "owner/project", revision)).toThrow("Invalid reference path");
    });

    it("日本語のファイル名を URL 化し参照パスの越境を拒否する", () => {
      const unicode: DocsJson = { ...docs, groups: [{ ...docs.groups[0], sections: [{
        ...docs.groups[0].sections[0],
        items: [docItem({ name: "設計", path: "../design/設計.md", source: "docs/設計.md", guideId: "design" }, "en")],
      }] }] };
      expect(renderStaticIndex(unicode, "owner/project", revision)).toContain(encodeURIComponent("設計.md"));

      const traversal: DocsJson = { ...docs, referenceLinks: [{ ...docs.referenceLinks[0], path: "../../other.html" }] };
      expect(() => renderStaticIndex(traversal, "owner/project", revision)).toThrow("Invalid reference path");
    });
  });

  describe("正常系", () => {
    it("Markdown の参照リンクも正本へ向ける", () => {
      const markdown: DocsJson = { ...docs, referenceLinks: [{
        sectionId: "guide", title: "Guide", path: "./guides/guide.md", source: "README.md",
      }] };
      expect(renderStaticIndex(markdown, "owner/project", revision)).toContain(`https://github.com/owner/project/blob/${revision}/README.md`);
    });

    it("言語メタデータのない文書も単一の目次へ表示する", () => {
      const english: DocsJson = { ...docs, groups: [{ ...docs.groups[0], sections: [{
        ...docs.groups[0].sections[0],
        items: [docItem({ name: "Guide", path: "./guides/guide.md", source: "README.md", guideId: "guide" })],
      }] }] };
      const html = renderStaticIndex(english, "owner/project", revision);

      expect(html).toContain('href="#en"');
      expect(html).not.toContain('href="#ja"');
      expect(html).not.toContain('id="ja"');
      expect(html).toContain(`https://github.com/owner/project/blob/${revision}/README.md`);
    });

    it("旧セットアップ URL から生成された概要セクションに移動する", () => {
      const setup: DocsJson = { ...docs, groups: [{
        ...docs.groups[0], title: "Setup", slug: "setup", sections: [{
          ...docs.groups[0].sections[0], id: "overview", slug: "overview", title: "Overview",
        }],
      }] };
      const html = renderStaticIndex(setup, "owner/project", revision);
      const { document } = parseHTML(html);
      const script = document.querySelector("script")?.textContent ?? "";
      expect(script).not.toBe("");

      const visited: string[] = [];
      runInNewContext(script, {
        location: { hash: "#/get-started/overview" },
        addEventListener: () => undefined,
        document: { getElementById: (id: string) => {
          return document.getElementById(id)
            ? { scrollIntoView: () => visited.push(id) }
            : null;
        } },
      });

      expect(visited).toEqual(["section-en-setup-overview"]);
    });

    it("日本語のみの文書を日本語の目次へ表示する", () => {
      const japanese: DocsJson = { ...docs, language: "ja", groups: [{
        ...docs.groups[0], sections: [{
          ...docs.groups[0].sections[0],
          items: [docItem({ name: "概要", path: "./guides/guide.md", source: "README.md", guideId: "guide" })],
        }],
      }] };
      const { document } = parseHTML(renderStaticIndex(japanese, "owner/project", revision));

      expect(document.documentElement.lang).toBe("ja");
      expect(document.getElementById("en")).toBeNull();
      expect(document.querySelector("#ja #section-ja-start-guide a")?.textContent).toBe("概要");
    });

    it("スラッシュのない旧グループ URL を解決する", () => {
      const html = renderStaticIndex(docs, "owner/project", revision);
      const script = parseHTML(html).document.querySelector("script")?.textContent ?? "";
      const visited: string[] = [];
      runInNewContext(script, {
        location: { hash: "#start" },
        addEventListener: () => undefined,
        document: { getElementById: (id: string) => {
          visited.push(id);
          return { scrollIntoView: () => undefined };
        } },
      });

      expect(visited).toEqual(["group-en-start"]);
    });
  });
});
