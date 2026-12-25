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
import { tryFileLock } from "../lock";
import { checkoutRecords, cloneRecords, gitCommonDirectory, marksReader, type Records } from "../records";
import { kindLabels } from "../score";
import { collectWindows, isSubstantive, phasesOf, representativeAt, windowClient, type Window } from "../windows";
import { isWindowId, parseSendMode, previewClient, publicSkillCounts } from "./policy";
import { publishableObservation } from "./publish";
import { createdIssue, indexCandidates, matchCandidate, parseAttempt, parseCandidates, parseRepository, type Attempt, type Repository } from "./recovery";
import { resolveWindowPullRequest } from "./provenance";
import { summarizeWindow, type Reading } from "./summary";
import { sessionFactsFor } from "./transcripts";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");
const CODEX_HOME = path.resolve(process.env.CODEX_HOME || path.join(os.homedir(), ".codex"));
const SUMMARY_TIMEOUT_MS = 180_000;
const SENT_SUMMARY_CLIENTS: ReadonlySet<Client> = new Set(["claude"]);
const PREVIEW_SUMMARY_CLIENTS: ReadonlySet<Client> = new Set(["claude", "codex"]);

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

function checkedDirectory(base: string, directory: string): boolean {
  if (directory === base) return true;
  if (!checkedDirectory(base, path.dirname(directory))) return false;
  const stat = statOptional(directory);
  if (stat === undefined) return false;
  if (!stat.isDirectory()) throw new Error("送出状態のディレクトリが不正です");
  return true;
}

function readState(base: string, file: string): string | undefined {
  if (!checkedDirectory(base, path.dirname(file))) return undefined;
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

function readIndex({ base, index }: Records): IndexStore {
  const raw = readState(base, index);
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

function readAttempts(records: Records): Map<string, Attempt> {
  if (!checkedDirectory(records.base, records.attempts)) return new Map();
  const attempts = new Map<string, Attempt>();
  for (const file of fs.readdirSync(records.attempts)) {
    if (!file.endsWith(".json")) continue;
    const windowId = file.slice(0, -5);
    const content = readState(records.base, path.join(records.attempts, file));
    if (content === undefined) throw new Error("送出試行記録を読めません");
    attempts.set(windowId, parseAttempt(content, windowId));
  }
  return attempts;
}

function attemptPath({ attempts }: Records, id: string): string {
  if (!isWindowId(id)) throw new Error("窓 ID が不正です");
  return path.join(attempts, `${id}.json`);
}

function acquireSendLock(records: Records): number | undefined {
  const directory = path.dirname(records.lock);
  checkedDirectory(records.base, directory);
  fs.mkdirSync(directory, { recursive: true });
  const lock = tryFileLock(records.lock);
  if (lock.state === "acquired") return lock.fd;
  if (lock.state === "busy") {
    console.error("別の送出が動いています。完了を待ってください。");
  } else {
    console.error("flock も lockf も使えないため、送出しません。");
    process.exitCode = 1;
  }
  return undefined;
}

function gh(args: string[], lock?: number): string {
  return execFileSync("gh", args, { cwd: REPO_ROOT, encoding: "utf8", maxBuffer: 32 * 1024 * 1024, stdio: ["ignore", "pipe", "ignore", ...(lock === undefined ? [] : [lock])] }).trim();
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
  const commonDirectory = gitCommonDirectory(git);
  const window = [cloneRecords(commonDirectory), checkoutRecords(REPO_ROOT)]
    .flatMap((records) => collectWindows(marksReader(records))).find(({ id }) => id === windowId);
  const client = previewClient(window, sessionId);
  if (window === undefined || client === undefined) return "指定した窓とセッションが一致しません。";
  const closedAt = representativeAt(window, "closedAt");
  if (closedAt === undefined) return "窓が閉じていません。";
  const transcriptsDir = client === "claude"
    ? path.join(os.homedir(), ".claude", "projects")
    : undefined;
  const work = windowWork(window, closedAt, { transcriptsDir, commonDirectory, skills: new Set() });
  if (work === undefined) return "窓に読める記録がありません。";
  return publishableObservation(renderObservation(work.observation)) ? work : "計測値に決めた形でない行があるため、要約しません。";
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
  commonDirectory: string;
  skills: ReadonlySet<string>;
};

function windowWork(window: Window, closedAt: number, context: SendContext): SendWork | undefined {
  const openedAt = representativeAt(window, "openedAt");
  const transcripts = sessionFactsFor(window, context.commonDirectory, context.transcriptsDir, CODEX_HOME, openedAt, closedAt);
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
  { repository, repo, claimed, lock }: Delivery,
): number | undefined {
  const body = sections === undefined ? renderObservation(observation) : renderBody(observation, sections);
  const labelArgs = ["feedback", ...labels].flatMap((label) => ["--label", label]);
  try {
    const url = gh(["issue", "create", "--repo", repo, "--title", issueTitle(observation), "--body", body, ...labelArgs], lock);
    return createdIssue(url, repository, claimed);
  } catch {
    return undefined;
  }
}

function printSendResult(place: string, dryRun: boolean, sent: number, pending: number, retired: number, uncertain: number, skipped: number): void {
  const counts = [`${dryRun ? "送出予定" : "送出"} ${sent} 件`];
  if (pending > 0) counts.push(`作成結果未確定 ${pending} 件`);
  if (retired > 0) counts.push(`旧コメント経路の廃止 ${retired} 件`);
  if (uncertain > 0) counts.push(`Issue 番号不明 ${uncertain} 件（要確認）`);
  if (skipped > 0) counts.push(`中身が無く送らなかった窓 ${skipped} 件`);
  console.log(place + counts.join(" / "));
}

function workWindows(records: Records, only: string | undefined): Map<string, { window: Window; closedAt: number }> {
  const windows = new Map<string, { window: Window; closedAt: number }>();
  for (const window of collectWindows(marksReader(records))) {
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

function collectWork(records: Records, store: IndexStore, attempts: ReadonlyMap<string, Attempt>, context: SendContext, only?: string) {
  const windows = workWindows(records, only);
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
  console.error(`${windowId.replace(/[^ -~]/g, "?")} は保留です。${reason}`);
}

function malformed(windowId: string, observation: Observation): boolean {
  if (publishableObservation(renderObservation(observation))) return false;
  pendingWindow(windowId, "計測値に決めた形でない行があるため、送りません。");
  return true;
}

function runDrySend(store: IndexStore, work: ReadonlyMap<string, SendWork | undefined>,
  attempts: ReadonlyMap<string, Attempt>): [number, number] {
  let planned = 0;
  let pending = 0;
  for (const [windowId, item] of work) {
    const observation = item?.observation;
    if (observation === undefined || attempts.has(windowId) || findByWindow(store, windowId) !== undefined) {
      pending += 1;
    } else if (malformed(windowId, observation)) {
      pending += 1;
    } else {
      console.log(`--- ${issueTitle(observation)}\nラベル: feedback\n${renderObservation(observation)}`);
      planned += 1;
    }
  }
  return [planned, pending];
}

type Delivery = {
  records: Records;
  repository: Repository;
  repo: string;
  candidates: ReturnType<typeof indexCandidates>;
  claimed: Set<number>;
  summarize: boolean;
  /** `gh` の作成が終わるまでロックを保つために渡す。送出だけが落ちても、作成中に次の送出を始めさせない。 */
  lock: number;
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
  if (malformed(id, observation)) return undefined;
  const reading: Reading = delivery.summarize
    ? summarizeWindow(observation, events, runModel, SENT_SUMMARY_CLIENTS) : { state: "disabled" };
  const labels = existingLabels(kindLabels(reading.summary?.kinds ?? []), delivery.repo);
  if (labels === undefined) {
    pendingWindow(id, "分類ラベルの一覧を取得できません。次回の送出で作成します。");
    return undefined;
  }
  const pullRequest = resolveWindowPullRequest(window, observation.closedAt, (args) => gh([...args, "--repo", delivery.repo]));
  const published = {
    ...observation, ...pullRequest, summaryState: reading.state, modelKinds: reading.summary?.kinds, droppedSections: reading.dropped,
  };
  if (malformed(id, published)) return undefined;
  const journal = attemptPath(delivery.records, id);
  writeState(journal, { windowId: id, repository: delivery.repository.origin + "/" + delivery.repository.slug });
  const issue = createFeedbackIssue(published, reading.summary?.sections, labels, delivery);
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
  const file = attempt === undefined ? undefined : attemptPath(delivery.records, id);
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
  writeState(delivery.records.index, store);
  delivery.claimed.add(issue);
  if (attempt !== undefined) fs.unlinkSync(attempt);
}

function deliver(records: Records, store: IndexStore, work: ReadonlyMap<string, SendWork | undefined>, attempts: ReadonlyMap<string, Attempt>,
  retry: boolean, summarize: boolean, lock: number): [number, number] {
  if (work.size === 0) return [0, 0];
  const repository = parseRepository(viewOrigin(git, gh));
  const repo = repository.host + "/" + repository.slug;
  const candidates = indexCandidates(parseCandidates(gh([
    "api", "--hostname", repository.host, "--paginate", "--slurp",
    `repos/${repository.slug}/issues?state=all&per_page=100`,
  ])));
  const claimed = new Set(store.entries.flatMap(({ feedbackIssue }) => feedbackIssue === undefined ? [] : [feedbackIssue]));
  const delivery: Delivery = { records, repository, repo, candidates, claimed, summarize, lock };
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

type SendOptions = { summarize: boolean; commonDirectory: string; transcripts?: string; only?: string };

function send(records: Records, lock: number | undefined, { summarize, commonDirectory, transcripts, only }: SendOptions): void {
  const dryRun = lock === undefined;
  const previous = readIndex(records);
  const attempts = readAttempts(records);
  const store = only === undefined ? retireCandidateComments(previous) : previous;
  const context: SendContext = { transcriptsDir: transcripts, commonDirectory, skills: declaredSkills() };
  const { work, skipped } = collectWork(records, store, attempts, context, only);
  if (only !== undefined && (!work.has(only) || !needsSend(findByWindow(store, only)))) {
    throw new Error("再試行できる未確定の窓を指定してください");
  }
  if (!dryRun && store !== previous) writeState(records.index, store);
  const retired = store.entries.filter((entry) => entry.candidateComment === "retired");
  const uncertain = retired.filter((entry) => entry.feedbackIssue === undefined).length;
  if (dryRun) console.log(`送出先 ${readOrigin(git)}`);
  const [sent, pending] = dryRun
    ? runDrySend(store, work, attempts)
    : deliver(records, store, work, attempts, only !== undefined, summarize, lock);
  printSendResult(records.base === REPO_ROOT ? "以前の置き場: " : "", dryRun, sent, pending, retired.length, uncertain, skipped);
}

function recordsToSend(commonDirectory: string, only: string | undefined): Records[] {
  const clone = cloneRecords(commonDirectory);
  const checkout = checkoutRecords(REPO_ROOT);
  if (only !== undefined) {
    const holds = (records: Records) => fs.existsSync(attemptPath(records, only)) || fs.existsSync(path.join(records.marks, only));
    return [!holds(clone) && holds(checkout) ? checkout : clone];
  }
  return fs.existsSync(checkout.marks) || fs.existsSync(checkout.attempts) ? [clone, checkout] : [clone];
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
    const commonDirectory = gitCommonDirectory(git);
    const only = mode.mode === "retry" ? mode.windowId : undefined;
    const options = { summarize: mode.summarize, commonDirectory, transcripts: mode.transcripts, only };
    for (const records of recordsToSend(commonDirectory, only)) {
      const lock = mode.mode === "dry-run" ? undefined : acquireSendLock(records);
      if (mode.mode === "dry-run" || lock !== undefined) send(records, lock, options);
    }
  } catch (error) {
    if (error instanceof OriginError) console.error(error.message);
    console.error("送出を中断しました。ローカル索引・試行記録の形式と権限、GitHub の接続・一覧を確認してください。");
    process.exitCode = 1;
  }
}

main();
