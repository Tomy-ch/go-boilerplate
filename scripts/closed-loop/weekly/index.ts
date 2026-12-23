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

import {
  buildConcernPrompt,
  integrationSourceNumbers,
  parseConcerns,
  rollupTargets,
  INTEGRATION_LABEL,
  ROLLED_UP_REASON,
  type RollupSource,
} from "../integration";
import { parseObservation, parseSections, IMPROVEMENT_SECTION } from "../issue";
import { resolvePeriod, withinPeriod } from "../report";
import {
  clusterIssues,
  failureRate,
  labelsToKinds,
  mergeWaitSec,
  reevaluations,
  waitDominated,
  REEVALUATION_DAYS,
  type FeedbackIssue,
  type IntegrationCompletion,
} from "../score";
import { consolidationStatus, runConsolidation, type ConsolidationGitHub } from "./consolidation";

// 分解に必要なのは渡した本文だけ。読解と同じく、外界へ出る手段は落としてリポジトリの外で走らせる
// （docs/design/security.md「Secrets」）。
const CONSOLIDATE_DENIED_TOOLS = "Read Bash Glob Grep Edit Write NotebookEdit WebFetch WebSearch Task";
const CONSOLIDATE_TIMEOUT_MS = 180_000;

function gh(args: string[]): string {
  return execFileSync("gh", args, { encoding: "utf8", maxBuffer: 32 * 1024 * 1024 }).trim();
}

function repositoryContext() {
  const repository = new URL(JSON.parse(gh(["repo", "view", "--json", "url"])).url);
  const slug = repository.pathname.slice(1);
  return { repository, slug };
}

function consolidationContext() {
  const { repository, slug } = repositoryContext();
  const repoFlag = ["--repo", `${repository.host}/${slug}`];
  const gitDir = execFileSync("git", ["rev-parse", "--path-format=absolute", "--git-common-dir"], { encoding: "utf8" }).trim();
  return { repository, slug, repoFlag, directory: path.join(gitDir, "gbp-closed-loop") };
}

type IntegrationIssue = {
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

function readIntegrationIssues({ repository, slug }: ReturnType<typeof repositoryContext>): IntegrationIssue[] {
  const pages: unknown = JSON.parse(gh([
    "api", "--hostname", repository.host, "--paginate", "--slurp",
    `repos/${slug}/issues?state=all&labels=${encodeURIComponent(INTEGRATION_LABEL)}&per_page=100`,
  ]));
  if (!Array.isArray(pages) || !pages.every(Array.isArray)) {
    throw new Error("統合 Issue 一覧のページ形式が不正です");
  }
  const issues = new Map<number, IntegrationIssue>();
  for (const issue of (pages as IntegrationIssue[][]).flat()) {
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
    createDestination(title, body) {
      const url = new URL(gh(["issue", "create", ...repoFlag, "--title", title, "--body", body, "--label", INTEGRATION_LABEL]));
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
  closedAt: string | null;
  stateReason: string | null;
  labels: { name: string }[];
};

const epoch = (iso: string | null): number | undefined => {
  if (iso === null) return undefined;
  const n = Math.floor(Date.parse(iso) / 1000);
  return Number.isFinite(n) ? n : undefined;
};

function readFeedback(repoFlag: string[] = []): RawIssue[] {
  return JSON.parse(gh([
    "issue", "list", ...repoFlag,
    "--label", "feedback",
    "--state", "all",
    "--limit", "200",
    "--json", "number,title,body,createdAt,closedAt,stateReason,labels",
  ]));
}

// 統合は明示したときだけ走らせる。既定を読むだけに保つのは、この入口が定期実行から無人で
// 呼ばれるため。Issue を作って閉じる副作用が既定に入ると、意図しない畳み込みが起きたときに
// 気づく人がいない。
if (process.argv.includes("--consolidate") && !process.argv.includes("--json")) {
  const context = consolidationContext();
  const result = runConsolidation(context.directory, context.repository.href, consolidationGitHub(context), () => {
    const sources: RollupSource[] = [];
    for (const issue of readFeedback(context.repoFlag)) {
      if (issue.closedAt !== null) continue;
      const observation = parseObservation(issue.body);
      if (observation !== undefined) {
        sources.push({ number: issue.number, observation, sections: parseSections(issue.body) });
      }
    }

    const targets = rollupTargets(sources);
    if (targets.length === 0) return [];
    const out = execFileSync("claude", ["-p", "--model", "sonnet", "--disallowed-tools", CONSOLIDATE_DENIED_TOOLS], {
      cwd: os.tmpdir(),
      encoding: "utf8",
      input: buildConcernPrompt(targets),
      stdio: ["pipe", "pipe", "ignore"],
      timeout: CONSOLIDATE_TIMEOUT_MS,
    });
    const concerns = parseConcerns(out, targets.map((item) => item.number));
    if (concerns.length === 0) throw new Error("統合: 関心へ分解できませんでした");
    return concerns;
  });
  console.log(`\n${result.status.join("\n")}`);
  for (const message of result.blocked) console.error(message);
  process.exit(result.blocked.length > 0 ? 1 : 0);
}

const period = resolvePeriod(flag("from"), flag("to"), Math.floor(Date.now() / 1000));

// `gh search` サブコマンドは REST の検索バケット（30/h）を消費する。list は GraphQL 側
// （5,000/h）なのでこちらを使う。
const raw = readFeedback();

// 期間の内と外を両方組み立てる。検討課題は期間内で並べるが、測り直しは「期間より前に閉じた
// 改善が、期間内で再発したか」を問うので、期間外の Issue が母数から落ちると答えが出せない。
const issues: FeedbackIssue[] = [];
const all: FeedbackIssue[] = [];
let unparsed = 0;
for (const r of raw) {
  const createdAt = epoch(r.createdAt);
  const observation = parseObservation(r.body);
  if (observation === undefined) {
    // 人が手で壊した issue 1 件で週次全体を落とさない。件数だけ報告する。
    unparsed += 1;
    continue;
  }
  const issue: FeedbackIssue = {
    number: r.number,
    kinds: labelsToKinds(r.labels.map((l) => l.name)),
    observation,
    createdAt,
    resolvedAt: epoch(r.closedAt),
    completed: r.stateReason === "COMPLETED",
    sections: parseSections(r.body),
  };
  all.push(issue);
  if (createdAt !== undefined && withinPeriod(createdAt, period)) issues.push(issue);
}

const clusters = clusterIssues(issues);
const waiting = waitDominated(issues);
const integrations: IntegrationCompletion[] = readIntegrationIssues(repositoryContext()).flatMap((issue) => {
  const createdAt = epoch(issue.created_at);
  if (createdAt === undefined) return [];
  const closedAt = epoch(issue.closed_at);
  const completedAt = issue.state === "closed" && issue.state_reason === "completed" &&
    closedAt !== undefined && closedAt >= createdAt ? closedAt : undefined;
  return [{
    number: issue.number,
    kinds: labelsToKinds(issue.labels.map(({ name }) => name)),
    sources: integrationSourceNumbers(issue.body ?? ""),
    createdAt,
    completedAt,
  }];
});
const remeasured = reevaluations(all, period.to, integrations);

if (process.argv.includes("--json")) {
  console.log(
    JSON.stringify(
      { period, issues: issues.length, unparsed, clusters, waitDominated: waiting, reevaluations: remeasured },
      null,
      2,
    ),
  );
  process.exit(0);
}

const asDate = (e: number) => new Date(e * 1000).toISOString().slice(0, 10);
console.log(`期間 ${asDate(period.from)} 〜 ${asDate(period.to)}`);
console.log(`Feedback Issue ${issues.length} 件${unparsed > 0 ? `（解析できず ${unparsed} 件）` : ""}`);

if (clusters.length > 0) {
  console.log("\n検討課題（スコア降順）");
  const byNumber = new Map(issues.map((i) => [i.number, i]));
  for (const c of clusters) {
    console.log(
      `  [${c.score.toString().padStart(4)}] ${c.key}  件数${c.frequency} 影響${c.impact} 介入${c.humanIntervention} ${c.isRecurring ? "反復" : "単発"}`,
    );
    console.log(`         ${c.issues.map((n) => `#${n}`).join(" ")}`);
    // 順位だけでなく提案そのものを並べる。GitHub を開かずにレトロの議題が読めるようにする
    // （scripts/README.md）。
    for (const n of c.issues) {
      const proposal = byNumber.get(n)?.sections?.[IMPROVEMENT_SECTION];
      if (proposal === undefined) continue;
      for (const line of proposal.split("\n")) console.log(`         #${n} ${line}`);
    }
  }
}

if (remeasured.length > 0) {
  console.log(`\n測り直し（着地から ${REEVALUATION_DAYS} 日後に判定する）`);
  for (const r of remeasured) {
    const when = asDate(r.landedAt);
    const since = r.recurred.length === 0 ? "再発なし" : `再発 ${r.recurred.map((n) => `#${n}`).join(" ")}`;
    console.log(`  ${r.key}  #${r.landedIssue} を ${when} にクローズ → ${since}${r.due ? "" : "（判定はまだ早い）"}`);
  }
  console.log("  効いたかを決めるのはここではない。保持 / 簡素化 / 撤回はレトロで決めること");
}

if (waiting.length > 0) {
  console.log(`\n待ち時間が実装時間を上回る窓: ${waiting.map((n) => `#${n}`).join(" ")}`);
  console.log("  実装を速くしても縮まない。レビューとマージの経路を見ること");
}

console.log("\n窓ごとの実測");
for (const i of issues) {
  const fr = failureRate(i.observation);
  const wait = mergeWaitSec(i.observation);
  console.log(
    `  #${i.number} ${i.observation.branch ?? "-"}` +
      `  失敗${fr === undefined ? "—" : `${(fr * 100).toFixed(1)}%`}` +
      ` 中断${i.observation.interrupts ?? "—"}` +
      ` 待ち${wait === undefined ? "—" : `${Math.round(wait / 60)}分`}`,
  );
}
