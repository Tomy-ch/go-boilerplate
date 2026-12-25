import { randomUUID } from "node:crypto";
import {
  closeSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync, unlinkSync, writeFileSync,
} from "node:fs";
import path from "node:path";

import { z } from "zod";

import {
  integrationSourceNumbers, renderIntegrationBody, renderRollupComment, rollupDestinations, type Concern,
} from "../integration";
import { FINDING_KINDS, type FindingKind } from "../score";

const issueNumber = z.number().int().positive();
const concern = z.object({
  title: z.string().min(1),
  body: z.string(),
  sources: z.array(issueNumber).min(1),
  // 分類を持たない版が保存した計画も読めるようにする。
  kinds: z.array(z.enum(FINDING_KINDS)).default([]),
});
const destination = z.object({
  concern,
  marker: z.uuid(),
  progress: z.discriminatedUnion("stage", [
    z.object({ stage: z.literal("pending") }),
    z.object({ stage: z.literal("creating") }),
    z.object({ stage: z.literal("created"), issue: issueNumber }),
  ]),
});
const planSchema = z.object({
  version: z.literal(1),
  repository: z.string().min(1),
  destinations: z.array(destination).min(1),
  sources: z.array(z.object({
    issue: issueNumber,
    marker: z.uuid(),
    stage: z.enum(["pending", "commenting", "commented", "closing", "closed"]),
  })).min(1),
}).refine((plan) => {
  const expected = new Set(plan.destinations.flatMap((item) => item.concern.sources));
  return plan.sources.length === expected.size && new Set(plan.sources.map((item) => item.issue)).size === expected.size
    && plan.sources.every((item) => expected.has(item.issue));
}, "統合計画と元 Issue の一覧が一致しません");

type Plan = z.infer<typeof planSchema>;

export type ConsolidationGitHub = {
  listDestinations(): readonly { readonly number: number; readonly title: string; readonly body: string }[];
  createDestination(title: string, body: string, kinds: readonly FindingKind[]): number;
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
    repository,
    destinations: concerns.map((item) => ({
      concern: { ...item, sources: [...new Set(item.sources)], kinds: [...item.kinds] },
      marker: randomUUID(),
      progress: { stage: "pending" },
    })),
    sources: [...new Set(concerns.flatMap((item) => item.sources))]
      .map((issue) => ({ issue, marker: randomUUID(), stage: "pending" })),
  };
}

function operationMarker(marker: string): string {
  return `<!-- closed-loop-consolidation:${marker} -->`;
}

function normalizedBody(body: string): string {
  return body.replaceAll("\r\n", "\n").trimEnd();
}

function hasMarker(body: string, marker: string): boolean {
  return body.split(/\r?\n/, 1)[0] === marker;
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
      let stage = "未作成";
      if (item.progress.stage === "created") {
        stage = `作成済み #${item.progress.issue}`;
      } else if (item.progress.stage === "creating") {
        stage = `作成結果未確定 ${operationMarker(item.marker)}`;
      }
      const sources = item.concern.sources.map((issue) => `#${issue}`).join(" ");
      return `  統合先 ${i + 1}: ${stage} ${item.concern.title} (元 Issue ${sources})`;
    }),
    ...plan.sources.map((item) => {
      const waitingForDestination = plan.destinations.some(
        (destination) => destination.concern.sources.includes(item.issue) && destination.progress.stage !== "created",
      );
      const stages = {
        pending: waitingForDestination ? "統合先待ち" : "参照コメント待ち",
        commenting: "参照コメントの結果未確定",
        commented: "クローズ待ち",
        closing: "クローズ結果未確定",
        closed: "クローズ済み",
      };
      const marker = item.stage === "commenting" ? ` ${operationMarker(item.marker)}` : "";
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

function reconcileDestination(
  item: Plan["destinations"][number], marker: string, body: string,
  existing: ReturnType<ConsolidationGitHub["listDestinations"]>,
): number {
  const matches = existing.filter((candidate) => hasMarker(candidate.body, marker));
  if (matches.length !== 1) {
    throw new Error(`作成結果を一意に確認できません（照合 ${matches.length} 件）`);
  }
  const match = matches[0];
  if (match.title !== item.concern.title || normalizedBody(match.body) !== normalizedBody(body)) {
    throw new Error("保存済みの件名・本文と一致しません");
  }
  return match.number;
}

function advanceDestinations(plan: Plan, directory: string, github: ConsolidationGitHub): string[] {
  const blocked: string[] = [];
  let existing: ReturnType<ConsolidationGitHub["listDestinations"]> | undefined;
  for (const [i, item] of plan.destinations.entries()) {
    if (item.progress.stage === "created") continue;
    const marker = operationMarker(item.marker);
    const body = `${marker}\n${renderIntegrationBody(item.concern)}`;
    try {
      let issue: number;
      if (item.progress.stage === "creating") {
        existing ??= github.listDestinations();
        issue = reconcileDestination(item, marker, body, existing);
      } else {
        if (item.concern.kinds.length === 0) throw new Error(`保存済みの計画に分類がありません。${PLAN_FILE} の concern.kinds に足してください`);
        item.progress = { stage: "creating" };
        savePlan(directory, plan);
        issue = github.createDestination(item.concern.title, body, item.concern.kinds);
      }
      item.progress = { stage: "created", issue: issueNumber.parse(issue) };
      savePlan(directory, plan);
    } catch (error) {
      if (error instanceof PlanWriteError) throw error;
      blocked.push(`統合先 ${i + 1} を確認できません: ${String(error).split("\n")[0]}`);
    }
  }
  return blocked;
}

function advanceSource(
  plan: Plan, directory: string, github: ConsolidationGitHub,
  source: Plan["sources"][number], destinations: number[],
): void {
  const marker = operationMarker(source.marker);
  const body = `${marker}\n${renderRollupComment(destinations)}`;
  const remote = github.readSource(source.issue);
  const matches = remote.comments.filter((comment) => hasMarker(comment, marker));
  const commented = matches.length === 1 && normalizedBody(matches[0]) === normalizedBody(body);
  if (matches.length > 0 && !commented) {
    throw new Error("参照コメントを一意に確認できません");
  }
  if (remote.closed) {
    if (!commented) throw new Error("クローズ済みですが参照コメントを確認できません");
    source.stage = "closed";
    savePlan(directory, plan);
    return;
  }
  if (source.stage === "closing") throw new Error("クローズ結果を確認できません");
  if (!commented) {
    if (source.stage !== "pending") throw new Error("参照コメントを確認できません");
    source.stage = "commenting";
    savePlan(directory, plan);
    github.commentSource(source.issue, body);
  }
  source.stage = "commented";
  savePlan(directory, plan);
  source.stage = "closing";
  savePlan(directory, plan);
  github.closeSource(source.issue);
  source.stage = "closed";
  savePlan(directory, plan);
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
    try {
      advanceSource(plan, directory, github, source, destinations);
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
  } catch (cause) {
    throw new Error(`統合ロックを取得できませんでした: ${lock}`, { cause });
  }
  try {
    writeFileSync(fd, `${process.pid}\n`);
    let plan = loadPlan(directory, repository);
    if (plan === undefined || isComplete(plan)) {
      const concerns = makeConcerns();
      if (concerns.length === 0) return { status: ["統合: 新しい統合先がありません"], blocked: [] };
      const previous = previousDestinations(concerns, github.listDestinations());
      if (previous.length > 0) {
        const refs = previous.map((issue) => `#${issue}`).join(" ");
        return { status: [], blocked: [`元 Issue を参照する統合先が既にあります: ${refs}`] };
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
