import { describe, expect, it } from "vitest";

import {
  findByBranch,
  needsSend,
  findByWindow,
  parseIndex,
  parseWritableIndex,
  isIssueNumber,
  pendingEntries,
  retireCandidateComments,
  upsert,
  type IndexEntry,
  type IndexStore,
} from "./index-store";

const entry = (o: Partial<IndexEntry> & { windowId: string }): IndexEntry => ({ updatedAt: 0, ...o });
const store = (...entries: IndexEntry[]): IndexStore => ({ entries });

describe("isIssueNumber", () => {
  describe("正常系", () => {
    it("正の安全整数を認める", () => {
      expect(isIssueNumber(1)).toBe(true);
      expect(isIssueNumber(Number.MAX_SAFE_INTEGER)).toBe(true);
    });
  });
  describe("異常系", () => {
    it.each([0, -1, 1.5, NaN, 2 ** 53, "1"])("番号として使えない値を拒否する (%j)", (value) => {
      expect(isIssueNumber(value)).toBe(false);
    });
  });
});

describe("parseWritableIndex", () => {
  describe("正常系", () => {
    it("旧形式と有効な関連を維持する", () => {
      const index = { entries: [
        { windowId: "old", feedbackIssue: 3, commentPending: true },
        { windowId: "new", parentIssue: 4, branch: "feature/new", updatedAt: 15, candidateComment: "retired" },
        { windowId: "waiting", commentPending: false },
      ] };
      expect(parseWritableIndex(index).entries).toMatchObject([
        { windowId: "old", feedbackIssue: 3, updatedAt: 0, commentPending: true },
        index.entries[1],
        { windowId: "waiting", updatedAt: 0 },
      ]);
    });
  });

  describe("異常系", () => {
    it.each([
      null, {}, { unrelated: [] }, { entries: "invalid" }, { entries: [], extra: 1 },
      ...[
        null, "invalid", {}, { windowId: 1 }, { windowId: " " }, { windowId: "w", feedbackIssue: "3" },
        { windowId: "w", feedbackIssue: -1 }, { windowId: "w", parentIssue: 1.5 },
        { windowId: "w", parentIssue: 2 ** 53 }, { windowId: "w", updatedAt: -1 },
        { windowId: "w", updatedAt: "1" }, { windowId: "w", branch: null },
        { windowId: "w", commentPending: "yes" }, { windowId: "w", candidateComment: true },
        { windowId: "w", unknown: 7 },
      ].map((entry) => ({ entries: [{ windowId: "safe", feedbackIssue: 5 }, entry] })),
      { entries: [{ windowId: "w" }, { windowId: "w" }] },
      { entries: [{ windowId: "a", feedbackIssue: 7 }, { windowId: "b", feedbackIssue: 7 }] },
    ])("異常な索引全体を拒否する (%j)", (raw) => {
      expect(() => parseWritableIndex(raw)).toThrow(/送出索引/);
    });
  });
});

describe("parseIndex", () => {
  describe("正常系", () => {
    it("entries を読み取る", () => {
      const s = parseIndex({ entries: [{ windowId: "w1", branch: "feature/x", feedbackIssue: 12, updatedAt: 5 }] });
      expect(s.entries).toEqual([{ windowId: "w1", branch: "feature/x", parentIssue: undefined, feedbackIssue: 12, updatedAt: 5 }]);
    });

    it("親 issue 番号を読み取る", () => {
      const s = parseIndex({ entries: [{ windowId: "w1", parentIssue: 1204 }] });
      expect(s.entries[0]?.parentIssue).toBe(1204);
    });

    it("コメント未投稿の印を読み取る", () => {
      const st = parseIndex({ entries: [{ windowId: "w1", feedbackIssue: 5, commentPending: true }] });
      expect(st.entries[0]?.commentPending).toBe(true);
    });

    it("空の entries を受け入れる", () => {
      expect(parseIndex({ entries: [] }).entries).toEqual([]);
    });
  });

  describe("異常系", () => {
    it("null を空として扱う", () => {
      expect(parseIndex(null).entries).toEqual([]);
    });

    it("entries を持たない形を空として扱う", () => {
      expect(parseIndex({ foo: 1 }).entries).toEqual([]);
    });

    it("entries が配列でなければ空として扱う", () => {
      expect(parseIndex({ entries: "こわれている" }).entries).toEqual([]);
    });

    it("windowId の無い要素を捨てる", () => {
      expect(parseIndex({ entries: [{ branch: "x" }, { windowId: "w1" }] }).entries).toHaveLength(1);
    });

    it("windowId が空文字の要素を捨てる", () => {
      expect(parseIndex({ entries: [{ windowId: "" }] }).entries).toEqual([]);
    });

    it("要素がオブジェクトでなければ捨てる", () => {
      expect(parseIndex({ entries: ["w1", null] }).entries).toEqual([]);
    });

    it("commentPending が true 以外なら持たない", () => {
      const st = parseIndex({ entries: [{ windowId: "w1", commentPending: "yes" }] });
      expect(st.entries[0]?.commentPending).toBeUndefined();
    });

    it("型の合わない項目を落として読み進める", () => {
      const s = parseIndex({ entries: [{ windowId: "w1", branch: 1, feedbackIssue: "12", updatedAt: "x" }] });
      expect(s.entries[0]).toEqual({ windowId: "w1", branch: undefined, parentIssue: undefined, feedbackIssue: undefined, updatedAt: 0 });
    });
  });
});

describe("findByWindow", () => {
  describe("正常系", () => {
    it("窓 ID で引く", () => {
      expect(findByWindow(store(entry({ windowId: "w1" }), entry({ windowId: "w2" })), "w2")?.windowId).toBe("w2");
    });
  });

  describe("異常系", () => {
    it("見つからなければ undefined を返す", () => {
      expect(findByWindow(store(), "w1")).toBeUndefined();
    });
  });
});

describe("findByBranch", () => {
  describe("正常系", () => {
    it("ブランチで引く", () => {
      expect(findByBranch(store(entry({ windowId: "w1", branch: "feature/x" })), "feature/x")?.windowId).toBe("w1");
    });

    it("同じブランチに複数あれば最も新しいものを返す", () => {
      const s = store(
        entry({ windowId: "w1", branch: "feature/x", updatedAt: 100 }),
        entry({ windowId: "w2", branch: "feature/x", updatedAt: 200 }),
      );
      expect(findByBranch(s, "feature/x")?.windowId).toBe("w2");
    });
  });

  describe("異常系", () => {
    it("該当が無ければ undefined を返す", () => {
      expect(findByBranch(store(entry({ windowId: "w1", branch: "a" })), "b")).toBeUndefined();
    });

    it("ブランチを持たない entry には当たらない", () => {
      expect(findByBranch(store(entry({ windowId: "w1" })), "a")).toBeUndefined();
    });
  });
});

describe("pendingEntries", () => {
  describe("正常系", () => {
    it("Feedback Issue を持たない窓を挙げる", () => {
      const s = store(entry({ windowId: "w1" }), entry({ windowId: "w2", feedbackIssue: 5 }));
      expect(pendingEntries(s).map((e) => e.windowId)).toEqual(["w1"]);
    });
  });

  describe("異常系", () => {
    it("すべて送出済みなら空になる", () => {
      expect(pendingEntries(store(entry({ windowId: "w1", feedbackIssue: 5 })))).toEqual([]);
    });

    it("旧コメント経路が廃止された窓は再送しない", () => {
      const st = store(entry({ windowId: "w1", feedbackIssue: 5, commentPending: true }));
      expect(pendingEntries(retireCandidateComments(st))).toEqual([]);
    });
  });
});

describe("needsSend", () => {
  describe("正常系", () => {
    it("索引に無い窓は送る", () => {
      expect(needsSend(undefined)).toBe(true);
    });

    it("issue がまだ無い窓は送る", () => {
      expect(needsSend(entry({ windowId: "w1" }))).toBe(true);
    });

    it("通常の未送出は旧フラグが false でも送る", () => {
      expect(needsSend(entry({ windowId: "w1", commentPending: false }))).toBe(true);
    });
  });

  describe("異常系", () => {
    it("issue が作成済みなら送らない", () => {
      expect(needsSend(entry({ windowId: "w1", feedbackIssue: 5 }))).toBe(false);
    });

    it("commentPending が明示的に false でも送らない", () => {
      expect(needsSend(entry({ windowId: "w1", feedbackIssue: 5, commentPending: false }))).toBe(false);
    });
  });
});

describe("upsert", () => {
  describe("正常系", () => {
    it("新しい窓を足す", () => {
      expect(upsert(store(), entry({ windowId: "w1" })).entries).toHaveLength(1);
    });

    it("同じ窓 ID を置き換える", () => {
      const s = upsert(store(entry({ windowId: "w1", updatedAt: 1 })), entry({ windowId: "w1", feedbackIssue: 9, updatedAt: 2 }));
      expect(s.entries).toHaveLength(1);
      expect(s.entries[0]?.feedbackIssue).toBe(9);
    });

    it("窓 ID の順に並べる", () => {
      const s = upsert(upsert(store(), entry({ windowId: "w2" })), entry({ windowId: "w1" }));
      expect(s.entries.map((e) => e.windowId)).toEqual(["w1", "w2"]);
    });

    it("元の索引を書き換えない", () => {
      const original = store(entry({ windowId: "w1" }));
      upsert(original, entry({ windowId: "w2" }));
      expect(original.entries).toHaveLength(1);
    });
  });
});

describe("retireCandidateComments", () => {
  describe("正常系", () => {
    it("旧保留を別状態に移し Issue 番号と窓の関連情報を保持する", () => {
      const other = entry({ windowId: "other" });
      const legacy = entry({ windowId: "legacy", feedbackIssue: 5, parentIssue: 7, branch: "feature/work", commentPending: true });
      const migrated = retireCandidateComments(store(legacy, other));
      expect(migrated.entries).toEqual([
        { windowId: "legacy", feedbackIssue: 5, parentIssue: 7, branch: "feature/work", updatedAt: legacy.updatedAt, candidateComment: "retired" },
        other,
      ]);
      expect(parseIndex(JSON.parse(JSON.stringify(migrated))).entries[0]?.candidateComment).toBe("retired");
      expect(retireCandidateComments(migrated)).toBe(migrated);
    });
  });

  describe("異常系", () => {
    it("番号不明の旧保留と移行済みを再送に回さない", () => {
      const legacy = entry({ windowId: "legacy", commentPending: true });
      expect(needsSend(legacy)).toBe(false);
      expect(needsSend(retireCandidateComments(store(legacy)).entries[0])).toBe(false);
    });
  });
});
