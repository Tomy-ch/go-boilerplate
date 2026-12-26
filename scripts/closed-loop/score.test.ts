import { describe, expect, it } from "vitest";

import type { Observation } from "./issue";
import {
  DEFAULT_WEIGHTS,
  FINDING_KINDS,
  KIND_LABEL_PREFIX,
  kindLabels,
  labelsToKinds,
  clusterIssues,
  clusterKeys,
  closureOf,
  closureSummary,
  failureRate,
  mergeWaitSec,
  reevaluations,
  requireCloseReasons,
  waitDominated,
  REEVALUATION_DAYS,
  UNCLASSIFIED,
  type FeedbackIssue,
  type FindingKind,
} from "./score";

const obs = (o: Partial<Observation> = {}): Observation => ({
  windowId: "w1",
  client: "claude",
  phases: [],
  ...o,
});

const issue = (number: number, kinds: FindingKind[], o: Partial<Observation> = {}): FeedbackIssue => ({
  number,
  kinds,
  observation: obs(o),
});

describe("DEFAULT_WEIGHTS", () => {
  describe("正常系", () => {
    it("再発を最も重く見る", () => {
      const w = DEFAULT_WEIGHTS;
      expect(w.recurrence).toBeGreaterThan(w.humanIntervention);
      expect(w.humanIntervention).toBeGreaterThan(w.impact);
      expect(w.impact).toBeGreaterThan(w.frequency);
    });
  });
});

describe("KIND_LABEL_PREFIX", () => {
  describe("正常系", () => {
    it("ラベルの名前空間と一致している", () => {
      expect(KIND_LABEL_PREFIX).toBe("feedback/");
    });
  });
});

describe("FINDING_KINDS", () => {
  describe("正常系", () => {
    it("重複した分類を持たない", () => {
      expect(new Set(FINDING_KINDS).size).toBe(FINDING_KINDS.length);
    });
  });
});

describe("kindLabels", () => {
  describe("正常系", () => {
    it("付けたラベルから全分類を読み返せる", () => {
      expect(kindLabels(["skill"])).toEqual(["feedback/skill"]);
      expect(labelsToKinds(kindLabels(FINDING_KINDS))).toEqual([...FINDING_KINDS]);
    });
  });
});

describe("labelsToKinds", () => {
  describe("正常系", () => {
    it("接頭辞を外して分類を取り出す", () => {
      expect(labelsToKinds(["feedback/skill", "feedback/ci"])).toEqual(["skill", "ci"]);
    });

    it("宣言されている全分類を取り出せる", () => {
      const labels = FINDING_KINDS.map((k) => `${KIND_LABEL_PREFIX}${k}`);
      expect(labelsToKinds(labels)).toEqual([...FINDING_KINDS]);
    });
  });

  describe("異常系", () => {
    it("接頭辞の無いラベルを捨てる", () => {
      expect(labelsToKinds(["feedback", "bug", "feedback/skill"])).toEqual(["skill"]);
    });

    it("知らない分類を捨てる", () => {
      expect(labelsToKinds(["feedback/unknown-kind"])).toEqual([]);
    });

    it("ラベルが無ければ空になる", () => {
      expect(labelsToKinds([])).toEqual([]);
    });
  });
});

describe("failureRate", () => {
  describe("正常系", () => {
    it("呼出数に対する失敗の割合を返す", () => {
      expect(failureRate(obs({ toolCalls: 200, toolFailures: 20 }))).toBeCloseTo(0.1);
    });

    it("規模の違う窓を比較できる", () => {
      const big = failureRate(obs({ toolCalls: 10_000, toolFailures: 100 })) as number;
      const small = failureRate(obs({ toolCalls: 200, toolFailures: 20 })) as number;
      expect(small).toBeGreaterThan(big);
    });
  });

  describe("異常系", () => {
    it("呼出が観測できなければ undefined を返す", () => {
      expect(failureRate(obs({ toolFailures: 5 }))).toBeUndefined();
    });

    it("失敗が観測できなければ undefined を返す", () => {
      expect(failureRate(obs({ toolCalls: 100 }))).toBeUndefined();
    });

    it("呼出が 0 なら undefined を返す", () => {
      expect(failureRate(obs({ toolCalls: 0, toolFailures: 0 }))).toBeUndefined();
    });
  });
});

describe("mergeWaitSec", () => {
  describe("正常系", () => {
    it("GitHub の作成から merge までを秒で返す", () => {
      expect(mergeWaitSec({ pullRequest: { createdAt: 100, mergedAt: 3700 } })).toBe(3600);
    });
  });

  describe("異常系", () => {
    it("PR が定まらないか merge されていなければ undefined を返す", () => {
      expect(mergeWaitSec({})).toBeUndefined();
      expect(mergeWaitSec({ pullRequest: { createdAt: 100 } })).toBeUndefined();
    });
  });
});

describe("clusterKeys", () => {
  describe("正常系", () => {
    it("分類ごとに 1 つの鍵を返す", () => {
      expect(clusterKeys(issue(1, ["tooling", "ci"]))).toEqual(["tooling", "ci"]);
    });
  });

  describe("異常系", () => {
    it("分類が無ければ unclassified にまとめる", () => {
      expect(clusterKeys(issue(1, []))).toEqual(["unclassified"]);
    });
  });
});

describe("clusterIssues", () => {
  describe("正常系", () => {
    it("同じ鍵の Issue をまとめる", () => {
      const clusters = clusterIssues([issue(1, ["skill"]), issue(2, ["skill"]), issue(3, ["ci"])]);
      expect(clusters).toHaveLength(2);
      expect(clusters.find((c) => c.key === "skill")?.issues).toEqual([1, 2]);
    });

    it("分類が複数ある Issue は、それぞれのまとまりで数える", () => {
      const clusters = clusterIssues([issue(1, ["skill", "ci"], { toolFailures: 3 }), issue(2, ["ci"])]);
      expect(clusters.map(({ key, issues, impact, isRecurring }) => ({ key, issues, impact, isRecurring }))).toEqual([
        { key: "ci", issues: [1, 2], impact: 3, isRecurring: true },
        { key: "skill", issues: [1], impact: 3, isRecurring: false },
      ]);
    });

    it("複数の Issue に跨れば反復事象になる", () => {
      const [c] = clusterIssues([issue(1, ["skill"]), issue(2, ["skill"])]);
      expect(c?.isRecurring).toBe(true);
      expect(c?.recurrence).toBe(1);
    });

    it("未分類は件数と影響を維持し、反復点を加えない", () => {
      const clusters = clusterIssues([
        issue(1, [], { toolFailures: 1 }),
        issue(2, []),
        issue(3, ["skill"]),
        issue(4, ["skill"]),
      ]);
      expect(clusters.find((c) => c.key === UNCLASSIFIED)).toMatchObject({
        frequency: 2,
        impact: 1,
        issues: [1, 2],
        isRecurring: false,
        recurrence: 0,
        score: 2 * DEFAULT_WEIGHTS.frequency + DEFAULT_WEIGHTS.impact,
      });
      expect(clusters.find((c) => c.key === "skill")?.isRecurring).toBe(true);
    });

    it("影響と人間の介入を合算する", () => {
      const [c] = clusterIssues([
        issue(1, ["skill"], { toolFailures: 10, interrupts: 2 }),
        issue(2, ["skill"], { toolFailures: 5, interrupts: 3 }),
      ]);
      expect(c?.impact).toBe(15);
      expect(c?.humanIntervention).toBe(5);
    });

    it("スコアの降順に並べる", () => {
      const clusters = clusterIssues([
        issue(1, ["skill"], { interrupts: 100 }),
        issue(2, ["ci"], { interrupts: 1 }),
      ]);
      expect(clusters[0]?.key).toBe("skill");
    });

    it("重みを差し替えられる", () => {
      const only = { frequency: 1, impact: 0, humanIntervention: 0, recurrence: 0 };
      const [c] = clusterIssues([issue(1, ["skill"], { toolFailures: 999 })], only);
      expect(c?.score).toBe(1);
    });

    it("スコアが同じなら鍵の順に並べる", () => {
      const clusters = clusterIssues([issue(2, ["skill"]), issue(1, ["ci"])]);
      expect(clusters.map((c) => c.key)).toEqual(["ci", "skill"]);
    });
  });

  describe("異常系", () => {
    it("単発は反復事象にしない", () => {
      const [c] = clusterIssues([issue(1, ["skill"])]);
      expect(c?.isRecurring).toBe(false);
      expect(c?.recurrence).toBe(0);
    });

    it("観測できていない項目を 0 として扱う", () => {
      const [c] = clusterIssues([issue(1, ["skill"])]);
      expect(c?.impact).toBe(0);
      expect(c?.humanIntervention).toBe(0);
    });

    it("Issue が無ければ空になる", () => {
      expect(clusterIssues([])).toEqual([]);
    });
  });
});

describe("waitDominated", () => {
  const waited = (number: number, sec: number | undefined, phases: Observation["phases"]): FeedbackIssue => ({
    ...issue(number, [], { phases }),
    pullRequest: { createdAt: 1000, mergedAt: sec === undefined ? undefined : 1000 + sec },
  });
  const worked = (sec: number) => [{ from: "openedAt", to: "prOpenedAt", sec }];

  describe("正常系", () => {
    it("待ち時間が実装時間を上回る Issue を番号の順に挙げる", () => {
      expect(waitDominated([waited(9, 5000, worked(100)), waited(2, 5000, worked(100))])).toEqual([2, 9]);
    });

    it("PR 作成前の区間だけを実装時間に数える", () => {
      const phases = [
        { from: "openedAt", to: "commitAt", sec: 420 },
        { from: "commitAt", to: "prOpenedAt", sec: 180 },
        { from: "prOpenedAt", to: "mergedAt", sec: 1800 },
        { from: "mergedAt", to: "closedAt", sec: 3600 },
      ];
      expect(waitDominated([waited(1, 1800, phases)])).toEqual([1]);
    });

    it("手元の打刻の待ちではなく GitHub の待ちを使う", () => {
      const phases = [...worked(100), { from: "prOpenedAt", to: "mergedAt", sec: 5000 }];
      expect(waitDominated([waited(1, 50, phases), issue(2, [], { phases })])).toEqual([]);
    });
  });

  describe("異常系", () => {
    it("実装時間以下の待ちは挙げない（上回るときだけ）", () => {
      expect(waitDominated([waited(1, 100, worked(5000)), waited(2, 100, worked(100))])).toEqual([]);
    });

    it("merge されていなければ挙げない", () => {
      expect(waitDominated([waited(1, undefined, worked(10))])).toEqual([]);
    });

    it("PR 作成前の作業時間が欠測なら挙げない", () => {
      expect(waitDominated([waited(1, 1800, [{ from: "mergedAt", to: "closedAt", sec: 300 }])])).toEqual([]);
    });

    it("負の区間を実装時間に数えない", () => {
      expect(waitDominated([waited(1, 100, worked(-500))])).toEqual([1]);
    });
  });
});

const DAY = 86_400;

const tracked = (
  number: number,
  kinds: FindingKind[],
  t: { createdAt?: number; resolvedAt?: number; closeReason?: string },
): FeedbackIssue => ({
  number,
  kinds,
  observation: obs(),
  ...t,
});

describe("UNCLASSIFIED", () => {
  describe("正常系", () => {
    it("clusterKeys が分類なしに返す鍵と一致する", () => {
      expect(clusterKeys(issue(1, []))).toEqual([UNCLASSIFIED]);
    });
  });
});

describe("REEVALUATION_DAYS", () => {
  describe("正常系", () => {
    it("日数として扱える整数である", () => {
      expect(Number.isInteger(REEVALUATION_DAYS)).toBe(true);
      expect(REEVALUATION_DAYS).toBeGreaterThan(0);
    });

    it("この日数がそのまま due の境界になる", () => {
      const at = 100 + REEVALUATION_DAYS * DAY;
      expect(reevaluations([tracked(1, ["skill"], { resolvedAt: 100, closeReason: "completed" })], at)[0]?.due).toBe(true);
      expect(reevaluations([tracked(1, ["skill"], { resolvedAt: 100, closeReason: "completed" })], at - 1)[0]?.due).toBe(false);
    });
  });
});

const integrated = { number: 100, sources: [1], kinds: ["skill" as const], resolvedAt: 100, closeReason: "completed" };

describe("closureOf", () => {
  describe("正常系", () => {
    it("閉じた Issue の時刻と理由を返す", () => {
      expect(closureOf({ state: "closed", closedAt: 100, stateReason: "completed" }))
        .toEqual({ resolvedAt: 100, closeReason: "completed" });
    });

    it("再び開いた Issue は、以前に閉じた時刻と理由が残っていても閉じたものにしない", () => {
      expect(closureOf({ state: "open", closedAt: 100, stateReason: "reopened" })).toEqual({});
    });
  });

  describe("異常系", () => {
    it("理由が無ければ completed とみなさない", () => {
      expect(closureOf({ state: "closed", closedAt: 100, stateReason: null }).closeReason).toBeUndefined();
    });
  });
});

describe("requireCloseReasons", () => {
  describe("正常系", () => {
    it("開いている Issue と、理由のある閉じた Issue を通す", () => {
      expect(() => requireCloseReasons([
        { number: 1, state: "open", stateReason: null },
        { number: 2, state: "closed", closedAt: 100, stateReason: "duplicate" },
      ])).not.toThrow();
    });
  });

  describe("異常系", () => {
    it("理由の無い閉じた Issue を、すべて番号で挙げて失敗する", () => {
      const closed = (number: number) => ({ number, state: "closed", closedAt: 100, stateReason: null });
      expect(() => requireCloseReasons([closed(3), closed(5)])).toThrow("閉じた理由の無い Issue があります: #3 #5");
    });
  });
});

describe("closureSummary", () => {
  describe("正常系", () => {
    it("完了と、ほかの理由で閉じたものを分けて数える", () => {
      const issues = [
        tracked(1, ["skill"], { createdAt: 10, resolvedAt: 50, closeReason: "duplicate" }),
        tracked(2, ["ci"], { createdAt: 10, resolvedAt: 60, closeReason: "completed" }),
        tracked(3, ["ci"], { createdAt: 10, resolvedAt: 60, closeReason: "duplicate" }),
        tracked(4, ["ci"], { createdAt: 10 }),
      ];
      expect(closureSummary(issues, 200, [integrated, { ...integrated, number: 101, closeReason: "not_planned" }])).toEqual({
        completed: 2, incomparable: [], otherwise: { duplicate: 2, not_planned: 1 },
      });
    });

    it("集計終端の秒に閉じたものは含め、それより後は数えない", () => {
      const issues = [
        tracked(1, ["skill"], { resolvedAt: 200, closeReason: "completed" }),
        tracked(2, ["skill"], { resolvedAt: 201, closeReason: "completed" }),
        tracked(3, ["skill"], { resolvedAt: 200, closeReason: "duplicate" }),
        tracked(4, ["skill"], { resolvedAt: 201, closeReason: "duplicate" }),
      ];
      expect(closureSummary(issues, 200)).toEqual({ completed: 1, incomparable: [], otherwise: { duplicate: 1 } });
    });
  });

  describe("異常系", () => {
    it("分類が無いか、元の観測が裏付けない完了を、比べられないものとして番号の順に挙げる", () => {
      const issues = [
        tracked(1, ["skill"], { createdAt: 10 }),
        tracked(9, [], { createdAt: 10, resolvedAt: 50, closeReason: "completed" }),
        tracked(8, ["ci"], { createdAt: 101 }),
      ];
      const integrations = [
        integrated,
        { ...integrated, number: 104, kinds: ["ci" as const] },
        { ...integrated, number: 103, sources: [8], kinds: ["ci" as const] },
        { ...integrated, number: 102, sources: [999] },
        { ...integrated, number: 101, kinds: [] },
      ];
      expect(closureSummary(issues, 200, integrations)).toEqual({
        completed: 6, incomparable: [9, 101, 102, 103, 104], otherwise: {},
      });
    });
  });
});

describe("reevaluations", () => {
  describe("正常系", () => {
    it("統合先の完了を、元の観測が裏付ける分類ごとの着地にする", () => {
      const issues = [tracked(1, ["skill", "ci"], { createdAt: 10 }), tracked(2, ["ci"], { createdAt: 150 })];
      const r = reevaluations(issues, 200, [{ ...integrated, kinds: ["skill", "ci", "tooling"] }]);
      expect(r.map(({ key, landedIssue, recurred }) => ({ key, landedIssue, recurred }))).toEqual([
        { key: "ci", landedIssue: 100, recurred: [2] },
        { key: "skill", landedIssue: 100, recurred: [] },
      ]);
    });

    it("分類ごとに最新の完了を着地にし、同時刻なら若い番号を採る", () => {
      const issues = [tracked(1, ["skill"], { createdAt: 10, resolvedAt: 50, closeReason: "completed" })];
      const landed = (integrations: (typeof integrated)[]) => reevaluations(issues, 200, integrations)[0]?.landedIssue;
      expect(landed([integrated])).toBe(100);
      expect(landed([{ ...integrated, resolvedAt: 40 }])).toBe(1);
      expect(landed([{ ...integrated, number: 101 }, integrated, { ...integrated, number: 103 }])).toBe(100);
    });

    it("着地から 14 日ちょうどまでと、それより後の再発を分ける", () => {
      const end = 100 + REEVALUATION_DAYS * DAY;
      const issues = [
        tracked(1, ["skill"], { createdAt: 10, resolvedAt: 100, closeReason: "completed" }),
        tracked(2, ["skill"], { createdAt: end }),
        tracked(3, ["skill"], { createdAt: end + 1 }),
        tracked(4, ["skill"], { createdAt: end + 3 }),
      ];
      expect(reevaluations(issues, end + 2)).toEqual([
        { key: "skill", landedIssue: 1, landedAt: 100, recurred: [2], recurredLater: [3], due: true },
      ]);
    });

    it("重複で閉じた観測も再発に数える", () => {
      const issues = [
        tracked(1, ["skill"], { createdAt: 10, resolvedAt: 100, closeReason: "completed" }),
        tracked(2, ["skill"], { createdAt: 150, resolvedAt: 160, closeReason: "duplicate" }),
      ];
      expect(reevaluations(issues, 200)[0]?.recurred).toEqual([2]);
    });

    it("completed として閉じた Issue を着地として扱う", () => {
      const r = reevaluations([tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" })], 100 + REEVALUATION_DAYS * DAY);
      expect(r).toHaveLength(1);
      expect(r[0]?.landedIssue).toBe(1);
      expect(r[0]?.landedAt).toBe(100);
    });

    it("着地後に作られた同じ鍵の Issue を再発として挙げる", () => {
      const r = reevaluations(
        [tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" }), tracked(2, ["skill"], { createdAt: 200 })],
        1_000_000,
      );
      expect(r[0]?.recurred).toEqual([2]);
    });

    it("同じ鍵で複数閉じていれば最後の 1 件を着地とする", () => {
      const r = reevaluations(
        [
          tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" }),
          tracked(2, ["skill"], { createdAt: 50, resolvedAt: 300, closeReason: "completed" }),
        ],
        1_000_000,
      );
      expect(r[0]?.landedIssue).toBe(2);
    });

    it("再計測の基準日より後の完了と再発を除き、境界の観測は含める", () => {
      const r = reevaluations(
        [
          tracked(1, ["skill"], { createdAt: 10, resolvedAt: 100, closeReason: "completed" }),
          tracked(2, ["skill"], { createdAt: 30, resolvedAt: 301, closeReason: "completed" }),
          tracked(3, ["skill"], { createdAt: 300 }),
          tracked(4, ["skill"], { createdAt: 301 }),
          tracked(5, ["ci"], { createdAt: 10, resolvedAt: 300, closeReason: "completed" }),
        ],
        300,
      );
      expect(r.map(({ landedIssue, recurred }) => ({ landedIssue, recurred }))).toEqual([
        { landedIssue: 1, recurred: [3] },
        { landedIssue: 5, recurred: [] },
      ]);
    });

    it("再発が多い鍵を先に並べる", () => {
      const r = reevaluations(
        [
          tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" }),
          tracked(2, ["ci"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" }),
          tracked(3, ["ci"], { createdAt: 200 }),
          tracked(4, ["ci"], { createdAt: 300 }),
        ],
        1_000_000,
      );
      expect(r[0]?.key).toBe("ci");
    });

    it("再発の数が同じなら鍵の順に並べ、実行ごとに順序が変わらないようにする", () => {
      const r = reevaluations([tracked(1, ["skill"], { resolvedAt: 100, closeReason: "completed" }), tracked(2, ["ci"], { resolvedAt: 100, closeReason: "completed" })], 1_000_000);
      expect(r.map((x) => x.key)).toEqual(["ci", "skill"]);
    });

    it("着地と同じ秒に作られた Issue は再発に数えない", () => {
      const r = reevaluations(
        [tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" }), tracked(2, ["skill"], { createdAt: 100 })],
        1_000_000,
      );
      expect(r[0]?.recurred).toEqual([]);
    });

    it("再発の境界は含まず、判定期の境界は含む（非対称を同じ入力で固定する）", () => {
      const r = reevaluations(
        [tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" }), tracked(2, ["skill"], { createdAt: 100 })],
        100 + REEVALUATION_DAYS * DAY,
      );
      expect(r[0]?.recurred).toEqual([]);
      expect(r[0]?.due).toBe(true);
    });

    it("判定の時期が来ていれば due を立てる", () => {
      const at = 100 + REEVALUATION_DAYS * DAY;
      expect(reevaluations([tracked(1, ["skill"], { resolvedAt: 100, closeReason: "completed" })], at)[0]?.due).toBe(true);
    });
  });

  describe("異常系", () => {
    it("閉じた Issue が無い鍵は挙げない", () => {
      expect(reevaluations([tracked(1, ["skill"], { createdAt: 0 })], 1_000_000)).toEqual([]);
    });

    it("畳まれて閉じた Issue は着地に数えない", () => {
      const r = reevaluations([tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "duplicate" })], 1_000_000);
      expect(r).toEqual([]);
    });

    it("分類なしは測り直しの対象にしない", () => {
      expect(reevaluations([tracked(1, [], { createdAt: 0, resolvedAt: 100, closeReason: "completed" })], 1_000_000)).toEqual([]);
    });

    it("着地より前に作られた Issue は再発に数えない", () => {
      const r = reevaluations(
        [tracked(1, ["skill"], { createdAt: 500, resolvedAt: 600, closeReason: "completed" }), tracked(2, ["skill"], { createdAt: 100 })],
        1_000_000,
      );
      expect(r[0]?.recurred).toEqual([]);
    });

    it("作成時刻が観測できない Issue は再発に数えない", () => {
      const r = reevaluations(
        [tracked(1, ["skill"], { createdAt: 0, resolvedAt: 100, closeReason: "completed" }), tracked(2, ["skill"], {})],
        1_000_000,
      );
      expect(r[0]?.recurred).toEqual([]);
    });

    it("14 日経つ前は due を立てない", () => {
      const at = 100 + REEVALUATION_DAYS * DAY - 1;
      expect(reevaluations([tracked(1, ["skill"], { resolvedAt: 100, closeReason: "completed" })], at)[0]?.due).toBe(false);
    });
  });
});
