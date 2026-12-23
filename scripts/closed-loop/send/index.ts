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

import { findByWindow, needsSend, parseIndex, parseWritableIndex, retireCandidateComments, upsert, type IndexStore } from "../index-store";
import { issueTitle, renderObservation, type Observation } from "../issue";
import { foldWindowEvents } from "../report";
import { collectWindows, isSubstantive, phasesOf, representativeAt, type MarksReader, type Window } from "../windows";
import { isWindowId, parseSendMode, publicSkillCounts } from "./policy";
import { createdIssue, indexCandidates, matchCandidate, parseAttempt, parseCandidates, parseRepository, type Attempt, type Repository } from "./recovery";
import { previewSummary } from "./summary";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const MARKS_DIR = path.join(REPO_ROOT, "tmp", "closed-loop", "marks");
const LOCK_DIR = path.join(path.dirname(MARKS_DIR), "send.lock");
const ATTEMPTS_DIR = path.join(path.dirname(MARKS_DIR), "send-attempts");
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

function missing(error: unknown): boolean {
  return (error as NodeJS.ErrnoException).code === "ENOENT";
}

function statOptional(file: string): fs.Stats | undefined {
  try {
    return fs.lstatSync(file);
  } catch (error) {
    if (missing(error)) return undefined;
    throw error;
  }
}

function checkedDirectory(directory: string): boolean {
  if (directory === REPO_ROOT) return true;
  if (!checkedDirectory(path.dirname(directory))) return false;
  const stat = statOptional(directory);
  if (stat === undefined) return false;
  if (!stat.isDirectory()) throw new Error("送出状態のディレクトリが不正です");
  return true;
}

function readState(file: string): string | undefined {
  if (!checkedDirectory(path.dirname(file))) return undefined;
  const stat = statOptional(file);
  if (stat === undefined) return undefined;
  if (!stat.isFile()) throw new Error("送出状態が通常ファイルではありません");
  const descriptor = fs.openSync(file, fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW | fs.constants.O_NONBLOCK);
  try {
    if (!fs.fstatSync(descriptor).isFile()) throw new Error("送出状態が通常ファイルではありません");
    return fs.readFileSync(descriptor, "utf8");
  } finally {
    fs.closeSync(descriptor);
  }
}

function readIndex(): IndexStore {
  const raw = readState(INDEX_FILE);
  return raw === undefined ? parseIndex(undefined) : parseWritableIndex(JSON.parse(raw));
}

function writeState(target: string, value: unknown): void {
  const directory = path.dirname(target);
  fs.mkdirSync(directory, { recursive: true });
  const temporary = fs.mkdtempSync(path.join(directory, ".closed-loop-write-"));
  try {
    const file = path.join(temporary, "state.json");
    fs.writeFileSync(file, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o600 });
    fs.renameSync(file, target);
  } finally {
    fs.rmSync(temporary, { recursive: true, force: true });
  }
}

function readAttempts(): Map<string, Attempt> {
  if (!checkedDirectory(ATTEMPTS_DIR)) return new Map();
  const attempts = new Map<string, Attempt>();
  for (const file of fs.readdirSync(ATTEMPTS_DIR)) {
    if (!file.endsWith(".json")) continue;
    const windowId = file.slice(0, -5);
    const content = readState(path.join(ATTEMPTS_DIR, file));
    if (content === undefined) throw new Error("送出試行記録を読めません");
    attempts.set(windowId, parseAttempt(content, windowId));
  }
  return attempts;
}

function attemptPath(id: string): string {
  if (!isWindowId(id)) throw new Error("窓 ID が不正です");
  return path.join(ATTEMPTS_DIR, `${id}.json`);
}

function trySendLock(): boolean {
  try {
    fs.mkdirSync(LOCK_DIR);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
    return false;
  }
  try {
    fs.writeFileSync(path.join(LOCK_DIR, "pid"), String(process.pid), { flag: "wx", mode: 0o600 });
    return true;
  } catch (error) {
    fs.rmdirSync(LOCK_DIR);
    throw error;
  }
}

function deadOwner(): boolean {
  const pid = Number(readState(path.join(LOCK_DIR, "pid")));
  if (!Number.isSafeInteger(pid) || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return false;
  } catch (error) {
    return (error as NodeJS.ErrnoException).code === "ESRCH";
  }
}

function acquireSendLock(): boolean {
  checkedDirectory(path.dirname(LOCK_DIR));
  fs.mkdirSync(path.dirname(LOCK_DIR), { recursive: true });
  const recovery = `${LOCK_DIR}.recovery`;
  if (statOptional(recovery) === undefined && trySendLock()) return true;
  const lock = statOptional(LOCK_DIR);
  if (lock?.isDirectory() && Date.now() - lock.mtimeMs <= STALE_LOCK_MS) return false;
  try {
    fs.mkdirSync(recovery);
  } catch {
    console.error("送出回復ロックを確認してください。送出と gh が停止していることを確認してから残留ロックを退避してください。");
    return false;
  }
  try {
    const current = statOptional(LOCK_DIR);
    if (current === undefined) return trySendLock();
    if (current.ino !== lock?.ino || !current.isDirectory() || Date.now() - current.mtimeMs <= STALE_LOCK_MS
      || !deadOwner()) {
      console.error("送出ロックの所有者を確認してください。送出と gh が停止していることを確認してから残留ロックを退避してください。");
      return false;
    }
    fs.unlinkSync(path.join(LOCK_DIR, "pid"));
    fs.rmdirSync(LOCK_DIR);
    return trySendLock();
  } finally {
    fs.rmdirSync(recovery);
  }
}

function gh(args: string[]): string {
  return execFileSync("gh", args, { cwd: REPO_ROOT, encoding: "utf8", maxBuffer: 32 * 1024 * 1024, stdio: ["ignore", "pipe", "ignore"] }).trim();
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
    const b = execFileSync("git", ["rev-parse", "--abbrev-ref", "HEAD"], { cwd: REPO_ROOT, encoding: "utf8" }).trim();
    return b === "HEAD" ? undefined : b;
  } catch {
    return undefined;
  }
}

/** ブランチに紐づく PR 番号。無ければ undefined。 */
function prFor(branch: string, repo: string): number | undefined {
  try {
    const out = gh(["pr", "list", "--repo", repo, "--head", branch, "--state", "all", "--limit", "1", "--json", "number"]);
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

function createFeedbackIssue(
  observation: Observation, repository: Repository, repo: string, claimed: ReadonlySet<number>,
): number | undefined {
  try {
    const url = gh(["issue", "create", "--repo", repo, "--title", issueTitle(observation), "--body", renderObservation(observation), "--label", "feedback"]);
    return createdIssue(url, repository, claimed);
  } catch {
    return undefined;
  }
}

function printSendResult(dryRun: boolean, sent: number, pending: number, retired: number, uncertain: number, skipped: number): void {
  const counts = [`${dryRun ? "送出予定" : "送出"} ${sent} 件`];
  if (pending > 0) counts.push(`作成結果未確定 ${pending} 件`);
  if (retired > 0) counts.push(`旧コメント経路の廃止 ${retired} 件`);
  if (uncertain > 0) counts.push(`Issue 番号不明 ${uncertain} 件（要確認）`);
  if (skipped > 0) counts.push(`中身が無く送らなかった窓 ${skipped} 件`);
  console.log(counts.join(" / "));
}

function workWindows(only: string | undefined): Map<string, { window: Window; closedAt: number }> {
  const windows = new Map<string, { window: Window; closedAt: number }>();
  for (const window of collectWindows(marksReader)) {
    const closedAt = representativeAt(window, "closedAt");
    if (closedAt !== undefined && (only === undefined || window.id === only)) windows.set(window.id, { window, closedAt });
  }
  return windows;
}

function collectWork(store: IndexStore, attempts: ReadonlyMap<string, Attempt>, context: SendContext, only?: string) {
  const windows = workWindows(only);
  const work = new Map<string, Observation | undefined>();
  for (const id of attempts.keys()) {
    if (only === undefined || id === only) work.set(id, undefined);
  }
  for (const entry of store.entries) {
    if ((only === undefined || entry.windowId === only) && needsSend(entry)) work.set(entry.windowId, undefined);
  }
  let skipped = 0;
  for (const [id, { window, closedAt }] of windows) {
    const entry = findByWindow(store, id);
    if (!needsSend(entry) || (only !== undefined && !work.has(id))) continue;
    const observation = windowObservation(window, closedAt, context);
    if (observation !== undefined) work.set(id, observation);
    else skipped += 1;
  }
  return { work, skipped };
}

function pendingWindow(windowId: string, reason: string): void {
  console.error(`${windowId} は保留です。${reason}`);
}

function runDrySend(store: IndexStore, work: ReadonlyMap<string, Observation | undefined>,
  attempts: ReadonlyMap<string, Attempt>): [number, number] {
  let planned = 0;
  let pending = 0;
  for (const [windowId, observation] of work) {
    if (observation === undefined || attempts.has(windowId) || findByWindow(store, windowId) !== undefined) {
      pending += 1;
    } else {
      console.log(`--- ${issueTitle(observation)}\nラベル: feedback\n${renderObservation(observation)}`);
      planned += 1;
    }
  }
  return [planned, pending];
}

type Delivery = {
  repository: Repository;
  repo: string;
  candidates: ReturnType<typeof indexCandidates>;
  claimed: Set<number>;
  pr?: number;
};

function registerIssue(store: IndexStore, id: string, issue: number, details: { branch?: string; parentIssue?: number }): IndexStore {
  const previous = findByWindow(store, id);
  return upsert(store, {
    ...previous, windowId: id, feedbackIssue: issue,
    branch: previous?.branch ?? details.branch, parentIssue: previous?.parentIssue ?? details.parentIssue,
    updatedAt: Math.floor(Date.now() / 1000),
  });
}

function startAttempt(id: string, observation: Observation, store: IndexStore, delivery: Delivery): IndexStore | undefined {
  const journal = attemptPath(id);
  writeState(journal, { windowId: id, repository: delivery.repository.origin + "/" + delivery.repository.slug });
  const issue = createFeedbackIssue({ ...observation, pr: delivery.pr }, delivery.repository, delivery.repo, delivery.claimed);
  if (issue === undefined) {
    pendingWindow(id, "作成応答を確認できません。次回は既存 Issue を照合します。");
    return undefined;
  }
  const next = registerIssue(store, id, issue, observation);
  saveDelivery(next, journal, issue, delivery);
  return next;
}

function resumeOrCreate(
  id: string, observation: Observation | undefined, store: IndexStore, attempts: ReadonlyMap<string, Attempt>,
  delivery: Delivery, retry: boolean,
): IndexStore | undefined {
  const previous = findByWindow(store, id);
  const attempt = attempts.get(id);
  const file = attempt === undefined ? undefined : attemptPath(id);
  if (attempt !== undefined && attempt.repository !== delivery.repository.origin + "/" + delivery.repository.slug) {
    pendingWindow(id, "試行時と現在の送出先を照合してください。");
    return undefined;
  }
  if (!needsSend(previous)) {
    if (file !== undefined && previous?.feedbackIssue !== undefined) fs.unlinkSync(file);
    return store;
  }
  const match = matchCandidate(delivery.candidates, id, delivery.claimed);
  if (match.kind === "conflict") {
    pendingWindow(id, "既存 Issue を一意に確定できません。");
    return undefined;
  }
  if (match.kind === "found") {
    const next = registerIssue(store, id, match.number, match);
    saveDelivery(next, file, match.number, delivery);
    return next;
  }
  if (observation === undefined || (!retry && (attempt !== undefined || previous !== undefined))) {
    pendingWindow(id, "未作成と確認し、前回の送出と gh が停止してから --retry-unconfirmed で対象窓を指定してください。");
    return undefined;
  }
  return startAttempt(id, observation, store, delivery);
}

function saveDelivery(store: IndexStore, attempt: string | undefined, issue: number, delivery: Delivery): void {
  writeState(INDEX_FILE, store);
  delivery.claimed.add(issue);
  if (attempt !== undefined) fs.unlinkSync(attempt);
}

function deliver(store: IndexStore, work: ReadonlyMap<string, Observation | undefined>, attempts: ReadonlyMap<string, Attempt>,
  branch: string | undefined, retry: boolean): [number, number] {
  if (work.size === 0) return [0, 0];
  const repository = parseRepository(gh(["repo", "view", "--json", "url"]));
  const repo = repository.host + "/" + repository.slug;
  const candidates = indexCandidates(parseCandidates(gh([
    "api", "--hostname", repository.host, "--paginate", "--slurp",
    `repos/${repository.slug}/issues?state=all&per_page=100`,
  ])));
  const claimed = new Set(store.entries.flatMap(({ feedbackIssue }) => feedbackIssue === undefined ? [] : [feedbackIssue]));
  const pr = branch === undefined || ![...work.values()].some((observation) => observation !== undefined)
    ? undefined : prFor(branch, repo);
  const delivery: Delivery = { repository, repo, candidates, claimed, pr };
  let sent = 0;
  let pending = 0;
  for (const [id, observation] of work) {
    const updated = resumeOrCreate(id, observation, store, attempts, delivery, retry);
    if (updated === undefined) pending += 1;
    else if (updated !== store) {
      sent += 1;
      store = updated;
    }
  }
  return [sent, pending];
}

function send(dryRun: boolean, transcriptsDir?: string, only?: string): void {
  const previous = readIndex();
  const attempts = readAttempts();
  const store = only === undefined ? retireCandidateComments(previous) : previous;
  const branch = currentBranch();
  const context: SendContext = { transcriptsDir, branch, skills: declaredSkills() };
  const { work, skipped } = collectWork(store, attempts, context, only);
  if (only !== undefined && (!work.has(only) || !needsSend(findByWindow(store, only)))) {
    throw new Error("再試行できる未確定の窓を指定してください");
  }
  if (!dryRun && store !== previous) writeState(INDEX_FILE, store);
  const retired = store.entries.filter((entry) => entry.candidateComment === "retired");
  const uncertain = retired.filter((entry) => entry.feedbackIssue === undefined).length;
  const [sent, pending] = dryRun
    ? runDrySend(store, work, attempts)
    : deliver(store, work, attempts, branch, only !== undefined);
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
  try {
    if (mode.mode === "dry-run") return send(true, mode.transcripts);
    if (!acquireSendLock()) return;
    try {
      send(false, mode.transcripts, mode.mode === "retry" ? mode.windowId : undefined);
    } finally {
      const owner = path.join(LOCK_DIR, "pid");
      if (readState(owner) === String(process.pid)) {
        fs.unlinkSync(owner);
        fs.rmdirSync(LOCK_DIR);
      }
    }
  } catch {
    console.error("送出を中断しました。ローカル索引・試行記録の形式と権限、GitHub の接続・一覧を確認してください。");
    process.exitCode = 1;
  }
}

main();
