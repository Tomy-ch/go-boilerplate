import type { Window } from "../windows";

type Query = (args: string[]) => string;
type PullRequestAttribution = { pr: number; prState?: never } | { pr?: never; prState: "missing" | "ambiguous" };
type Candidate = { number: number; createdAt: number; closedAt?: number };

const limit = 100;

function epoch(date: unknown): number {
  return typeof date === "string" ? Date.parse(date) / 1000 : Number.NaN;
}

function candidates(raw: unknown, branch: string): Candidate[] | undefined {
  if (!Array.isArray(raw) || raw.length >= limit) return undefined;

  const found: Candidate[] = [];
  for (const entry of raw) {
    if (typeof entry !== "object" || entry === null ||
        typeof entry.headRefName !== "string" || typeof entry.isCrossRepository !== "boolean") {
      return undefined;
    }
    if (entry.isCrossRepository || entry.headRefName !== branch) continue;

    const createdAt = epoch(entry.createdAt);
    const closedAt = entry.closedAt === null ? undefined : epoch(entry.closedAt);
    if (typeof entry.number !== "number" || !Number.isSafeInteger(entry.number) || entry.number <= 0 ||
        !Number.isFinite(createdAt) || (closedAt !== undefined && (!Number.isFinite(closedAt) || closedAt < createdAt))) {
      return undefined;
    }
    found.push({ number: entry.number, createdAt, closedAt });
  }
  return found;
}

function confirmsCommit(query: Query, number: number, commits: readonly string[]): boolean {
  if (commits.length === 0) return false;

  const raw: unknown = JSON.parse(query(["pr", "view", String(number), "--json", "commits"]));
  if (typeof raw !== "object" || raw === null || !("commits" in raw) || !Array.isArray(raw.commits)) return false;
  return raw.commits.some((commit: unknown) =>
    typeof commit === "object" && commit !== null && "oid" in commit &&
    typeof commit.oid === "string" && commits.includes(commit.oid),
  );
}

export function resolveWindowPullRequest(window: Window, closedAt: number, query: Query): PullRequestAttribution {
  if (window.branch === undefined) return { prState: "missing" };

  const startedAt = Object.entries(window.marks)
    .filter(([name]) => name !== "openedAt" && name !== "closedAt")
    .flatMap(([, times]) => times)
    .reduce((first, time) => Math.min(first, time), Number.POSITIVE_INFINITY);
  if (!Number.isFinite(startedAt) || startedAt > closedAt) return { prState: "missing" };

  try {
    const raw: unknown = JSON.parse(query([
      "pr", "list", "--head=" + window.branch, "--state", "all", "--limit", String(limit),
      "--json", "number,headRefName,isCrossRepository,createdAt,closedAt",
    ]));
    const listed = candidates(raw, window.branch);
    if (listed === undefined) return { prState: "missing" };

    const matches = listed.filter((pr) =>
      (pr.closedAt === undefined || pr.closedAt >= startedAt) &&
      (pr.createdAt <= closedAt || confirmsCommit(query, pr.number, window.workCommits ?? [])),
    );
    if (matches.length > 1) return { prState: "ambiguous" };
    if (matches.length === 0) return { prState: "missing" };

    return { pr: matches[0].number };
  } catch {
    return { prState: "missing" };
  }
}
