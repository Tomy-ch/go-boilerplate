#!/usr/bin/env -S tsx
// Feedback Issue を集めて検討課題の順に並べる、週次の統合機構。
//
// 期間は絶対日付で受け取る（--from / --to）。Actions が落ちた週を後から取り直せることが
// 目的なので、「いつ基準の 1 週間か」が実行時刻に依存してはならない。
//
// 使い方:
//   tsx scripts/closed-loop/weekly [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--json]

import { execFileSync } from "node:child_process";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
  buildConcernPrompt,
  integrationSourceNumbers,
  parseConcerns,
  rollupTargets,
  INTEGRATION_LABEL,
  ROLLED_UP_REASON,
  type RollupSource,
  hasFinding,
} from "../integration";
import { parseObservation, parseSections, IMPROVEMENT_SECTION } from "../issue";
import { viewOrigin } from "../origin";
import { gitCommonDirectory, loopDirectory } from "../records";
import { formatJstDay, resolveWeeklyPeriod, withinPeriod } from "../report";
import {
  closureOf,
  closureSummary,
  clusterIssues,
  failureRate,
  kindLabels,
  labelsToKinds,
  mergeWaitSec,
  reevaluations,
  requireCloseReasons,
  waitDominated,
  REEVALUATION_DAYS,
  UNCLASSIFIED,
  type FeedbackIssue,
  type IntegrationIssue,
  type PullRequestTimes,
} from "../score";
import { consolidationStatus, runConsolidation, type ConsolidationGitHub } from "./consolidation";

// 分解に必要なのは渡した本文だけ。読解と同じく、外界へ出る手段は落としてリポジトリの外で走らせる
// （docs/design/security.md「Secrets」）。
const CONSOLIDATE_DENIED_TOOLS = "Read Bash Glob Grep Edit Write NotebookEdit WebFetch WebSearch Task";
const CONSOLIDATE_TIMEOUT_MS = 180_000;

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../..");

function git(args: string[]): string {
  return execFileSync("git", args, { cwd: REPO_ROOT, encoding: "utf8" }).trim();
}

function gh(args: string[]): string {
  return execFileSync("gh", args, { encoding: "utf8", maxBuffer: 32 * 1024 * 1024 }).trim();
}

function repositoryContext() {
  const repository = new URL(JSON.parse(viewOrigin(git, gh)).url);
  const slug = repository.pathname.slice(1);
  return { repository, slug };
}

function consolidationContext() {
  const { repository, slug } = repositoryContext();
  const repoFlag = ["--repo", `${repository.host}/${slug}`];
  return { repository, slug, repoFlag, directory: loopDirectory(gitCommonDirectory(git)) };
}

type RawIntegrationIssue = {
  number: number;
  title: string;
  body: string | null;
  state: string;
  state_reason: string | null;
  created_at: string;
  closed_at: string | null;
  labels: { name: string }[];
  pull_request?: unknown;
};

function readIntegrationIssues({ repository, slug }: ReturnType<typeof repositoryContext>): RawIntegrationIssue[] {
  const pages: unknown = JSON.parse(gh([
    "api", "--hostname", repository.host, "--paginate", "--slurp",
    `repos/${slug}/issues?state=all&labels=${encodeURIComponent(INTEGRATION_LABEL)}&per_page=100`,
  ]));
  if (!Array.isArray(pages) || !pages.every(Array.isArray)) {
    throw new Error("統合 Issue 一覧のページ形式が不正です");
  }
  const issues = new Map<number, RawIntegrationIssue>();
  for (const issue of (pages as RawIntegrationIssue[][]).flat()) {
    if (issue.pull_request === undefined) issues.set(issue.number, issue);
  }
  return [...issues.values()];
}

function consolidationGitHub({ repository, slug, repoFlag }: ReturnType<typeof consolidationContext>): ConsolidationGitHub {
  return {
    listDestinations() {
      return readIntegrationIssues({ repository, slug })
        .map(({ number, title, body }) => ({ number, title, body: body ?? "" }));
    },
    createDestination(title, body, kinds) {
      const labels = [INTEGRATION_LABEL, ...kindLabels(kinds)].flatMap((label) => ["--label", label]);
      const url = new URL(gh(["issue", "create", ...repoFlag, "--title", title, "--body", body, ...labels]));
      const prefix = `${repository.pathname}/issues/`;
      if (url.origin !== repository.origin || !url.pathname.startsWith(prefix)) {
        throw new Error("統合 Issue の URL が現在のリポジトリと一致しません");
      }
      const number = url.pathname.slice(prefix.length);
      if (!/^\d+$/.test(number)) throw new Error("統合 Issue の URL から番号を取得できません");
      return Number(number);
    },
    readSource(issue) {
      const source: { state: "OPEN" | "CLOSED"; comments: { body: string }[] } = JSON.parse(
        gh(["issue", "view", ...repoFlag, String(issue), "--json", "state,comments"]),
      );
      return { closed: source.state === "CLOSED", comments: source.comments.map(({ body }) => body) };
    },
    commentSource(issue, body) {
      gh(["issue", "comment", ...repoFlag, String(issue), "--body", body]);
    },
    closeSource(issue) {
      gh(["issue", "close", ...repoFlag, String(issue), "--reason", ROLLED_UP_REASON]);
    },
  };
}

if (process.argv.includes("--consolidation-status")) {
  const { directory, repository } = consolidationContext();
  console.log(consolidationStatus(directory, repository.href).join("\n"));
  process.exit(0);
}

function flag(name: string): string | undefined {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 ? process.argv[i + 1] : undefined;
}

type RawIssue = {
  number: number;
  title: string;
  body: string;
  createdAt: string;
  state: string;
  closedAt?: number;
  stateReason: string | null;
  labels: { name: string }[];
};

const epoch = (iso: string | null): number | undefined => {
  if (iso === null) return undefined;
  const n = Math.floor(Date.parse(iso) / 1000);
  return Number.isFinite(n) ? n : undefined;
};

function readFeedbackIssues({ repository, slug }: ReturnType<typeof repositoryContext>): RawIssue[] {
  const pages: unknown = JSON.parse(gh([
    "api", "--hostname", repository.host, "--paginate", "--slurp",
    `repos/${slug}/issues?state=all&labels=feedback&sort=created&direction=asc&per_page=100`,
  ]));
  if (!Array.isArray(pages) || !pages.every(Array.isArray)) {
    throw new Error("Feedback Issue 一覧のページ形式が不正です");
  }
  const issues = new Map<number, RawIssue>();
  type RestIssue = {
    number: number;
    title: string;
    body: string | null;
    created_at: string;
    state: string;
    closed_at: string | null;
    state_reason: string | null;
    labels: { name: string }[];
    pull_request?: unknown;
  };
  for (const item of (pages as RestIssue[][]).flat()) {
    if (item.pull_request !== undefined) continue;
    issues.set(item.number, {
      number: item.number,
      title: item.title,
      body: item.body ?? "",
      createdAt: item.created_at,
      state: item.state,
      closedAt: epoch(item.closed_at),
      stateReason: item.state_reason,
      labels: item.labels,
    });
  }
  return [...issues.values()];
}

function readPullRequests({ repository, slug }: ReturnType<typeof repositoryContext>): Map<number, PullRequestTimes> {
  const rows = gh([
    "api", "--hostname", repository.host, "--paginate", "--jq", ".[] | [.number, .created_at, .merged_at]",
    `repos/${slug}/pulls?state=all&per_page=100`,
  ]);
  return new Map(rows.split("\n").filter((row) => row !== "").map((row) => {
    const [number, created, merged] = JSON.parse(row) as [number, string, string | null];
    const createdAt = epoch(created);
    if (createdAt === undefined) throw new Error(`PR #${number} の作成時刻を読めません`);
    return [number, { createdAt, mergedAt: epoch(merged) }];
  }));
}

// 統合は明示したときだけ走らせる。既定を読むだけに保つのは、この入口が定期実行から無人で
// 呼ばれるため。Issue を作って閉じる副作用が既定に入ると、意図しない畳み込みが起きたときに
// 気づく人がいない。
if (process.argv.includes("--consolidate") && !process.argv.includes("--json")) {
  const context = consolidationContext();
  const result = runConsolidation(context.directory, context.repository.href, consolidationGitHub(context), () => {
    const sources: RollupSource[] = [];
    for (const issue of readFeedbackIssues(context)) {
      if (issue.state === "closed") continue;
      const observation = parseObservation(issue.body);
      if (observation !== undefined) {
        sources.push({
          number: issue.number,
          kinds: labelsToKinds(issue.labels.map(({ name }) => name)),
          observation,
          sections: parseSections(issue.body),
        });
      }
    }

    const { targets, unclassified } = rollupTargets(sources);
    if (unclassified.length > 0) {
      const numbers = unclassified.map(({ number }) => `#${number}`).join(" ");
      console.log(`統合: 分類が無いので開いたまま残す ${unclassified.length} 件 ${numbers}`);
    }
    if (targets.length === 0) return [];
    const out = execFileSync("claude", ["-p", "--model", "sonnet", "--disallowed-tools", CONSOLIDATE_DENIED_TOOLS], {
      cwd: os.tmpdir(),
      encoding: "utf8",
      input: buildConcernPrompt(targets),
      stdio: ["pipe", "pipe", "ignore"],
      timeout: CONSOLIDATE_TIMEOUT_MS,
    });
    const concerns = parseConcerns(out, targets);
    if (concerns.length === 0) throw new Error("統合: 関心へ分解できませんでした");
    return concerns;
  });
  console.log(`\n${result.status.join("\n")}`);
  for (const message of result.blocked) console.error(message);
  process.exit(result.blocked.length > 0 ? 1 : 0);
}

const period = resolveWeeklyPeriod(flag("from"), flag("to"), Math.floor(Date.now() / 1000));
const weeklyRepository = repositoryContext();
const raw = readFeedbackIssues(weeklyRepository);
const rawIntegrations = readIntegrationIssues(weeklyRepository).map((issue) => ({
  ...issue, closedAt: epoch(issue.closed_at), stateReason: issue.state_reason,
}));
requireCloseReasons([...raw, ...rawIntegrations]);

// `issues` は期間内の観測（検討課題に使う）、`all` は集計終端までの全観測（閉じ方の内訳と再計測に使う）。
const issues: FeedbackIssue[] = [];
const all: FeedbackIssue[] = [];
let unparsed = 0;
let unparsedClosed = 0;
for (const r of raw) {
  const createdAt = epoch(r.createdAt);
  if (createdAt === undefined || createdAt > period.to) continue;
  const inPeriod = withinPeriod(createdAt, period);
  const observation = parseObservation(r.body);
  if (observation === undefined) {
    // 人が手で壊した issue 1 件で週次全体を落とさない。件数だけ報告する。
    if (inPeriod) unparsed += 1;
    if (r.closedAt !== undefined && r.closedAt <= period.to) unparsedClosed += 1;
    continue;
  }
  const issue: FeedbackIssue = {
    number: r.number,
    kinds: labelsToKinds(r.labels.map((l) => l.name)),
    observation,
    createdAt,
    ...closureOf(r),
    sections: parseSections(r.body),
  };
  all.push(issue);
  if (inPeriod) issues.push(issue);
}

let pullRequestsUnreadable = false;
if (issues.some(({ observation }) => observation.pr !== undefined)) {
  try {
    const pullRequests = readPullRequests(weeklyRepository);
    for (const [i, issue] of issues.entries()) {
      const { pr } = issue.observation;
      if (pr !== undefined) issues[i] = { ...issue, pullRequest: pullRequests.get(pr) };
    }
  } catch (error) {
    console.error(String(error));
    pullRequestsUnreadable = true;
  }
}

const clusters = clusterIssues(issues);
const waiting = waitDominated(issues);
const integrations: IntegrationIssue[] = rawIntegrations.map((issue) => ({
  number: issue.number,
  kinds: labelsToKinds(issue.labels.map(({ name }) => name)),
  sources: integrationSourceNumbers(issue.body ?? ""),
  ...closureOf(issue),
}));
const remeasured = reevaluations(all, period.to, integrations);
const closures = closureSummary(all, period.to, integrations);

if (process.argv.includes("--json")) {
  console.log(
    JSON.stringify(
      {
        period, issues: issues.length, unparsed, clusters,
        pullRequestsUnreadable, waitDominated: pullRequestsUnreadable ? null : waiting,
        closures: { ...closures, unparsed: unparsedClosed }, reevaluations: remeasured,
      },
      null,
      2,
    ),
  );
  process.exit(0);
}

console.log(`期間 ${formatJstDay(period.from)} 〜 ${formatJstDay(period.to)} (JST)`);
console.log(`Feedback Issue ${issues.length} 件${unparsed > 0 ? `（解析できず ${unparsed} 件）` : ""}`);

if (clusters.length > 0) {
  console.log("\n検討課題（スコア降順）");
  console.log("  分類が複数ある Issue はそれぞれの行で数えるので、件数の合計は Issue の数を超えることがある");
  const proposals = new Map(issues.map((i) => [i.number, i.sections?.[IMPROVEMENT_SECTION]]));
  for (const c of clusters) {
    const recurrence = c.isRecurring ? " 反復" : " 単発";
    console.log(
      `  [${c.score.toString().padStart(4)}] ${c.key}  件数${c.frequency} 影響${c.impact} 介入${c.humanIntervention}${c.key === UNCLASSIFIED ? "" : recurrence}`,
    );
    console.log(`         ${c.issues.map((n) => `#${n}`).join(" ")}`);
    for (const n of c.issues) {
      const proposal = proposals.get(n);
      proposals.delete(n);
      if (!hasFinding(proposal)) continue;
      for (const line of proposal.split("\n")) console.log(`         #${n} ${line}`);
    }
  }
}

const otherwise = Object.entries(closures.otherwise).sort(([a], [b]) => a.localeCompare(b));
console.log("\n閉じた Issue（集計終端まで）");
console.log(`  完了 ${closures.completed} 件`);
if (closures.incomparable.length > 0) {
  const numbers = closures.incomparable.map((n) => `#${n}`).join(" ");
  console.log(`    うち分類から比べられない ${closures.incomparable.length} 件 ${numbers}`);
}
const reasons = otherwise.map(([reason, count]) => `${reason} ${count}`).join(" / ");
console.log(`  ほかの理由 ${otherwise.reduce((sum, [, count]) => sum + count, 0)} 件` +
  (otherwise.length > 0 ? `（${reasons}）` : ""));

if (unparsedClosed > 0) console.log(`  解析できず、上の内訳に入れていない ${unparsedClosed} 件`);

if (remeasured.length > 0) {
  console.log(`\n測り直し（着地から ${REEVALUATION_DAYS} 日後に判定する）`);
  for (const r of remeasured) {
    const when = formatJstDay(r.landedAt);
    const list = (numbers: readonly number[]) => numbers.length === 0 ? "なし" : numbers.map((n) => `#${n}`).join(" ");
    const verdict = r.due ? "" : "判定できない（期間の途中） ";
    console.log(
      `  ${r.key}  #${r.landedIssue} を ${when} に完了 → ${verdict}${REEVALUATION_DAYS} 日の間の再発 ${list(r.recurred)}` +
        ` / その後 ${list(r.recurredLater)}`,
    );
  }
  console.log("  効いたかを決めるのはここではない。保持 / 簡素化 / 撤回はレトロで決めること");
}

if (pullRequestsUnreadable) {
  console.log("\nPR の時刻を読めなかったので、merge 待ちは分からない（理由は実行ログ）");
} else if (waiting.length > 0) {
  console.log(`\n待ち時間が実装時間を上回る窓: ${waiting.map((n) => `#${n}`).join(" ")}`);
  console.log("  実装を速くしても縮まない。レビューとマージの経路を見ること");
}

console.log("\n窓ごとの実測");
for (const i of issues) {
  const fr = failureRate(i.observation);
  const wait = mergeWaitSec(i);
  let waited = "—";
  if (pullRequestsUnreadable && i.observation.pr !== undefined) waited = "読めず";
  else if (wait !== undefined) waited = `${Math.round(wait / 60)}分`;
  console.log(
    `  #${i.number} ${i.observation.branch ?? "-"}` +
      `  失敗${fr === undefined ? "—" : `${(fr * 100).toFixed(1)}%`}` +
      ` 中断${i.observation.interrupts ?? "—"}` +
      ` 待ち${waited}`,
  );
}
