import fs from "node:fs";

import { describe, expect, it } from "vitest";

import {
  WORKFLOW_DECLARATION_FILES,
  dropWorkflowDeclarations,
  removeCheckDeclarations,
  removeJobDeclarations,
} from "./workflow-declarations";
import { toAbsolutePath } from "./file-utils";

const read = (file: string): string => fs.readFileSync(toAbsolutePath(file), "utf8");

describe("WORKFLOW_DECLARATION_FILES", () => {
  describe("正常系", () => {
    it("挙げた対象がすべて実在する", () => {
      for (const file of WORKFLOW_DECLARATION_FILES) {
        expect(fs.existsSync(toAbsolutePath(file)), file).toBe(true);
      }
    });
  });
});

describe("removeJobDeclarations", () => {
  const egress = [
    "[class.base]",
    'hosts = ["a"]',
    "",
    '[job."sonarqube.yaml:preflight"]',
    "classes = []",
    "",
    '[job."sonarqube.yaml:sonarqube"]',
    'classes = ["mise"]',
    "extra = [",
    '  "sonarcloud.io",',
    "]",
    'sudo = "needs docker"',
    "",
    '[ip."127.0.0.100"]',
    'reason = "loopback"',
    "",
    '[job."sql-lint.yaml:sql-lint"]',
    'classes = ["mise"]',
    "",
  ].join("\n");
  describe("正常系", () => {
    it("消す workflow の全ジョブの宣言を本文ごと落とし、ほかの節は残す", () => {
      expect(removeJobDeclarations(egress, [".github/workflows/sonarqube.yaml"])).toBe(
        [
          "[class.base]",
          'hosts = ["a"]',
          "",
          '[ip."127.0.0.100"]',
          'reason = "loopback"',
          "",
          '[job."sql-lint.yaml:sql-lint"]',
          'classes = ["mise"]',
          "",
        ].join("\n"),
      );
    });

    it("節の後ろに続く撤去マーカーは残す", () => {
      const marked = [
        '[job."sonarqube.yaml:sonarqube"]',
        "classes = []",
        "",
        "# marker:begin",
        '[job."sample.yaml:sample"]',
        "classes = []",
        "# marker:end",
        "",
      ].join("\n");

      expect(removeJobDeclarations(marked, [".github/workflows/sonarqube.yaml"])).toBe(
        ["# marker:begin", '[job."sample.yaml:sample"]', "classes = []", "# marker:end", ""].join("\n"),
      );
    });

    it("節の途中にある行頭のコメントは、続く値と一緒に落とす", () => {
      const commented = [
        '[job."sonarqube.yaml:sonarqube"]',
        "classes = []",
        "# reason",
        "",
        "extra = [",
        '  "sonarcloud.io",',
        "]",
        "",
        "# next",
        '[job."sql-lint.yaml:sql-lint"]',
        "classes = []",
        "",
      ].join("\n");

      expect(removeJobDeclarations(commented, [".github/workflows/sonarqube.yaml"])).toBe(
        ["# next", '[job."sql-lint.yaml:sql-lint"]', "classes = []", ""].join("\n"),
      );
    });

    it("複数の workflow を渡すと該当する宣言をすべて落とす", () => {
      const result = removeJobDeclarations(egress, [
        ".github/workflows/sonarqube.yaml",
        ".github/workflows/sql-lint.yaml",
      ]);

      expect(result).toBe(
        ["[class.base]", 'hosts = ["a"]', "", '[ip."127.0.0.100"]', 'reason = "loopback"', ""].join(
          "\n",
        ),
      );
    });
  });

  describe("異常系", () => {
    it("宣言の無い workflow を渡しても本文を変えない", () => {
      expect(removeJobDeclarations(egress, [".github/workflows/absent.yaml"])).toBe(egress);
    });

    it("workflow の置き場所の外にある同名のファイルでは落とさない", () => {
      expect(removeJobDeclarations(egress, ["docs/sonarqube.yaml"])).toBe(egress);
    });

    it("名前が途中まで一致するだけの workflow の宣言は残す", () => {
      expect(removeJobDeclarations(egress, [".github/workflows/lint.yaml"])).toBe(egress);
    });
  });
});

describe("removeCheckDeclarations", () => {
  const always = { name: "setup-scripts-check", workflow: "setup-scripts-check.yaml", always: "理由" };
  const sonarqube = { name: "Sonar", workflow: "sonarqube.yaml", paths: ["**.go"] };
  const sqlLint = { name: "sql-lint", workflow: "sql-lint.yaml", paths: ["database/**"] };
  const format = (...checks: object[]): string => `${JSON.stringify({ checks }, null, 2)}\n`;

  describe("正常系", () => {
    it("消す workflow の検査だけを落とし、ほかの検査の値と順序を保つ", () => {
      expect(
        removeCheckDeclarations(format(always, sonarqube, sqlLint), [
          ".github/workflows/sonarqube.yaml",
        ]),
      ).toBe(format(always, sqlLint));
    });

    it("複数の workflow を渡すと該当する検査をすべて落とす", () => {
      expect(
        removeCheckDeclarations(format(always, sonarqube, sqlLint), [
          ".github/workflows/sonarqube.yaml",
          ".github/workflows/sql-lint.yaml",
        ]),
      ).toBe(format(always));
    });

    it("現物から 1 件を落としても、ほかの行の整形を変えない", () => {
      const actual = read(".github/settings/checks.json");
      const result = removeCheckDeclarations(actual, [".github/workflows/sql-lint.yaml"]);
      const kept = new Set(actual.split("\n"));

      expect(result).not.toBe(actual);
      expect(result.split("\n").filter((line) => !kept.has(line))).toEqual([]);
    });
  });

  describe("異常系", () => {
    it("宣言の無い workflow を渡せば、整形も含めて本文を変えない", () => {
      const compact = JSON.stringify({ checks: [always] });

      expect(removeCheckDeclarations(compact, [".github/workflows/absent.yaml"])).toBe(compact);
    });

    it("workflow の置き場所の外にある同名のファイルでは落とさない", () => {
      const content = format(sonarqube);

      expect(removeCheckDeclarations(content, ["docs/sonarqube.yaml"])).toBe(content);
    });

    it("名前が途中まで一致するだけの workflow の検査は残す", () => {
      const content = format(always);

      expect(removeCheckDeclarations(content, [".github/workflows/scripts-check.yaml"])).toBe(content);
    });

    it("読めない宣言は、消さずに投げる", () => {
      expect(() => removeCheckDeclarations("{", [".github/workflows/sonarqube.yaml"])).toThrow();
    });
  });
});

describe("dropWorkflowDeclarations", () => {
  describe("正常系", () => {
    it("宣言を持つファイルをすべて返し、ドライランでは書き込まない", () => {
      const before = WORKFLOW_DECLARATION_FILES.map(read);

      expect(dropWorkflowDeclarations([".github/workflows/sql-lint.yaml"], true)).toEqual(
        WORKFLOW_DECLARATION_FILES,
      );
      expect(WORKFLOW_DECLARATION_FILES.map(read)).toEqual(before);
    });
  });

  describe("異常系", () => {
    it("落とす宣言が無ければ何も返さない", () => {
      expect(dropWorkflowDeclarations(["scripts/setup"], true)).toEqual([]);
    });
  });
});
