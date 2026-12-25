import { constants as bufferConstants } from "node:buffer";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";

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

function belongsToCheckout(cwd: unknown, checkout: string): boolean {
  if (typeof cwd !== "string" || !path.isAbsolute(cwd)) return false;
  try {
    const canonical = fs.realpathSync(cwd);
    if (canonical === checkout) return true;
    if (!inside(checkout, canonical)) return false;
    const top = execFileSync("git", ["-C", canonical, "rev-parse", "--show-toplevel"], {
      encoding: "utf8", stdio: ["ignore", "pipe", "ignore"],
    }).trim();
    return fs.realpathSync(top) === checkout;
  } catch {
    return false;
  }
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
  return firstTranscript(named.flatMap((file) => [file, file + ".zst"]));
}

function readCodex(window: Window, checkout: string, codexHome: string, period: Period): WindowEvents | undefined {
  const contents = codexTranscript(window.codexTranscript ?? "", codexHome);
  if (contents === undefined) return undefined;
  const [first, ...lines] = contents.split("\n");
  const header = rolloutRecord(first);
  const session = header?.payload?.id;
  if (header?.type !== "session_meta" || typeof session !== "string" || !SESSION_ID.test(session)
      || (window.codexSessionId !== undefined && session !== window.codexSessionId)
      || !belongsToCheckout(header.payload?.cwd, checkout)) return undefined;
  const verified = new Map<unknown, boolean>([[header.payload?.cwd, true]]);
  const belongs = (cwd: unknown) => {
    if (!verified.has(cwd)) verified.set(cwd, belongsToCheckout(cwd, checkout));
    return verified.get(cwd) === true;
  };
  let inCheckout = true;
  const owned = lines.filter((line) => {
    const record = rolloutRecord(line);
    if (record?.type === "turn_context") {
      inCheckout = belongs(record.payload?.cwd);
      return false;
    }
    return inCheckout && (record?.payload?.cwd === undefined || belongs(record.payload.cwd));
  });
  return foldWindowEvents([owned.join("\n")], period, "codex");
}

function readClaude(window: Window, checkout: string, dir: string | undefined, period: Period): WindowEvents | undefined {
  const sessionId = window.claudeSessionId;
  if (dir === undefined || sessionId === undefined || !SESSION_ID.test(sessionId)) return undefined;
  const contents = regularTranscript(path.resolve(dir, `${sessionId}.jsonl`));
  if (contents === undefined) return undefined;

  const verified = new Map<string, boolean>();
  return foldWindowEvents([contents], period, "claude", (event) => {
    if (event.sessionId !== sessionId || event.cwd === undefined) return false;
    if (!verified.has(event.cwd)) verified.set(event.cwd, belongsToCheckout(event.cwd, checkout));
    return verified.get(event.cwd) === true;
  });
}

export function sessionFactsFor(
  window: Window,
  checkout: string,
  claudeDir: string | undefined,
  codexHome: string,
  openedAt: number | undefined,
  closedAt: number | undefined,
): WindowEvents | undefined {
  if (openedAt === undefined || closedAt === undefined || closedAt - openedAt < 2) return undefined;
  const period = { from: openedAt + 1, to: closedAt - 1 };
  try {
    const canonical = fs.realpathSync(checkout);
    const result = windowClient(window) === "claude"
      ? readClaude(window, canonical, claudeDir, period)
      : readCodex(window, canonical, codexHome, period);
    return result && result.events.length > 0 ? result : undefined;
  } catch {
    return undefined;
  }
}
