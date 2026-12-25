#!/usr/bin/env -S tsx
// 閉じた窓を Feedback Issue へ送出する。
//
// 窓を閉じるのはここではなく .agents/closed-loop/marks.sh。
//
// 届かなかった窓は索引に feedbackIssue を持たないまま残り、次回に持ち越す。
//
// 使い方:
//   tsx scripts/closed-loop/send [--dry-run] [--no-summary] [--transcripts <dir>]

import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import type { Client, Event } from "../events";
import { findByWindow, needsSend, parseIndex, parseWritableIndex, retireCandidateComments, upsert, type IndexStore } from "../index-store";
import { issueTitle, renderBody, renderObservation, type Observation } from "../issue";
import { OriginError, readOrigin, viewOrigin } from "../origin";
import { kindLabels } from "../score";
import { collectWindows, isSubstantive, phasesOf, representativeAt, windowClient, type MarksReader, type Window } from "../windows";
import { isWindowId, parseSendMode, previewClient, publicSkillCounts } from "./policy";
import { createdIssue, indexCandidates, matchCandidate, parseAttempt, parseCandidates, parseRepository, type Attempt, type Repository } from "./recovery";
import { resolveWindowPullRequest } from "./provenance";
import { summarizeWindow, type Reading } from "./summary";
import { sessionFactsFor } from "./transcripts";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const CODEX_HOME = path.resolve(process.env.CODEX_HOME || path.join(os.homedir(), ".codex"));
const MARKS_DIR = path.join(REPO_ROOT, "tmp", "closed-loop", "marks");
const LOCK_DIR = path.join(path.dirname(MARKS_DIR), "send.lock");
const ATTEMPTS_DIR = path.join(path.dirname(MARKS_DIR), "send-attempts");
const INDEX_FILE = path.join(REPO_ROOT, ".agents", "private", "closed_loop_index.json");
const SUMMARY_TIMEOUT_MS = 180_000;
const STALE_LOCK_MS = 30 * 60 * 1000;
const SENT_SUMMARY_CLIENTS: ReadonlySet<Client> = new Set(["claude"]);
const PREVIEW_SUMMARY_CLIENTS: ReadonlySet<Client> = new Set(["claude", "codex"]);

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

function lockOwner(): { pid?: number; state: "alive" | "dead" | "unknown" } {
  const pid = Number(readState(path.join(LOCK_DIR, "pid")));
  if (!Number.isSafeInteger(pid) || pid <= 0) return { state: "unknown" };
  try {
    process.kill(pid, 0);
    return { pid, state: "alive" };
  } catch (error) {
    return { pid, state: (error as NodeJS.ErrnoException).code === "ESRCH" ? "dead" : "unknown" };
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
    const owner = current.isDirectory() ? lockOwner() : { state: "unknown" as const };
    if (owner.state === "alive") {
      console.error(`送出ロックの所有者 (pid ${owner.pid}) が動作中です。送出であれば完了を待ち、別のプロセスであれば残留ロックを退避してください。`);
      return false;
    }
    if (current.ino !== lock?.ino || !current.isDirectory() || Date.now() - current.mtimeMs <= STALE_LOCK_MS
      || owner.state !== "dead") {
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

function git(args: string[]): string {
  return execFileSync("git", args, { cwd: REPO_ROOT, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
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

function previewWork(windowId: string, sessionId: string): SendWork | string {
  const window = collectWindows(marksReader).find(({ id }) => id === windowId);
  const client = previewClient(window, sessionId);
  if (window === undefined || client === undefined) return "指定した窓とセッションが一致しません。";
  const closedAt = representativeAt(window, "closedAt");
  if (closedAt === undefined) return "窓が閉じていません。";
  const transcriptsDir = client === "claude"
    ? path.join(fs.realpathSync(os.homedir()), ".claude", "projects", REPO_ROOT.replace(/[^a-zA-Z0-9-]/g, "-"))
    : undefined;
  return windowWork(window, closedAt, { transcriptsDir, skills: new Set() }) ?? "窓に読める記録がありません。";
}

function runPreview(windowId: string, sessionId: string): void {
  try {
    const work = previewWork(windowId, sessionId);
    if (typeof work === "string") {
      console.error(work);
      process.exitCode = 1;
      return;
    }
    const { summary, state } = summarizeWindow(work.observation, work.events, runModel, PREVIEW_SUMMARY_CLIENTS);
    if (summary === undefined) {
      console.error(`要約がありません (${state})。`);
      process.exitCode = 1;
      return;
    }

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
  skills: ReadonlySet<string>;
};

function windowWork(window: Window, closedAt: number, context: SendContext): SendWork | undefined {
  const openedAt = representativeAt(window, "openedAt");
  const transcripts = sessionFactsFor(window, REPO_ROOT, context.transcriptsDir, CODEX_HOME, openedAt, closedAt);
  if (!isSubstantive(window, transcripts?.facts)) return undefined;

  const observation: SendWork["observation"] = {
    windowId: window.id,
    client: windowClient(window),
    branch: window.branch,
    branchState: window.branch === undefined ? window.branchState ?? "missing" : undefined,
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
  return { window, observation, events: transcripts?.events };
}

function existingLabels(labels: readonly string[], repo: string): string[] | undefined {
  if (labels.length === 0) return [];
  try {
    const listed: unknown = JSON.parse(gh(["label", "list", "--repo", repo, "--limit", "1000", "--json", "name"]));
    if (!Array.isArray(listed)) return undefined;
    const names = new Set(listed.map((label: { name?: unknown } | null) => label?.name));
    return labels.filter((label) => names.has(label));
  } catch {
    return undefined;
  }
}

function createFeedbackIssue(
  observation: Observation, sections: Readonly<Record<string, string>> | undefined, labels: readonly string[],
  repository: Repository, repo: string, claimed: ReadonlySet<number>,
): number | undefined {
  const body = sections === undefined ? renderObservation(observation) : renderBody(observation, sections);
  const labelArgs = ["feedback", ...labels].flatMap((label) => ["--label", label]);
  try {
    const url = gh(["issue", "create", "--repo", repo, "--title", issueTitle(observation), "--body", body, ...labelArgs]);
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

type SendWork = {
  window: Window;
  observation: Observation & { closedAt: number };
  events?: readonly Event[];
};

function collectWork(store: IndexStore, attempts: ReadonlyMap<string, Attempt>, context: SendContext, only?: string) {
  const windows = workWindows(only);
  const work = new Map<string, SendWork | undefined>();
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
    const item = windowWork(window, closedAt, context);
    if (item !== undefined) work.set(id, item);
    else skipped += 1;
  }
  return { work, skipped };
}

function pendingWindow(windowId: string, reason: string): void {
  console.error(`${windowId} は保留です。${reason}`);
}

function runDrySend(store: IndexStore, work: ReadonlyMap<string, SendWork | undefined>,
  attempts: ReadonlyMap<string, Attempt>): [number, number] {
  let planned = 0;
  let pending = 0;
  for (const [windowId, item] of work) {
    const observation = item?.observation;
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
  summarize: boolean;
};

function registerIssue(store: IndexStore, id: string, issue: number, details: { branch?: string; parentIssue?: number }): IndexStore {
  const previous = findByWindow(store, id);
  return upsert(store, {
    ...previous, windowId: id, feedbackIssue: issue,
    branch: details.branch, parentIssue: previous?.parentIssue ?? details.parentIssue,
    updatedAt: Math.floor(Date.now() / 1000),
  });
}

function startAttempt(id: string, { window, observation, events }: SendWork, store: IndexStore, delivery: Delivery): IndexStore | undefined {
  const reading: Reading = delivery.summarize
    ? summarizeWindow(observation, events, runModel, SENT_SUMMARY_CLIENTS) : { state: "disabled" };
  const labels = existingLabels(kindLabels(reading.summary?.kinds ?? []), delivery.repo);
  if (labels === undefined) {
    pendingWindow(id, "分類ラベルの一覧を取得できません。次回の送出で作成します。");
    return undefined;
  }
  const journal = attemptPath(id);
  writeState(journal, { windowId: id, repository: delivery.repository.origin + "/" + delivery.repository.slug });
  const pullRequest = resolveWindowPullRequest(window, observation.closedAt, (args) => gh([...args, "--repo", delivery.repo]));
  const issue = createFeedbackIssue(
    { ...observation, ...pullRequest, summaryState: reading.state, modelKinds: reading.summary?.kinds, droppedSections: reading.dropped },
    reading.summary?.sections, labels,
    delivery.repository, delivery.repo, delivery.claimed,
  );
  if (issue === undefined) {
    pendingWindow(id, "作成応答を確認できません。次回は既存 Issue を照合します。");
    return undefined;
  }
  const next = registerIssue(store, id, issue, observation);
  saveDelivery(next, journal, issue, delivery);
  return next;
}

function resumeOrCreate(
  id: string, item: SendWork | undefined, store: IndexStore, attempts: ReadonlyMap<string, Attempt>,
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
  if (item === undefined || (!retry && (attempt !== undefined || previous !== undefined))) {
    pendingWindow(id, "未作成と確認し、前回の送出と gh が停止してから --retry-unconfirmed で対象窓を指定してください。");
    return undefined;
  }
  return startAttempt(id, item, store, delivery);
}

function saveDelivery(store: IndexStore, attempt: string | undefined, issue: number, delivery: Delivery): void {
  writeState(INDEX_FILE, store);
  delivery.claimed.add(issue);
  if (attempt !== undefined) fs.unlinkSync(attempt);
}

function deliver(store: IndexStore, work: ReadonlyMap<string, SendWork | undefined>, attempts: ReadonlyMap<string, Attempt>,
  retry: boolean, summarize: boolean): [number, number] {
  if (work.size === 0) return [0, 0];
  const repository = parseRepository(viewOrigin(git, gh));
  const repo = repository.host + "/" + repository.slug;
  const candidates = indexCandidates(parseCandidates(gh([
    "api", "--hostname", repository.host, "--paginate", "--slurp",
    `repos/${repository.slug}/issues?state=all&per_page=100`,
  ])));
  const claimed = new Set(store.entries.flatMap(({ feedbackIssue }) => feedbackIssue === undefined ? [] : [feedbackIssue]));
  const delivery: Delivery = { repository, repo, candidates, claimed, summarize };
  let sent = 0;
  let pending = 0;
  for (const [id, item] of work) {
    const updated = resumeOrCreate(id, item, store, attempts, delivery, retry);
    if (updated === undefined) pending += 1;
    else if (updated !== store) {
      sent += 1;
      store = updated;
    }
  }
  return [sent, pending];
}

function send(dryRun: boolean, summarize: boolean, transcriptsDir?: string, only?: string): void {
  const previous = readIndex();
  const attempts = readAttempts();
  const store = only === undefined ? retireCandidateComments(previous) : previous;
  const context: SendContext = { transcriptsDir, skills: declaredSkills() };
  const { work, skipped } = collectWork(store, attempts, context, only);
  if (only !== undefined && (!work.has(only) || !needsSend(findByWindow(store, only)))) {
    throw new Error("再試行できる未確定の窓を指定してください");
  }
  if (!dryRun && store !== previous) writeState(INDEX_FILE, store);
  const retired = store.entries.filter((entry) => entry.candidateComment === "retired");
  const uncertain = retired.filter((entry) => entry.feedbackIssue === undefined).length;
  if (dryRun) console.log(`送出先 ${readOrigin(git)}`);
  const [sent, pending] = dryRun
    ? runDrySend(store, work, attempts)
    : deliver(store, work, attempts, only !== undefined, summarize);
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
    if (mode.mode === "dry-run") return send(true, mode.summarize, mode.transcripts);
    if (!acquireSendLock()) return;
    try {
      send(false, mode.summarize, mode.transcripts, mode.mode === "retry" ? mode.windowId : undefined);
    } finally {
      const owner = path.join(LOCK_DIR, "pid");
      if (readState(owner) === String(process.pid)) {
        fs.unlinkSync(owner);
        fs.rmdirSync(LOCK_DIR);
      }
    }
  } catch (error) {
    if (error instanceof OriginError) console.error(error.message);
    console.error("送出を中断しました。ローカル索引・試行記録の形式と権限、GitHub の接続・一覧を確認してください。");
    process.exitCode = 1;
  }
}

main();
