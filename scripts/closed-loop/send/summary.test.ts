import { describe, expect, it, vi } from "vitest";
import type { Event } from "../events";
import type { Observation } from "../issue";
import { previewSummary } from "./summary";

const window: Observation = { windowId: "w1", client: "claude", openedAt: 100, closedAt: 200, phases: [] };
const checkout = "/fixture";
const event: Event = {
  client: "claude", kind: "prompt", at: 150, cwd: checkout, sessionId: "s1", text: "違う、合成の作業記録です",
};

describe("previewSummary", () => {
  describe("正常系", () => {
    it("指定窓とセッションに一致する候補だけを読解する", () => {
      const model = vi.fn(() => "## Outcome\n確認できた作業");
      const events = [
        { ...event, at: 100, text: "違う、開始境界" },
        event,
        { ...event, at: 200, text: "違う、終了境界" },
      ];

      expect(previewSummary(window, events, "s1", checkout, model)?.sections.Outcome).toBe("確認できた作業");
      expect(model).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("合成の作業記録"));
      expect(model.mock.calls[0]).not.toContainEqual(expect.stringContaining("開始境界"));
      expect(model.mock.calls[0]).not.toContainEqual(expect.stringContaining("終了境界"));
    });
  });

  describe("異常系", () => {
    it("対象クライアントでない窓や閉じていない窓は読解しない", () => {
      const model = vi.fn(() => "");
      for (const invalid of [
        { ...window, client: "codex" },
        { ...window, openedAt: undefined },
        { ...window, closedAt: undefined },
      ]) {
        expect(previewSummary(invalid, [event], "s1", checkout, model)).toBeUndefined();
      }
      expect(model).not.toHaveBeenCalled();
    });

    it("ログの所属不一致や候補なしではモデルを呼ばない", () => {
      const model = vi.fn(() => "");
      expect(previewSummary(window, [{ ...event, sessionId: undefined }], "s1", checkout, model)).toBeUndefined();
      expect(previewSummary(window, [{ ...event, sessionId: "s2" }], "s1", checkout, model)).toBeUndefined();
      expect(previewSummary(window, [event, { ...event, cwd: "/another" }], "s1", checkout, model)).toBeUndefined();
      expect(previewSummary(window, [], "s1", checkout, model)).toBeUndefined();
      expect(model).not.toHaveBeenCalled();
    });

    it.each(["ENOENT", "AUTH_FAILED", "ETIMEDOUT"])("モデルの失敗を結果にしない %s", (code) => {
      const model = vi.fn(() => { throw Object.assign(new Error(), { code }); });
      expect(previewSummary(window, [event], "s1", checkout, model)).toBeUndefined();
      expect(model).toHaveBeenCalledOnce();
    });
  });
});
