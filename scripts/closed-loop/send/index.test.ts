import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

let root: string;
let home: string;
let calls: string;
let index: string;
let transcripts: string;
let bin: string;
let launcher: string;

beforeEach(() => {
  root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "closed-loop-cli-")));
  home = path.join(root, "home");
  calls = path.join(root, "calls");
  bin = path.join(root, "bin");
  const entry = path.join(root, "scripts", "closed-loop");
  fs.mkdirSync(path.dirname(entry), { recursive: true });
  fs.cpSync(path.resolve(import.meta.dirname, ".."), entry, {
    recursive: true,
    filter: (source) => !source.endsWith(".test.ts"),
  });
  launcher = path.resolve(import.meta.dirname, "../../node_modules/tsx/dist/cli.mjs");
  fs.mkdirSync(path.join(root, ".agents/closed-loop"), { recursive: true });
  fs.copyFileSync(path.resolve(import.meta.dirname, "../../../.agents/closed-loop/send.sh"),
    path.join(root, ".agents/closed-loop/send.sh"));
  fs.mkdirSync(path.join(root, "scripts/node_modules/.bin"), { recursive: true });
  fs.writeFileSync(path.join(root, "scripts/node_modules/.bin/tsx"),
    `#!/bin/sh\nexec "${process.execPath}" "${launcher}" "$@"\n`, { mode: 0o755 });

  const mark = path.join(root, "tmp/closed-loop/marks/w1");
  fs.mkdirSync(mark, { recursive: true });
  fs.writeFileSync(path.join(mark, "openedAt"), "100\n");
  fs.writeFileSync(path.join(mark, "commitAt"), "150\n");
  fs.writeFileSync(path.join(mark, "closedAt"), "200\n");
  fs.writeFileSync(path.join(mark, "branchObservations"), "refs/heads/feature/fixture\t-\n");
  index = path.join(root, ".agents/private/closed_loop_index.json");
  fs.mkdirSync(path.dirname(index), { recursive: true });
  fs.mkdirSync(bin);
  const skill = path.join(root, ".claude/skills/known");
  fs.mkdirSync(skill, { recursive: true });
  fs.writeFileSync(path.join(skill, "SKILL.md"), "fixture");
  const localSkill = path.join(root, ".claude/skills/local-only");
  fs.mkdirSync(localSkill, { recursive: true });
  fs.writeFileSync(path.join(localSkill, "SKILL.md"), "local fixture");
  transcripts = path.join(home, ".claude/projects", root.replace(/[^a-zA-Z0-9-]/g, "-"));
  fs.mkdirSync(transcripts, { recursive: true });
  const meta = { cwd: root, timestamp: new Date(140_000).toISOString(), sessionId: "s1" };
  fs.writeFileSync(path.join(transcripts, "s1.jsonl"), [
    { ...meta, type: "user", message: { content: "違う、合成の原文です" } },
    { ...meta, type: "assistant", message: { content: [
      { type: "tool_use", name: "Skill", input: { skill: "known" } },
      { type: "tool_use", name: "Skill", input: { skill: "arbitrary-skill-text" } },
      { type: "tool_use", name: "Skill", input: { skill: "local-only" } },
    ] } },
  ].map((event) => JSON.stringify(event)).join("\n"));
  for (const name of ["gh", "git", "claude"]) {
    fs.writeFileSync(path.join(bin, name), `#!${process.execPath}
const fs = require("node:fs");
const name = require("node:path").basename(process.argv[1]);
const args = process.argv.slice(2);
const context = name === "claude" ? { input: fs.readFileSync(0, "utf8"), cwd: process.cwd() } : {};
fs.appendFileSync(process.env.CALLS, JSON.stringify({ name, args, ...context }) + "\\n");
if (name === "git") {
  if (args[0] === "ls-tree") process.stdout.write(".claude/skills/known/SKILL.md\\0");
  else console.log("feature/later");
}
if (name === "gh" && args[0] === "pr") console.log(JSON.stringify([
  { number: 17, headRefName: "feature/fixture", isCrossRepository: false, createdAt: new Date(170000).toISOString(), closedAt: null },
]));
if (name === "gh" && args[0] === "issue") console.log("https://example.invalid/issues/321");
if (name === "claude") {
  if (process.env.MODEL_FAIL === "1") process.exit(1);
  console.log("## Outcome\\n要約できました");
}
`, { mode: 0o755 });
  }
});

afterEach(() => {
  fs.rmSync(root, { recursive: true, force: true });
});

function invoke(args: readonly string[], modelFailure = false) {
  return spawnSync(process.execPath, [launcher, path.join(root, "scripts/closed-loop/send/index.ts"), ...args], {
    cwd: root,
    env: { PATH: bin, HOME: home, CALLS: calls, MODEL_FAIL: modelFailure ? "1" : "0" },
    encoding: "utf8",
    timeout: 8000,
  });
}

function recordedCalls(): Array<{ name: string; args: string[] }> {
  if (!fs.existsSync(calls)) return [];
  return fs.readFileSync(calls, "utf8").trim().split("\n").map((line) => JSON.parse(line));
}

function invokeShell(args: readonly string[]) {
  return spawnSync("/bin/sh", [path.join(root, ".agents/closed-loop/send.sh"), ...args], {
    cwd: root,
    env: { PATH: `${bin}:/usr/bin:/bin`, HOME: home, CALLS: calls },
    encoding: "utf8",
    timeout: 8000,
  });
}

describe("Closed-loop 送出 CLI", () => {
  it("フック経由でも計測値の送出だけを開始する", async () => {
    expect(invokeShell(["--hook", "--dry-run"]).status).toBe(2);
    expect(recordedCalls()).toEqual([]);
    expect(invokeShell(["--hook"]).status).toBe(0);
    const lock = path.join(root, "tmp/closed-loop/send.lock");
    for (let elapsed = 0; elapsed < 8000; elapsed += 50) {
      if (fs.existsSync(index) && !fs.existsSync(lock)) break;
      await delay(50);
    }

    expect(JSON.parse(fs.readFileSync(index, "utf8")).entries[0].feedbackIssue).toBe(321);
    expect(fs.existsSync(lock)).toBe(false);
    expect(recordedCalls().map(({ name, args }) => [name, ...args.slice(0, 2)]))
      .toEqual([["git", "ls-tree", "-rz"], ["gh", "pr", "list"], ["gh", "issue", "create"]]);
  });

  it.each([false, true])("既定と旧オプションは計測値と既知スキルだけを送る %s", (legacy) => {
    const args = ["--transcripts", transcripts];
    if (legacy) args.push("--no-summary");
    expect(invoke(args).status).toBe(0);
    const calls = recordedCalls();
    expect(calls.map(({ name, args: argv }) => [name, ...argv.slice(0, 2)]))
      .toEqual([["git", "ls-tree", "-rz"], ["gh", "pr", "list"], ["gh", "issue", "create"]]);
    expect(calls[1].args).toContain("--head=feature/fixture");
    const write = calls[2];
    const body = write.args[5];
    expect(write.args).toEqual([
      "issue", "create", "--title", "[feedback] feature/fixture (w1)", "--body", body, "--label", "feedback",
    ]);
    expect(body).toContain("tool_calls: 3");
    expect(body).toContain("known: 1");
    expect(body).toContain("branch: feature/fixture\npr: 17\n");
    expect(JSON.parse(fs.readFileSync(index, "utf8")).entries[0].branch).toBe("feature/fixture");
    expect(body).not.toMatch(/合成の原文|arbitrary-skill-text|local-only|needs-summary/);
  });

  it("曖昧な枝と旧窓を現在の枝へ補完せず、計測値だけを送る", () => {
    const marks = path.join(root, "tmp/closed-loop/marks");
    const legacy = path.join(marks, "w-legacy");
    fs.cpSync(path.join(marks, "w1"), legacy, { recursive: true });
    fs.unlinkSync(path.join(legacy, "branchObservations"));
    fs.appendFileSync(path.join(marks, "w1", "branchObservations"), "refs/heads/feature/other\t-\n");
    fs.writeFileSync(index, JSON.stringify({ entries: [
      { windowId: "w-legacy", branch: "feature/incorrect", updatedAt: 1 },
    ] }));

    expect(invoke(["--transcripts", transcripts]).status).toBe(0);
    const calls = recordedCalls();
    expect(calls.some(({ args }) => args[0] === "pr" || args[0] === "rev-parse")).toBe(false);
    const bodies = calls.filter(({ args }) => args[0] === "issue").map(({ args }) => args[5]);
    expect(bodies).toHaveLength(2);
    expect(bodies.join("\n")).not.toMatch(/^branch:|^pr:/m);
    expect(bodies.join("\n")).toContain("branch_state: missing");
    expect(bodies.join("\n")).toContain("branch_state: ambiguous");
    expect(JSON.parse(fs.readFileSync(index, "utf8")).entries.every((entry: { branch?: string }) =>
      entry.branch === undefined)).toBe(true);
  });

  it("旧保留は Issue に触れず移行し、不明な番号は再起票しない", () => {
    const marks = path.join(root, "tmp/closed-loop/marks");
    fs.cpSync(path.join(marks, "w1"), path.join(marks, "unknown"), { recursive: true });
    fs.writeFileSync(index, JSON.stringify({ entries: [
      { windowId: "w1", feedbackIssue: 321, parentIssue: 7, updatedAt: 1, commentPending: true },
      { windowId: "unknown", updatedAt: 2, commentPending: true },
    ] }));
    const result = invoke(["--transcripts", transcripts]);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain("Issue 番号不明 1 件");
    expect(JSON.parse(fs.readFileSync(index, "utf8")).entries).toMatchObject([
      { windowId: "w1", feedbackIssue: 321, parentIssue: 7, updatedAt: 1, candidateComment: "retired" },
      { windowId: "unknown", updatedAt: 2, candidateComment: "retired" },
    ]);
    expect(recordedCalls().map(({ name }) => name)).toEqual(["git"]);
  });

  it("送出予定はモデルにも GitHub にも接続せず索引を書かない", () => {
    const result = invoke(["--transcripts", transcripts, "--dry-run"]);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain("送出予定 1 件");
    expect(recordedCalls().map(({ name }) => name)).toEqual(["git"]);
    expect(fs.existsSync(index)).toBe(false);
  });

  it("明示要約はモデル結果を手元に表示し、失敗や混在指定で送出しない", () => {
    const args = ["--preview-summary", "w1", "s1"];
    fs.writeFileSync(path.join(transcripts, "s2.jsonl"), JSON.stringify({
      cwd: root,
      timestamp: new Date(141_000).toISOString(),
      sessionId: "s2",
      type: "user",
      message: { content: "違う、別のセッションです" },
    }));
    const result = invokeShell(args);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain("要約できました");
    expect(invoke(args, true).status).toBe(1);
    expect(invoke([...args, "--dry-run"]).status).toBe(2);
    expect(recordedCalls().map(({ name }) => name)).toEqual(["claude", "claude"]);
    const request = JSON.parse(fs.readFileSync(calls, "utf8").split("\n")[0]);
    expect(request.input).toContain("合成の原文");
    expect(request.input).not.toContain("別のセッション");
    expect(request.cwd).not.toBe(root);
    expect(request.args).toEqual(expect.arrayContaining(["--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence"]));
    expect(fs.existsSync(index)).toBe(false);
  });

  it("別の送出がロックを保持しているときは直接実行からも書き込まない", () => {
    fs.mkdirSync(path.join(root, "tmp/closed-loop/send.lock"));
    expect(invoke(["--no-summary"]).status).toBe(0);
    expect(recordedCalls()).toEqual([]);
    expect(fs.existsSync(index)).toBe(false);
  });

  it("期限切れのロックから復旧して送出する", () => {
    const lock = path.join(root, "tmp/closed-loop/send.lock");
    fs.mkdirSync(lock);
    fs.utimesSync(lock, new Date(0), new Date(0));
    expect(invoke(["--no-summary"]).status).toBe(0);
    expect(JSON.parse(fs.readFileSync(index, "utf8")).entries[0].feedbackIssue).toBe(321);
    expect(fs.existsSync(lock)).toBe(false);
  });

  it("指定ログがシンボリックリンクならモデルを呼ばない", () => {
    const selected = path.join(transcripts, "s1.jsonl");
    const other = path.join(transcripts, "other.jsonl");
    fs.renameSync(selected, other);
    fs.symlinkSync(other, selected);
    expect(invoke(["--preview-summary", "w1", "s1"]).status).toBe(1);
    expect(recordedCalls()).toEqual([]);
    expect(fs.existsSync(index)).toBe(false);
  });
});
