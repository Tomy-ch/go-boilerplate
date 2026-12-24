import fs from "node:fs";
import path from "node:path";
import { parseClaudeLine, parseCodexLine, summarizeSession, type Client, type Event, type SessionFacts } from "./events";
import { summarizePeriod, uncalledSkills, withinPeriod, type Period } from "./report";

type InputStatus = "not-provided" | "complete" | "partial" | "failed";
type ParseLine = (line: string) => Event[];
type InputCoverage = {
  status: InputStatus;
  filesRead: number;
  filesIncomplete: number;
  directoriesUnreadable: number;
};

function readLog(file: string): string {
  const descriptor = fs.openSync(file, fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW | fs.constants.O_NONBLOCK);
  try {
    if (!fs.fstatSync(descriptor).isFile()) throw new Error("セッション記録を読めません");
    return fs.readFileSync(descriptor, "utf8");
  } finally {
    fs.closeSync(descriptor);
  }
}

function readableRecord(line: string, parse: ParseLine): boolean {
  try {
    const value: unknown = JSON.parse(line);
    if (typeof value !== "object" || value === null || Array.isArray(value)) return false;
    const { timestamp } = value as { timestamp?: unknown };
    if (typeof timestamp === "string" && Number.isFinite(Date.parse(timestamp))) return true;
    return parse(JSON.stringify({ ...value, timestamp: "1970-01-01T00:00:00Z" })).length === 0;
  } catch {
    return false;
  }
}

function parseSession(contents: string, client: Client, parse: ParseLine, period: Period) {
  const events: Event[] = [];
  let incomplete = false;
  for (const line of contents.split("\n")) {
    if (line.trim() === "") continue;
    const parsed = parse(line);
    if (parsed.length === 0 && !readableRecord(line, parse)) incomplete = true;
    events.push(...parsed.filter((event) => withinPeriod(event.at, period)));
  }
  if (events.some((event) => event.kind === "skill_invoke" && !event.skill)) incomplete = true;
  return { incomplete, facts: events.length > 0 ? summarizeSession(client, events) : undefined };
}

function collectLogs(directory: string, coverage: InputCoverage, read: (file: string) => void): void {
  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(directory, { withFileTypes: true });
  } catch {
    coverage.directoriesUnreadable += 1;
    return;
  }
  for (const entry of entries.sort((a, b) => a.name.localeCompare(b.name))) {
    const file = path.join(directory, entry.name);
    if (entry.isDirectory()) {
      collectLogs(file, coverage, read);
    } else if (entry.name.endsWith(".jsonl")) {
      if (entry.isFile()) read(file);
      else coverage.filesIncomplete += 1;
    }
  }
}

function readInput(dir: string | undefined, client: Client, period: Period) {
  const coverage: InputCoverage = { status: "not-provided", filesRead: 0, filesIncomplete: 0, directoriesUnreadable: 0 };
  const sessions: SessionFacts[] = [];
  if (dir === undefined) return { coverage, sessions };
  const parse = client === "claude" ? parseClaudeLine : parseCodexLine;
  collectLogs(dir, coverage, (file) => {
    try {
      const { incomplete, facts } = parseSession(readLog(file), client, parse, period);
      coverage.filesRead += 1;
      if (incomplete) coverage.filesIncomplete += 1;
      if (facts !== undefined) sessions.push(facts);
    } catch {
      coverage.filesIncomplete += 1;
    }
  });
  if (coverage.filesIncomplete + coverage.directoriesUnreadable === 0) coverage.status = "complete";
  else coverage.status = coverage.filesRead > 0 ? "partial" : "failed";
  return { coverage, sessions };
}

export function sessionReport(
  claudeDir: string | undefined,
  codexDir: string | undefined,
  period: Period,
  declaredSkills: readonly string[],
) {
  const claude = readInput(claudeDir, "claude", period);
  const codex = readInput(codexDir, "codex", period);
  const summary = summarizePeriod([...claude.sessions, ...codex.sessions], period);
  const canDetermineUnused = claude.coverage.status === "complete"
    && summary.skillCalls !== undefined
    && (codex.coverage.status === "not-provided"
        || (codex.coverage.status === "complete" && codex.sessions.length === 0));
  return {
    summary,
    inputs: { claude: claude.coverage, codex: codex.coverage },
    uncalledSkills: canDetermineUnused ? uncalledSkills(declaredSkills, summary) : null,
  };
}
