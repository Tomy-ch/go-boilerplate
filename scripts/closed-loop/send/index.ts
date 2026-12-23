#!/usr/bin/env -S tsx
// 閉じた窓を Feedback Issue へ送出する。
//
// 窓を閉じるのはここではなく .agents/closed-loop/marks.sh。
//
// 届かなかった窓は索引に feedbackIssue を持たないまま残り、次回に持ち越す。
//
// 使い方:
//   tsx scripts/closed-loop/send [--dry-run] [--transcripts <dir>]

import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { findByWindow, needsSend, parseIndex, retireCandidateComments, upsert, type IndexEntry } from "../index-store";
import { issueTitle, renderObservation, type Observation } from "../issue";
import { foldWindowEvents } from "../report";
import { collectWindows, isSubstantive, phasesOf, representativeAt, type MarksReader, type Window } from "../windows";
import { parseSendMode, publicSkillCounts } from "./policy";
import { previewSummary } from "./summary";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const MARKS_DIR = path.join(REPO_ROOT, "tmp", "closed-loop", "marks");
const LOCK_DIR = path.join(path.dirname(MARKS_DIR), "send.lock");
const INDEX_FILE = path.join(REPO_ROOT, ".agents", "private", "closed_loop_index.json");
const SUMMARY_TIMEOUT_MS = 180_000;
const STALE_LOCK_MS = 30 * 60 * 1000;

const marksReader: MarksReader = {
  listWindowIds: () =>
    fs.existsSync(MARKS_DIR)
      ? fs
          .readdirSync(MARKS_DIR, { withFileTypes: true })
          .filter((e) => e.isDirectory())
          .map((e) => e.name)
      : [],
  listFiles: (id) => fs.readdirSync(path.join(MARKS_DIR, id)),
  readFile: (id, file) => fs.readFileSync(path.join(MARKS_DIR, id, file), "utf8"),
};

function readIndex() {
  try {
    return parseIndex(JSON.parse(fs.readFileSync(INDEX_FILE, "utf8")));
  } catch {
    return parseIndex(undefined);
  }
}

function writeIndex(store: { entries: readonly IndexEntry[] }): void {
  const directory = path.dirname(INDEX_FILE);
  fs.mkdirSync(directory, { recursive: true });
  const temporary = fs.mkdtempSync(path.join(directory, ".closed-loop-index-"));
  try {
    const file = path.join(temporary, "index.json");
    fs.writeFileSync(file, `${JSON.stringify(store, null, 2)}\n`);
    fs.renameSync(file, INDEX_FILE);
  } finally {
    fs.rmSync(temporary, { recursive: true, force: true });
  }
}

function acquireSendLock(): boolean {
  fs.mkdirSync(path.dirname(LOCK_DIR), { recursive: true });
  try {
    fs.mkdirSync(LOCK_DIR);
    return true;
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
  }
  const recovery = `${LOCK_DIR}.recovery`;
  try {
    fs.mkdirSync(recovery);
  } catch {
    return false;
  }
  try {
    const lock = fs.lstatSync(LOCK_DIR);
    if (!lock.isDirectory() || Date.now() - lock.mtimeMs <= STALE_LOCK_MS) return false;
    fs.rmdirSync(LOCK_DIR);
    fs.mkdirSync(LOCK_DIR);
    return true;
  } catch {
    return false;
  } finally {
    fs.rmdirSync(recovery);
  }
}

function gh(args: string[]): string {
  return execFileSync("gh", args, { encoding: "utf8" }).trim();
}

function runModel(prompt: string): string {
  return execFileSync("claude", [
    "-p", "--model", "sonnet", "--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence",
  ], {
    cwd: os.tmpdir(),
    encoding: "utf8",
    input: prompt,
    stdio: ["pipe", "pipe", "ignore"],
    timeout: SUMMARY_TIMEOUT_MS,
  });
}

/** 窓のブランチ。打刻には無いので git から引く。窓ごとに違う値は取れないため現在値を使う。 */
function currentBranch(): string | undefined {
  try {
    const b = execFileSync("git", ["rev-parse", "--abbrev-ref", "HEAD"], { encoding: "utf8" }).trim();
    return b === "HEAD" ? undefined : b;
  } catch {
    return undefined;
  }
}

/** ブランチに紐づく PR 番号。無ければ undefined。 */
function prFor(branch: string): number | undefined {
  try {
    const out = gh(["pr", "list", "--head", branch, "--state", "all", "--limit", "1", "--json", "number"]);
    const parsed: unknown = JSON.parse(out);
    const first = Array.isArray(parsed) ? parsed[0] : undefined;
    const n = typeof first === "object" && first !== null ? (first as { number?: unknown }).number : undefined;
    return typeof n === "number" ? n : undefined;
  } catch {
    return undefined;
  }
}

/**
 * 窓の期間に落ちるイベントだけを畳む。
 *
 * ディレクトリ全体を畳むと、窓 1 件の本文に全期間の合計が載る。窓ごとの数字であることが
 * 前提の集計なので、期間で絞るのはここの責務になる。
 */
function readTranscripts(dir: string): string[] {
  const contents: string[] = [];
  for (const f of fs.readdirSync(dir).filter((n) => n.endsWith(".jsonl"))) {
    try {
      contents.push(fs.readFileSync(path.join(dir, f), "utf8"));
    } catch {
      // 読めないファイルは無いものとして扱う
    }
  }
  return contents;
}

function sessionFactsFor(window: Window, dir: string | undefined, from: number | undefined, to: number | undefined) {
  if (from === undefined || to === undefined) return undefined;
  if (window.codexTranscript !== undefined) {
    if (!path.isAbsolute(window.codexTranscript) || path.extname(window.codexTranscript) !== ".jsonl") return undefined;
    try {
      const transcript = fs.openSync(window.codexTranscript, fs.constants.O_RDONLY | fs.constants.O_NONBLOCK);
      try {
        if (!fs.fstatSync(transcript).isFile()) return undefined;
        const contents = fs.readFileSync(transcript, "utf8");
        const result = foldWindowEvents([contents], { from, to }, "codex");
        return result.events.length > 0 ? result : undefined;
      } finally {
        fs.closeSync(transcript);
      }
    } catch {
      return undefined;
    }
  }
  if (dir === undefined || !fs.existsSync(dir)) return undefined;
  return foldWindowEvents(readTranscripts(dir), { from, to });
}

function readPreviewEvents(sessionId: string, from: number, to: number) {
  const home = fs.realpathSync(os.homedir());
  const project = REPO_ROOT.replace(/[^a-zA-Z0-9-]/g, "-");
  const dir = path.join(home, ".claude", "projects", project);
  if (fs.realpathSync(dir) !== dir) return [];
  const descriptor = fs.openSync(
    path.join(dir, `${sessionId}.jsonl`),
    fs.constants.O_RDONLY | fs.constants.O_NONBLOCK | fs.constants.O_NOFOLLOW,
  );
  try {
    if (!fs.fstatSync(descriptor).isFile()) return [];
    return foldWindowEvents([fs.readFileSync(descriptor, "utf8")], { from, to }).events;
  } finally {
    fs.closeSync(descriptor);
  }
}

function runPreview(windowId: string, sessionId: string): void {
  try {
    const window = collectWindows(marksReader).find(({ id }) => id === windowId);
    if (window === undefined || window.codexTranscript !== undefined) throw new Error("Claude の対象窓がありません");
    const openedAt = representativeAt(window, "openedAt");
    const closedAt = representativeAt(window, "closedAt");
    if (openedAt === undefined || closedAt === undefined) throw new Error("窓の開始・終了時刻を確認できません");
    const events = readPreviewEvents(sessionId, openedAt, closedAt);
    const summary = previewSummary(
      { windowId, client: "claude", openedAt, closedAt, phases: [] },
      events, sessionId, REPO_ROOT, runModel,
    );
    if (summary === undefined) throw new Error("表示できる要約がありません");

    for (const [heading, section] of Object.entries(summary.sections)) {
      console.log(`## ${heading}\n\n${section}\n`);
    }
    if (summary.kinds.length > 0) console.log(`分類候補 ${summary.kinds.join(", ")}`);
  } catch {
    console.error("要約を作成できませんでした。窓・セッションの所属、候補、モデルの設定を確認してください。");
    process.exitCode = 1;
  }
}

function declaredSkills(): ReadonlySet<string> {
  try {
    const tracked = execFileSync("git", ["ls-tree", "-rz", "--name-only", "HEAD", "--", ".claude/skills"], {
      cwd: REPO_ROOT,
      encoding: "utf8",
    });
    return new Set(tracked.split("\0").flatMap((file) => {
      const match = /^\.claude\/skills\/([^/]+)\/SKILL\.md$/.exec(file);
      return match === null ? [] : [match[1]];
    }));
  } catch {
    return new Set();
  }
}

type SendContext = {
  dryRun: boolean;
  transcriptsDir?: string;
  branch?: string;
  skills: ReadonlySet<string>;
};

function windowObservation(window: Window, closedAt: number, context: SendContext): Observation | undefined {
  const openedAt = representativeAt(window, "openedAt");
  const transcripts = sessionFactsFor(window, context.transcriptsDir, openedAt, closedAt);
  if (!isSubstantive(window, transcripts?.facts)) return undefined;

  return {
    windowId: window.id,
    client: window.codexTranscript === undefined ? "claude" : "codex",
    branch: context.branch,
    pr: context.dryRun || context.branch === undefined ? undefined : prFor(context.branch),
    openedAt,
    closedAt,
    phases: phasesOf(window).map((p) => ({ from: p.from, to: p.to, sec: p.durationSec })),
    sessions: transcripts?.sessions,
    prompts: transcripts?.facts.prompts,
    toolCalls: transcripts?.facts.toolCalls,
    toolFailures: transcripts?.facts.toolFailures,
    interrupts: transcripts?.facts.interrupts,
    skills: publicSkillCounts(transcripts?.facts.skillCalls, context.skills),
  };
}

function createFeedbackIssue(title: string, body: string, windowId: string): number | undefined {
  try {
    const url = gh(["issue", "create", "--title", title, "--body", body, "--label", "feedback"]);
    const match = /\/(\d+)$/.exec(url);
    return match === null ? undefined : Number(match[1]);
  } catch {
    console.error(`Issue を作成できませんでした（次回に持ち越します）: ${windowId}`);
    return undefined;
  }
}

function printSendResult(dryRun: boolean, sent: number, pending: number, retired: number, uncertain: number, skipped: number): void {
  const counts = [`${dryRun ? "送出予定" : "送出"} ${sent} 件`];
  if (pending > 0) counts.push(`未送出 ${pending} 件（次回に持ち越し）`);
  if (retired > 0) counts.push(`旧コメント経路の廃止 ${retired} 件`);
  if (uncertain > 0) counts.push(`Issue 番号不明 ${uncertain} 件（要確認）`);
  if (skipped > 0) counts.push(`中身が無く送らなかった窓 ${skipped} 件`);
  console.log(counts.join(" / "));
}

function send(dryRun: boolean, transcriptsDir?: string): void {
  const branch = currentBranch();
  const context: SendContext = { dryRun, transcriptsDir, branch, skills: declaredSkills() };
  const previous = readIndex();
  let store = retireCandidateComments(previous);
  if (!dryRun && store !== previous) writeIndex(store);

  const retired = store.entries.filter((entry) => entry.candidateComment === "retired");
  const uncertain = retired.filter((entry) => entry.feedbackIssue === undefined).length;
  let sent = 0;
  let pending = 0;
  let skipped = 0;

  for (const window of collectWindows(marksReader)) {
    const closedAt = representativeAt(window, "closedAt");
    if (closedAt === undefined) continue;
    const existing = findByWindow(store, window.id);
    if (!needsSend(existing)) continue;

    const observation = windowObservation(window, closedAt, context);
    if (observation === undefined) {
      skipped += 1;
      continue;
    }

    const title = issueTitle(observation);
    const body = renderObservation(observation);
    if (dryRun) {
      console.log(`--- ${title}\nラベル: feedback\n${body}`);
      sent += 1;
      continue;
    }

    const issueNumber = createFeedbackIssue(title, body, window.id);
    store = upsert(store, {
      ...existing,
      windowId: window.id,
      branch,
      feedbackIssue: issueNumber,
      updatedAt: Math.floor(Date.now() / 1000),
    });
    writeIndex(store);
    if (issueNumber === undefined) pending += 1;
    else sent += 1;
  }

  printSendResult(dryRun, sent, pending, retired.length, uncertain, skipped);
}

function main(): void {
  const mode = parseSendMode(process.argv.slice(2));
  if (mode === undefined) {
    console.error("送出モードと引数の組み合わせを確認してください。");
    process.exitCode = 2;
    return;
  }
  if (mode.mode === "preview") {
    runPreview(mode.windowId, mode.sessionId);
    return;
  }
  if (mode.mode === "dry-run") {
    send(true, mode.transcripts);
    return;
  }
  if (!acquireSendLock()) return;
  try {
    send(false, mode.transcripts);
  } finally {
    fs.rmdirSync(LOCK_DIR);
  }
}

main();
