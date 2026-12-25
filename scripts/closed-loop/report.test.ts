import { describe, expect, it } from "vitest";

import type { SessionFacts } from "./events";
import {
  DAY_BOUNDARY_OFFSET_SEC,
  overlapsPeriod,
  resolvePeriod,
  resolveWeeklyPeriod,
  formatJstDay,
  summarizePeriod,
  uncalledSkills,
  withinPeriod,
  type Period,
  foldWindowEvents,
} from "./report";

const DAY = 86_400;
const day = (s: string) => Math.floor(Date.parse(`${s}T00:00:00Z`) / 1000) - DAY_BOUNDARY_OFFSET_SEC;

const facts = (o: Partial<SessionFacts>): SessionFacts => ({
  client: "claude",
  branches: [],
  prompts: 0,
  toolCalls: 0,
  interrupts: 0,
  compactions: 0,
  ...o,
});

const period: Period = { from: day("2026-08-10"), to: day("2026-08-17") + DAY - 1 };

describe("DAY_BOUNDARY_OFFSET_SEC", () => {
  describe("正常系", () => {
    it("運用タイムゾーン（JST）の境界になっている", () => {
      expect(DAY_BOUNDARY_OFFSET_SEC).toBe(9 * 3600);
    });
  });
});

describe("resolvePeriod", () => {
  describe("正常系", () => {
    it("指定した日が、その日の 00:00 から 23:59:59 になる", () => {
      const p = resolvePeriod("2026-08-19", "2026-08-19", day("2026-08-25"));
      const jst = (e: number) => new Date(e * 1000).toLocaleString("sv-SE", { timeZone: "Asia/Tokyo" });
      expect(jst(p.from)).toBe("2026-08-19 00:00:00");
      expect(jst(p.to)).toBe("2026-08-19 23:59:59");
    });

    it("両端を指定すればその期間になる", () => {
      const p = resolvePeriod("2026-08-01", "2026-08-07", day("2026-08-19"));
      expect(p.from).toBe(day("2026-08-01"));
      expect(p.to).toBe(day("2026-08-07") + DAY - 1);
    });

    it("to を省略すると now の日になる", () => {
      const p = resolvePeriod("2026-08-01", undefined, day("2026-08-19") + 3600);
      expect(p.to).toBe(day("2026-08-19") + DAY - 1);
    });

    it("from を省略すると to の 7 日前になる", () => {
      const p = resolvePeriod(undefined, "2026-08-19", day("2026-08-19"));
      expect(p.from).toBe(day("2026-08-12"));
    });

    it("同じ入力なら実行時刻に依らず同じ期間になる", () => {
      const a = resolvePeriod("2026-08-01", "2026-08-07", day("2026-08-19"));
      const b = resolvePeriod("2026-08-01", "2026-08-07", day("2027-01-01"));
      expect(a).toEqual(b);
    });

    it("同じ日を指定するとその 1 日になる", () => {
      const p = resolvePeriod("2026-08-05", "2026-08-05", day("2026-08-19"));
      expect(p.to - p.from).toBe(DAY - 1);
    });
  });

  describe("異常系", () => {
    it("日付の形式が違えば拒否する", () => {
      expect(() => resolvePeriod("2026/08/01", undefined, day("2026-08-19"))).toThrow("YYYY-MM-DD");
    });

    it("存在しない日付を拒否する", () => {
      expect(() => resolvePeriod("2026-13-99", undefined, day("2026-08-19"))).toThrow("解釈できない");
    });

    it("from が to より後なら拒否する", () => {
      expect(() => resolvePeriod("2026-08-20", "2026-08-01", day("2026-08-19"))).toThrow("逆転");
    });

    it("to を省略していても from が未来なら拒否する", () => {
      expect(() => resolvePeriod("2027-01-01", undefined, day("2026-08-19"))).toThrow("to=(既定)");
    });
  });
});

describe("resolveWeeklyPeriod", () => {
  describe("正常系", () => {
    it("月曜 0 時ちょうどから、前日の日曜までの週を対象にする", () => {
      expect(resolveWeeklyPeriod(undefined, undefined, day("2026-12-21"))).toEqual({
        from: day("2026-12-14"),
        to: day("2026-12-21") - 1,
      });
    });

    it("日曜の最後の秒では、終わっていないその週を対象にしない", () => {
      expect(resolveWeeklyPeriod(undefined, undefined, day("2026-12-21") - 1)).toEqual({
        from: day("2026-12-07"),
        to: day("2026-12-14") - 1,
      });
    });

    it("月曜の予定が火曜に遅れて始まっても同じ週を対象にする", () => {
      const scheduled = resolveWeeklyPeriod(undefined, undefined, day("2026-12-21") + 14 * 3600 + 15 * 60);
      const delayed = resolveWeeklyPeriod(undefined, undefined, day("2026-12-22") + 3600);
      expect(delayed).toEqual(scheduled);
    });

    it("週の途中の手動実行でも、直近に完了した月曜から日曜を対象にする", () => {
      expect(resolveWeeklyPeriod(undefined, undefined, day("2026-12-24") + 12 * 3600)).toEqual({
        from: day("2026-12-14"),
        to: day("2026-12-21") - 1,
      });
    });

    it("年をまたぐ連続した週を重複や欠落なく区切る", () => {
      const first = resolveWeeklyPeriod(undefined, undefined, day("2026-12-28"));
      const next = resolveWeeklyPeriod(undefined, undefined, day("2027-01-05"));
      expect(first.to + 1).toBe(next.from);
      expect(next).toEqual({ from: day("2026-12-28"), to: day("2027-01-04") - 1 });
    });

    it("開始日だけを指定すると、曜日に関わらず前日までを対象にする", () => {
      expect(resolveWeeklyPeriod("2026-12-16", undefined, day("2026-12-24") + 3600)).toEqual({
        from: day("2026-12-16"),
        to: day("2026-12-24") - 1,
      });
    });

    it("終了日から両端込みの7日間を再現し、明示した単日も扱える", () => {
      const now = day("2026-10-01");
      expect(resolveWeeklyPeriod(undefined, "2026-09-03", now).from).toBe(day("2026-08-28"));
      const single = resolveWeeklyPeriod("2026-09-03", "2026-09-03", now);
      expect(single).toEqual({ from: day("2026-09-03"), to: day("2026-09-04") - 1 });
    });
  });

  describe("異常系", () => {
    it("当日・未来・存在しない日・逆転した期間を拒否する", () => {
      const now = day("2026-10-01");
      expect(() => resolveWeeklyPeriod(undefined, "2026-10-01", now)).toThrow("完了済み");
      expect(() => resolveWeeklyPeriod(undefined, "2026-10-02", now)).toThrow("完了済み");
      expect(() => resolveWeeklyPeriod(undefined, "2026-02-30", now)).toThrow("解釈できない");
      expect(() => resolveWeeklyPeriod("2026-09-04", "2026-09-03", now)).toThrow("逆転");
      expect(() => resolveWeeklyPeriod("2026-10-01", undefined, now)).toThrow("逆転");
    });
  });
});

describe("formatJstDay", () => {
  describe("正常系", () => {
    it("UTC では前日になる JST 0時も同じ暦日で表示する", () => {
      expect(formatJstDay(day("2026-09-04") - 1)).toBe("2026-09-03");
      expect(formatJstDay(day("2026-09-04"))).toBe("2026-09-04");
    });
  });
});

describe("withinPeriod", () => {
  describe("正常系", () => {
    it("期間の内側を含む", () => {
      expect(withinPeriod(day("2026-08-12"), period)).toBe(true);
    });

    it("始端ちょうどを含む", () => {
      expect(withinPeriod(period.from, period)).toBe(true);
    });

    it("終端ちょうどを含む", () => {
      expect(withinPeriod(period.to, period)).toBe(true);
    });
  });

  describe("異常系", () => {
    it("始端の 1 秒前を外す", () => {
      expect(withinPeriod(period.from - 1, period)).toBe(false);
    });

    it("終端の 1 秒後を外す", () => {
      expect(withinPeriod(period.to + 1, period)).toBe(false);
    });
  });
});

describe("overlapsPeriod", () => {
  describe("正常系", () => {
    it("期間に完全に収まるセッションを含む", () => {
      expect(overlapsPeriod(facts({ startedAt: day("2026-08-12"), endedAt: day("2026-08-13") }), period)).toBe(true);
    });

    it("期間の前から始まり中で終わるセッションを含む", () => {
      expect(overlapsPeriod(facts({ startedAt: day("2026-08-01"), endedAt: day("2026-08-11") }), period)).toBe(true);
    });

    it("期間の中で始まり後で終わるセッションを含む", () => {
      expect(overlapsPeriod(facts({ startedAt: day("2026-08-16"), endedAt: day("2026-08-25") }), period)).toBe(true);
    });

    // 契約は「from を含み to を含む」。ちょうど境界のケースが無いと、<= を < に
    // 変えるミューテーションを既存ケースが 1 つも検出できない（実測で確認済み）。
    it("期間の終端ちょうどに終わるセッションを含む", () => {
      expect(overlapsPeriod(facts({ startedAt: period.to, endedAt: period.to }), period)).toBe(true);
    });

    it("期間の始端ちょうどに始まるセッションを含む", () => {
      expect(overlapsPeriod(facts({ startedAt: period.from, endedAt: period.from }), period)).toBe(true);
    });

    it("期間全体を覆うセッションを含む", () => {
      expect(overlapsPeriod(facts({ startedAt: day("2026-08-01"), endedAt: day("2026-08-25") }), period)).toBe(true);
    });
  });

  describe("異常系", () => {
    it("期間より前に終わったセッションを外す", () => {
      expect(overlapsPeriod(facts({ startedAt: day("2026-08-01"), endedAt: day("2026-08-02") }), period)).toBe(false);
    });

    it("終端の 1 秒後に始まるセッションを外す", () => {
      expect(overlapsPeriod(facts({ startedAt: period.to + 1, endedAt: period.to + 2 }), period)).toBe(false);
    });

    it("始端の 1 秒前に終わるセッションを外す", () => {
      expect(overlapsPeriod(facts({ startedAt: period.from - 2, endedAt: period.from - 1 }), period)).toBe(false);
    });

    it("期間より後に始まるセッションを外す", () => {
      expect(overlapsPeriod(facts({ startedAt: day("2026-08-20"), endedAt: day("2026-08-21") }), period)).toBe(false);
    });

    it("開始時刻の無いセッションを外す", () => {
      expect(overlapsPeriod(facts({ endedAt: day("2026-08-12") }), period)).toBe(false);
    });

    it("終了時刻の無いセッションを外す", () => {
      expect(overlapsPeriod(facts({ startedAt: day("2026-08-12") }), period)).toBe(false);
    });
  });
});

describe("summarizePeriod", () => {
  const inside = { startedAt: day("2026-08-12"), endedAt: day("2026-08-13") };

  describe("正常系", () => {
    it("期間内のセッションだけを畳む", () => {
      const s = summarizePeriod(
        [facts({ ...inside, prompts: 3 }), facts({ startedAt: day("2026-08-01"), endedAt: day("2026-08-02"), prompts: 99 })],
        period,
      );
      expect(s.sessions).toBe(1);
      expect(s.prompts).toBe(3);
    });

    it("クライアント別に数える", () => {
      const s = summarizePeriod([facts(inside), facts({ ...inside, client: "codex" })], period);
      expect(s.byClient).toEqual({ claude: 1, codex: 1 });
    });

    it("スキル呼出を合算する", () => {
      const s = summarizePeriod(
        [facts({ ...inside, skillCalls: { commit: 2 } }), facts({ ...inside, skillCalls: { commit: 1, "submit-pr": 4 } })],
        period,
      );
      expect(s.skillCalls).toEqual({ commit: 3, "submit-pr": 4 });
    });

    it("失敗率をツール呼出数に対して出す", () => {
      const s = summarizePeriod([facts({ ...inside, toolCalls: 10, toolFailures: 2 })], period);
      expect(s.toolFailureRate).toBeCloseTo(0.2);
    });

    it("ブランチを重複なく並べる", () => {
      const s = summarizePeriod([facts({ ...inside, branches: ["b", "a"] }), facts({ ...inside, branches: ["a"] })], period);
      expect(s.branches).toEqual(["a", "b"]);
    });
  });

  describe("異常系", () => {
    it("発話未観測のセッションが含まれる期間は観測済みの件数だけを総数として返さない", () => {
      const s = summarizePeriod(
        [facts({ ...inside, prompts: 7 }), facts({ ...inside, client: "codex", prompts: undefined, toolCalls: 5 })],
        period,
      );
      expect(s.prompts).toBeUndefined();
      expect(s.toolCalls).toBe(5);
    });

    it("観測できたセッションが無ければ失敗数は undefined になる", () => {
      const s = summarizePeriod([facts({ ...inside, client: "codex", toolCalls: 5 })], period);
      expect(s.toolFailures).toBeUndefined();
      expect(s.toolFailureRate).toBeUndefined();
    });

    it("観測できたセッションが無ければスキル呼出は undefined になる", () => {
      const s = summarizePeriod([facts({ ...inside, client: "codex" })], period);
      expect(s.skillCalls).toBeUndefined();
    });

    it("観測はできたが 0 件なら 0 として残る", () => {
      const s = summarizePeriod([facts({ ...inside, skillCalls: {}, toolCalls: 3, toolFailures: 0 })], period);
      expect(s.skillCalls).toEqual({});
      expect(s.toolFailures).toBe(0);
    });

    it("ツール呼出が 0 なら失敗率は出さない", () => {
      const s = summarizePeriod([facts({ ...inside, toolCalls: 0, toolFailures: 0 })], period);
      expect(s.toolFailureRate).toBeUndefined();
    });

    it("該当するセッションが無くても壊れない", () => {
      const s = summarizePeriod([], period);
      expect(s).toMatchObject({ sessions: 0, prompts: 0, branches: [] });
    });
  });
});

describe("uncalledSkills", () => {
  const inside = { startedAt: day("2026-08-12"), endedAt: day("2026-08-13") };

  describe("正常系", () => {
    it("呼ばれなかった宣言済みスキルを挙げる", () => {
      const s = summarizePeriod([facts({ ...inside, skillCalls: { commit: 1 } })], period);
      expect(uncalledSkills(["commit", "tool-map", "arch-check"], s)).toEqual(["arch-check", "tool-map"]);
    });

    it("すべて呼ばれていれば空になる", () => {
      const s = summarizePeriod([facts({ ...inside, skillCalls: { commit: 1 } })], period);
      expect(uncalledSkills(["commit"], s)).toEqual([]);
    });
  });

  describe("異常系", () => {
    it("スキル呼出を観測できない期間では候補を出さない", () => {
      const s = summarizePeriod([facts({ ...inside, client: "codex" })], period);
      expect(uncalledSkills(["commit", "tool-map"], s)).toEqual([]);
    });
  });
});

describe("foldWindowEvents", () => {
  const line = (o: Record<string, unknown>) => JSON.stringify(o);
  const claude = (at: number, sid: string) =>
    line({
      type: "user",
      timestamp: new Date(at * 1000).toISOString(),
      sessionId: sid,
      message: { role: "user", content: "本文" },
    });

  describe("正常系", () => {
    it("期間に落ちるイベントだけを畳む", () => {
      const contents = [`${claude(150, "s1")}\n${claude(900, "s1")}`];
      const out = foldWindowEvents(contents, { from: 100, to: 200 });
      expect(out.facts.prompts).toBe(1);
    });

    it("セッションを重複なく数える", () => {
      const contents = [`${claude(150, "s1")}\n${claude(160, "s1")}\n${claude(170, "s2")}`];
      expect(foldWindowEvents(contents, { from: 100, to: 200 }).sessions).toBe(2);
    });

    it("複数ファイルを 1 つの窓として畳む", () => {
      const out = foldWindowEvents([claude(150, "s1"), claude(160, "s2")], { from: 100, to: 200 });
      expect(out.events).toHaveLength(2);
    });

    it("Codex のログだけを窓の期間内に絞り、識別子のないイベントを同じセッションに数える", () => {
      const prompt = (at: number) =>
        line({
          type: "event_msg",
          timestamp: new Date(at * 1000).toISOString(),
          payload: { type: "user_message" },
        });
      const failure = line({
        type: "response_item",
        timestamp: new Date(160 * 1000).toISOString(),
        payload: { type: "function_call_output", output: "Script failed" },
      });
      const contents = [[prompt(150), prompt(151), failure, prompt(900)].join("\n"), claude(155, "s1")];
      const result = foldWindowEvents(contents, { from: 100, to: 200 }, "codex");
      expect(result.sessions).toBe(1);
      expect(result.facts.prompts).toBe(2);
      expect(result.facts.toolFailures).toBe(1);
      expect(result.facts.skillCalls).toBeUndefined();
    });
  });

  describe("異常系", () => {
    it("Codex のユーザー役の項目だけでは発話数を確定しない", () => {
      const timestamp = new Date(150 * 1000).toISOString();
      const message = line({
        type: "response_item",
        timestamp,
        payload: {
          type: "message",
          role: "user",
          content: [{ type: "input_text", text: "<environment_context>環境情報</environment_context>" }],
        },
      });
      const tool = line({ type: "response_item", timestamp, payload: { type: "function_call", name: "exec" } });
      const { facts: observed } = foldWindowEvents([`${message}\n${tool}`], { from: 100, to: 200 }, "codex");
      expect(observed.prompts).toBeUndefined();
      expect(observed.toolCalls).toBe(1);
    });

    it("解析できない行を飛ばして続ける", () => {
      const contents = [`壊れた行\n${claude(150, "s1")}`];
      expect(foldWindowEvents(contents, { from: 100, to: 200 }).facts.prompts).toBe(1);
    });

    it("期間に落ちるイベントが無ければ 0 件になる", () => {
      const out = foldWindowEvents([claude(900, "s1")], { from: 100, to: 200 });
      expect(out.events).toEqual([]);
      expect(out.sessions).toBe(0);
    });

    it("セッション ID を持たないイベントはセッション数に数えない", () => {
      const noSid = JSON.stringify({
        type: "user",
        timestamp: new Date(150 * 1000).toISOString(),
        message: { role: "user", content: "本文" },
      });
      const out = foldWindowEvents([noSid], { from: 100, to: 200 });
      expect(out.events).toHaveLength(1);
      expect(out.sessions).toBe(0);
    });

    it("中身が無ければ空を返す", () => {
      expect(foldWindowEvents([], { from: 100, to: 200 }).events).toEqual([]);
    });
  });
});
