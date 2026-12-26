import { describe, expect, it } from "vitest";

import { readBaseline, scanRepository } from "../../setup/lib/marker-baseline";

// 撤去の道具の一部は、TypeScript の走査で基準値を書き直す。Go の照合と数え方がずれると、撤去の後に照合が落ちる。
describe("scanRepository", () => {
  describe("正常系", () => {
    it("Go の照合が使う基準値と、同じ行数を数える", () => {
      expect(scanRepository()).toEqual(readBaseline());
    });
  });
});
