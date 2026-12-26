import { describe, expect, it } from "vitest";

import { readBaseline, scanRepository } from "../setup/lib/marker-baseline";
import { diffBaseline } from "./rules";

describe("diffBaseline", () => {
  describe("正常系", () => {
    it("一致していれば空を返す", () => {
      expect(diffBaseline({ "a.md": 2 }, { "a.md": 2 })).toEqual([]);
    });

    it("実ツリーがベースラインと一致する", () => {
      expect(diffBaseline(scanRepository(), readBaseline() ?? {}).join("\n")).toBe("");
    });
  });

  describe("異常系", () => {
    it("マーカーを持つファイルが増えたら落とす", () => {
      const failures = diffBaseline({ "a.md": 2, "new.md": 2 }, { "a.md": 2 });

      expect(failures).toHaveLength(1);
      expect(failures[0]).toContain("new.md");
      expect(failures[0]).toContain("MARKER_LITERAL_FILES");
    });

    it("既存ファイルで行数が変わったら落とす", () => {
      const failures = diffBaseline({ "a.md": 4 }, { "a.md": 2 });

      expect(failures).toHaveLength(1);
      expect(failures[0]).toContain("2 → 4");
    });

    it("マーカーが無くなったら落とす", () => {
      const failures = diffBaseline({}, { "a.md": 2 });

      expect(failures).toHaveLength(1);
      expect(failures[0]).toContain("ベースラインのほうが古い");
    });
  });
});
