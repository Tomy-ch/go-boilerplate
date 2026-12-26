import { describe, expect, it } from "vitest";

import {
  collectWindows,
  MARK_ORDER,
  anomaliesOf,
  isSubstantive,
  substantiveMarks,
  parseMarkFile,
  phasesOf,
  representativeAt,
  stampCount,
  toWindow,
  totalDurationSec,
  windowClient,
  type Window,
  type MarksReader,
} from "./windows";

const windowOf = (marks: Record<string, number[]>): Window => ({ id: "w1-test", marks });

describe("MARK_ORDER", () => {
  describe("正常系", () => {
    it("窓の開始と終了で挟まれている", () => {
      expect(MARK_ORDER[0]).toBe("openedAt");
      expect(MARK_ORDER[MARK_ORDER.length - 1]).toBe("closedAt");
    });

    it("重複した名前を持たない", () => {
      expect(new Set(MARK_ORDER).size).toBe(MARK_ORDER.length);
    });
  });
});

describe("windowClient", () => {
  describe("正常系", () => {
    it("Codex の打刻が無い窓は Claude の窓とする", () => {
      expect(windowClient({ id: "w1", marks: {}, claudeSessionId: "s1" })).toBe("claude");
    });

    it.each([
      ["rollout だけ", { codexTranscript: "/tmp/rollout.jsonl" }],
      ["セッション ID だけ", { codexSessionId: "c1" }],
      ["空の rollout", { codexTranscript: "" }],
      ["Claude の打刻と混在", { codexSessionId: "c1", claudeSessionId: "s1" }],
    ])("Codex の打刻がある窓は Codex の窓とする (%s)", (_, fields) => {
      expect(windowClient({ id: "w1", marks: {}, ...fields })).toBe("codex");
    });
  });
});

describe("parseMarkFile", () => {
  describe("正常系", () => {
    it("1 行 1 epoch を打刻順に読む", () => {
      expect(parseMarkFile("100\n200\n300\n")).toEqual([100, 200, 300]);
    });

    it("後から追記された古い打刻を、時刻順に並べる", () => {
      expect(parseMarkFile("300\n100\n200\n")).toEqual([100, 200, 300]);
    });

    it("末尾に改行が無くても読む", () => {
      expect(parseMarkFile("100")).toEqual([100]);
    });

    it("前後の空白を無視する", () => {
      expect(parseMarkFile("  100  \n\t200\n")).toEqual([100, 200]);
    });
  });

  describe("異常系", () => {
    it("空ファイルは空配列になる", () => {
      expect(parseMarkFile("")).toEqual([]);
    });

    it("数値でない行を落とす", () => {
      expect(parseMarkFile("100\nnot-a-number\n200\n")).toEqual([100, 200]);
    });

    it("0 と負数を落とす", () => {
      expect(parseMarkFile("0\n-5\n100\n")).toEqual([100]);
    });

    it("小数を落とす", () => {
      expect(parseMarkFile("100.5\n200\n")).toEqual([200]);
    });
  });
});

describe("toWindow", () => {
  describe("正常系", () => {
    it("正準順序にあるマーカーを取り込む", () => {
      const w = toWindow("w1", { openedAt: "100\n", closedAt: "300\n" });
      expect(w.id).toBe("w1");
      expect(w.marks).toEqual({ openedAt: [100], closedAt: [300] });
    });

    it("同じ枝の観測をまとめ、打刻したコミットだけを保持する", () => {
      const sha = "a".repeat(40);
      const w = toWindow("w1", {
        branchObservations: `refs/heads/feature/a\t-\nrefs/heads/feature/a\t${sha}\nrefs/heads/feature/a\t${sha}\n`,
      });
      expect(w).toMatchObject({ branch: "feature/a", workCommits: [sha] });
    });
  });

  describe("異常系", () => {
    it.each([
      ["refs/heads/a\t-\nrefs/heads/b\t-\nrefs/heads/a\t-\n", "ambiguous"],
      ["refs/heads/a\t-\n-\t-\n", "ambiguous"],
      ["-\t-\n", "missing"],
      ["", "missing"],
      ["refs/heads/a\t-\n不正な行\n", "missing"],
    ])("枝が一意に取れない観測 %j は %s とする", (branchObservations, branchState) => {
      const w = toWindow("w1", { branchObservations });
      expect(w.branch).toBeUndefined();
      expect(w.branchState).toBe(branchState);
    });

    it("正準順序に無い名前を捨てる", () => {
      const w = toWindow("w1", { openedAt: "100\n", bogusAt: "200\n" });
      expect(w.marks).toEqual({ openedAt: [100] });
    });

    it("中身が空のマーカーは持たない", () => {
      const w = toWindow("w1", { openedAt: "100\n", commitAt: "\n\n" });
      expect(w.marks).toEqual({ openedAt: [100] });
    });
  });
});

describe("representativeAt", () => {
  describe("正常系", () => {
    it("最初の打刻を代表時刻にする", () => {
      expect(representativeAt(windowOf({ commitAt: [100, 200, 300] }), "commitAt")).toBe(100);
    });
  });

  describe("異常系", () => {
    it("打刻の無いマーカーは undefined になる", () => {
      expect(representativeAt(windowOf({}), "commitAt")).toBeUndefined();
    });
  });
});

describe("stampCount", () => {
  describe("正常系", () => {
    it("繰り返した打刻を数える", () => {
      expect(stampCount(windowOf({ reviewStartedAt: [100, 200] }), "reviewStartedAt")).toBe(2);
    });
  });

  describe("異常系", () => {
    it("打刻の無いマーカーは 0 になる", () => {
      expect(stampCount(windowOf({}), "reviewStartedAt")).toBe(0);
    });
  });
});

describe("phasesOf", () => {
  describe("正常系", () => {
    it("隣り合うマーカーの間に区間を張る", () => {
      const phases = phasesOf(windowOf({ openedAt: [100], implStartedAt: [150], closedAt: [400] }));
      expect(phases).toEqual([
        { from: "openedAt", to: "implStartedAt", startedAt: 100, endedAt: 150, durationSec: 50 },
        { from: "implStartedAt", to: "closedAt", startedAt: 150, endedAt: 400, durationSec: 250 },
      ]);
    });

    it("欠けたマーカーを飛ばして次の実在マーカーへ繋ぐ", () => {
      const phases = phasesOf(windowOf({ openedAt: [100], mergedAt: [500] }));
      expect(phases).toHaveLength(1);
      expect(phases[0]).toMatchObject({ from: "openedAt", to: "mergedAt", durationSec: 400 });
    });

    it("繰り返した打刻があっても最初の時刻で区間を張る", () => {
      const phases = phasesOf(windowOf({ openedAt: [100], commitAt: [200, 900] }));
      expect(phases[0]).toMatchObject({ durationSec: 100 });
    });
  });

  describe("異常系", () => {
    it("マーカーが 1 つだけなら区間は張られない", () => {
      expect(phasesOf(windowOf({ openedAt: [100] }))).toEqual([]);
    });

    it("マーカーが無ければ区間は張られない", () => {
      expect(phasesOf(windowOf({}))).toEqual([]);
    });

    it("時刻が前後していても宣言順のまま負の区間として残す", () => {
      const phases = phasesOf(windowOf({ openedAt: [500], closedAt: [100] }));
      expect(phases[0]).toMatchObject({ from: "openedAt", to: "closedAt", durationSec: -400 });
    });
  });
});

describe("anomaliesOf", () => {
  describe("正常系", () => {
    it("開始と終了が揃い時刻も順当なら何も報告しない", () => {
      expect(anomaliesOf(windowOf({ openedAt: [100], closedAt: [200] }))).toEqual([]);
    });
  });

  describe("異常系", () => {
    it("openedAt が無ければ missing-open を報告する", () => {
      const kinds = anomaliesOf(windowOf({ closedAt: [200] })).map((a) => a.kind);
      expect(kinds).toContain("missing-open");
    });

    it("closedAt が無ければ unclosed を報告する", () => {
      const kinds = anomaliesOf(windowOf({ openedAt: [100] })).map((a) => a.kind);
      expect(kinds).toContain("unclosed");
    });

    it("時刻が前後していれば out-of-order を報告する", () => {
      const anomalies = anomaliesOf(windowOf({ openedAt: [500], closedAt: [100] }));
      expect(anomalies.map((a) => a.kind)).toContain("out-of-order");
      expect(anomalies.find((a) => a.kind === "out-of-order")?.detail).toContain("openedAt");
    });

    it("マーカーが 1 つも無ければ開始と終了の両方を報告する", () => {
      const kinds = anomaliesOf(windowOf({})).map((a) => a.kind);
      expect(kinds).toEqual(["missing-open", "unclosed"]);
    });
  });
});

describe("substantiveMarks", () => {
  describe("正常系", () => {
    it("開始と終了以外の打刻を挙げる", () => {
      const w = windowOf({ openedAt: [100], commitAt: [200], closedAt: [300] });
      expect(substantiveMarks(w)).toEqual(["commitAt"]);
    });

    it("正準順序で並べる", () => {
      const w = windowOf({ reviewStartedAt: [300], implStartedAt: [200] });
      expect(substantiveMarks(w)).toEqual(["implStartedAt", "reviewStartedAt"]);
    });
  });

  describe("異常系", () => {
    it("開始と終了しか無ければ空になる", () => {
      expect(substantiveMarks(windowOf({ openedAt: [100], closedAt: [200] }))).toEqual([]);
    });

    it("打刻が無ければ空になる", () => {
      expect(substantiveMarks(windowOf({}))).toEqual([]);
    });
  });
});

describe("isSubstantive", () => {
  describe("正常系", () => {
    it("実質的な打刻があれば送るに値する", () => {
      expect(isSubstantive(windowOf({ openedAt: [100], commitAt: [150], closedAt: [200] }))).toBe(true);
    });

    it("打刻が無くても発話があれば送るに値する", () => {
      const w = windowOf({ openedAt: [100], closedAt: [200] });
      expect(isSubstantive(w, { prompts: 3, toolCalls: 0, interrupts: 0 })).toBe(true);
    });

    it("打刻が無くてもツール呼出があれば送るに値する", () => {
      const w = windowOf({ openedAt: [100], closedAt: [200] });
      expect(isSubstantive(w, { prompts: 0, toolCalls: 5, interrupts: 0 })).toBe(true);
    });

    it("発話数が未観測でもツール呼出があれば送る", () => {
      const w = windowOf({ openedAt: [100], closedAt: [200] });
      expect(isSubstantive(w, { toolCalls: 5, interrupts: 0 })).toBe(true);
    });

    it.each([
      ["中断", { interrupts: 1 }],
      ["ツールの失敗", { interrupts: 0, toolFailures: 1 }],
    ])("打刻も発話も無くても、%sだけがあれば送る", (_, activity) => {
      const w = windowOf({ openedAt: [100], closedAt: [200] });
      expect(isSubstantive(w, { prompts: 0, toolCalls: 0, ...activity })).toBe(true);
    });

    it("打刻があれば活動が 0 でも送るに値する", () => {
      const w = windowOf({ openedAt: [100], reviewStartedAt: [150], closedAt: [200] });
      expect(isSubstantive(w, { prompts: 0, toolCalls: 0, interrupts: 0 })).toBe(true);
    });
  });

  describe("異常系", () => {
    it("開いて閉じただけの窓は送らない", () => {
      const w = windowOf({ openedAt: [100], closedAt: [200] });
      expect(isSubstantive(w, { prompts: 0, toolCalls: 0, interrupts: 0 })).toBe(false);
    });

    it("活動を観測できなければ、打刻が無い窓は送らない", () => {
      expect(isSubstantive(windowOf({ openedAt: [100], closedAt: [200] }))).toBe(false);
    });

    it("打刻が 1 つも無い窓は送らない", () => {
      expect(isSubstantive(windowOf({}), { prompts: 0, toolCalls: 0, interrupts: 0 })).toBe(false);
    });
  });
});

describe("totalDurationSec", () => {
  describe("正常系", () => {
    it("開始から終了までの秒を返す", () => {
      expect(totalDurationSec(windowOf({ openedAt: [100], closedAt: [460] }))).toBe(360);
    });
  });

  describe("異常系", () => {
    it("終了が無ければ undefined を返す", () => {
      expect(totalDurationSec(windowOf({ openedAt: [100] }))).toBeUndefined();
    });

    it("開始が無ければ undefined を返す", () => {
      expect(totalDurationSec(windowOf({ closedAt: [100] }))).toBeUndefined();
    });
  });
});

const fakeReader = (
  tree: Readonly<Record<string, Readonly<Record<string, string>>>>,
  unreadable: readonly string[] = [],
): MarksReader => ({
  listWindowIds: () => Object.keys(tree),
  listFiles: (id) => Object.keys(tree[id] ?? {}),
  readFile: (id, file) => {
    if (unreadable.includes(`${id}/${file}`)) throw new Error("EACCES");
    return tree[id]?.[file] ?? "";
  },
});

describe("collectWindows", () => {
  describe("正常系", () => {
    it("打刻ファイルから窓を組み立てる", () => {
      const windows = collectWindows(fakeReader({ w1: { openedAt: "100\n", closedAt: "200\n" } }));
      expect(windows).toHaveLength(1);
      expect(representativeAt(windows[0] as Window, "openedAt")).toBe(100);
      expect(representativeAt(windows[0] as Window, "closedAt")).toBe(200);
    });

    it("窓 ID の順に並べ、実行ごとに順序が変わらないようにする", () => {
      const windows = collectWindows(fakeReader({ w3: { openedAt: "3\n" }, w1: { openedAt: "1\n" }, w2: { openedAt: "2\n" } }));
      expect(windows.map((w) => w.id)).toEqual(["w1", "w2", "w3"]);
    });

    it("Codex のログパスとログ未取得の窓を区別して取り込む", () => {
      const windows = collectWindows(
        fakeReader({
          w1: { openedAt: "100\n", codexTranscript: "/tmp/codex rollout.jsonl\n" },
          w2: { openedAt: "200\n", codexTranscript: "" },
          w3: { openedAt: "300\n" },
        }),
      );
      expect(windows.map((w) => w.codexTranscript)).toEqual(["/tmp/codex rollout.jsonl", "", undefined]);
      expect(windows[0]?.marks).toEqual({ openedAt: [100] });
    });
  });

  describe("異常系", () => {
    it("読めないファイルがあっても同じ窓の残りは取り込む", () => {
      const windows = collectWindows(fakeReader({ w1: { openedAt: "100\n", commitAt: "150\n" } }, ["w1/commitAt"]));
      expect(representativeAt(windows[0] as Window, "openedAt")).toBe(100);
      expect(representativeAt(windows[0] as Window, "commitAt")).toBeUndefined();
    });

    it("読めないファイルがあっても他の窓は落とさない", () => {
      const windows = collectWindows(
        fakeReader({ w1: { openedAt: "100\n" }, w2: { openedAt: "200\n" } }, ["w1/openedAt"]),
      );
      expect(windows).toHaveLength(2);
      expect(representativeAt(windows[1] as Window, "openedAt")).toBe(200);
    });

    it("打刻がひとつも無ければ空を返す", () => {
      expect(collectWindows(fakeReader({}))).toEqual([]);
    });
  });
});
