import { describe, expect, it } from "vitest";
import type { Candidate } from "../candidates";
import { publishableSections } from "./publish";

const candidate = (text: string): Candidate => ({ at: 1, reason: "corrective", text });
const publish = (text: string) => publishableSections({ Friction: text }, []).Friction;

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
