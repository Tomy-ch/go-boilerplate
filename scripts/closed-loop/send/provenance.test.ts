import { describe, expect, it, vi } from "vitest";

import type { Window } from "../windows";
import { resolveWindowPullRequest } from "./provenance";

const sha = "a".repeat(40);
const time = (second: number) => new Date(second * 1000).toISOString();
const window: Window = {
  id: "w1",
  branch: "feature/a",
  marks: { openedAt: [100], implStartedAt: [150], closedAt: [200] },
  workCommits: [sha],
};

function pr(overrides: Readonly<Record<string, unknown>> = {}) {
  return {
    number: 7, headRefName: "feature/a", isCrossRepository: false,
    createdAt: time(160), closedAt: null, ...overrides,
  };
}

describe("resolveWindowPullRequest", () => {
  describe("正常系", () => {
    it("窓に記録したブランチの同一リポジトリの PR を使う", () => {
      const query = vi.fn(() => JSON.stringify([
        pr(),
        pr({ number: 8, isCrossRepository: true }),
        pr({ number: 9, headRefName: "feature/b" }),
        pr({ number: 10, createdAt: time(10), closedAt: time(149) }),
      ]));
      expect(resolveWindowPullRequest(window, 200, query)).toEqual({ pr: 7 });
      expect(query).toHaveBeenCalledOnce();
      expect(query.mock.calls[0]).toEqual([expect.arrayContaining(["--head=feature/a"])]);
    });

    it("窓終了後の PR は窓内のコミットが確認できるときだけ関連付ける", () => {
      const query = vi.fn()
        .mockReturnValueOnce(JSON.stringify([pr({ createdAt: time(250) })]))
        .mockReturnValueOnce(JSON.stringify({ commits: [null, {}, { oid: 9 }, { oid: "b".repeat(40) }, { oid: sha }] }));
      expect(resolveWindowPullRequest(window, 200, query)).toEqual({ pr: 7 });
      expect(query).toHaveBeenNthCalledWith(2, ["pr", "view", "7", "--json", "commits"]);
    });
  });

  describe("異常系", () => {
    const incompleteWindows: Window[] = [
      { ...window, branch: undefined },
      { ...window, marks: { openedAt: [100], closedAt: [200] } },
      { ...window, marks: { implStartedAt: [201] } },
    ];
    it.each(incompleteWindows)("枝または作業時間が分からない窓は照会しない", (unknownWindow) => {
      const query = vi.fn();
      expect(resolveWindowPullRequest(unknownWindow, 200, query)).toEqual({ prState: "missing" });
      expect(query).not.toHaveBeenCalled();
    });

    it("該当候補が複数なら曖昧とする", () => {
      const query = () => JSON.stringify([pr(), pr({ number: 9, closedAt: time(190) })]);
      expect(resolveWindowPullRequest(window, 200, query)).toEqual({ prState: "ambiguous" });
    });

    it.each([
      null, [], Array.from({ length: 100 }, () => pr()),
      [null], [1], [pr({ headRefName: 1 })], [pr({ isCrossRepository: null })],
      [pr({ number: "7" })], [pr({ number: -1 })], [pr({ number: 3.3 })],
      [pr({ createdAt: "不明" })], [pr({ createdAt: null })], [pr({ closedAt: "不明" })], [pr({ closedAt: time(140) })],
    ].map((raw) => ({ raw })))("候補が無いか照会結果が不確定なら未確定にする %j", ({ raw }) => {
      expect(resolveWindowPullRequest(window, 200, () => JSON.stringify(raw)))
        .toEqual({ prState: "missing" });
    });

    it.each([null, 1, {}, { commits: "不明" }, { commits: [{ oid: "b".repeat(40) }] }])(
      "後日 PR のコミットを確かめられないときは関連付けない %j",
      (raw) => {
        const query = vi.fn()
          .mockReturnValueOnce(JSON.stringify([pr({ createdAt: time(250) })]))
          .mockReturnValueOnce(JSON.stringify(raw));
        expect(resolveWindowPullRequest(window, 200, query)).toEqual({ prState: "missing" });
      },
    );

    it("窓内のコミットが無ければ後日 PR の詳細は照会しない", () => {
      const query = vi.fn(() => JSON.stringify([pr({ createdAt: time(250) })]));
      expect(resolveWindowPullRequest({ ...window, workCommits: undefined }, 200, query))
        .toEqual({ prState: "missing" });
      expect(query).toHaveBeenCalledOnce();
    });

    it("GitHub への照会失敗は関連付けだけを欠測にする", () => {
      const query = () => { throw new Error("合成の通信失敗"); };
      expect(resolveWindowPullRequest(window, 200, query)).toEqual({ prState: "missing" });
    });
  });
});
