import { describe, expect, it } from "vitest";
import { isWindowId, parseSendMode, publicSkillCounts } from "./policy";

describe("isWindowId", () => {
  describe("正常系", () => {
    it("生成済みの窓 ID を認める", () => {
      expect(isWindowId("w1798-0011ab")).toBe(true);
    });
  });
  describe("異常系", () => {
    it.each([undefined, 1, "", "../w1"])("不正な ID を拒否する (%j)", (value) => {
      expect(isWindowId(value)).toBe(false);
    });
  });
});

describe("parseSendMode", () => {
  describe("正常系", () => {
    it("既定は要約を付け、無効指定では計測だけを送出する", () => {
      expect(parseSendMode([])).toEqual({ mode: "send", summarize: true });
      expect(parseSendMode(["--no-summary"])).toEqual({ mode: "send", summarize: false });
    });

    it("送出予定と明示要約を別のモードにする", () => {
      expect(parseSendMode(["--transcripts", "/example", "--dry-run"]))
        .toEqual({ mode: "dry-run", transcripts: "/example", summarize: true });
      expect(parseSendMode(["--preview-summary", "window-1", "session-1"]))
        .toEqual({ mode: "preview", windowId: "window-1", sessionId: "session-1" });
    });

    it("対象窓を指定した明示再試行を分ける", () => {
      expect(parseSendMode(["--retry-unconfirmed", "w1"])).toEqual({ mode: "retry", windowId: "w1", summarize: true });
      expect(parseSendMode(["--retry-unconfirmed", "w1", "--transcripts", "/example"]))
        .toEqual({ mode: "retry", windowId: "w1", transcripts: "/example", summarize: true });
      expect(parseSendMode(["--retry-unconfirmed", "w1", "--no-summary"]))
        .toEqual({ mode: "retry", windowId: "w1", summarize: false });
    });
  });

  describe("異常系", () => {
    it.each([
      ["--preview-summary", "../window", "session"],
      ["--preview-summary", "window", "../session"],
      ["--preview-summary", "window", "--dry-run"],
      ["--preview-summary", "window"],
      ["--preview-summary", "window", "session", "--dry-run"],
      ["--dry-run", "--preview-summary", "window", "session"],
      ["--retry-unconfirmed"],
      ["--retry-unconfirmed", "../window"],
      ["--retry-unconfirmed", "w1", "--dry-run"],
      ["--retry-unconfirmed", "w1", "--dry-run", "/"],
      ["--retry-unconfirmed", "w1", "--transcripts", ""],
      ["--retry-unconfirmed", "w1", "--transcripts", "--no-summary"],
      ["--transcripts"],
      ["--transcripts", "--dry-run"],
      ["--dry-run", "--dry-run"],
      ["--no-summary", "--no-summary"],
      ["--transcripts", "/first", "--transcripts", "/second"],
      ["--unknown"],
    ])("不正な引数を拒否する %j", (...args: string[]) => {
      expect(parseSendMode(args)).toBeUndefined();
    });
  });
});

describe("publicSkillCounts", () => {
  describe("正常系", () => {
    it("登録済みの名前で、公開用の構文に合うものだけを返す", () => {
      expect(publicSkillCounts(
        { known: 2, unknown: 3, "text: invalid": 7 },
        new Set(["known", "text: invalid"]),
      )).toEqual({ known: 2 });
    });
  });

  describe("異常系", () => {
    it("計測や登録名が取得できない場合は未観測にする", () => {
      expect(publicSkillCounts(undefined, new Set(["known"]))).toBeUndefined();
      expect(publicSkillCounts({ known: 2 }, new Set())).toBeUndefined();
    });
  });
});
