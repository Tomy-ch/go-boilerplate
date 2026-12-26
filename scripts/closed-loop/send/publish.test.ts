import { describe, expect, it } from "vitest";
import type { Candidate } from "../candidates";
import { renderObservation, SUMMARY_STATES, type Observation } from "../issue";
import { FINDING_KINDS } from "../score";
import { publishableObservation, publishableSections } from "./publish";

const candidate = (text: string): Candidate => ({ at: 1, reason: "corrective", text });
const publish = (text: string) => publishableSections({ Friction: text }, []).Friction;

const minimal: Observation = { windowId: "w20260819-1a2b", client: "codex", phases: [] };

describe("publishableObservation", () => {
  describe("正常系", () => {
    it("書き出す側が作るすべての項目を通す", () => {
      const full: Required<Omit<Observation, "kind">> = {
        ...minimal, client: "claude", branch: "feature/12-a_b.c", branchState: "ambiguous", pr: 12, prState: "missing", parentIssue: 3,
        openedAt: 1787000000, closedAt: 1787000100,
        phases: [{ from: "openedAt", to: "commitAt", sec: 40 }, { from: "commitAt", to: "closedAt", sec: -5 }],
        sessions: 1, prompts: 2, toolCalls: 3, toolFailures: 0, interrupts: 1,
        summaryState: "no-candidates", modelKinds: FINDING_KINDS, droppedSections: 1, skills: { "impl-review": 2 },
      };
      expect(publishableObservation(renderObservation(full))).toBe(true);
    });

    it.each(SUMMARY_STATES)("要約の状態を通す (%s)", (summaryState) => {
      expect(publishableObservation(renderObservation({ ...minimal, summaryState, modelKinds: [] }))).toBe(true);
    });

    it.each(["fix/pk-collision-on-insert", "feature/sk-learn-upgrade-2024", "fix/pk-collision_on_insert", `feature/sk-${"a".repeat(15)}-2024`])("鍵の接頭辞と同じ綴りの、小文字の枝の名前を通す (%s)", (branch) => {
      expect(publishableObservation(renderObservation({ ...minimal, branch }))).toBe(true);
    });

    it("長い枝の名前とスキル名を通す", () => {
      const long: Observation = { ...minimal, branch: `feature/${"a".repeat(240)}`, skills: { ["b".repeat(100)]: 1 } };
      expect(publishableObservation(renderObservation(long))).toBe(true);
    });
  });

  describe("異常系", () => {
    it.each<[string, Partial<Observation>]>([
      ["窓の名前の空白", { windowId: "w1 memo" }],
      ["知らないクライアント", { client: "other" }],
      ["パス", { branch: "/home/fixture/work" }],
      ["接頭辞に続く鍵の形", { branch: `feature/sk-proj-${"aB3".repeat(8)}` }],
      ["接頭辞に続く、小文字と数字だけの鍵の形", { branch: `feature/sk-${"0a1b2c3d".repeat(4)}` }],
      ["短く区切った、英字と数字が混ざる鍵の形", { branch: `feature/sk-${["0a1b2c3d", "0a1b", "0a1b", "0a1b", "0a1b2c3d4e5f"].join("-")}` }],
      ["接頭辞に続く 16 文字の英字", { branch: `feature/sk-${"a".repeat(16)}` }],
      ["接頭辞に続く 5 桁の区切り", { branch: `feature/sk-${["12345", "12345", "12345"].join("-")}` }],
      ["区切りの後の鍵の形", { branch: `feature/sk-proj_${"0a1b2c3d".repeat(2)}` }],
      ["鍵の形の枝の名前", { branch: `feature/ghp_${"a".repeat(20)}` }],
      ["引用", { branch: "「違う、合成の発話です」" }],
      ["改行で足した行", { branch: "feature/a\nnote: 合成の発話" }],
      ["決めていない項目", { kind: "tooling" }],
      ["数でない値", { prompts: Number.NaN }],
      ["知らない分類", { modelKinds: ["tooling", "合成"] }],
      ["知らない打刻", { phases: [{ from: "openedAt", to: "memo", sec: 1 }] }],
      ["スキル名の空白", { skills: { "impl review": 1 } }],
    ])("1 行でも外れたら通さない (%s)", (_, fields) => {
      expect(publishableObservation(renderObservation({ ...minimal, ...fields }))).toBe(false);
    });

    it.each([
      ["空", ""],
      ["開始が無い", "client: codex\n```"],
      ["終わりが無い", "```yaml closed-loop\nclient: codex"],
      ["中身が無い", "```yaml closed-loop\n```"],
    ])("囲みが揃わないものは通さない (%s)", (_, block) => {
      expect(publishableObservation(block)).toBe(false);
    });
  });
});

describe("publishableSections", () => {
  describe("正常系", () => {
    it("要約の文章と同じリポジトリの番号参照は変えない", () => {
      expect(publish("手順の確認が #12 で漏れた")).toBe("手順の確認が #12 で漏れた");
    });

    it.each([
      ["https://github.com/team/app/issues/3", "https://redirect.github.com/team/app/issues/3"],
      ["https://www.github.com/team/app/pull/3", "https://redirect.github.com/team/app/pull/3"],
      ["https://redirect.github.com/team/app/issues/3", "https://redirect.github.com/team/app/issues/3"],
      ["`team/app#3` を参照", "`https://redirect.github.com/team/app/issues/3` を参照"],
      ["https://github.com/team/app/blob/main/a.md", "https://github.com/team/app/blob/main/a.md"],
      ["docs/security.md#1 と docs/security.md#1-foo", "docs/security.md#1 と docs/security.md#1-foo"],
    ])("他リポジトリのスレッドへ逆リンクを残さない (%s)", (input, expected) => {
      expect(publish(input)).toBe(expected);
    });

    it.each([
      "https://hooks.example.com/services/T0/B0/value",
      "http://10.1.2.3:8080/admin?key=value",
      "https://github.com:443/team/app/issues/3",
      "https://github.com/team/app/raw/main/a?token=value",
      "postgres://db.internal/app",
    ])("GitHub 以外の URL とクエリ付きの URL を載せない (%s)", (url) => {
      expect(publish(`接続先は${url}だった`)).toBe("接続先は（URL 省略）だった");
    });

    it("メンションを通知されない表記にし、メールアドレスは変えない", () => {
      expect(publish("@someone と a@example.com")).toBe("＠someone と a@example.com");
      expect(publish("担当/@someone と _@someone_")).toBe("担当/＠someone と _＠someone_");
    });

    it("後続の節を隠す記法を残さない", () => {
      expect(publish("前\n```ts\n本文\n<!-- 続き")).toBe("前\n\n本文\n&lt;!-- 続き");
      expect(publish("前\n<pre>\n続き")).toBe("前\n&lt;pre>\n続き");
    });
  });

  describe("異常系", () => {
    const long = "違う、" + "この設定は本番の接続先を指しているので先に確認してほしい".repeat(2);

    it("長い抜粋の一部を引用した節だけを落とす", () => {
      const sections = { Friction: "「" + long.slice(5, 50) + "」と指摘された", Outcome: "設定を直した" };
      expect(publishableSections(sections, [candidate(long)])).toEqual({ Outcome: "設定を直した" });
    });

    it("空白や引用記号で区切られた引用も落とす", () => {
      const quoted = long.slice(0, 25) + "\n> " + long.slice(25, 50);
      expect(publishableSections({ Evidence: quoted }, [candidate(long)])).toEqual({});
    });

    it("URL の直後に続く引用も落とす", () => {
      const quoted = "https://example.com/a" + long.slice(0, 45);
      expect(publishableSections({ Evidence: quoted }, [candidate(long)])).toEqual({});
    });

    it("短い発話は全文の引用を落とす", () => {
      expect(publishableSections({ Friction: "「違う、合成の作業記録です」" }, [candidate("違う、合成の作業記録です")]))
        .toEqual({});
    });

    it("囲みの行を除くと秘密の形になる節を落とす", () => {
      expect(publishableSections({ Evidence: "pwd:\n```\nhunter2secret\n```" }, [])).toEqual({});
    });

    it.each([
      ["短い語", "違う"],
      ["コマンド", "pnpm lint:ci"],
      ["長いパス", ".github/workflows/closed-loop-weekly.yaml が違う"],
      ["GitHub の URL", "https://github.com/team/app/commit/0123456789 が違う"],
    ])("一致が文章でなければ落とさない (%s)", (_, text) => {
      const section = text.replace(" が違う", "") + " の扱いを直した";
      expect(publishableSections({ Outcome: section }, [candidate(text)])).toEqual({ Outcome: section });
    });
  });
});
