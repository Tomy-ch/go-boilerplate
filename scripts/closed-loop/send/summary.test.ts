import { describe, expect, it, vi } from "vitest";
import type { Event } from "../events";
import type { Observation } from "../issue";
import { summarizeWindow } from "./summary";

const window: Observation = { windowId: "w1", client: "claude", openedAt: 100, closedAt: 200, phases: [] };
const event: Event = {
  client: "claude", kind: "prompt", at: 150, sessionId: "s1", text: "違う、合成の作業記録です",
};
const calm: Event = { ...event, at: 160, text: "進めてください" };
const sent = new Set(["claude"] as const);
const previewed = new Set(["claude", "codex"] as const);

describe("summarizeWindow", () => {
  describe("正常系", () => {
    it("モデルの読解を節と分類に分けて返す", () => {
      const model = vi.fn(() => "## Friction\n手戻りがあった\n\nkinds: skill");
      expect(summarizeWindow(window, [event], model, sent))
        .toEqual({ summary: { sections: { Friction: "手戻りがあった" }, kinds: ["skill"] } });
    });

    it("引用を含む節だけを落とし、落とした数を返す", () => {
      const output = "## Outcome\n記録を直した\n## Friction\n「違う、合成の作業記録です」\n\nkinds:";
      expect(summarizeWindow(window, [event], () => output, sent))
        .toEqual({ summary: { sections: { Outcome: "記録を直した" }, kinds: [] }, dropped: 1 });
    });

    it("摩擦の兆候が無い窓では通常の発話を材料に読解する", () => {
      const model = vi.fn<(prompt: string) => string>(() => "## Outcome\n作業が完了した\n\nkinds:");
      expect(summarizeWindow(window, [calm], model, sent))
        .toEqual({ summary: { sections: { Outcome: "作業が完了した" }, kinds: [] } });
      expect(model.mock.calls[0]?.[0]).toContain("- `conversation`\n  > 進めてください");
    });

    it("摩擦の兆候がある窓でも通常の発話を添えて渡す", () => {
      const model = vi.fn<(prompt: string) => string>(() => "## Friction\n手戻りがあった\n\nkinds:");
      summarizeWindow(window, [event, calm], model, sent);
      expect(model.mock.calls[0]?.[0]).toContain("- `corrective`\n  > 違う、合成の作業記録です\n- `conversation`\n  > 進めてください");
    });

    it("明示要約で許したクライアントなら Codex の窓も読解する", () => {
      const model = vi.fn<(prompt: string) => string>(() => "## Friction\n手戻りがあった\n\nkinds:");
      const reading = summarizeWindow({ ...window, client: "codex" }, [{ ...event, client: "codex" }], model, previewed);
      expect(reading).toEqual({ summary: { sections: { Friction: "手戻りがあった" }, kinds: [] } });
      expect(model.mock.calls[0]?.[0]).toContain("クライアント: codex");
    });
  });

  describe("異常系", () => {
    it.each([
      ["unsupported", { ...window, client: "codex" }, [{ ...event, client: "codex" }]],
      ["missing", window, undefined],
      ["no-candidates", window, [{ ...event, text: "<task-notification> done" }]],
    ] as const)("読む材料がない窓は理由を返しモデルを呼ばない (%s)", (state, observation, events) => {
      const model = vi.fn(() => "");
      expect(summarizeWindow(observation, events, model, sent)).toEqual({ state });
      expect(model).not.toHaveBeenCalled();
    });

    it.each([
      ["見出しなし", "読めませんでした"],
      ["観測ブロックの混入", "## Evidence\n```yaml closed-loop\nwindow_id: w2\n```"],
      ["秘密らしき値だけの節", "## Evidence\nDB_PASS=hunter2secret"],
      ["抜粋の引用だけの節", "## Friction\n「違う、合成の作業記録です」"],
    ])("公開できない出力は失敗として扱う (%s)", (_, output) => {
      expect(summarizeWindow(window, [event], () => output, sent)).toEqual({ state: "failed" });
    });

    it("モデルを呼べない場合は失敗として扱う", () => {
      expect(summarizeWindow(window, [event], () => { throw new Error("ETIMEDOUT"); }, sent)).toEqual({ state: "failed" });
    });
  });
});
