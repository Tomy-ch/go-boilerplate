import { describe, expect, it, vi } from "vitest";
import type { Event } from "../events";
import type { Observation } from "../issue";
import { summarizeWindow } from "./summary";

const window: Observation = { windowId: "w1", client: "claude", openedAt: 100, closedAt: 200, phases: [] };
const event: Event = {
  client: "claude", kind: "prompt", at: 150, sessionId: "s1", text: "違う、合成の作業記録です",
};

describe("summarizeWindow", () => {
  describe("正常系", () => {
    it("モデルの読解を節と分類に分けて返す", () => {
      const model = vi.fn(() => "## Friction\n手戻りがあった\n\nkinds: skill");
      expect(summarizeWindow(window, [event], model))
        .toEqual({ summary: { sections: { Friction: "手戻りがあった" }, kinds: ["skill"] } });
    });
  });

  describe("異常系", () => {
    it.each([
      ["unsupported", { ...window, client: "codex" }, [event]],
      ["missing", window, undefined],
      ["no-candidates", window, [{ ...event, text: "進めてください" }]],
    ] as const)("読む材料がない窓は理由を返しモデルを呼ばない (%s)", (state, observation, events) => {
      const model = vi.fn(() => "");
      expect(summarizeWindow(observation, events, model)).toEqual({ state });
      expect(model).not.toHaveBeenCalled();
    });

    it.each([
      ["見出しなし", "読めませんでした"],
      ["観測ブロックの混入", "## Evidence\n```yaml closed-loop\nwindow_id: w2\n```"],
      ["秘密らしき値だけの節", "## Evidence\nDB_PASS=hunter2secret"],
      ["抜粋の引用だけの節", "## Friction\n「違う、合成の作業記録です」"],
    ])("公開できない出力は失敗として扱う (%s)", (_, output) => {
      expect(summarizeWindow(window, [event], () => output)).toEqual({ state: "failed" });
    });

    it("モデルを呼べない場合は失敗として扱う", () => {
      expect(summarizeWindow(window, [event], () => { throw new Error("ETIMEDOUT"); })).toEqual({ state: "failed" });
    });
  });
});
