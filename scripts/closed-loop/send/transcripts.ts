import { constants as bufferConstants } from "node:buffer";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";

import { foldWindowEvents, type Period, type WindowEvents } from "../report";
import { windowClient, type Window } from "../windows";

const SESSION_ID = /^[a-zA-Z0-9_-]+$/u;

type RolloutRecord = { type?: unknown; timestamp?: unknown; payload?: { id?: unknown; cwd?: unknown } };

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
      const bytes = fs.readFileSync(descriptor);
      return (path.extname(file) === ".zst"
        ? zlib.zstdDecompressSync(bytes, { maxOutputLength: bufferConstants.MAX_STRING_LENGTH })
        : bytes).toString("utf8");
    } finally {
      fs.closeSync(descriptor);
    }
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") throw error;
    return undefined;
  }
}

/** `at`（epoch ミリ秒）に `cwd` でした作業が、この clone の中の作業か。 */
type Membership = (cwd: unknown, at: number) => boolean;

function cloneMembership(commonDirectory: string): Membership {
  const since = new Map<unknown, number>();
  // 呼び出し元の GIT_DIR などは `-C` より優先され、どの作業場所もこの clone に見せる。
  const env = Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith("GIT_")));
  const git = (...args: string[]) => execFileSync("git", args, { encoding: "utf8", env, stdio: ["ignore", "pipe", "ignore"] })
    .trimEnd().split("\n");
  let worktrees: string[] | undefined;
  const joinedAt = (cwd: unknown): number => {
    if (typeof cwd !== "string" || !path.isAbsolute(cwd)) return Infinity;
    try {
      const [top, admin, own] = git("-C", cwd, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir");
      // 別の場所の `.git` ファイルもこの clone を指せるので、登録済みの worktree であることも確かめる。
      worktrees ??= git("--git-dir", commonDirectory, "worktree", "list", "--porcelain")
        .filter((line) => line.startsWith("worktree ")).map((line) => line.slice("worktree ".length));
      if (!worktrees.includes(top) || fs.realpathSync(own) !== fs.realpathSync(commonDirectory)) return Infinity;
      // 同じパスに前にあった別の作業場所の分を含めない。`commondir` は worktree の作成時にだけ書かれる。
      return admin === own ? 0 : fs.statSync(path.join(admin, "commondir")).mtimeMs;
    } catch {
      return Infinity;
    }
  };
  return (cwd, at) => {
    const known = since.get(cwd) ?? joinedAt(cwd);
    since.set(cwd, known);
    return at >= known;
  };
}

function firstTranscript(candidates: readonly string[]): string | undefined {
  const [candidate, ...rest] = candidates;
  if (candidate === undefined) return undefined;
  try {
    return regularTranscript(candidate);
  } catch {
    return firstTranscript(rest);
  }
}

function codexTranscript(file: string, home: string): string | undefined {
  if (!path.isAbsolute(file) || path.extname(file) !== ".jsonl") return undefined;
  const resolvedHome = fs.realpathSync(home);
  const normalized = path.normalize(file);
  const selected = inside(home, normalized) ? path.join(resolvedHome, path.relative(home, normalized)) : normalized;
  const active = path.join(resolvedHome, "sessions");
  const archived = path.join(resolvedHome, "archived_sessions");
  if (!inside(active, selected) && !inside(archived, selected)) return undefined;
  const named = inside(active, selected) ? [selected, path.join(archived, path.basename(selected))] : [selected];
  return firstTranscript(named.flatMap((candidate) => [candidate, candidate + ".zst"]));
}

function readCodex(window: Window, inClone: Membership, codexHome: string, period: Period): WindowEvents | undefined {
  const contents = codexTranscript(window.codexTranscript ?? "", codexHome);
  if (contents === undefined) return undefined;
  const [first, ...lines] = contents.split("\n");
  const header = rolloutRecord(first);
  const session = header?.payload?.id;
  if (header?.type !== "session_meta" || typeof session !== "string" || !SESSION_ID.test(session)
      || session !== window.codexSessionId) return undefined;
  let working = header.payload?.cwd;
  const readable = lines.filter((line) => {
    const record = rolloutRecord(line);
    if (record?.type === "turn_context") {
      working = record.payload?.cwd;
      return false;
    }
    const at = Date.parse(String(record?.timestamp));
    return inClone(working, at) && (record?.payload?.cwd === undefined || inClone(record.payload.cwd, at));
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
  if (contents.length === 0 || !contents.every((content) => content !== undefined)) return undefined;
  // 別の checkout で再開したセッションは、同じ行を写した 2 つ目のファイルを持つことがある。
  return [...new Set(contents.flatMap((content) => content.split("\n")))].join("\n");
}

function readClaude(window: Window, inClone: Membership, projects: string | undefined, period: Period): WindowEvents | undefined {
  const sessionId = window.claudeSessionId;
  if (projects === undefined || sessionId === undefined || !SESSION_ID.test(sessionId)) return undefined;
  const contents = claudeTranscript(projects, sessionId);
  if (contents === undefined) return undefined;
  const folded = foldWindowEvents([contents], period, "claude", (event) => event.sessionId === sessionId);
  return { ...folded, events: folded.events.filter(({ cwd, at }) => inClone(cwd, at * 1000)) };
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
