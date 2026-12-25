import { execFileSync, spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

let root: string;
let repository: string;
const script = ".agents/closed-loop/marks.sh";
const loop = ".git/gbp-closed-loop";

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

function addWorktree(): string {
  const linked = path.join(root, "linked");
  git(repository, "worktree", "add", "--quiet", linked, "feature/a");
  return linked;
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

function file(window: string, name: string): string {
  return path.join(repository, loop, "marks", window, name);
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
    expect(fs.existsSync(file(work, "branchObservations"))).toBe(false);
    marks(repository, ["commitAt"]);
    marks(repository, ["implStartedAt"], { codex: "fixture-session" });
    marks(repository, ["implStartedAt"], { claude: "fixture-session" });

    git(repository, "switch", "--quiet", "feature/b");
    marks(repository, ["--checkout"]);
    git(repository, "switch", "--quiet", "feature/a");
    marks(repository, ["--checkout"]);
    const sha = git(repository, "rev-parse", "HEAD");
    expect(fs.readFileSync(file(work, "branchObservations"), "utf8"))
      .toBe("refs/heads/feature/a\t" + sha + "\nrefs/heads/feature/b\t-\nrefs/heads/feature/a\t-\n");
    for (const window of [codex, claude]) {
      expect(fs.readFileSync(file(window, "branchObservations"), "utf8"))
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

    expect(fs.readFileSync(file(work, "branchObservations"), "utf8"))
      .toBe("refs/heads/base\t-\n-\t-\n-\t-\n");
    expect(marks(repository, ["--window"], session)).toBe(work);
  });

  it("セッションの無い窓は checkout ごとに分け、他方の枝を記録しない", () => {
    const work = marks(repository, ["--window"]);
    marks(repository, ["implStartedAt"]);
    const linked = addWorktree();
    marks(linked, ["--checkout"]);
    const other = marks(linked, ["--window"]);
    expect(other).not.toBe(work);
    marks(linked, ["implStartedAt"]);
    expect(fs.readFileSync(file(work, "branchObservations"), "utf8")).toBe("refs/heads/base\t-\n");
    expect(fs.readFileSync(file(other, "branchObservations"), "utf8")).toBe("refs/heads/feature/a\t-\n");
  });

  it("別の worktree で作業したセッションは 1 つの窓にまとまり、閉じるときも作業した枝を記録する", () => {
    const session = { claude: "fixture-session", payload: JSON.stringify({ session_id: "fixture-session", source: "startup" }) };
    marks(repository, ["--hook", "session-start"], session);
    const linked = addWorktree();
    marks(linked, ["implStartedAt"], session);
    const work = marks(linked, ["--window"], session);
    expect(marks(repository, ["--window"], session)).toBe(work);

    git(repository, "switch", "--quiet", "feature/b");
    marks(repository, ["--checkout"], session);
    marks(repository, ["--hook", "session-end"], session);
    expect(fs.readFileSync(file(work, "branchObservations"), "utf8"))
      .toBe("refs/heads/feature/a\t-\nrefs/heads/feature/a\t-\n");
    expect(fs.readFileSync(file(work, "checkouts"), "utf8")).toBe(fs.realpathSync(linked) + "\n");
    expect(fs.existsSync(file(work, "closedAt"))).toBe(true);
  });

  it("作業した worktree を消した後に閉じても、起動元の枝を混ぜない", () => {
    const session = { claude: "fixture-session", payload: JSON.stringify({ session_id: "fixture-session" }) };
    const linked = addWorktree();
    marks(linked, ["implStartedAt"], session);
    const work = marks(linked, ["--window"], session);
    git(repository, "worktree", "remove", "--force", linked);
    marks(repository, ["--hook", "session-end"], session);
    expect(fs.readFileSync(file(work, "branchObservations"), "utf8")).toBe("refs/heads/feature/a\t-\n");
    expect(fs.existsSync(file(work, "closedAt"))).toBe(true);
  });
});

describe("置き場に書けないときの一時置き", () => {
  const session = (source: string) => ({
    codex: "fixture-session",
    payload: JSON.stringify({ session_id: "fixture-session", source, trigger: source, transcript_path: "/fixture/sessions/a.jsonl" }),
  });
  const staged = () => path.join(repository, "tmp/closed-loop/staged/session.codex.fixture-session");

  function stage(at: number, name: string, from = repository) {
    fs.mkdirSync(staged(), { recursive: true });
    fs.writeFileSync(path.join(staged(), `${at}.${name}.1`),
      `refs/heads/base\t-\n/fixture/sessions/a.jsonl\n${fs.realpathSync(from)}\n`);
  }

  function windows() {
    const read = (id: string, name: string) =>
      fs.existsSync(file(id, name)) ? fs.readFileSync(file(id, name), "utf8").trim() : undefined;
    return fs.readdirSync(path.join(repository, loop, "marks"))
      .map((id) => ({
        opened: read(id, "openedAt"), plan: read(id, "planApprovedAt"), impl: read(id, "implStartedAt"), closed: read(id, "closedAt"),
      }))
      .sort((a, b) => Number(a.opened) - Number(b.opened));
  }

  it("打刻だけが書けなければ checkout に残し、次に書けた打刻が同じ窓へ移す", () => {
    marks(repository, ["--hook", "session-start", "codex"], session("startup"));
    const work = marks(repository, ["--window"], session(""));
    const lock = path.join(repository, loop, ".rotate.codex.fixture-session.flock");
    fs.rmSync(lock);
    fs.mkdirSync(lock);
    marks(repository, ["implStartedAt"], session(""));
    expect(fs.existsSync(file(work, "implStartedAt"))).toBe(false);
    expect(marks(repository, ["--list"], session(""))).toMatch(/^openedAt \d+\nimplStartedAt \d+$/u);

    fs.rmdirSync(lock);
    marks(repository, ["commitAt"], session(""));
    expect(fs.readFileSync(file(work, "implStartedAt"), "utf8")).toMatch(/^\d+\n$/u);
    expect(fs.readFileSync(file(work, "branchObservations"), "utf8").trimEnd().split("\n")).toHaveLength(2);
    expect(fs.existsSync(staged())).toBe(false);
  });

  it("フックも書けなければ、窓の開始と終了も 1 つずつ残す", () => {
    fs.writeFileSync(path.join(repository, loop), "");
    marks(repository, ["--hook", "session-start", "codex"], session("startup"));
    marks(repository, ["--hook", "session-start", "codex"], session("resume"));
    marks(repository, ["implStartedAt"], session(""));
    marks(repository, ["--hook", "session-end", "codex"], session(""));
    expect(fs.readdirSync(staged()).map((name) => name.split(".")[1]).sort())
      .toEqual(["closedAt", "implStartedAt", "openedAt"]);
  });

  it("残した開始と終了から窓を組み立てる", () => {
    stage(100, "openedAt");
    stage(120, "implStartedAt");
    stage(200, "closedAt");
    marks(repository, ["--collect"]);
    expect(windows()).toEqual([{ opened: "100", impl: "120", closed: "200" }]);
    const [id] = fs.readdirSync(path.join(repository, loop, "marks"));
    expect(fs.readFileSync(file(id, "codexSessionId"), "utf8")).toBe("fixture-session\n");
    expect(fs.readFileSync(file(id, "codexTranscript"), "utf8")).toBe("/fixture/sessions/a.jsonl\n");
  });

  it("残した時刻に開いていた窓へ移し、今の窓には入れない", () => {
    stage(100, "openedAt");
    stage(200, "openedAt");
    marks(repository, ["--collect"]);
    stage(150, "implStartedAt");
    stage(200, "planApprovedAt");
    marks(repository, ["--collect"]);
    expect(windows()).toEqual([{ opened: "100", impl: "150", closed: "200" }, { opened: "200", plan: "200" }]);
  });

  it("どの窓より前の打刻は、次の窓の開始で閉じた窓にまとめる", () => {
    stage(200, "openedAt");
    marks(repository, ["--collect"]);
    const current = marks(repository, ["--window"], session(""));
    stage(100, "planApprovedAt");
    stage(120, "implStartedAt");
    marks(repository, ["--collect"]);
    expect(windows()).toEqual([{ opened: "100", plan: "100", impl: "120", closed: "200" }, { opened: "200" }]);
    expect(marks(repository, ["--window"], session(""))).toBe(current);
  });

  it("移した後に消せなかった打刻を、二重に数えない", () => {
    const entries = () => { stage(100, "openedAt"); stage(200, "openedAt"); stage(220, "implStartedAt"); };
    entries();
    marks(repository, ["--collect"]);
    entries();
    marks(repository, ["--collect"]);
    expect(windows()).toEqual([{ opened: "100", closed: "200" }, { opened: "200", impl: "220" }]);
  });

  it("閉じた時点の枝を記録し、移した時点の枝を混ぜない", () => {
    stage(100, "openedAt");
    stage(120, "implStartedAt");
    stage(200, "closedAt");
    git(repository, "switch", "--quiet", "feature/b");
    marks(repository, ["--collect"]);
    const [id] = fs.readdirSync(path.join(repository, loop, "marks"));
    expect(fs.readFileSync(file(id, "branchObservations"), "utf8")).toBe("refs/heads/base\t-\nrefs/heads/base\t-\n");
  });

  it("一時置き場がリンクなら、リンク先を読まず消さない", () => {
    stage(100, "openedAt");
    const area = path.dirname(staged());
    const outside = path.join(repository, "outside");
    fs.renameSync(area, outside);
    fs.symlinkSync(outside, area);
    marks(repository, ["--collect"]);
    expect(windows()).toEqual([]);
    expect(fs.readdirSync(path.join(outside, path.basename(staged())))).toEqual(["100.openedAt.1"]);
  });

  it("tmp を共有する別の checkout が置いた打刻は移さない", () => {
    const other = path.join(root, "other-repository");
    fs.mkdirSync(other);
    stage(100, "openedAt");
    stage(120, "implStartedAt", other);
    marks(repository, ["--collect"]);
    expect(windows()).toEqual([{ opened: "100" }]);
    expect(fs.readdirSync(staged())).toEqual(["120.implStartedAt.1"]);
  });

  it("セッション ID として読めない一時置きは移さない", () => {
    stage(100, "openedAt");
    fs.renameSync(staged(), path.join(path.dirname(staged()), "session.codex.a b"));
    marks(repository, ["--collect"]);
    expect(fs.existsSync(path.join(repository, loop, "marks"))).toBe(false);
  });

  it("名前を確かめられないファイルとリンクは移さない", () => {
    stage(100, "openedAt");
    stage(110, "unknown");
    fs.symlinkSync(path.join(staged(), "110.unknown.1"), path.join(staged(), "120.implStartedAt.1"));
    marks(repository, ["--collect"]);
    expect(windows()).toEqual([{ opened: "100" }]);
    expect(fs.readdirSync(staged()).sort()).toEqual(["110.unknown.1", "120.implStartedAt.1"]);
  });
});

describe("窓のロック", () => {
  const held = `exec 9>>"$1"
if command -v flock >/dev/null 2>&1; then flock -n 9; else lockf -s -t 0 9; fi && echo ready
exec sleep 60`;

  async function hold(name: string) {
    const holder = spawn("sh", ["-c", held, "sh", path.join(repository, loop, name)], { stdio: ["ignore", "pipe", "ignore"] });
    const exited = once(holder, "exit");
    expect(String((await once(holder.stdout, "data"))[0]).trim()).toBe("ready");
    return async () => {
      holder.kill("SIGKILL");
      await exited;
    };
  }

  it("保持されている間の打刻は諦めて 0 で終わり、保持側が強制終了すれば打刻できる", async () => {
    const work = marks(repository, ["--window"]);
    const kill = await hold(".rotate.flock");
    try {
      marks(repository, ["commitAt"]);
      expect(fs.existsSync(file(work, "commitAt"))).toBe(false);
    } finally {
      await kill();
    }
    marks(repository, ["commitAt"]);
    expect(fs.existsSync(file(work, "commitAt"))).toBe(true);
  }, 20_000);

  it("別のセッションの窓のロックには妨げられない", async () => {
    const session = { claude: "fixture-session" };
    const work = marks(repository, ["--window"], session);
    const kill = await hold(".rotate.flock");
    try {
      marks(repository, ["commitAt"], session);
    } finally {
      await kill();
    }
    expect(fs.existsSync(file(work, "commitAt"))).toBe(true);
  });

  it("ロックのコマンドが無ければ、フックは理由を出して 0 で終わる", () => {
    const bin = path.join(root, "bin");
    fs.mkdirSync(bin);
    for (const name of ["sh", "dirname", "mkdir", "cat", "date", "git", "jq"]) {
      const found = (process.env.PATH ?? "").split(path.delimiter).map((dir) => path.join(dir, name)).find((entry) => fs.existsSync(entry));
      if (found !== undefined) fs.symlinkSync(found, path.join(bin, name));
    }
    const result = spawnSync("sh", [path.join(repository, script), "--hook", "session-start"], {
      cwd: repository, encoding: "utf8", env: { ...isolated, PATH: bin },
      input: JSON.stringify({ session_id: "fixture-session", source: "startup" }),
    });
    expect(result.status).toBe(0);
    expect(result.stderr).toContain("flock も lockf も無い");
    expect(fs.readdirSync(path.join(repository, loop, "marks"))).toEqual([]);
  });
});
