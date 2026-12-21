import { randomUUID } from "node:crypto";
import {
  closeSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync, unlinkSync, writeFileSync,
} from "node:fs";
import path from "node:path";

import { z } from "zod";

import {
  integrationSourceNumbers, renderIntegrationBody, renderRollupComment, rollupDestinations, type Concern,
} from "../integration";

const issueNumber = z.number().int().positive();
const concern = z.object({ title: z.string().min(1), body: z.string(), sources: z.array(issueNumber).min(1) });
const destination = z.object({
  concern,
  progress: z.discriminatedUnion("stage", [
    z.object({ stage: z.literal("pending") }),
    z.object({ stage: z.literal("creating") }),
    z.object({ stage: z.literal("created"), issue: issueNumber }),
  ]),
});
const planSchema = z.object({
  version: z.literal(1),
  batch: z.uuid(),
  repository: z.string().min(1),
  destinations: z.array(destination).min(1),
  sources: z.array(z.object({
    issue: issueNumber,
    stage: z.enum(["pending", "commenting", "commented", "closing", "closed"]),
  })).min(1),
}).refine((plan) => {
  const expected = new Set(plan.destinations.flatMap((item) => item.concern.sources));
  return plan.sources.length === expected.size && new Set(plan.sources.map((item) => item.issue)).size === expected.size
    && plan.sources.every((item) => expected.has(item.issue));
}, "統合計画と元 Issue の一覧が一致しません");

type Plan = z.infer<typeof planSchema>;

export type ConsolidationGitHub = {
  listDestinations(): readonly { readonly number: number; readonly body: string }[];
  createDestination(title: string, body: string): number;
  readSource(issue: number): { readonly closed: boolean; readonly comments: readonly string[] };
  commentSource(issue: number, body: string): void;
  closeSource(issue: number): void;
};

const PLAN_FILE = "consolidation-v1.json";
const LOCK_FILE = "consolidation.lock";

class PlanWriteError extends Error {}

function readOptional(file: string): string | undefined {
  try {
    return readFileSync(file, "utf8");
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return undefined;
    throw error;
  }
}

function loadPlan(directory: string, repository: string): Plan | undefined {
  const contents = readOptional(path.join(directory, PLAN_FILE));
  if (contents === undefined) return undefined;
  const plan = planSchema.parse(JSON.parse(contents));
  if (plan.repository !== repository) throw new Error("統合計画のリポジトリが現在の対象と一致しません");
  return plan;
}

function savePlan(directory: string, plan: Plan): void {
  const temporary = path.join(directory, `${PLAN_FILE}.${process.pid}.tmp`);
  try {
    const fd = openSync(temporary, "w", 0o600);
    try {
      writeFileSync(fd, `${JSON.stringify(plan, null, 2)}\n`);
      fsyncSync(fd);
    } finally {
      closeSync(fd);
    }
    renameSync(temporary, path.join(directory, PLAN_FILE));
  } catch (cause) {
    throw new PlanWriteError("統合計画を保存できません", { cause });
  }
}

function buildPlan(repository: string, concerns: readonly Concern[]): Plan {
  return {
    version: 1,
    batch: randomUUID(),
    repository,
    destinations: concerns.map((item) => ({
      concern: { ...item, sources: [...new Set(item.sources)] },
      progress: { stage: "pending" },
    })),
    sources: [...new Set(concerns.flatMap((item) => item.sources))].map((issue) => ({ issue, stage: "pending" })),
  };
}

function operationMarker(plan: Plan, operation: string): string {
  return `<!-- closed-loop-consolidation:${plan.batch}:${operation} -->`;
}

function previousDestinations(
  concerns: readonly Concern[], destinations: ReturnType<ConsolidationGitHub["listDestinations"]>,
): number[] {
  const wanted = new Set(concerns.flatMap((item) => item.sources));
  return destinations.filter(({ body }) => integrationSourceNumbers(body).some((number) => wanted.has(number)))
    .map(({ number }) => number);
}

function statusOf(plan: Plan): string[] {
  return [
    ...plan.destinations.map((item, i) => {
      const stage = item.progress.stage === "created" ? `作成済み #${item.progress.issue}`
        : item.progress.stage === "creating" ? `作成結果未確定 ${operationMarker(plan, `destination-${i + 1}`)}` : "未作成";
      return `  統合先 ${i + 1}: ${stage} ${item.concern.title}`;
    }),
    ...plan.sources.map((item) => {
      const stages = {
        pending: "統合先または参照コメント待ち",
        commenting: "参照コメントの結果未確定",
        commented: "クローズ待ち",
        closing: "クローズ結果未確定",
        closed: "クローズ済み",
      };
      const marker = item.stage === "commenting" ? ` ${operationMarker(plan, `source-${item.issue}`)}` : "";
      return `  元 Issue #${item.issue}: ${stages[item.stage]}${marker}`;
    }),
  ];
}

export function consolidationStatus(directory: string, repository: string): string[] {
  const plan = loadPlan(directory, repository);
  const status = plan ? [`統合計画 ${path.join(directory, PLAN_FILE)}`, ...statusOf(plan)]
    : ["統合: 保存済みの計画がありません"];
  const lock = path.join(directory, LOCK_FILE);
  const owner = readOptional(lock);
  if (owner !== undefined) {
    status.push(`統合ロック ${lock} (PID ${owner.trim() || "不明"})`);
  }
  return status;
}

function isComplete(plan: Plan): boolean {
  return plan.destinations.every((item) => item.progress.stage === "created")
    && plan.sources.every((item) => item.stage === "closed");
}

function advanceDestinations(plan: Plan, directory: string, github: ConsolidationGitHub): string[] {
  const blocked: string[] = [];
  let existing: ReturnType<ConsolidationGitHub["listDestinations"]> | undefined;
  for (const [i, item] of plan.destinations.entries()) {
    if (item.progress.stage === "created") continue;
    const marker = operationMarker(plan, `destination-${i + 1}`);
    try {
      let issue: number;
      if (item.progress.stage === "creating") {
        existing ??= github.listDestinations();
        const matches = existing.filter(({ body }) => body.split(/\r?\n/, 1)[0] === marker);
        if (matches.length !== 1) {
          blocked.push(`統合先 ${i + 1} の作成結果を一意に確認できません（照合 ${matches.length} 件）`);
          continue;
        }
        issue = issueNumber.parse(matches[0].number);
      } else {
        item.progress = { stage: "creating" };
        savePlan(directory, plan);
        issue = issueNumber.parse(github.createDestination(item.concern.title, `${marker}\n${renderIntegrationBody(item.concern)}`));
      }
      item.progress = { stage: "created", issue };
      savePlan(directory, plan);
    } catch (error) {
      if (error instanceof PlanWriteError) throw error;
      blocked.push(`統合先 ${i + 1} を確認できません: ${String(error).split("\n")[0]}`);
    }
  }
  return blocked;
}

function advanceSources(plan: Plan, directory: string, github: ConsolidationGitHub): string[] {
  const blocked: string[] = [];
  const confirmed = rollupDestinations(plan.destinations.flatMap((item) => item.progress.stage === "created"
    ? [{ issue: item.progress.issue, sources: item.concern.sources }] : []));
  for (const source of plan.sources) {
    if (source.stage === "closed") continue;
    const destinations = confirmed.get(source.issue);
    if (destinations === undefined) continue;
    if (plan.destinations.some((item) => item.progress.stage !== "created" && item.concern.sources.includes(source.issue))) continue;
    const marker = operationMarker(plan, `source-${source.issue}`);
    try {
      const remote = github.readSource(source.issue);
      const commented = remote.comments.some((body) => body.split(/\r?\n/, 1)[0] === marker);
      if (remote.closed) {
        if (!commented) {
          blocked.push(`元 Issue #${source.issue} はクローズ済みですが参照コメントを確認できません`);
          continue;
        }
        source.stage = "closed";
        savePlan(directory, plan);
        continue;
      }
      if (source.stage === "closing") {
        blocked.push(`元 Issue #${source.issue} のクローズ結果を確認できません`);
        continue;
      }
      if (!commented) {
        if (source.stage !== "pending") {
          blocked.push(`元 Issue #${source.issue} の参照コメントを確認できません`);
          continue;
        }
        source.stage = "commenting";
        savePlan(directory, plan);
        github.commentSource(source.issue, `${marker}\n${renderRollupComment(destinations)}`);
      }
      source.stage = "commented";
      savePlan(directory, plan);
      source.stage = "closing";
      savePlan(directory, plan);
      github.closeSource(source.issue);
      source.stage = "closed";
      savePlan(directory, plan);
    } catch (error) {
      if (error instanceof PlanWriteError) throw error;
      blocked.push(`元 Issue #${source.issue} を確認できません: ${String(error).split("\n")[0]}`);
    }
  }
  return blocked;
}

export function runConsolidation(
  directory: string, repository: string, github: ConsolidationGitHub, makeConcerns: () => readonly Concern[],
): { readonly status: string[]; readonly blocked: string[] } {
  mkdirSync(directory, { recursive: true, mode: 0o700 });
  const lock = path.join(directory, LOCK_FILE);
  let fd: number;
  try {
    fd = openSync(lock, "wx", 0o600);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
    throw new Error(`統合が実行中か中断されています。ロックを確認してください: ${lock}`, { cause: error });
  }
  try {
    writeFileSync(fd, `${process.pid}\n`);
    let plan = loadPlan(directory, repository);
    if (plan === undefined || isComplete(plan)) {
      const concerns = makeConcerns();
      if (concerns.length === 0) return { status: ["統合: 新しい統合先がありません"], blocked: [] };
      const previous = previousDestinations(concerns, github.listDestinations());
      if (previous.length > 0) {
        return { status: [], blocked: [`元 Issue を参照する統合先が既にあります: ${previous.map((n) => `#${n}`).join(" ")}`] };
      }
      plan = planSchema.parse(buildPlan(repository, concerns));
      savePlan(directory, plan);
    }
    const blocked = [...advanceDestinations(plan, directory, github), ...advanceSources(plan, directory, github)];
    return { status: statusOf(plan), blocked };
  } finally {
    closeSync(fd);
    unlinkSync(lock);
  }
}
