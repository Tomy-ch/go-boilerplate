import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";

import { foldWindowEvents, type Period, type WindowEvents } from "../report";
import { windowClient, type Window } from "../windows";

const SESSION_ID = /^[a-zA-Z0-9_-]+$/u;

type RolloutRecord = { type?: unknown; payload?: { id?: unknown; cwd?: unknown } };

function rolloutRecord(line: string): RolloutRecord | undefined {
  try {
    return (JSON.parse(line) as RolloutRecord | null) ?? undefined;
  } catch {
    return undefined;
  }
}

function inside(directory: string, target: string): boolean {
  return target === directory || target.startsWith(directory + path.sep);
}

function regularTranscript(file: string): string | undefined {
  try {
    const descriptor = fs.openSync(
      file,
      fs.constants.O_RDONLY | fs.constants.O_NONBLOCK | fs.constants.O_NOFOLLOW | fs.constants.O_NOCTTY,
    );
    try {
      const opened = fs.fstatSync(descriptor);
      if (!opened.isFile() || fs.realpathSync(file) !== file) return undefined;
      const named = fs.lstatSync(file);
      if (opened.dev !== named.dev || opened.ino !== named.ino) return undefined;
      return fs.readFileSync(descriptor, "utf8");
    } finally {
      fs.closeSync(descriptor);
    }
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") throw error;
    return undefined;
  }
}

function cloneMembership(commonDirectory: string): (cwd: unknown) => boolean {
  const verified = new Map<unknown, boolean>();
  // 呼び出し元の GIT_DIR などは `-C` より優先され、どの作業場所もこの clone に見せる。
  const env = Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith("GIT_")));
  const git = (...args: string[]) => execFileSync("git", args, { encoding: "utf8", env, stdio: ["ignore", "pipe", "ignore"] })
    .trimEnd().split("\n");
  let worktrees: string[] | undefined;
  const verify = (cwd: unknown): boolean => {
    if (typeof cwd !== "string" || !path.isAbsolute(cwd)) return false;
    try {
      const [top, own] = git("-C", cwd, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir");
      // 別の場所の `.git` ファイルもこの clone を指せるので、登録済みの worktree であることも確かめる。
      worktrees ??= git("--git-dir", commonDirectory, "worktree", "list", "--porcelain")
        .filter((line) => line.startsWith("worktree ")).map((line) => line.slice("worktree ".length));
      return worktrees.includes(top) && fs.realpathSync(own) === fs.realpathSync(commonDirectory);
    } catch {
      return false;
    }
  };
  return (cwd) => {
    const known = verified.get(cwd) ?? verify(cwd);
    verified.set(cwd, known);
    return known;
  };
}

function codexTranscript(file: string, home: string): string | undefined {
  if (!path.isAbsolute(file) || path.extname(file) !== ".jsonl") return undefined;
  const resolvedHome = fs.realpathSync(home);
  const normalized = path.normalize(file);
  const selected = inside(home, normalized) ? path.join(resolvedHome, path.relative(home, normalized)) : normalized;
  const active = path.join(resolvedHome, "sessions");
  const archived = path.join(resolvedHome, "archived_sessions");
  if (!inside(active, selected) && !inside(archived, selected)) return undefined;
  try {
    return regularTranscript(selected);
  } catch {
    if (!inside(active, selected)) return undefined;
    return regularTranscript(path.join(archived, path.basename(selected)));
  }
}

function readCodex(window: Window, inClone: (cwd: unknown) => boolean, codexHome: string, period: Period): WindowEvents | undefined {
  const contents = codexTranscript(window.codexTranscript ?? "", codexHome);
  if (contents === undefined) return undefined;
  const [first, ...lines] = contents.split("\n");
  const header = rolloutRecord(first);
  const session = header?.payload?.id;
  if (header?.type !== "session_meta" || typeof session !== "string" || !SESSION_ID.test(session)
      || session !== window.codexSessionId) return undefined;
  let working = inClone(header.payload?.cwd);
  const readable = lines.filter((line) => {
    const record = rolloutRecord(line);
    if (record?.type === "turn_context") {
      working = inClone(record.payload?.cwd);
      return false;
    }
    return working && (record?.payload?.cwd === undefined || inClone(record.payload.cwd));
  });
  return {
    ...foldWindowEvents([lines.join("\n")], period, "codex"),
    events: foldWindowEvents([readable.join("\n")], period, "codex").events,
  };
}

function claudeTranscript(projects: string, sessionId: string): string | undefined {
  const root = fs.realpathSync(projects);
  const files = fs.readdirSync(root, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => path.join(root, entry.name, `${sessionId}.jsonl`))
    .filter((file) => fs.existsSync(file));
  const contents = files.map(regularTranscript);
  if (contents.length === 0 || contents.includes(undefined)) return undefined;
  // 別の checkout で再開したセッションは、同じ行を写した 2 つ目のファイルを持つことがある。
  return [...new Set(contents.flatMap((content) => content?.split("\n") ?? []))].join("\n");
}

function readClaude(window: Window, inClone: (cwd: unknown) => boolean, projects: string | undefined, period: Period): WindowEvents | undefined {
  const sessionId = window.claudeSessionId;
  if (projects === undefined || sessionId === undefined || !SESSION_ID.test(sessionId)) return undefined;
  const contents = claudeTranscript(projects, sessionId);
  if (contents === undefined) return undefined;
  const folded = foldWindowEvents([contents], period, "claude", (event) => event.sessionId === sessionId);
  return { ...folded, events: folded.events.filter(({ cwd }) => inClone(cwd)) };
}

/**
 * 窓のセッションの記録を、窓の期間だけ読む。
 *
 * @returns `facts` は、どこで作業した分も数えます。`events` は要約に渡り、公開の issue に載り得るので、
 * この clone の中の作業だけを返します。
 */
export function sessionFactsFor(
  window: Window,
  commonDirectory: string,
  claudeProjects: string | undefined,
  codexHome: string,
  openedAt: number | undefined,
  closedAt: number | undefined,
): WindowEvents | undefined {
  if (openedAt === undefined || closedAt === undefined || closedAt - openedAt < 2) return undefined;
  const period = { from: openedAt + 1, to: closedAt - 1 };
  try {
    const inClone = cloneMembership(commonDirectory);
    const result = windowClient(window) === "claude"
      ? readClaude(window, inClone, claudeProjects, period)
      : readCodex(window, inClone, codexHome, period);
    return result && result.sessions > 0 ? result : undefined;
  } catch {
    return undefined;
  }
}
