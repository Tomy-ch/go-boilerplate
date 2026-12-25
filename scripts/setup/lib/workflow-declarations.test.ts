import fs from "node:fs";

import { describe, expect, it } from "vitest";

import {
  WORKFLOW_DECLARATION_FILES,
  dropWorkflowDeclarations,
  removeWorkflowDeclarations,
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

describe("removeWorkflowDeclarations", () => {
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
  const checks = [
    '[check."setup-scripts-check.yaml"]',
    'always = "reason"',
    "",
    '[check."sonarqube.yaml"]',
    "paths = [",
    "  # reason",
    '  "**.go",',
    "]",
    "",
    "# marker:begin",
    '[check."sample.yaml"]',
    'paths = ["a"]',
    "# marker:end",
    "",
  ].join("\n");

  describe("正常系", () => {
    it("消す workflow の全ジョブの宣言を本文ごと落とし、ほかの節は残す", () => {
      expect(removeWorkflowDeclarations(egress, [".github/workflows/sonarqube.yaml"])).toBe(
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

    it("検査の宣言を落とし、後ろに続く撤去マーカーは残す", () => {
      expect(removeWorkflowDeclarations(checks, [".github/workflows/sonarqube.yaml"])).toBe(
        [
          '[check."setup-scripts-check.yaml"]',
          'always = "reason"',
          "",
          "# marker:begin",
          '[check."sample.yaml"]',
          'paths = ["a"]',
          "# marker:end",
          "",
        ].join("\n"),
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

      expect(removeWorkflowDeclarations(commented, [".github/workflows/sonarqube.yaml"])).toBe(
        ["# next", '[job."sql-lint.yaml:sql-lint"]', "classes = []", ""].join("\n"),
      );
    });

    it("複数の workflow を渡すと該当する宣言をすべて落とす", () => {
      const result = removeWorkflowDeclarations(egress, [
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
      expect(removeWorkflowDeclarations(egress, [".github/workflows/absent.yaml"])).toBe(egress);
    });

    it("workflow の置き場所の外にある同名のファイルでは落とさない", () => {
      expect(removeWorkflowDeclarations(egress, ["docs/sonarqube.yaml"])).toBe(egress);
    });

    it("名前が途中まで一致するだけの workflow の宣言は残す", () => {
      expect(removeWorkflowDeclarations(checks, [".github/workflows/scripts-check.yaml"])).toBe(
        checks,
      );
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
