import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { checkoutRecords, cloneRecords, gitCommonDirectory, loopDirectory, marksReader } from "./records";

let root: string;

beforeEach(() => { root = fs.mkdtempSync(path.join(os.tmpdir(), "loop-records-")); });
afterEach(() => { fs.rmSync(root, { force: true, recursive: true }); });

describe("gitCommonDirectory", () => {
  describe("正常系", () => {
    it("絶対パスで問い合わせ、改行を除いて返す", () => {
      const git = vi.fn(() => "/clone/.git\n");
      expect(gitCommonDirectory(git)).toBe("/clone/.git");
      expect(git).toHaveBeenCalledWith(["rev-parse", "--path-format=absolute", "--git-common-dir"]);
    });
  });

  describe("異常系", () => {
    it("絶対パスを返さない git では置き場を決めない", () => {
      expect(() => gitCommonDirectory(() => "--path-format=absolute\n.git\n")).toThrow("共通ディレクトリ");
    });
  });
});

describe("loopDirectory", () => {
  describe("正常系", () => {
    it("打刻のスクリプトと同じ置き場を返す", () => {
      const script = fs.readFileSync(path.resolve(import.meta.dirname, "../../.agents/closed-loop/marks.sh"), "utf8");
      const name = path.basename(loopDirectory("/clone/.git"));
      expect(script).toContain('LOOP_DIR="${GIT_COMMON}/' + name + '"');
    });
  });
});

describe("cloneRecords", () => {
  describe("正常系", () => {
    it("共通ディレクトリの下に、打刻・試行・ロック・索引をまとめる", () => {
      expect(cloneRecords("/clone/.git")).toEqual({
        base: "/clone/.git",
        marks: "/clone/.git/gbp-closed-loop/marks",
        attempts: "/clone/.git/gbp-closed-loop/send-attempts",
        lock: "/clone/.git/gbp-closed-loop/send.flock",
        index: "/clone/.git/gbp-closed-loop/index.json",
      });
    });
  });
});

describe("checkoutRecords", () => {
  describe("正常系", () => {
    it("以前の置き場と索引を返す", () => {
      expect(checkoutRecords("/checkout")).toEqual({
        base: "/checkout",
        marks: "/checkout/tmp/closed-loop/marks",
        attempts: "/checkout/tmp/closed-loop/send-attempts",
        lock: "/checkout/tmp/closed-loop/send.flock",
        index: "/checkout/.agents/private/closed_loop_index.json",
      });
    });
  });
});

describe("marksReader", () => {
  describe("正常系", () => {
    it("窓のディレクトリだけを並べ、中のファイルを読む", () => {
      const records = cloneRecords(root);
      fs.mkdirSync(path.join(records.marks, "w1"), { recursive: true });
      fs.writeFileSync(path.join(records.marks, "stray"), "");
      fs.writeFileSync(path.join(records.marks, "w1", "openedAt"), "100\n");
      const reader = marksReader(records);
      expect(reader.listWindowIds()).toEqual(["w1"]);
      expect(reader.listFiles("w1")).toEqual(["openedAt"]);
      expect(reader.readFile("w1", "openedAt")).toBe("100\n");
    });
  });

  describe("異常系", () => {
    it("置き場が無ければ窓は 0 件とする", () => {
      expect(marksReader(cloneRecords(root)).listWindowIds()).toEqual([]);
    });
  });
});
