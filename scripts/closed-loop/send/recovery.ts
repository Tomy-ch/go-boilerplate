import { isIssueNumber } from "../index-store";
import { parseObservation, renderObservation } from "../issue";
import { isWindowId } from "./policy";

export type Repository = { readonly origin: string; readonly host: string; readonly slug: string };
export type Attempt = { readonly windowId: string; readonly repository: string };
type Candidate = { readonly number: number; readonly title: string; readonly body: string; readonly feedback: boolean };
type Match =
  | { readonly kind: "absent" | "conflict" }
  | { readonly kind: "found"; readonly number: number; readonly branch?: string; readonly parentIssue?: number };

const fence = "```";
const start = fence + "yaml closed-loop";

function record(value: unknown): Record<string, unknown> | undefined {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? value as Record<string, unknown> : undefined;
}

export function parseRepository(output: string): Repository {
  const url = record(JSON.parse(output))?.url;
  if (typeof url !== "string") throw new Error("送出先リポジトリを確認できません");
  const { protocol, origin, hostname, pathname, username, password, search, hash } = new URL(url);
  if (protocol !== "https:" || username || password || search || hash || !/^\/[\w.-]+\/[\w.-]+$/.test(pathname)) {
    throw new Error("送出先リポジトリの URL が不正です");
  }
  return { origin, host: hostname, slug: pathname.slice(1) };
}

export function parseAttempt(content: string, windowId: string): Attempt {
  const attempt = record(JSON.parse(content));
  if (!isWindowId(windowId) || attempt?.windowId !== windowId || typeof attempt.repository !== "string"
    || Object.keys(attempt).length !== 2) {
    throw new Error("送出試行記録が不正です");
  }
  return { windowId, repository: attempt.repository };
}

export function createdIssue(output: string, repository: Repository, claimed: ReadonlySet<number>): number | undefined {
  const prefix = repository.origin + "/" + repository.slug + "/issues/";
  if (!output.startsWith(prefix)) return undefined;
  const suffix = output.slice(prefix.length);
  const number = Number(suffix);
  return /^\d+$/.test(suffix) && isIssueNumber(number) && !claimed.has(number) ? number : undefined;
}

function candidate(value: unknown): Candidate | undefined {
  const row = record(value);
  if (row === undefined) throw new Error("Issue 一覧に不正な行があります");
  if (Object.hasOwn(row, "pull_request")) return undefined;
  if (!isIssueNumber(row.number) || typeof row.title !== "string" || (typeof row.body !== "string" && row.body !== null)
    || !Array.isArray(row.labels)) {
    throw new Error("Issue 一覧の形式が不正です");
  }
  const labels = row.labels.map((label: unknown) => {
    const name = record(label)?.name;
    if (typeof name !== "string") throw new Error("Issue のラベルが不正です");
    return name;
  });
  return { number: row.number, title: row.title, body: row.body ?? "", feedback: labels.includes("feedback") };
}

export function parseCandidates(output: string): Candidate[] {
  const pages: unknown = JSON.parse(output);
  if (!Array.isArray(pages) || pages.length === 0 || !pages.every(Array.isArray)) {
    throw new Error("Issue 一覧のページを確認できません");
  }
  const rows = pages.flat().map(candidate).filter((item) => item !== undefined);
  if (new Set(rows.map((item) => item.number)).size !== rows.length) {
    throw new Error("Issue 一覧に重複があります");
  }
  return rows;
}

function identify(item: Candidate) {
  const lines = item.body.replaceAll("\r\n", "\n").split("\n");
  const blocks = lines.flatMap((line, i) => line === start ? [i] : []);
  const titleId = /^\[feedback\] .+ \(([\w-]+)\)$/.exec(item.title)?.[1];
  const ids = new Set(titleId === undefined ? [] : [titleId]);
  for (const opening of blocks) {
    const ending = lines.indexOf(fence, opening + 1);
    const block = lines.slice(opening + 1, ending < 0 ? undefined : ending);
    for (const line of block) {
      const id = /^window_id:\s*(\S+)\s*$/.exec(line)?.[1];
      if (id !== undefined) ids.add(id);
    }
  }
  if (blocks.length !== 1) return { ids };
  const ending = lines.indexOf(fence, blocks[0] + 1);
  if (ending < 0) return { ids };
  const raw = lines.slice(blocks[0], ending + 1).join("\n");
  const observation = parseObservation(raw);
  if (observation === undefined || !isWindowId(observation.windowId) || renderObservation(observation) !== raw
    || ids.size !== 1 || (!item.feedback && titleId === undefined)) return { ids };
  const parent = observation.parentIssue;
  if (parent !== undefined && !isIssueNumber(parent)) return { ids };
  return { ids, observation };
}

export function indexCandidates(candidates: readonly Candidate[]) {
  const indexed = new Map<string, { number: number; observation?: ReturnType<typeof parseObservation> }[]>();
  for (const item of candidates) {
    const { ids, observation } = identify(item);
    for (const id of ids) {
      const items = indexed.get(id) ?? [];
      items.push({ number: item.number, observation });
      indexed.set(id, items);
    }
  }
  return indexed;
}

export function matchCandidate(
  indexed: ReturnType<typeof indexCandidates>, windowId: string, claimed: ReadonlySet<number>,
): Match {
  const candidates = indexed.get(windowId);
  if (candidates === undefined) return { kind: "absent" };
  const [match] = candidates;
  if (candidates.length !== 1 || match.observation === undefined || claimed.has(match.number)) return { kind: "conflict" };
  return { kind: "found", number: match.number, branch: match.observation.branch, parentIssue: match.observation.parentIssue };
}
