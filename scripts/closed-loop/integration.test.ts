import { describe, expect, it } from "vitest";

import { IMPROVEMENT_SECTION, type Observation } from "./issue";
import {
  hasFinding,
  buildConcernPrompt,
  integrationSourceNumbers,
  parseConcerns,
  renderIntegrationBody,
  renderRollupComment,
  rollupDestinations,
  rollupTargets,
  INTEGRATION_LABEL,
  ROLLED_UP_REASON,
  type Concern,
  type RollupSource,
} from "./integration";

const obs = (o: Partial<Observation> = {}): Observation => ({
  windowId: "w1",
  client: "claude",
  phases: [],
  ...o,
});

const src = (number: number, sections: Record<string, string>, o: Partial<Observation> = {}): RollupSource => ({
  number,
  kinds: ["skill"],
  observation: obs(o),
  sections,
});

const known = (...numbers: number[]) => numbers.map((number) => ({ number, kinds: ["skill" as const] }));

const withImprovement = (number: number, text: string) => src(number, { [IMPROVEMENT_SECTION]: text });

describe("INTEGRATION_LABEL", () => {
  describe("正常系", () => {
    it("観測側の feedback ラベルと混ざらない名前である", () => {
      expect(INTEGRATION_LABEL).not.toBe("feedback");
      expect(INTEGRATION_LABEL.startsWith("feedback/")).toBe(false);
    });
  });
});

describe("ROLLED_UP_REASON", () => {
  describe("正常系", () => {
    it("着地を表す completed とは別の理由である", () => {
      expect(ROLLED_UP_REASON).not.toBe("completed");
    });
  });
});

describe("integrationSourceNumbers", () => {
  describe("正常系", () => {
    it("統合本文末尾の根拠リストだけを読み取る", () => {
      const rendered = renderIntegrationBody({ title: "確認", body: "## 根拠\n- #8", sources: [9, 10], kinds: [] });
      const body = `${rendered}\n\n## 対応方針\n- #11`.replaceAll("\n", "\r\n");

      expect(integrationSourceNumbers(body)).toEqual([9, 10]);
    });
  });

  describe("異常系", () => {
    it("根拠の見出しがなければ本文中の参照を取り込まない", () => {
      expect(integrationSourceNumbers("## 対応方針\n- #11")).toEqual([]);
    });
  });
});

describe("hasFinding", () => {
  describe("正常系", () => {
    it("内容のある節だけを所見とみなす", () => {
      expect(hasFinding("手順を文書へ移す")).toBe(true);
      for (const text of [undefined, "", "該当なし", "該当なし（候補なし）"]) expect(hasFinding(text)).toBe(false);
    });
  });
});

describe("rollupTargets", () => {
  describe("正常系", () => {
    it("改善提案を持つものを対象にする", () => {
      expect(rollupTargets([withImprovement(1, "skill を 1 つ減らす")]).targets.map((s) => s.number)).toEqual([1]);
    });

    it("分類の無いものは対象から外し、別に返す", () => {
      const bare = { ...withImprovement(2, "手順を直す"), kinds: [] };
      const { targets, unclassified } = rollupTargets([withImprovement(1, "手順を直す"), bare]);
      expect(targets.map((s) => s.number)).toEqual([1]);
      expect(unclassified).toEqual([bare]);
    });
  });

  describe("異常系", () => {
    it("改善提案が無いものは対象にしない", () => {
      expect(rollupTargets([src(2, { Outcome: "実装した" })])).toEqual({ targets: [], unclassified: [] });
    });

    it("該当なしと書かれたものは対象にしない", () => {
      expect(rollupTargets([withImprovement(3, "該当なし。根拠となる候補が無い")])).toEqual({ targets: [], unclassified: [] });
    });

    it("空文字の提案は対象にしない", () => {
      expect(rollupTargets([withImprovement(4, "")])).toEqual({ targets: [], unclassified: [] });
    });

    it("対象が無ければ空を返す", () => {
      expect(rollupTargets([])).toEqual({ targets: [], unclassified: [] });
    });
  });
});

describe("buildConcernPrompt", () => {
  describe("正常系", () => {
    it("まとめる軸がブランチではなく関心だと明示する", () => {
      const p = buildConcernPrompt([withImprovement(1, "x")]);
      expect(p).toContain("どのブランチで起きたか");
      expect(p).toContain("何が問題か");
    });

    it("各 Issue の番号とブランチを渡す", () => {
      const p = buildConcernPrompt([src(7, { [IMPROVEMENT_SECTION]: "x" }, { branch: "feature/y" })]);
      expect(p).toContain("## Feedback #7");
      expect(p).toContain("feature/y");
    });

    it("各 Issue の分類を渡し、その中から選ばせる", () => {
      const p = buildConcernPrompt([{ ...withImprovement(1, "x"), kinds: ["skill", "ci"] }]);
      expect(p).toContain("## Feedback #1\n分類: skill, ci\n");
      expect(p).toMatch(/^kinds: </m);
    });

    it("節の中身を見出しつきで渡す", () => {
      const p = buildConcernPrompt([src(1, { Friction: "遅かった", [IMPROVEMENT_SECTION]: "x" })]);
      expect(p).toContain("### Friction");
      expect(p).toContain("遅かった");
    });

    it("無理にまとめないよう指示する", () => {
      expect(buildConcernPrompt([withImprovement(1, "x")])).toContain("無理にまとめない");
    });
  });

  describe("異常系", () => {
    it("該当なしの節は渡さない", () => {
      const p = buildConcernPrompt([src(1, { Friction: "該当なし", [IMPROVEMENT_SECTION]: "x" })]);
      expect(p).not.toContain("### Friction");
    });

    it("ブランチが無ければ書かない", () => {
      expect(buildConcernPrompt([withImprovement(1, "x")])).not.toContain("ブランチ:");
    });
  });
});

describe("parseConcerns", () => {
  const classified = [{ number: 1, kinds: ["skill", "ci"] as const }, { number: 2, kinds: ["tooling"] as const }];

  describe("正常系", () => {
    it("見出しと根拠と本文を読む", () => {
      const c = parseConcerns("## skill が足りない\nsources: 1, 2\nkinds: skill\n本文\n", known(1, 2));
      expect(c).toHaveLength(1);
      expect(c[0]?.title).toBe("skill が足りない");
      expect(c[0]?.sources).toEqual([1, 2]);
      expect(c[0]?.body).toBe("本文");
    });

    it("複数の関心を読む", () => {
      const c = parseConcerns("## A\nsources: 1\nkinds: skill\naaa\n## B\nsources: 2\nkinds: skill\nbbb\n", known(1, 2));
      expect(c.map((x) => x.title)).toEqual(["A", "B"]);
    });

    it("番号に # が付いていても読む", () => {
      expect(parseConcerns("## A\nsources: #1, #2\nkinds: skill\n本文\n", known(1, 2))[0]?.sources).toEqual([1, 2]);
    });

    it("根拠のどれかが持つ分類だけを残す", () => {
      const [concern] = parseConcerns("## A\nsources: 1, 2\nkinds: tooling, ci, architecture\n本文\n", classified);
      expect(concern).toEqual({ title: "A", body: "本文", sources: [1, 2], kinds: ["ci", "tooling"] });
    });
  });

  describe("異常系", () => {
    it.each(["", "kinds: tooling\n", "kinds: 不明\n"])("根拠が裏付ける分類の無い関心があれば全体を失敗させる (%j)", (line) => {
      const output = `## B\nsources: 2\nkinds: tooling\n本文\n## A\nsources: 1\n${line}本文\n`;
      expect(() => parseConcerns(output, classified)).toThrow("分類の無い関心があります: A");
    });

    it("根拠を持たない関心は捨てる", () => {
      expect(parseConcerns("## A\n本文だけ\n", known(1))).toEqual([]);
    });

    it("知らない番号は根拠に数えない", () => {
      expect(parseConcerns("## A\nsources: 1, 999\nkinds: skill\n本文\n", known(1))[0]?.sources).toEqual([1]);
    });

    it("既知の根拠が 1 つも無ければ関心ごと捨てる", () => {
      expect(parseConcerns("## A\nsources: 999\nkinds: skill\n本文\n", known(1))).toEqual([]);
    });

    it("見出しが無ければ何も読まない", () => {
      expect(parseConcerns("sources: 1\nkinds: skill\n本文\n", known(1))).toEqual([]);
    });

    it("空の出力は空を返す", () => {
      expect(parseConcerns("", known(1))).toEqual([]);
    });

    it("サブ見出しは関心の区切りにしない", () => {
      const c = parseConcerns("## A\nsources: 1\nkinds: skill\n### 補足\n続き\n", known(1));
      expect(c).toHaveLength(1);
      expect(c[0]?.body).toBe("### 補足\n続き");
    });
  });
});

describe("renderIntegrationBody", () => {
  const concern: Concern = { title: "A", body: "説明", sources: [11, 22], kinds: ["skill"] };

  describe("正常系", () => {
    it("根拠の Issue を辿れる形で並べる", () => {
      const b = renderIntegrationBody(concern);
      expect(b).toContain("- #11");
      expect(b).toContain("- #22");
    });

    it("機械が作ったことを本文に明記する", () => {
      expect(renderIntegrationBody(concern)).toContain("週次の統合機構が作成");
    });

    it("関心の説明を含める", () => {
      expect(renderIntegrationBody(concern)).toContain("説明");
    });
  });
});

describe("renderRollupComment", () => {
  describe("正常系", () => {
    it("畳んだ先を閉じられた側から辿れるようにする", () => {
      expect(renderRollupComment([42])).toContain("#42");
    });

    it("畳み先が複数あればすべて挙げる", () => {
      const c = renderRollupComment([42, 43]);
      expect(c).toContain("#42");
      expect(c).toContain("#43");
    });
  });
});

describe("rollupDestinations", () => {
  describe("正常系", () => {
    it("大元を鍵にして畳み先を引けるようにする", () => {
      const d = rollupDestinations([{ issue: 10, sources: [1, 2] }]);
      expect(d.get(1)).toEqual([10]);
      expect(d.get(2)).toEqual([10]);
    });

    it("同じ大元が複数の関心の根拠なら畳み先をまとめる", () => {
      const d = rollupDestinations([
        { issue: 10, sources: [1] },
        { issue: 11, sources: [1] },
      ]);
      expect(d.get(1)).toEqual([10, 11]);
      expect(d.size).toBe(1);
    });
  });

  describe("異常系", () => {
    it("関心が無ければ空を返す", () => {
      expect(rollupDestinations([]).size).toBe(0);
    });
  });
});
