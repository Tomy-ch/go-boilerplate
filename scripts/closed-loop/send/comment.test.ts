import { describe, expect, it, vi } from "vitest";
import type { Event } from "../events";
import { needsSend, parseIndex } from "../index-store";
import { sendCandidateComment } from "./comment";

const events: readonly Event[] = [
  { client: "claude", kind: "prompt", at: 140, text: "違う、合成の作業記録です" },
];

const initialFailure = (): boolean | undefined =>
  sendCandidateComment(undefined, "model-unavailable", events, () => false);

describe("sendCandidateComment", () => {
  describe("正常系", () => {
    it("候補の再投稿に失敗してから成功した時点でだけ保留を解除する", () => {
      const post = vi.fn<(body: string) => boolean>().mockReturnValueOnce(false).mockReturnValueOnce(true);

      const retry = sendCandidateComment(initialFailure(), "model-unavailable", events, post);
      const completed = sendCandidateComment(retry, "model-unavailable", events, post);

      expect(retry).toBe(true);
      expect(completed).toBeUndefined();
      expect(needsSend({ windowId: "w-synthetic", feedbackIssue: 321, commentPending: completed, updatedAt: 190 }))
        .toBe(false);
      expect(post).toHaveBeenCalledTimes(2);
      expect(post).toHaveBeenLastCalledWith(expect.stringContaining("違う、合成の作業記録です"));
    });

    it("初回は候補がない場合も従来の案内を投稿する", () => {
      const post = vi.fn(() => true);

      expect(sendCandidateComment(undefined, "model-unavailable", [], post)).toBeUndefined();
      expect(post).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("該当したターンはありませんでした"));
    });
  });

  describe("異常系", () => {
    it("初回の投稿失敗を既存 Issue の保留として読み戻せる", () => {
      const index = parseIndex({
        entries: [{ windowId: "w-synthetic", feedbackIssue: 321, commentPending: initialFailure() }],
      });

      expect(index.entries[0]).toMatchObject({ feedbackIssue: 321, commentPending: true });
      expect(needsSend(index.entries[0])).toBe(true);
    });

    it("記録が取得できない場合は投稿せず保留を維持する", () => {
      const post = vi.fn(() => true);

      expect(sendCandidateComment(initialFailure(), "material-unavailable", undefined, post)).toBe(true);
      expect(post).not.toHaveBeenCalled();
    });

    it("記録に公開用の候補がない場合は投稿せず保留を維持する", () => {
      const post = vi.fn(() => true);
      const ordinaryPrompt: Event = { client: "claude", kind: "prompt", at: 140, text: "合成入力です" };

      expect(sendCandidateComment(initialFailure(), "model-unavailable", [], post)).toBe(true);
      expect(sendCandidateComment(initialFailure(), "model-unavailable", [ordinaryPrompt], post)).toBe(true);
      expect(post).not.toHaveBeenCalled();
    });

    it("ローカル要約だけが成功した場合は投稿せず保留を維持する", () => {
      const post = vi.fn(() => true);

      expect(sendCandidateComment(initialFailure(), "read", events, post)).toBe(true);
      expect(post).not.toHaveBeenCalled();
    });
  });
});
