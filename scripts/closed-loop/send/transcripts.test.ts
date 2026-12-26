import { constants as bufferConstants } from "node:buffer";
import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import zlib from "node:zlib";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Window } from "../windows";
import { sessionFactsFor } from "./transcripts";

let fixture: string;
let checkout: string;
let home: string;
let claude: string;
let projects: string;
let common: string;
let active: string;
let archive: string;

beforeEach(() => {
  fixture = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "loop-transcripts-")));
  checkout = path.join(fixture, "worktree");
  home = path.join(fixture, "codex");
  projects = path.join(fixture, "claude");
  claude = path.join(projects, "started-here");
  common = path.join(checkout, ".git");
  active = path.join(home, "sessions", "2026", "12", "24", "rollout-c1.jsonl");
  archive = path.join(home, "archived_sessions", path.basename(active));
  for (const dir of [checkout, claude, path.dirname(active), path.dirname(archive)]) {
    fs.mkdirSync(dir, { recursive: true });
  }
  execFileSync("git", ["init", "--quiet", "--template=", checkout]);
});

afterEach(() => {
  vi.restoreAllMocks();
  fs.rmSync(fixture, { recursive: true, force: true });
});

function writeCodex(file: string, cwd: string, id = "c1"): string {
  fs.writeFileSync(file, [
    { type: "session_meta", payload: { id, cwd } },
    { type: "event_msg", timestamp: new Date(120_000).toISOString(), payload: { type: "user_message" } },
  ].map((event) => JSON.stringify(event)).join("\n"));
  return file;
}

function compress(file: string): string {
  fs.writeFileSync(file + ".zst", zlib.zstdCompressSync(fs.readFileSync(file)));
  fs.unlinkSync(file);
  return file + ".zst";
}

function writeClaude(sessionId: string, events: ReadonlyArray<{ at: number; cwd: string; id: string }>): void {
  fs.writeFileSync(path.join(claude, `${sessionId}.jsonl`), events.map(({ at, cwd, id }) => JSON.stringify({
    type: "user", timestamp: new Date(at * 1000).toISOString(), cwd, sessionId: id,
    message: { content: "合成データ" },
  })).join("\n"));
}

function read(fields: Partial<Window>, from = 100, to = 200) {
  return sessionFactsFor({ id: "w1", marks: {}, codexSessionId: fields.codexTranscript && "c1", ...fields }, common, projects, home, from, to);
}

describe("sessionFactsFor", () => {
  describe("正常系", () => {
    it("許可領域の同じセッションの Codex ログを集計する", () => {
      writeCodex(active, checkout);
      expect(read({ codexTranscript: active, codexSessionId: "c1" })?.facts.prompts).toBe(1);
    });

    it("元ファイルが移動した場合は同じ名前のアーカイブを照合する", () => {
      writeCodex(archive, checkout);
      expect(read({ codexTranscript: active, codexSessionId: "c1" })?.facts.prompts).toBe(1);
      expect(read({ codexTranscript: archive })?.facts.prompts).toBe(1);
    });

    it("圧縮済みの Codex ログを元の名前の打刻から集計する", () => {
      compress(writeCodex(active, checkout));
      expect(read({ codexTranscript: active, codexSessionId: "c1" })?.facts.prompts).toBe(1);
    });

    it("圧縮済みのアーカイブを元の名前とアーカイブの打刻から集計する", () => {
      compress(writeCodex(archive, checkout));
      expect(read({ codexTranscript: active, codexSessionId: "c1" })?.facts.prompts).toBe(1);
      expect(read({ codexTranscript: archive, codexSessionId: "c1" })?.facts.prompts).toBe(1);
    });

    it("平文、圧縮済み、アーカイブの平文、圧縮済みのアーカイブの順に最初に存在する記録を読む", () => {
      compress(writeCodex(active, checkout, "c2"));
      writeCodex(active, checkout);
      expect(read({ codexTranscript: active, codexSessionId: "c1" })?.facts.prompts).toBe(1);
      compress(active);
      writeCodex(archive, checkout, "c2");
      expect(read({ codexTranscript: active, codexSessionId: "c1" })?.facts.prompts).toBe(1);
      fs.unlinkSync(active + ".zst");
      compress(archive);
      writeCodex(archive, checkout);
      expect(read({ codexTranscript: active, codexSessionId: "c1" })?.facts.prompts).toBe(1);
    });

    it("圧縮済みの記録は文字列の上限を指定して展開する", () => {
      compress(writeCodex(active, checkout));
      const decompress = vi.spyOn(zlib, "zstdDecompressSync");
      expect(read({ codexTranscript: active })?.facts.prompts).toBe(1);
      expect(decompress).toHaveBeenCalledWith(expect.any(Buffer), { maxOutputLength: bufferConstants.MAX_STRING_LENGTH });
    });

    it("Codex home の別名でも実パスと設定上のパスを読める", () => {
      const alias = path.join(fixture, "home-alias");
      fs.symlinkSync(home, alias);
      writeCodex(active, checkout);
      const contents = (file: string) =>
        sessionFactsFor({ id: "w1", marks: {}, codexTranscript: file, codexSessionId: "c1" }, common, projects, alias, 100, 200);
      expect(contents(active)?.facts.prompts).toBe(1);
      expect(contents(path.join(alias, path.relative(home, active)))?.facts.prompts).toBe(1);
    });

    it("同一 checkout のサブディレクトリで開始した Codex ログを数える", () => {
      const nested = path.join(checkout, "subdirectory");
      fs.mkdirSync(nested);
      writeCodex(active, nested);
      expect(read({ codexTranscript: active })?.facts.prompts).toBe(1);
      expect(read({ codexTranscript: active }, 130, 140)).toBeUndefined();
    });

    it("Codex は全部の作業を数え、要約に渡すのは turn_context がこの clone を指す間の分だけにする", () => {
      fs.writeFileSync(active, [
        { type: "session_meta", payload: { id: "c1", cwd: checkout } },
        { type: "turn_context", timestamp: new Date(90_000).toISOString(), payload: { cwd: fixture } },
        { type: "event_msg", timestamp: new Date(120_000).toISOString(), payload: { type: "user_message" } },
        { type: "turn_context", timestamp: new Date(130_000).toISOString(), payload: { cwd: checkout } },
        { type: "event_msg", timestamp: new Date(140_000).toISOString(), payload: { type: "user_message", cwd: fixture } },
        { type: "event_msg", timestamp: new Date(150_000).toISOString(), payload: { type: "user_message" } },
      ].map((event) => JSON.stringify(event)).join("\n"));
      const result = read({ codexTranscript: active, codexSessionId: "c1" });
      expect(result?.facts.prompts).toBe(3);
      expect(result?.events.map(({ at }) => at)).toEqual([150]);
    });

    it("Claude は全部の作業を数え、要約に渡すのはこの clone の worktree の分だけにする", () => {
      const linked = path.join(fixture, "linked");
      const author = ["-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"];
      execFileSync("git", ["-C", checkout, ...author, "commit", "--quiet", "--allow-empty", "--no-verify", "-m", "fixture"]);
      execFileSync("git", ["-C", checkout, ...author, "worktree", "add", "--quiet", "--detach", linked]);
      const other = path.join(fixture, "other-repository");
      execFileSync("git", ["init", "--quiet", "--template=", other]);
      writeClaude("s1", [
        { at: 120, cwd: checkout, id: "s1" },
        { at: 125, cwd: linked, id: "s1" },
        { at: 130, cwd: other, id: "s1" },
        { at: 135, cwd: path.join(fixture, "removed"), id: "s1" },
        { at: 140, cwd: checkout, id: "s2" },
      ]);
      const created = path.join(common, "worktrees", "linked", "commondir");
      fs.utimesSync(created, 125, 125);
      const result = read({ claudeSessionId: "s1" });
      expect(result?.facts.prompts).toBe(4);
      expect(result?.events.map(({ at }) => at)).toEqual([120, 125]);

      fs.utimesSync(created, 126, 126);
      expect(read({ claudeSessionId: "s1" })?.events.map(({ at }) => at)).toEqual([120]);
      writeCodex(active, linked);
      expect(read({ codexTranscript: active })?.facts.prompts).toBe(1);
      expect(read({ codexTranscript: active })?.events).toEqual([]);
      fs.utimesSync(created, 120, 120);
      expect(read({ codexTranscript: active })?.events).toHaveLength(1);
    });

    it("呼び出し元の GIT_DIR と、この clone を指す .git ファイルに惑わされない", () => {
      const forged = path.join(fixture, "forged");
      fs.mkdirSync(forged);
      fs.writeFileSync(path.join(forged, ".git"), `gitdir: ${common}\n`);
      writeClaude("s1", [
        { at: 120, cwd: checkout, id: "s1" },
        { at: 125, cwd: forged, id: "s1" },
        { at: 130, cwd: fixture, id: "s1" },
      ]);
      vi.stubEnv("GIT_DIR", common);
      const result = read({ claudeSessionId: "s1" });
      vi.unstubAllEnvs();
      expect(result?.facts.prompts).toBe(3);
      expect(result?.events.map(({ at }) => at)).toEqual([120]);
    });

    it("別の checkout で再開したセッションの記録を合わせ、写された行を二重に数えない", () => {
      writeClaude("s1", [{ at: 120, cwd: checkout, id: "s1" }]);
      const original = path.join(claude, "s1.jsonl");
      const first = fs.readFileSync(original, "utf8");
      const resumed = path.join(projects, "resumed-here");
      fs.mkdirSync(resumed);
      fs.renameSync(original, path.join(resumed, "s1.jsonl"));
      writeClaude("s1", [{ at: 130, cwd: checkout, id: "s1" }]);
      fs.appendFileSync(original, "\n" + first);
      expect(read({ claudeSessionId: "s1" })?.facts.prompts).toBe(2);
    });
  });

  describe("異常系", () => {
    it("形式の異なるパス、境界の不足、ディレクトリを欠測にする", () => {
      expect(read({ codexSessionId: "c1" })).toBeUndefined();
      expect(read({ codexTranscript: "relative.jsonl" })).toBeUndefined();
      expect(read({ codexTranscript: active + ".bak" })).toBeUndefined();
      expect(read({ codexTranscript: archive })).toBeUndefined();
      expect(sessionFactsFor({ id: "w", marks: {} }, common, projects, home, undefined, 200)).toBeUndefined();
      expect(sessionFactsFor({ id: "w", marks: {} }, common, projects, home, 100, undefined)).toBeUndefined();
      fs.mkdirSync(active);
      expect(read({ codexTranscript: active })).toBeUndefined();
    });

    it("Codex home や Claude の記録の置き場が無ければ欠測にする", () => {
      const missing = path.join(fixture, "missing");
      expect(sessionFactsFor({ id: "w", marks: {}, codexTranscript: active, codexSessionId: "c1" }, common, projects, missing, 100, 200)).toBeUndefined();
      expect(sessionFactsFor({ id: "w", marks: {}, claudeSessionId: "s1" }, common, missing, home, 100, 200)).toBeUndefined();
    });

    it("圧縮済みの記録を直接指す打刻は欠測にする", () => {
      const compressed = compress(writeCodex(active, checkout));
      expect(read({ codexTranscript: compressed })).toBeUndefined();
    });

    it("圧縮済みの記録が別名、ディレクトリ、圧縮されていない中身、末尾欠けならアーカイブに切り替えず欠測にする", () => {
      writeCodex(archive, checkout);
      const other = compress(writeCodex(active.replace("rollout-c1", "rollout-other"), checkout));
      fs.symlinkSync(other, active + ".zst");
      expect(read({ codexTranscript: active })).toBeUndefined();
      fs.unlinkSync(active + ".zst");
      fs.mkdirSync(active + ".zst");
      expect(read({ codexTranscript: active })).toBeUndefined();
      fs.rmdirSync(active + ".zst");
      writeCodex(active + ".zst", checkout);
      expect(read({ codexTranscript: active })).toBeUndefined();
      const whole = fs.readFileSync(other);
      fs.writeFileSync(active + ".zst", whole.subarray(0, whole.length - 4));
      expect(read({ codexTranscript: active })).toBeUndefined();
    });

    it("平文の記録を検証できなければ圧縮済みの記録に切り替えない", () => {
      compress(writeCodex(active, checkout));
      fs.symlinkSync(writeCodex(active.replace("rollout-c1", "rollout-other"), checkout), active);
      expect(read({ codexTranscript: active })).toBeUndefined();
      fs.unlinkSync(active);
      fs.mkdirSync(active);
      expect(read({ codexTranscript: active })).toBeUndefined();
    });

    it("許可領域内の別名ディレクトリは辿らない", () => {
      writeCodex(active, checkout);
      const alias = path.join(home, "sessions", "alias");
      fs.symlinkSync(path.dirname(active), alias);
      expect(read({ codexTranscript: path.join(alias, path.basename(active)) })).toBeUndefined();
    });

    it("開いた記述子の種類またはファイル識別子が変われば読まない", () => {
      writeCodex(active, checkout);
      writeCodex(archive, checkout);
      const stat = vi.spyOn(fs, "fstatSync");
      stat.mockImplementationOnce(() => ({ ...fs.statSync(active), isFile: () => false }) as fs.Stats);
      expect(read({ codexTranscript: active })).toBeUndefined();
      stat.mockImplementationOnce(() => fs.statSync(archive));
      expect(read({ codexTranscript: active })).toBeUndefined();
      stat.mockImplementationOnce(() => ({ ...fs.statSync(active), dev: -1, isFile: () => true }) as fs.Stats);
      expect(read({ codexTranscript: active })).toBeUndefined();
      const realpath = fs.realpathSync;
      vi.spyOn(fs, "realpathSync").mockImplementation((file) => file === active ? archive : realpath(file));
      expect(read({ codexTranscript: active })).toBeUndefined();
    });

    it("読取エラーではアーカイブに切り替えない", () => {
      writeCodex(active, checkout);
      writeCodex(archive, checkout);
      const open = fs.openSync;
      vi.spyOn(fs, "openSync").mockImplementation((p, flags, mode) => {
        if (p === active) throw Object.assign(new Error("fixture"), { code: "EACCES" });
        return open(p, flags, mode);
      });
      expect(read({ codexTranscript: active })).toBeUndefined();
    });

    it("許可範囲外と、許可範囲内から外を指すリンクを欠測にする", () => {
      const outside = path.join(fixture, path.basename(active));
      writeCodex(outside, checkout);
      writeCodex(archive, checkout);
      expect(read({ codexTranscript: outside })).toBeUndefined();
      fs.symlinkSync(outside, active);
      expect(read({ codexTranscript: active })).toBeUndefined();
    });

    it("Codex ログのセッションと形式を確認できなければ欠測にする", () => {
      writeCodex(active, checkout, "invalid/id");
      expect(read({ codexTranscript: active })).toBeUndefined();
      fs.writeFileSync(active, JSON.stringify({ type: "session_meta", payload: {} }));
      expect(read({ codexTranscript: active })).toBeUndefined();
      fs.writeFileSync(active, "null\n");
      expect(read({ codexTranscript: active })).toBeUndefined();
      writeCodex(active, checkout, "wrong-session");
      expect(read({ codexTranscript: active, codexSessionId: "c1" })).toBeUndefined();
      fs.writeFileSync(active, "{");
      expect(read({ codexTranscript: active })).toBeUndefined();
      fs.unlinkSync(active);
      expect(read({ codexTranscript: active })).toBeUndefined();
    });

    it("Claude の指定セッションだけを集計し、作業場所の無い行は要約に渡さない", () => {
      writeClaude("s1", [
        { at: 120, cwd: checkout, id: "s1" },
        { at: 125, cwd: fixture, id: "s1" },
        { at: 130, cwd: checkout, id: "s2" },
        { at: 135, cwd: checkout, id: "s1" },
        { at: 136, cwd: fixture, id: "s1" },
      ]);
      writeClaude("s2", [{ at: 120, cwd: checkout, id: "s2" }]);
      expect(read({ claudeSessionId: "s1" })?.events.map(({ at }) => at)).toEqual([120, 135]);
      expect(read({ claudeSessionId: "s1" })?.facts.prompts).toBe(4);
      expect(read({})).toBeUndefined();
      expect(read({ claudeSessionId: "bad/id" })).toBeUndefined();
      expect(sessionFactsFor({ id: "w", marks: {}, claudeSessionId: "s1" }, common, undefined, home, 100, 200)).toBeUndefined();
      const original = path.join(claude, "s1.jsonl");
      fs.appendFileSync(original, "\n" + JSON.stringify({
        type: "user", timestamp: new Date(141_000).toISOString(), sessionId: "s1", message: { content: "合成データ" },
      }));
      expect(read({ claudeSessionId: "s1" })?.facts.prompts).toBe(5);
      expect(read({ claudeSessionId: "s1" })?.events.map(({ at }) => at)).toEqual([120, 135]);
      fs.unlinkSync(original);
      fs.symlinkSync(path.join(claude, "s2.jsonl"), original);
      expect(read({ claudeSessionId: "s1" })).toBeUndefined();
    });

    it("隣接する窓の境界を二重に集計せず、同秒の窓は欠測にする", () => {
      writeClaude("s1", [120, 200, 220].map((at) => ({ at, cwd: checkout, id: "s1" })));
      const window = { claudeSessionId: "s1" };
      expect(read(window, 100, 200)?.events.map(({ at }) => at)).toEqual([120]);
      expect(read(window, 200, 300)?.events.map(({ at }) => at)).toEqual([220]);
      expect(read(window, 200, 200)).toBeUndefined();
    });
  });
});

it("Claude の並行セッションを別窓に記録し、自動 compact では窓を維持する", () => {
  const script = path.join(checkout, ".agents/closed-loop/marks.sh");
  fs.mkdirSync(path.dirname(script), { recursive: true });
  fs.copyFileSync(fileURLToPath(new URL("../../../.agents/closed-loop/marks.sh", import.meta.url)), script);
  const loop = path.join(common, "gbp-closed-loop");
  const envFile = path.join(fixture, "claude-env");
  const hook = (event: string, sessionId: string, payload = {}) => {
    const result = spawnSync("sh", [script, "--hook", event], {
      input: JSON.stringify({ session_id: sessionId, ...payload }),
      env: { ...process.env, CLAUDE_ENV_FILE: envFile },
      encoding: "utf8",
    });
    expect(result.status).toBe(0);
  };
  const current = (id: string) => fs.readFileSync(path.join(loop, `current.claude.${id}`), "utf8").trim();
  const mark = (window: string, field: string) => path.join(loop, "marks", window, field);

  hook("session-start", "s1", { source: "startup" });
  hook("session-start", "s2", { source: "startup" });
  const first = current("s1");
  const second = current("s2");
  expect(first).not.toBe(second);
  expect(fs.readFileSync(mark(first, "claudeSessionId"), "utf8")).toBe("s1\n");
  expect(fs.readFileSync(envFile, "utf8")).toContain("export GBP_CLAUDE_SESSION_ID=s1\n");
  const stamp = spawnSync("sh", [script, "implStartedAt"], {
    env: { ...process.env, CODEX_SESSION_ID: "", CODEX_THREAD_ID: "", GBP_CLAUDE_SESSION_ID: "s1" },
  });
  expect(stamp.status).toBe(0);
  expect(fs.existsSync(mark(first, "implStartedAt"))).toBe(true);
  hook("pre-compact", "s1", { trigger: "auto" });
  expect(current("s1")).toBe(first);
  hook("pre-compact", "s1", { trigger: "manual" });
  expect(current("s1")).not.toBe(first);
  expect(fs.existsSync(mark(first, "closedAt"))).toBe(true);
  hook("session-end", "s1");
  expect(fs.existsSync(mark(current("s1"), "closedAt"))).toBe(true);
  expect(current("s2")).toBe(second);
  expect(fs.existsSync(mark(second, "closedAt"))).toBe(false);
});
