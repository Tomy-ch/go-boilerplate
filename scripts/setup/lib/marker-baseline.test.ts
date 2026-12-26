import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import {
  EXCLUDED_DIRECTORIES,
  EXCLUDED_PATH_PREFIXES,
  countMarkerLines,
  isBaselineTarget,
  readBaseline,
  scanRepository,
  writeBaseline,
} from "./marker-baseline";

// 本文へマーカーをそのまま書くと、撤去ツールがこのファイルの行を本物として刈り取る。
function marker(namespace: string, suffix: string): string {
  return `${namespace}:${suffix}`;
}

function tempBaseline(content?: string): string {
  const path = join(mkdtempSync(join(tmpdir(), "setup-marker-baseline-")), "baseline.json");
  if (content !== undefined) writeFileSync(path, content, "utf8");

  return path;
}

describe("countMarkerLines", () => {
  describe("正常系", () => {
    it.each(["boilerplate-only", "sample-api", "doc-pair", "lang-choice"])(
      "%s の全接尾辞を数える",
      (namespace) => {
        const content = [
          `<!-- ${marker(namespace, "begin")} -->`,
          `<!-- ${marker(namespace, "end")} -->`,
          `x // ${marker(namespace, "line")}`,
          `# ${marker(namespace, "replace-begin")}`,
          `# ${marker(namespace, "replace-with")}`,
          `%% ${marker(namespace, "replace-end")}`,
        ].join("\n");

        expect(countMarkerLines(content)).toBe(6);
      },
    );

    it("コードフェンスの中でも数える", () => {
      const content = ["```go", `usercount.New, // ${marker("sample-api", "line")}`, "```"].join("\n");

      expect(countMarkerLines(content)).toBe(1);
    });

    it("マーカーが無ければ 0", () => {
      expect(countMarkerLines("# Title\n\nNormal prose.")).toBe(0);
    });
  });

  describe("異常系", () => {
    it("コメント記号の無い同名トークンを数えない", () => {
      expect(countMarkerLines(`grep -rn "${marker("sample-api", "begin")}" docs/`)).toBe(0);
      expect(countMarkerLines(`| \`${marker("boilerplate-only", "line")}\` | 行末コメント |`)).toBe(0);
    });

    it("接尾辞の無いマーカー名を数えない", () => {
      expect(countMarkerLines("<!-- sample-api -->")).toBe(0);
    });

    it("別名のマーカーを数えない", () => {
      expect(countMarkerLines(`# ${marker("setup-localize", "begin")}`)).toBe(0);
    });
  });
});

describe("isBaselineTarget", () => {
  describe("正常系", () => {
    it("通常の本文を対象にする", () => {
      expect(isBaselineTarget("docs/adr/README.md")).toBe(true);
      expect(isBaselineTarget("internal/di/module/job.go")).toBe(true);
    });
  });

  describe("異常系", () => {
    it("生成物の接頭辞を対象から外す", () => {
      for (const prefix of EXCLUDED_PATH_PREFIXES) {
        expect(isBaselineTarget(`${prefix}anything.md`), prefix).toBe(false);
      }
    });

    it("接頭辞が途中まで一致するだけのパスは外さない", () => {
      expect(isBaselineTarget("docs/portal/manifest.yaml")).toBe(true);
    });
  });
});

describe("scanRepository", () => {
  describe("正常系", () => {
    it("除外ディレクトリ配下を 1 件も含まない", () => {
      const offenders = Object.keys(scanRepository()).filter((rel) =>
        [...EXCLUDED_DIRECTORIES].some((dir) => rel.startsWith(`${dir}/`) || rel.includes(`/${dir}/`)),
      );

      expect(offenders).toEqual([]);
    });
  });
});

describe("readBaseline", () => {
  describe("正常系", () => {
    it("書かれている分布を返す", () => {
      expect(readBaseline(tempBaseline('{ "a.md": 2 }'))).toEqual({ "a.md": 2 });
    });

    it("ファイルが無ければ null を返す", () => {
      expect(readBaseline(tempBaseline())).toBeNull();
    });
  });

  describe("異常系", () => {
    it("在るのに読めなければ投げる", () => {
      const directory = mkdtempSync(join(tmpdir(), "setup-marker-baseline-"));

      expect(() => readBaseline(directory)).toThrow("EISDIR");
    });

    it("JSON として壊れていれば、ファイル名を添えて投げる", () => {
      const path = tempBaseline('{ "a.md": 2');

      expect(() => readBaseline(path)).toThrow(`${path} を JSON として読めません`);
    });

    it.each([
      ["null", "null"],
      ["配列", "[1]"],
      ["数値", "1"],
      ["行数が文字列", '{ "a.md": "2" }'],
      ["行数が 0", '{ "a.md": 0 }'],
      ["行数が小数", '{ "a.md": 1.5 }'],
    ])("分布の形をしていなければ投げる: %s", (_name, content) => {
      expect(() => readBaseline(tempBaseline(content))).toThrow("ベースラインの形");
    });
  });
});

describe("writeBaseline", () => {
  describe("正常系", () => {
    it("2 スペースで整形し、末尾を改行で終える", () => {
      const path = tempBaseline();

      writeBaseline({ "b.md": 1, "a.md": 2 }, path);

      expect(readFileSync(path, "utf8")).toBe('{\n  "b.md": 1,\n  "a.md": 2\n}\n');
    });
  });
});
