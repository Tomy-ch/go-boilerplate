import { spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

const LOCKERS = ["flock", "lockf"];

let root: string;
let home: string;
let calls: string;
let index: string;
let transcripts: string;
let projects: string;
let bin: string;
let launcher: string;
let remote: string;
let faultPath: string;
let attempts: string;

beforeEach(() => {
  root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "closed-loop-cli-")));
  home = path.join(root, "home");
  calls = path.join(root, "calls");
  remote = path.join(root, "remote");
  faultPath = path.join(root, "fault.cjs");
  attempts = path.join(root, ".git/gbp-closed-loop/send-attempts");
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

  const mark = path.join(root, ".git/gbp-closed-loop/marks/w1");
  fs.mkdirSync(mark, { recursive: true });
  fs.writeFileSync(path.join(mark, "openedAt"), "100\n");
  fs.writeFileSync(path.join(mark, "commitAt"), "150\n");
  fs.writeFileSync(path.join(mark, "branchObservations"), "refs/heads/feature/fixture\t-\n");
  fs.writeFileSync(path.join(mark, "closedAt"), "200\n");
  fs.writeFileSync(path.join(mark, "claudeSessionId"), "s1\n");
  index = path.join(root, ".git/gbp-closed-loop/index.json");
  fs.mkdirSync(path.dirname(index), { recursive: true });
  fs.mkdirSync(bin);
  const skill = path.join(root, ".claude/skills/known");
  fs.mkdirSync(skill, { recursive: true });
  fs.writeFileSync(path.join(skill, "SKILL.md"), "fixture");
  const localSkill = path.join(root, ".claude/skills/local-only");
  fs.mkdirSync(localSkill, { recursive: true });
  fs.writeFileSync(path.join(localSkill, "SKILL.md"), "local fixture");
  projects = path.join(home, ".claude/projects");
  transcripts = path.join(projects, "fixture-checkout");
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
if (name === "git" && args.includes("--git-common-dir")) {
  const root = process.env.FIXTURE_ROOT;
  const cwd = args[0] === "-C" ? args[1] : process.cwd();
  if (cwd !== root && !cwd.startsWith(root + "/")) process.exit(1);
  if (args.includes("--show-toplevel")) console.log(root + "\\n" + root + "/.git");
  console.log(root + "/.git");
  process.exit(0);
}
if (name === "git" && args.includes("worktree")) {
  console.log("worktree " + process.env.FIXTURE_ROOT);
  process.exit(0);
}
const context = name === "claude" ? {
  input: fs.readFileSync(0, "utf8"), cwd: process.cwd(),
  attempted: fs.existsSync(process.env.FIXTURE_ROOT + "/.git/gbp-closed-loop/send-attempts/w1.json"),
} : {};
fs.appendFileSync(process.env.CALLS, JSON.stringify({ name, args, ...context }) + "\\n");
if (name === "git") {
  if (args[0] === "ls-tree") process.stdout.write(".claude/skills/known/SKILL.md\\0");
  else if (args.join(" ") === "remote get-url origin") {
    if (process.cwd() !== process.env.FIXTURE_ROOT) process.exit(8);
    if (process.env.SCENARIO === "no-origin") process.exit(2);
    console.log(process.env.SCENARIO === "ssh-alias" ? "git@github-work:team/fixture.git" : "git@example.invalid:team/fixture.git");
  }
  else console.log("feature/later");
}
if (name === "gh") {
  const remote = process.env.REMOTE;
  const rows = fs.existsSync(remote) ? JSON.parse(fs.readFileSync(remote, "utf8")) : [];
  const scenario = process.env.SCENARIO;
  const issueUrl = "https://example.invalid/team/fixture";
  if (process.cwd() !== process.env.FIXTURE_ROOT) process.exit(8);
  if (args[0] === "repo" && args[2] !== "example.invalid/team/fixture") process.exit(9);
  if (args[0] === "repo") console.log(JSON.stringify({ url: issueUrl }));
  if (args[0] === "pr") console.log(JSON.stringify([
    { number: 17, headRefName: "feature/fixture", isCrossRepository: false, createdAt: new Date(170000).toISOString(), closedAt: null },
  ]));
  if (args[0] === "label" && (scenario === "label-error" || args[args.indexOf("--repo") + 1] !== "example.invalid/team/fixture")) process.exit(1);
  if (args[0] === "label") console.log(JSON.stringify(scenario === "no-labels" ? [] : [{ name: "feedback/skill" }]));
  if (args[0] === "api") {
    if (scenario === "list-error") process.exit(1);
    console.log(JSON.stringify([[], scenario === "hidden" ? [] : rows]));
  }
  if (args[0] === "issue") {
    if (scenario === "not-created") process.exit(1);
    if (scenario === "orphan") {
      process.kill(process.ppid, "SIGKILL");
      for (let n = 0; n < 300 && !fs.existsSync(process.env.FIXTURE_ROOT + "/release"); n += 1)
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 50);
    }
    const number = 321 + rows.length;
    rows.push({ number, title: args[args.indexOf("--title") + 1], body: args[args.indexOf("--body") + 1], labels: [{ name: "feedback" }] });
    fs.writeFileSync(remote, JSON.stringify(rows));
    if (scenario === "lost") process.exit(1);
    if (scenario === "crash") process.kill(process.ppid, "SIGKILL");
    if (scenario === "concurrent") Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 1200);
    console.log(scenario === "invalid-url" ? "https://other.invalid/team/fixture/issues/" + number : issueUrl + "/issues/" + number);
  }
}
if (name === "claude") {
  if (process.env.MODEL_FAIL === "1") process.exit(1);
  console.log("## Outcome\\n要約できました\\n\\nkinds: skill");
}
`, { mode: 0o755 });
  }
  for (const name of LOCKERS) {
    const found = (process.env.PATH ?? "").split(path.delimiter).map((dir) => path.join(dir, name)).find((file) => fs.existsSync(file));
    if (found !== undefined) fs.symlinkSync(found, path.join(bin, name));
  }
  fs.writeFileSync(faultPath, `
const fs = require("node:fs");
const { SCENARIO, INDEX, REMOTE } = process.env;
const deny = () => { throw Object.assign(new Error("fixture permission failure"), { code: "EACCES" }); };
const rename = fs.renameSync;
const open = fs.openSync;
const unlink = fs.unlinkSync;
fs.renameSync = (from, to) => {
  if (SCENARIO === "save-fails" && to === INDEX) deny();
  if (SCENARIO === "journal-fails" && to.includes("/send-attempts/")) deny();
  if (SCENARIO === "before-create" && to.includes("/send-attempts/")) {
    rename(from, to);
    process.exit(13);
  }
  return rename(from, to);
};
fs.openSync = (file, ...args) => SCENARIO === "read-fails" && file === INDEX ? deny() : open(file, ...args);
fs.unlinkSync = (file) => SCENARIO === "after-index" && fs.existsSync(REMOTE) && file.includes("/send-attempts/")
  ? deny() : unlink(file);
`);
});

afterEach(() => {
  fs.rmSync(root, { recursive: true, force: true });
});

function fixtureEnv(scenario?: string, modelFailure = false) {
  return {
    PATH: bin, HOME: home, CALLS: calls, MODEL_FAIL: modelFailure ? "1" : "0",
    SCENARIO: scenario, REMOTE: remote, INDEX: index, FIXTURE_ROOT: root,
    NODE_OPTIONS: `--require=${faultPath}`,
  };
}

function invoke(args: readonly string[], modelFailure = false, scenario?: string) {
  return spawnSync(process.execPath, [launcher, path.join(root, "scripts/closed-loop/send/index.ts"), ...args], {
    cwd: root,
    env: fixtureEnv(scenario, modelFailure),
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
    env: { ...fixtureEnv(), PATH: `${bin}:/usr/bin:/bin` },
    encoding: "utf8",
    timeout: 8000,
  });
}

function createCalls() {
  return recordedCalls().filter(({ name, args }) => name === "gh" && args[0] === "issue");
}

function seedIndex() {
  const other = { windowId: "other", feedbackIssue: 7, parentIssue: 2, updatedAt: 1 };
  const original = JSON.stringify({ entries: [other] });
  fs.writeFileSync(index, original);
  return { other, original };
}

function savedEntries() {
  return JSON.parse(fs.readFileSync(index, "utf8")).entries;
}

function codexWindow(options: { marks?: Record<string, string>; header?: Record<string, unknown>; lines?: readonly object[] } = {}) {
  const rollout = path.join(home, ".codex/sessions/2026/12/24/rollout-c1.jsonl");
  const at = (sec: number) => new Date(sec * 1000).toISOString();
  const said = (sec: number, text: string) => ({
    timestamp: at(sec), type: "event_msg",
    payload: { type: "item_completed", item: { type: "UserMessage", content: [{ type: "text", text, text_elements: [] }] } },
  });
  const elsewhere = path.join(path.dirname(root), "other-checkout");
  const lines = options.lines ?? [
    said(50, "開始前の合成発話です"),
    said(140, "違う、Codex の合成発話です"),
    { timestamp: at(145), type: "turn_context", payload: { cwd: elsewhere } },
    said(150, "別の checkout の合成発話です"),
    { timestamp: at(155), type: "turn_context", payload: { cwd: root } },
    { timestamp: at(160), type: "event_msg", payload: { type: "turn_aborted", duration_ms: 900 } },
    said(250, "終了後の合成発話です"),
  ];
  fs.mkdirSync(path.dirname(rollout), { recursive: true });
  fs.writeFileSync(rollout, [
    { timestamp: at(100), type: "session_meta", payload: { id: "c1", cwd: root }, ...options.header },
    ...lines,
  ].map((line) => JSON.stringify(line)).join("\n"));
  const mark = path.join(root, ".git/gbp-closed-loop/marks/wc");
  fs.mkdirSync(mark, { recursive: true });
  const marks: Record<string, string> = {
    openedAt: "100\n", closedAt: "200\n", codexSessionId: "c1\n", codexTranscript: `${rollout}\n`, ...options.marks,
  };
  for (const [name, value] of Object.entries(marks)) {
    if (value !== "") fs.writeFileSync(path.join(mark, name), value);
  }
  return rollout;
}

function expectNoWrites() {
  expect(recordedCalls().some(({ name }) => name === "gh")).toBe(false);
  expect(fs.existsSync(index)).toBe(false);
  expect(fs.existsSync(attempts)).toBe(false);
  expect(fs.existsSync(path.join(root, ".git/gbp-closed-loop/send.flock"))).toBe(false);
}

describe("Closed-loop 送出 CLI", () => {
  it("フック経由でも要約を付けた送出を開始する", async () => {
    expect(invokeShell(["--hook", "--dry-run"]).status).toBe(2);
    expect(recordedCalls()).toEqual([]);
    expect(invokeShell(["--hook"]).status).toBe(0);
    const attempt = path.join(attempts, "w1.json");
    for (let elapsed = 0; elapsed < 8000; elapsed += 50) {
      if (fs.existsSync(index) && !fs.existsSync(attempt)) break;
      await delay(50);
    }

    expect(JSON.parse(fs.readFileSync(index, "utf8")).entries[0].feedbackIssue).toBe(321);
    expect(fs.existsSync(attempt)).toBe(false);
    expect(recordedCalls().map(({ name, args }) => [name, ...args.slice(0, 2)]))
      .toEqual([["git", "ls-tree", "-rz"], ["git", "remote", "get-url"], ["gh", "repo", "view"], ["gh", "api", "--hostname"], ["claude", "-p", "--model"], ["gh", "label", "list"], ["gh", "pr", "list"], ["gh", "issue", "create"]]);
  });

  it("既定は手元の要約と分類を計測値に添え、会話の原文を載せない", () => {
    expect(invoke(["--transcripts", projects]).status).toBe(0);
    const [{ args }] = createCalls();
    expect(args[7]).toContain("## Outcome\n要約できました\n");
    expect(args[7]).toContain("tool_calls: 3");
    expect(args[7]).not.toMatch(/合成の原文|summary_state/);
    expect(args[7]).toContain("model_kinds: skill");
    expect(args.slice(8)).toEqual(["--label", "feedback", "--label", "feedback/skill"]);
    const model = recordedCalls().find(({ name }) => name === "claude");
    expect(model).toMatchObject({ input: expect.stringContaining("合成の原文"), attempted: false });
  });

  it("要約に失敗した窓は計測値と理由だけを送り、次回も二重に起票しない", () => {
    expect(invoke(["--transcripts", projects], true).status).toBe(0);
    const [{ args }] = createCalls();
    expect(args[7]).toContain("summary_state: failed");
    expect(args[7]).not.toMatch(/合成の原文|## /);
    expect(args.slice(8)).toEqual(["--label", "feedback"]);
    expect(invoke(["--transcripts", projects]).status).toBe(0);
    expect(createCalls()).toHaveLength(1);
  });

  it("分類ラベルが無いリポジトリでも起票し、分類は本文に残す", () => {
    expect(invoke(["--transcripts", projects], false, "no-labels").status).toBe(0);
    const [{ args }] = createCalls();
    expect(args[7]).toContain("model_kinds: skill");
    expect(args.slice(8)).toEqual(["--label", "feedback"]);
    expect(savedEntries()).toMatchObject([{ windowId: "w1", feedbackIssue: 321 }]);
  });

  it("ラベルの一覧を取得できない窓は試行を残さず次回に送る", () => {
    const result = invoke(["--transcripts", projects], false, "label-error");
    expect(result.stderr).toContain("分類ラベル");
    expect(createCalls()).toEqual([]);
    expect(fs.existsSync(path.join(attempts, "w1.json"))).toBe(false);
    expect(invoke(["--transcripts", projects]).status).toBe(0);
    expect(createCalls()).toHaveLength(1);
  });

  it("send.sh の無効指定は通常送出と再試行の両方でモデルを呼ばない", () => {
    invoke(["--transcripts", projects, "--no-summary"], false, "not-created");
    expect(invokeShell(["--retry-unconfirmed", "w1", "--no-summary"]).status).toBe(0);
    fs.cpSync(path.join(root, ".git/gbp-closed-loop/marks/w1"), path.join(root, ".git/gbp-closed-loop/marks/w2"), { recursive: true });
    expect(invokeShell(["--no-summary"]).status).toBe(0);
    expect(savedEntries()).toMatchObject([{ windowId: "w1" }, { windowId: "w2" }]);
    expect(createCalls().every(({ args }) => args[7].includes("summary_state: disabled"))).toBe(true);
    expect(recordedCalls().some(({ name }) => name === "claude")).toBe(false);
  });

  it("要約付きで作った Issue にも応答喪失後に再接続する", () => {
    invoke(["--transcripts", projects], false, "lost");
    expect(invoke(["--transcripts", projects]).status).toBe(0);
    expect(savedEntries()).toMatchObject([{ windowId: "w1", feedbackIssue: 321 }]);
    expect(createCalls()).toHaveLength(1);
  });

  it.each([
    { content: "<command-name>/clear</command-name>", created: 0 },
    { content: "やって", created: 1 },
  ])("作業の打刻が無い窓は、人の発話があるときだけ送る ($content)", ({ content, created }) => {
    fs.rmSync(path.join(root, ".git/gbp-closed-loop/marks/w1/commitAt"));
    fs.writeFileSync(path.join(transcripts, "s1.jsonl"), JSON.stringify({
      cwd: root, timestamp: new Date(140_000).toISOString(), sessionId: "s1", type: "user", message: { content },
    }));
    expect(invoke(["--transcripts", projects, "--no-summary"]).status).toBe(0);
    expect(createCalls()).toHaveLength(created);
  });

  it("要約の無効指定はモデルを呼ばず計測値と既知スキルだけを送る", () => {
    expect(invoke(["--transcripts", projects, "--no-summary"]).status).toBe(0);
    const calls = recordedCalls();
    expect(calls.map(({ name, args: argv }) => [name, ...argv.slice(0, 2)]))
      .toEqual([["git", "ls-tree", "-rz"], ["git", "remote", "get-url"], ["gh", "repo", "view"], ["gh", "api", "--hostname"], ["gh", "pr", "list"], ["gh", "issue", "create"]]);
    expect(calls[4].args).toEqual(expect.arrayContaining(["--head=feature/fixture", "--repo", "example.invalid/team/fixture"]));
    const write = calls[5];
    const body = write.args[7];
    expect(calls[3].args).toEqual([
      "api", "--hostname", "example.invalid", "--paginate", "--slurp", "repos/team/fixture/issues?state=all&per_page=100",
    ]);
    expect(write.args).toEqual([
      "issue", "create", "--repo", "example.invalid/team/fixture", "--title", "[feedback] feature/fixture (w1)", "--body", body, "--label", "feedback",
    ]);
    expect(body).toContain("tool_calls: 3");
    expect(body).toContain("summary_state: disabled");
    expect(body).toContain("known: 1");
    expect(body).toContain("branch: feature/fixture\npr: 17\n");
    expect(savedEntries()[0].branch).toBe("feature/fixture");
    expect(body).not.toMatch(/合成の原文|arbitrary-skill-text|local-only|needs-summary/);
  });

  it("枝が曖昧な窓と旧窓は帰属状態と計測値を送る", () => {
    const marks = path.join(root, ".git/gbp-closed-loop/marks");
    const legacy = path.join(marks, "w-legacy");
    fs.cpSync(path.join(marks, "w1"), legacy, { recursive: true });
    fs.unlinkSync(path.join(legacy, "branchObservations"));
    fs.appendFileSync(path.join(marks, "w1", "branchObservations"), "refs/heads/feature/other\t-\n");

    expect(invoke(["--transcripts", projects]).status).toBe(0);
    expect(recordedCalls().some(({ args }) => args[0] === "pr" || args[0] === "rev-parse")).toBe(false);
    const bodies = createCalls().map(({ args }) => args[7]);
    expect(bodies).toHaveLength(2);
    expect(bodies.join("\n")).not.toMatch(/^branch:|^pr:/m);
    expect(bodies.join("\n")).toContain("branch_state: missing");
    expect(bodies.join("\n")).toContain("branch_state: ambiguous");
    expect(savedEntries().every((entry: { branch?: string }) => entry.branch === undefined)).toBe(true);
  });

  it("計測値に決めた形でない行がある窓は、モデルも呼ばず、試行も残さずに保留する", () => {
    const marks = path.join(root, ".git/gbp-closed-loop/marks");
    fs.renameSync(path.join(marks, "w1"), path.join(marks, "w1 memo"));
    for (const args of [["--dry-run"], []]) {
      const result = invoke(args);
      expect(result.status).toBe(0);
      expect(result.stderr).toContain("w1 memo は保留です。計測値に決めた形でない行がある");
      expect(result.stdout).not.toContain("window_id");
    }
    expect(recordedCalls().some(({ name }) => name === "claude")).toBe(false);
    expect(createCalls()).toEqual([]);
    expect(fs.existsSync(attempts) ? fs.readdirSync(attempts) : []).toEqual([]);
  });

  it("枝の名前が鍵の形なら、送出も明示要約もモデルを呼ばず、名前を出さない", () => {
    const key = `ghp_${"a".repeat(20)}`;
    fs.writeFileSync(path.join(root, ".git/gbp-closed-loop/marks/w1/branchObservations"), `refs/heads/feature/${key}\t-\n`);
    for (const args of [["--preview-summary", "w1", "s1"], []]) {
      const result = invoke(args);
      expect(result.status).toBe(args.length > 0 ? 1 : 0);
      expect(result.stderr).toContain("計測値に決めた形でない行があるため");
      expect(result.stdout + result.stderr).not.toContain(key);
    }
    expect(recordedCalls().some(({ name }) => name === "claude")).toBe(false);
    expect(createCalls()).toEqual([]);
  });

  it("人が止めただけの窓も送る", () => {
    codexWindow({ lines: [{ timestamp: new Date(160_000).toISOString(), type: "event_msg", payload: { type: "turn_aborted" } }] });
    expect(invoke(["--no-summary"]).status).toBe(0);
    const bodies = createCalls().map(({ args }) => args[args.indexOf("--body") + 1]);
    expect(bodies.find((body) => body.includes("window_id: wc"))).toContain("\ntool_calls: 0\ninterrupts: 1\n");
  });

  it("旧保留は Issue に触れず移行し、不明な番号は再起票しない", () => {
    const marks = path.join(root, ".git/gbp-closed-loop/marks");
    fs.cpSync(path.join(marks, "w1"), path.join(marks, "unknown"), { recursive: true });
    fs.writeFileSync(index, JSON.stringify({ entries: [
      { windowId: "w1", feedbackIssue: 321, parentIssue: 7, updatedAt: 1, commentPending: true },
      { windowId: "unknown", updatedAt: 2, commentPending: true },
    ] }));
    const result = invoke(["--transcripts", projects]);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain("Issue 番号不明 1 件");
    expect(JSON.parse(fs.readFileSync(index, "utf8")).entries).toMatchObject([
      { windowId: "w1", feedbackIssue: 321, parentIssue: 7, updatedAt: 1, candidateComment: "retired" },
      { windowId: "unknown", updatedAt: 2, candidateComment: "retired" },
    ]);
    expect(recordedCalls().map(({ name }) => name)).toEqual(["git"]);
  });

  it("送出予定はモデルにも GitHub にも接続せず索引を書かない", () => {
    const result = invoke(["--transcripts", projects, "--dry-run"]);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain("送出先 example.invalid/team/fixture");
    expect(result.stdout).toContain("送出予定 1 件");
    expect(recordedCalls().map(({ name }) => name)).toEqual(["git", "git"]);
    expect(fs.existsSync(index)).toBe(false);
  });

  it.each([
    { scenario: "no-origin", reason: "origin がありません" },
    { scenario: "ssh-alias", reason: "SSH の別名" },
  ])("送出先を origin から決められなければ理由を出し GitHub に接続しない ($scenario)", ({ scenario, reason }) => {
    for (const args of [["--dry-run"], ["--no-summary"]]) {
      const result = invoke(args, false, scenario);
      expect(result.status).toBe(1);
      expect(result.stderr).toContain(reason);
    }
    expect(recordedCalls().some(({ name }) => name === "gh")).toBe(false);
    expect(fs.existsSync(index)).toBe(false);
    expect(fs.existsSync(attempts)).toBe(false);
  });

  it("同じ checkout で並行した別の Claude セッションを送出に含めない", () => {
    const other = { cwd: root, timestamp: new Date(140_000).toISOString(), sessionId: "s2" };
    fs.writeFileSync(path.join(transcripts, "s2.jsonl"), JSON.stringify({
      ...other, type: "assistant", message: { content: [{ type: "tool_use", name: "Bash" }] },
    }));
    expect(invoke(["--transcripts", projects]).status).toBe(0);
    expect(createCalls()[0].args[7]).toContain("tool_calls: 3");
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
    const failed = invoke(args, true);
    expect(failed.status).toBe(1);
    expect(failed.stderr).toContain("failed");
    expect(invoke([...args, "--dry-run"]).status).toBe(2);
    expect(recordedCalls().map(({ name }) => name)).toEqual(["claude", "claude"]);
    const request = JSON.parse(fs.readFileSync(calls, "utf8").split("\n")[0]);
    expect(request.input).toContain("合成の原文");
    expect(request.input).not.toContain("別のセッション");
    expect(request.cwd).not.toBe(root);
    expect(request.args).toEqual(expect.arrayContaining(["--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence"]));
    expect(fs.existsSync(index)).toBe(false);
  });

  it("明示要約は checkout 内のサブディレクトリで行った作業も読む", () => {
    const directory = path.join(root, "scripts");
    const log = path.join(transcripts, "s1.jsonl");
    const lines = fs.readFileSync(log, "utf8").split("\n").map((line) => JSON.parse(line));
    fs.writeFileSync(log, lines.map((line) => JSON.stringify({ ...line, cwd: directory })).join("\n"));
    expect(invoke(["--preview-summary", "w1", "s1"]).stdout).toContain("要約できました");
  });

  it("別の送出が動いている間は書き込まず、その送出が強制終了すれば次が送る", async () => {
    const holder = spawn(process.execPath, [launcher, "-e", `
      import { tryFileLock } from ${JSON.stringify(path.join(root, "scripts/closed-loop/lock.ts"))};
      console.log(process.pid, tryFileLock(${JSON.stringify(path.join(root, ".git/gbp-closed-loop/send.flock"))}).state);
      setInterval(() => {}, 1000);
    `], { cwd: root, env: fixtureEnv(), stdio: ["ignore", "pipe", "ignore"] });
    const exited = once(holder, "exit");
    const [pid, state] = String((await once(holder.stdout, "data"))[0]).trim().split(" ");
    try {
      expect(state).toBe("acquired");
      const blocked = invoke(["--no-summary"]);
      expect(blocked.status).toBe(0);
      expect(blocked.stderr).toContain("別の送出が動いています");
      expect(recordedCalls()).toEqual([]);
      expect(fs.existsSync(index)).toBe(false);
    } finally {
      process.kill(Number(pid), "SIGKILL");
      await exited;
    }
    expect(invoke(["--no-summary"]).status).toBe(0);
    expect(savedEntries()).toMatchObject([{ windowId: "w1", feedbackIssue: 321 }]);
  });

  describe("checkout ごとの以前の置き場", () => {
    let old: string;
    let oldIndex: string;

    beforeEach(() => {
      old = path.join(root, "tmp", "closed-loop");
      oldIndex = path.join(root, ".agents", "private", "closed_loop_index.json");
      fs.mkdirSync(path.join(old, "marks"), { recursive: true });
      fs.mkdirSync(path.dirname(oldIndex), { recursive: true });
      for (const id of ["old-sent", "old-unsent"]) {
        fs.cpSync(path.join(root, ".git/gbp-closed-loop/marks/w1"), path.join(old, "marks", id), { recursive: true });
      }
      fs.writeFileSync(oldIndex, JSON.stringify({ entries: [{ windowId: "old-sent", feedbackIssue: 7, updatedAt: 1 }] }));
      fs.mkdirSync(path.join(old, "send.lock"));
    });

    it("未送出の窓だけを送り、結果をその置き場の索引に残す", () => {
      const result = invoke(["--no-summary"]);
      expect(result.status).toBe(0);
      expect(result.stdout).toContain("以前の置き場: 送出 1 件");
      expect(createCalls().map(({ args }) => args[5])).toEqual([
        "[feedback] feature/fixture (w1)", "[feedback] feature/fixture (old-unsent)",
      ]);
      expect(savedEntries()).toMatchObject([{ windowId: "w1", feedbackIssue: 321 }]);
      expect(JSON.parse(fs.readFileSync(oldIndex, "utf8")).entries)
        .toMatchObject([{ windowId: "old-sent", feedbackIssue: 7 }, { windowId: "old-unsent", feedbackIssue: 322 }]);
      expect(invoke(["--no-summary"]).status).toBe(0);
      expect(createCalls()).toHaveLength(2);
    });

    it("作成結果が未確定の窓を、その置き場から再試行する", () => {
      const attempt = path.join(old, "send-attempts", "old-unsent.json");
      expect(invoke(["--no-summary"], false, "not-created").status).toBe(0);
      expect(fs.existsSync(attempt)).toBe(true);
      expect(invoke(["--retry-unconfirmed", "old-unsent", "--no-summary"]).status).toBe(0);
      expect(fs.existsSync(attempt)).toBe(false);
      expect(fs.existsSync(index)).toBe(false);
    });
  });

  it("checkout に一時置きされた打刻を、送出の前に窓へ移す", () => {
    const script = path.join(root, ".agents/closed-loop/marks.sh");
    fs.copyFileSync(path.resolve(import.meta.dirname, "../../../.agents/closed-loop/marks.sh"), script);
    fs.chmodSync(script, 0o755);
    const staged = path.join(root, "tmp", "closed-loop", "staged", "session.claude.s1");
    fs.mkdirSync(staged, { recursive: true });
    fs.writeFileSync(path.join(staged, "160.reviewStartedAt.1"), `refs/heads/feature/fixture\t-\n\n${fs.realpathSync(root)}\n`);
    const mark = path.join(root, ".git/gbp-closed-loop/marks/w1/reviewStartedAt");

    expect(invokeShell(["--dry-run"]).status).toBe(0);
    expect(fs.existsSync(mark)).toBe(false);
    expect(invokeShell(["--no-summary"]).status).toBe(0);
    expect(fs.readFileSync(mark, "utf8")).toBe("160\n");
    expect(fs.existsSync(staged)).toBe(false);
    expect(createCalls()).toHaveLength(1);
  });

  it("ロックのコマンドが無ければ、理由を出して送らない", () => {
    for (const name of LOCKERS) fs.rmSync(path.join(bin, name), { force: true });
    const result = invoke(["--no-summary"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("flock も lockf も使えない");
    expect(recordedCalls()).toEqual([]);
  });

  it.each([["--no-summary"], ["--retry-unconfirmed", "w1", "--no-summary"]])("送出だけが落ちて gh が作成を続けている間は、次の送出を始めない (%s)", async (...args) => {
    seedIndex();
    const child = spawn(process.execPath, [launcher, path.join(root, "scripts/closed-loop/send/index.ts"), "--no-summary"],
      { cwd: root, env: fixtureEnv("orphan"), stdio: "ignore" });
    await once(child, "exit");
    expect(fs.existsSync(remote)).toBe(false);
    expect(invoke(args).stderr).toContain("別の送出が動いています");
    fs.writeFileSync(path.join(root, "release"), "");
    let next = invoke(["--no-summary"]);
    for (let n = 0; n < 40 && next.stderr.includes("別の送出が動いています"); n += 1) {
      await delay(50);
      next = invoke(["--no-summary"]);
    }
    expect(next.status).toBe(0);
    expect(createCalls()).toHaveLength(1);
    expect(savedEntries()).toMatchObject([{ windowId: "other" }, { windowId: "w1", feedbackIssue: 321 }]);
  }, 30_000);

  it.each(["broken", "read-fails", "list-error"])("障害時は索引を上書きしない (%s)", (scenario) => {
    const { original } = seedIndex();
    const expected = scenario === "broken" ? original.slice(0, -1) : original;
    fs.writeFileSync(index, expected);
    expect(invoke([], false, scenario).status).toBe(1);
    expect(fs.readFileSync(index, "utf8")).toBe(expected);
    expect(createCalls()).toEqual([]);
    expect(fs.existsSync(attempts)).toBe(false);
  });

  it("索引がリンク切れでも初回とみなさない", () => {
    fs.symlinkSync(path.join(root, "missing-index"), index);
    expect(invoke([]).status).toBe(1);
    expect(fs.lstatSync(index).isSymbolicLink()).toBe(true);
    expect(createCalls()).toEqual([]);
  });

  it.each(["lost", "invalid-url", "crash", "save-fails"])("既に作った Issue に再接続する (%s)", (scenario) => {
    const { other, original } = seedIndex();
    invoke([], false, scenario);
    expect(fs.readFileSync(index, "utf8")).toBe(original);
    expect(createCalls()).toHaveLength(1);
    expect(fs.existsSync(path.join(attempts, "w1.json"))).toBe(true);
    expect(invoke([], false, "hidden").status).toBe(0);
    expect(fs.readFileSync(index, "utf8")).toBe(original);
    expect(createCalls()).toHaveLength(1);
    fs.rmSync(path.join(root, ".git/gbp-closed-loop/marks/w1"), { recursive: true });
    expect(invoke([]).status).toBe(0);
    expect(savedEntries()).toMatchObject([other, { windowId: "w1", branch: "feature/fixture", feedbackIssue: 321 }]);
    expect(createCalls()).toHaveLength(1);
    expect(fs.existsSync(path.join(attempts, "w1.json"))).toBe(false);
  });

  it("作成試行の記録が失敗した場合は作成を呼ばない", () => {
    const { original } = seedIndex();
    expect(invoke([], false, "journal-fails").status).toBe(1);
    expect(fs.readFileSync(index, "utf8")).toBe(original);
    expect(createCalls()).toEqual([]);
  });

  it.each(["before-create", "not-created"])("未確定0件は窓を明示したときだけ再試行する (%s)", (scenario) => {
    const { other } = seedIndex();
    invoke([], false, scenario);
    const mark = path.join(root, ".git/gbp-closed-loop/marks");
    fs.cpSync(path.join(mark, "w1"), path.join(mark, "w2"), { recursive: true });
    expect(invoke(["--retry-unconfirmed", "w2"]).status).toBe(1);
    expect(invokeShell(["--retry-unconfirmed", "w1"]).status).toBe(0);
    expect(createCalls().map(({ args }) => args[5])).toEqual(
      Array(scenario === "before-create" ? 1 : 2).fill("[feedback] feature/fixture (w1)"),
    );
    expect(savedEntries()).toMatchObject([other, { windowId: "w1", branch: "feature/fixture", feedbackIssue: 321 }]);
  });

  it("索引保存直後の中断で残った試行を片付け、再起票しない", () => {
    expect(invoke([], false, "after-index").status).toBe(1);
    expect(savedEntries()).toMatchObject([{ windowId: "w1", feedbackIssue: 321 }]);
    expect(fs.existsSync(path.join(attempts, "w1.json"))).toBe(true);
    expect(invoke([]).status).toBe(0);
    expect(fs.existsSync(path.join(attempts, "w1.json"))).toBe(false);
    expect(createCalls()).toHaveLength(1);
  });

  it("試行だけが残る場合は一覧に反映されるまで再投稿を保留する", () => {
    seedIndex();
    invoke([], false, "lost");
    fs.unlinkSync(index);
    expect(invoke([], false, "hidden").status).toBe(0);
    expect(createCalls()).toHaveLength(1);
    expect(fs.existsSync(index)).toBe(false);
    expect(invoke([]).status).toBe(0);
    expect(savedEntries()).toMatchObject([{ windowId: "w1", feedbackIssue: 321 }]);
    expect(createCalls()).toHaveLength(1);
  });

  it("旧番号なしの窓を既存 Issue と照合し、親と本文の帰属を索引に反映する", () => {
    const observations = path.join(root, ".git/gbp-closed-loop/marks/w1/branchObservations");
    fs.unlinkSync(observations);
    expect(invoke([]).status).toBe(0);
    fs.writeFileSync(observations, "refs/heads/feature/restored\t-\n");
    fs.writeFileSync(index, JSON.stringify({ entries: [{ windowId: "w1", branch: "feature/incorrect", parentIssue: 7 }] }));
    expect(invoke([]).status).toBe(0);
    expect(savedEntries()).toMatchObject([{ windowId: "w1", parentIssue: 7, feedbackIssue: 321 }]);
    expect(savedEntries()[0].branch).toBeUndefined();
    expect(createCalls()).toHaveLength(1);
    expect(recordedCalls().some(({ args }) => args[0] === "pr")).toBe(false);
  });

  it("別の送出先の試行からは作成も復旧も行わない", () => {
    const journal = path.join(attempts, "w1.json");
    fs.mkdirSync(attempts);
    fs.writeFileSync(journal, JSON.stringify({ windowId: "w1", repository: "https://example.invalid/other/repo" }));
    expect(invokeShell(["--retry-unconfirmed", "w1"]).status).toBe(0);
    expect(fs.existsSync(journal)).toBe(true);
    expect(createCalls()).toEqual([]);
    expect(fs.existsSync(index)).toBe(false);
  });

  it("明示再試行中のフックは同じ窓を起票しない", async () => {
    invoke([], false, "not-created");
    const child = spawn(process.execPath, [
      launcher, path.join(root, "scripts/closed-loop/send/index.ts"), "--retry-unconfirmed", "w1",
    ], { cwd: home, env: fixtureEnv("concurrent"), stdio: "ignore" });
    const done = new Promise((resolve) => child.once("exit", resolve));
    try {
      for (let elapsed = 0; !fs.existsSync(remote) && elapsed < 5000; elapsed += 25) await delay(25);
      expect(fs.existsSync(remote)).toBe(true);
      expect(invokeShell(["--hook"]).status).toBe(0);
      expect(await done).toBe(0);
      expect(JSON.parse(fs.readFileSync(remote, "utf8"))).toHaveLength(1);
      expect(createCalls()).toHaveLength(2);
    } finally {
      if (child.exitCode === null) child.kill();
    }
  });

  it("Codex の窓も明示要約で期間内の自分の発話だけを読み、GitHub と索引に書かない", () => {
    codexWindow();
    const result = invokeShell(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain("要約できました");
    const [request, ...rest] = recordedCalls() as Array<{ name: string; args: string[]; input: string; cwd: string }>;
    expect(rest).toEqual([]);
    expect(request.name).toBe("claude");
    expect(request.input).toContain("Codex の合成発話");
    expect(request.input).toContain("クライアント: codex");
    expect(request.input).not.toMatch(/開始前の合成発話|終了後の合成発話|別の checkout の合成発話/);
    expect(request.cwd).not.toBe(root);
    expect(request.args).toEqual(expect.arrayContaining(["--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence"]));
    expectNoWrites();
  });

  it.each([
    ["セッション ID 違い", {}, "c2"],
    ["Claude の打刻と混在", { claudeSessionId: "c1\n" }, "c1"],
    ["Codex のセッション ID の欠落", { codexSessionId: "" }, "c1"],
    ["rollout の欠落", { codexTranscript: "" }, "c1"],
  ])("対象を確かめられない Codex の窓はモデルを呼ばない (%s)", (_, marks, session) => {
    codexWindow({ marks });
    const result = invoke(["--preview-summary", "wc", session]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("一致しません");
    expect(recordedCalls()).toEqual([]);
    expectNoWrites();
  });

  it("閉じていない Codex の窓はモデルを呼ばない", () => {
    codexWindow({ marks: { closedAt: "" } });
    const result = invoke(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("閉じていません");
    expect(recordedCalls()).toEqual([]);
    expectNoWrites();
  });

  it.each([
    ["rollout の欠測", (rollout: string) => fs.rmSync(rollout)],
    ["rollout のシンボリックリンク", (rollout: string) => {
      const other = rollout.replace("rollout-c1", "rollout-other");
      fs.renameSync(rollout, other);
      fs.symlinkSync(other, rollout);
    }],
  ])("読める記録が無い Codex の窓はモデルを呼ばない (%s)", (_, alter) => {
    alter(codexWindow());
    const result = invoke(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("読める記録がありません");
    expect(recordedCalls()).toEqual([]);
    expectNoWrites();
  });

  it.each([
    ["形式不明のヘッダ", () => ({ type: "unknown" })],
    ["別のセッションのヘッダ", () => ({ payload: { id: "c2", cwd: root } })],
  ])("所属を確かめられない rollout はモデルを呼ばない (%s)", (_, header) => {
    codexWindow({ header: header() });
    const result = invoke(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("読める記録がありません");
    expect(recordedCalls()).toEqual([]);
    expectNoWrites();
  });

  it("この clone の外で作業した Codex の発話はモデルに渡さない", () => {
    codexWindow({ header: { payload: { id: "c1", cwd: path.join(path.dirname(root), "other-repository") } } });
    const result = invoke(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("要約がありません (no-candidates)");
    expect(recordedCalls()).toEqual([]);
    expectNoWrites();
  });

  it("実質的な打刻がある Codex の窓で記録を読めなければ欠測として扱う", () => {
    fs.rmSync(codexWindow({ marks: { commitAt: "150\n" } }));
    const result = invoke(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("(missing)");
    expect(recordedCalls()).toEqual([]);
  });

  it("本文を確かめられる発話が無い Codex の窓はモデルを呼ばない", () => {
    const at = new Date(140_000).toISOString();
    codexWindow({ lines: [{ timestamp: at, type: "event_msg", payload: { type: "user_message", message: "違う、Codex の合成発話です" } }] });
    const result = invoke(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("(no-candidates)");
    expect(recordedCalls()).toEqual([]);
  });

  it("モデルが無い場合は Codex の窓の要約を失敗として扱い、モデルを呼ばない", () => {
    codexWindow();
    fs.rmSync(path.join(bin, "claude"));
    const result = invoke(["--preview-summary", "wc", "c1"]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("(failed)");
    expect(recordedCalls()).toEqual([]);
    expectNoWrites();
  });

  it("モデルが失敗した場合は Codex の窓の要約を失敗として扱う", () => {
    codexWindow();
    const result = invoke(["--preview-summary", "wc", "c1"], true);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain("(failed)");
    expect(recordedCalls().map(({ name }) => name)).toEqual(["claude"]);
    expectNoWrites();
  });

  it("既定の送出は Codex の窓を要約せず計測値だけで起票する", () => {
    codexWindow();
    expect(invoke(["--transcripts", projects]).status).toBe(0);
    const models = recordedCalls().filter(({ name }) => name === "claude") as Array<{ name: string; args: string[]; input: string }>;
    expect(models).toHaveLength(1);
    expect(models[0].input).toContain("合成の原文");
    const codexBody = createCalls().map(({ args }) => args[7]).find((body) => body.includes("client: codex"));
    expect(codexBody).toContain("summary_state: unsupported");
    expect(codexBody).not.toContain("合成発話");
    expect(savedEntries()).toMatchObject([{ windowId: "w1" }, { windowId: "wc" }]);
  });

  it("Codex の窓の再試行も要約せず計測値だけで起票する", () => {
    codexWindow();
    expect(invoke(["--transcripts", projects, "--no-summary"], false, "not-created").status).toBe(0);
    expect(invoke(["--retry-unconfirmed", "wc", "--transcripts", projects]).status).toBe(0);
    expect(recordedCalls().some(({ name }) => name === "claude")).toBe(false);
    const retried = createCalls().at(-1)?.args[7];
    expect(retried).toContain("client: codex");
    expect(retried).toContain("summary_state: unsupported");
    expect(retried).not.toContain("合成発話");
  });

  it("Codex の窓を含む送出予定もモデルと GitHub に接続せず書き込まない", () => {
    codexWindow();
    const result = invoke(["--transcripts", projects, "--dry-run"]);
    expect(result.status).toBe(0);
    expect(result.stdout).toContain("送出予定 2 件");
    expect(recordedCalls().map(({ name }) => name)).toEqual(["git", "git"]);
    expectNoWrites();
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
