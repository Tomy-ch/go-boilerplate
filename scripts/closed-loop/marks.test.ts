import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

let root: string;
let repository: string;
const script = ".agents/closed-loop/marks.sh";
const loop = "tmp/closed-loop";

const isolated = {
  GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_SYSTEM: "/dev/null",
  GIT_AUTHOR_NAME: "Fixture", GIT_AUTHOR_EMAIL: "fixture@example.invalid",
  GIT_COMMITTER_NAME: "Fixture", GIT_COMMITTER_EMAIL: "fixture@example.invalid",
};

function git(cwd: string, ...args: string[]): string {
  return execFileSync("git", ["-C", cwd, ...args], {
    encoding: "utf8",
    env: { ...process.env, ...isolated },
  }).trim();
}

type Session = { codex?: string; claude?: string; payload?: string };

function marks(cwd: string, args: string[], { codex = "", claude = "", payload = "" }: Session = {}): string {
  return execFileSync("sh", [path.join(cwd, script), ...args], {
    cwd,
    env: {
      ...process.env, ...isolated,
      CODEX_SESSION_ID: codex, CODEX_THREAD_ID: "", GBP_CLAUDE_SESSION_ID: claude, CLAUDE_ENV_FILE: "",
    },
    input: payload,
    encoding: "utf8",
  }).trim();
}

function file(cwd: string, window: string, name: string): string {
  return path.join(cwd, loop, "marks", window, name);
}

beforeEach(() => {
  root = fs.mkdtempSync(path.join(os.tmpdir(), "branch-marks-"));
  repository = path.join(root, "main");
  fs.mkdirSync(path.join(repository, ".agents/closed-loop"), { recursive: true });
  fs.copyFileSync(path.resolve(import.meta.dirname, "../..", script), path.join(repository, script));
  fs.writeFileSync(path.join(repository, ".gitignore"), "/tmp/\n");
  git(repository, "init", "--template=", "-q", "--initial-branch=base");
  git(repository, "add", "--", ".");
  git(repository, "commit", "--quiet", "-m", "fixture");
  git(repository, "branch", "feature/a");
  git(repository, "branch", "feature/b");
});

afterEach(() => { fs.rmSync(root, { force: true, recursive: true }); });

describe("窓のブランチ打刻", () => {
  it("作業前の切替を数えず、作業中の枝切替を通常窓と個別窓の両方に記録する", () => {
    const work = marks(repository, ["--window"]);
    const codex = marks(repository, ["--window"], { codex: "fixture-session" });
    const claude = marks(repository, ["--window"], { claude: "fixture-session" });
    git(repository, "switch", "--quiet", "feature/a");
    marks(repository, ["--checkout"]);
    expect(fs.existsSync(file(repository, work, "branchObservations"))).toBe(false);
    marks(repository, ["commitAt"]);
    marks(repository, ["implStartedAt"], { codex: "fixture-session" });
    marks(repository, ["implStartedAt"], { claude: "fixture-session" });

    git(repository, "switch", "--quiet", "feature/b");
    marks(repository, ["--checkout"]);
    git(repository, "switch", "--quiet", "feature/a");
    marks(repository, ["--checkout"]);
    const sha = git(repository, "rev-parse", "HEAD");
    expect(fs.readFileSync(file(repository, work, "branchObservations"), "utf8"))
      .toBe("refs/heads/feature/a\t" + sha + "\nrefs/heads/feature/b\t-\nrefs/heads/feature/a\t-\n");
    for (const window of [codex, claude]) {
      expect(fs.readFileSync(file(repository, window, "branchObservations"), "utf8"))
        .toBe("refs/heads/feature/a\t-\nrefs/heads/feature/b\t-\nrefs/heads/feature/a\t-\n");
    }
  });

  it("detached を記録し、終了した窓に次の checkout を追記しない", () => {
    const session = { claude: "fixture-session", payload: JSON.stringify({ session_id: "fixture-session" }) };
    const work = marks(repository, ["--window"], session);
    marks(repository, ["implStartedAt"], session);
    git(repository, "switch", "--quiet", "--detach", "HEAD");
    marks(repository, ["--checkout"]);
    marks(repository, ["--hook", "session-end"], session);
    git(repository, "switch", "--quiet", "feature/b");
    marks(repository, ["--checkout"]);

    expect(fs.readFileSync(file(repository, work, "branchObservations"), "utf8"))
      .toBe("refs/heads/base\t-\n-\t-\n-\t-\n");
    expect(marks(repository, ["--window"], session)).toBe(work);
  });

  it("linked worktree から親の窓を変更せず、他方の枝だけを記録する", () => {
    const work = marks(repository, ["--window"]);
    marks(repository, ["implStartedAt"]);
    const linked = path.join(root, "linked");
    git(repository, "worktree", "add", "--quiet", linked, "feature/a");
    marks(linked, ["--checkout"]);
    expect(fs.existsSync(path.join(linked, loop, "current"))).toBe(false);
    const other = marks(linked, ["--window"]);
    marks(linked, ["implStartedAt"]);
    expect(fs.readFileSync(file(repository, work, "branchObservations"), "utf8")).toBe("refs/heads/base\t-\n");
    expect(fs.readFileSync(file(linked, other, "branchObservations"), "utf8")).toBe("refs/heads/feature/a\t-\n");
  });
});
