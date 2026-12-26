import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resolvePeriod } from "./report";
import { sessionReport } from "./session-report";

let fixture: string;
let claude: string;
let codex: string;
const day = "2026-09-04";
const period = resolvePeriod(day, day, 0);
const declared = ["used", "unused"];

beforeEach(() => {
  fixture = fs.mkdtempSync(path.join(os.tmpdir(), "closed-loop-report-"));
  claude = path.join(fixture, "claude");
  codex = path.join(fixture, "codex");
  fs.mkdirSync(claude);
  fs.mkdirSync(codex);
});

afterEach(() => {
  vi.restoreAllMocks();
  fs.rmSync(fixture, { recursive: true, force: true });
});

function prompt(at = period.from) {
  return { timestamp: new Date(at * 1000).toISOString(), type: "user", message: { content: "公開しない合成記録" } };
}

function skill(name: string) {
  return {
    ...prompt(), type: "assistant",
    message: { content: [{ type: "tool_use", name: "Skill", input: { skill: name } }] },
  };
}

function write(dir: string, name: string, ...rows: unknown[]): string {
  const file = path.join(dir, name);
  fs.writeFileSync(file, rows.map((row) => JSON.stringify(row)).join("\n") + "\n");
  return file;
}

function denyFiles(...files: string[]): void {
  const open = fs.openSync;
  vi.spyOn(fs, "openSync").mockImplementation((file, flags, mode) => {
    if (typeof file === "string" && files.includes(file)) throw Object.assign(new Error("合成の読取失敗"), { code: "EACCES" });
    return open(file, flags, mode);
  });
}

function cli(...flags: string[]): string {
  const scripts = path.join(fixture, "scripts", "closed-loop");
  if (!fs.existsSync(scripts)) {
    execFileSync("git", ["init", "--quiet", "--template=", fixture]);
    fs.cpSync(import.meta.dirname, scripts, { recursive: true, filter: (file) => !file.endsWith(".test.ts") });
    for (const name of declared) fs.mkdirSync(path.join(fixture, ".claude", "skills", name), { recursive: true });
  }
  const entry = path.join(scripts, "index.ts");
  const launcher = path.join(import.meta.dirname, "../node_modules/tsx/dist/cli.mjs");
  const result = spawnSync(process.execPath, [launcher, entry, "--from", day, "--to", day, ...flags], {
    cwd: fixture, encoding: "utf8", timeout: 8000,
  });
  expect(result.status).toBe(0);
  expect(result.stderr).toBe("");
  expect(result.stdout).not.toContain(fixture);
  expect(result.stdout).not.toContain("公開しない合成記録");
  return result.stdout;
}

describe("sessionReport", () => {
  describe("正常系", () => {
    it("全件取得時は観測した呼出と呼ばれなかったスキルを区別する", () => {
      write(claude, "skill.jsonl", skill("used"), { type: "metadata" }, { timestamp: prompt().timestamp, type: "metadata" });
      const nested = path.join(claude, "nested");
      fs.mkdirSync(nested);
      write(nested, "prompt.jsonl", prompt());
      write(nested, "ignored.txt", prompt());
      const report = sessionReport(claude, undefined, period, declared);
      expect(report.inputs.claude).toEqual({
        status: "complete", filesRead: 2, filesIncomplete: 0, directoriesUnreadable: 0,
      });
      expect(report.summary).toMatchObject({ sessions: 2, skillCalls: { used: 1 } });
      expect(report.uncalledSkills).toEqual(["unused"]);
    });

    it("期間外の活動は対象期間の観測ゼロに混ぜない", () => {
      write(claude, "spans-period.jsonl", prompt(period.from - 1), prompt(period.to + 1));
      const report = sessionReport(claude, undefined, period, declared);
      expect(report.inputs.claude.status).toBe("complete");
      expect(report.summary.sessions).toBe(0);
      expect(report.summary.skillCalls).toBeUndefined();
      expect(report.uncalledSkills).toBeNull();
    });

    it("指定なしと空ディレクトリを区別する", () => {
      const report = sessionReport(claude, undefined, period, declared);
      expect(report.inputs.claude.status).toBe("complete");
      expect(report.inputs.codex.status).toBe("not-provided");
      expect(report.summary.sessions).toBe(0);
      expect(report.uncalledSkills).toBeNull();
    });

    it("Claude の観測上のゼロと、Codex の未観測を区別する", () => {
      write(claude, "prompt.jsonl", prompt());
      const claudeOnly = sessionReport(claude, codex, period, declared);
      expect(claudeOnly.summary.skillCalls).toEqual({});
      expect(claudeOnly.uncalledSkills).toHaveLength(declared.length);
      expect(claudeOnly.uncalledSkills).toEqual(expect.arrayContaining(declared));
      write(codex, "session.jsonl", {
        ...prompt(), type: "event_msg", payload: { type: "user_message" },
      });
      const mixed = sessionReport(claude, codex, period, declared);
      expect(mixed.summary.byClient).toEqual({ claude: 1, codex: 1 });
      expect(mixed.summary.skillCalls).toEqual({});
      expect(mixed.uncalledSkills).toBeNull();
      expect(sessionReport(undefined, codex, period, declared).summary.skillCalls).toBeUndefined();
    });
  });

  describe("異常系", () => {
    it("一方だけ、または両方を読めない場合も未使用を断定しない", () => {
      const used = write(claude, "skill.jsonl", skill("used"));
      const other = write(claude, "prompt.jsonl", prompt());
      denyFiles(used);
      const partial = sessionReport(claude, undefined, period, declared);
      expect(partial.inputs.claude).toMatchObject({ status: "partial", filesRead: 1, filesIncomplete: 1 });
      expect(partial.summary).toMatchObject({ sessions: 1, prompts: 1, skillCalls: {} });
      expect(partial.uncalledSkills).toBeNull();
      vi.restoreAllMocks();
      denyFiles(used, other);
      const failed = sessionReport(claude, undefined, period, declared);
      expect(failed.inputs.claude).toMatchObject({ status: "failed", filesRead: 0, filesIncomplete: 2 });
      expect(failed.summary.sessions).toBe(0);
      expect(failed.uncalledSkills).toBeNull();
    });

    it("指定した Codex ディレクトリが読めなければ Claude の観測値だけを残す", () => {
      write(claude, "skill.jsonl", skill("used"));
      const report = sessionReport(claude, path.join(codex, "missing"), period, declared);
      expect(report.inputs.codex).toMatchObject({ status: "failed", directoriesUnreadable: 1 });
      expect(report.summary.skillCalls).toEqual({ used: 1 });
      expect(report.uncalledSkills).toBeNull();
    });

    it("破損行のあるファイルからも読めたイベントを残す", () => {
      const file = write(claude, "mixed.jsonl", skill("used"), null, false, []);
      fs.appendFileSync(file, "{");
      const report = sessionReport(claude, undefined, period, declared);
      expect(report.inputs.claude).toMatchObject({ status: "partial", filesRead: 1, filesIncomplete: 1 });
      expect(report.summary.skillCalls).toEqual({ used: 1 });
      expect(report.uncalledSkills).toBeNull();
    });

    it("時刻や名前の分からないスキル呼出があれば未使用の判定を保留する", () => {
      const withBadTime = write(claude, "bad-time.jsonl", prompt(), { ...skill("used"), timestamp: "invalid" });
      const first = sessionReport(claude, undefined, period, declared);
      expect(first.inputs.claude.filesIncomplete).toBe(1);
      expect(first.uncalledSkills).toBeNull();
      fs.unlinkSync(withBadTime);
      write(claude, "no-skill-name.jsonl", prompt(), {
        ...skill("used"), message: { content: [{ type: "tool_use", name: "Skill" }] },
      });
      const second = sessionReport(claude, undefined, period, declared);
      expect(second.inputs.claude.filesIncomplete).toBe(1);
      expect(second.uncalledSkills).toBeNull();
    });

    it("開いた記述子の種類が変われば集計しない", () => {
      write(claude, "prompt.jsonl", prompt());
      vi.spyOn(fs, "fstatSync").mockImplementationOnce(() => fs.statSync(claude));
      expect(sessionReport(claude, undefined, period, declared).inputs.claude.status).toBe("failed");
    });

    it("通常ファイルへのリンクは追跡せず欠測に数える", () => {
      const target = write(fixture, "outside.jsonl", skill("used"));
      const link = path.join(claude, "linked.jsonl");
      fs.symlinkSync(target, link);
      const open = vi.spyOn(fs, "openSync");

      const report = sessionReport(claude, undefined, period, declared);

      expect(open.mock.calls.map(([file]) => file)).not.toContain(link);
      expect(report.inputs.claude).toMatchObject({ status: "failed", filesRead: 0, filesIncomplete: 1 });
      expect(report.summary.sessions).toBe(0);
      expect(report.uncalledSkills).toBeNull();
    });

    it("CLI の通常出力と JSON が未指定と取得完了を区別する", () => {
      write(claude, "skill.jsonl", skill("used"));
      expect(cli()).toContain("セッション記録は渡されていません");
      expect(JSON.parse(cli("--json")).inputs.claude.status).toBe("not-provided");
      expect(cli("--transcripts", claude)).toContain("この期間に呼ばれなかったスキル");
      const complete = JSON.parse(cli("--transcripts", claude, "--json"));
      expect(complete.summary.skillCalls).toEqual({ used: 1 });
      expect(complete.uncalledSkills).toEqual(["unused"]);
      expect(cli("--codex", codex)).toContain("対象期間に観測されたセッションは 0 件");
    });

    it("CLI の通常出力と JSON が一部欠測と全件失敗を区別する", () => {
      const second = write(claude, "prompt.jsonl", prompt());
      const first = path.join(claude, "unreadable.jsonl");
      fs.symlinkSync(second, first);
      const text = cli("--transcripts", claude);
      expect(text).toContain("未使用スキル: 判定できず");
      expect(text).toContain("スキル呼出（観測分） 0 件");
      const partial = JSON.parse(cli("--transcripts", claude, "--json"));
      expect(partial.inputs.claude.status).toBe("partial");
      expect(partial.uncalledSkills).toBeNull();
      fs.unlinkSync(second);
      expect(cli("--transcripts", claude)).toContain("対象期間の活動を確認できません");
      expect(JSON.parse(cli("--transcripts", claude, "--json")).inputs.claude.status).toBe("failed");
    });
  });
});
