import { execFileSync } from "node:child_process";
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

const source = new URL("../.agents/doc-router/doc-router.sh", import.meta.url);
const hooks = JSON.parse(readFileSync(new URL("../.codex/hooks.json", import.meta.url), "utf8")) as {
  hooks: { PreToolUse: { matcher: string; hooks: { command: string }[] }[] };
};
const command = hooks.hooks.PreToolUse.find((entry) => entry.matcher === "apply_patch")?.hooks[0]?.command ?? "";
let fixture: string;
let repo: string;

function git(cwd: string, ...args: string[]): void {
  execFileSync("git", ["-C", cwd, ...args], { stdio: "pipe" });
}

beforeEach(() => {
  fixture = realpathSync(mkdtempSync(join(tmpdir(), "doc-router-")));
  repo = join(fixture, "repo");
  const router = join(repo, ".agents", "doc-router");
  mkdirSync(router, { recursive: true });
  const routerScript = join(router, "doc-router.sh");
  copyFileSync(source, routerScript);
  chmodSync(routerScript, 0o700);
  writeFileSync(join(router, "routes.conf"), "src/* = docs/source.md\ndst/* = docs/destination.md\n");
  mkdirSync(join(repo, "src"), { recursive: true });
  mkdirSync(join(repo, "dst"));
  writeFileSync(join(repo, "src", "README.md"), "source\n");
  writeFileSync(join(repo, "dst", "README.md"), "destination\n");
  git(repo, "init", "--quiet");
  git(repo, "add", "--", ".agents", "src", "dst");
  git(repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture");
});

afterEach(() => {
  rmSync(fixture, { recursive: true, force: true });
});

function patch(cwd: string, ...records: string[]): string {
  return JSON.stringify({
    cwd,
    tool_name: "apply_patch",
    tool_input: { command: ["*** Begin Patch", ...records, "*** End Patch"].join("\n") },
  });
}

function launch(cwd: string, input: string): string {
  return execFileSync("/bin/sh", ["-c", command], { cwd, input, encoding: "utf8" });
}

function context(output: string): string {
  const result = JSON.parse(output) as { hookSpecificOutput: { additionalContext: string } };
  return result.hookSpecificOutput.additionalContext;
}

describe("Codex の doc-router", () => {
  it("checkout ルートからの相対パスと絶対パスを案内する", () => {
    const output = context(launch(repo, patch(
      repo,
      "*** Add File: src/new.ts",
      `*** Delete File: ${join(repo, "dst", "old.ts")}`,
    )));
    expect(output).toContain("src/new.ts: governed by src/README.md");
    expect(output).toContain("dst/old.ts: governed by dst/README.md");
  });

  it("サブディレクトリから移動元と移動先を解決し重複するパスを除く", () => {
    const cwd = join(repo, "src");
    const output = context(launch(cwd, patch(
      cwd,
      "*** Update File: old.ts",
      "*** Move to: ../dst/new.ts",
      `*** Update File: ${join(repo, "dst", "new.ts")}`,
    )));
    expect(output).toContain("src/old.ts: governed by src/README.md");
    expect(output).toContain("dst/new.ts: governed by dst/README.md");
    expect(output.split("dst/new.ts:")).toHaveLength(2);
  });

  it("リンクされた worktree を起点にする", () => {
    const linked = join(fixture, "linked checkout");
    git(repo, "worktree", "add", "--quiet", "--detach", linked, "HEAD");
    const cwd = join(linked, "dst");
    expect(context(launch(cwd, patch(cwd, "*** Add File: new.ts")))).toContain("dst/new.ts: governed by dst/README.md");
  });

  it("無関係な checkout と壊れた入力を黙って通す", () => {
    const foreign = join(fixture, "foreign");
    mkdirSync(foreign);
    git(foreign, "init", "--quiet");
    expect(launch(foreign, patch(foreign, "*** Update File: file.ts"))).toBe("");
    expect(launch(repo, patch(foreign, "*** Update File: file.ts"))).toBe("");
    expect(launch(repo, patch(repo, `*** Update File: ${join(foreign, "file.ts")}`))).toBe("");
    expect(launch(repo, "{invalid")).toBe("");
  });

  it("jq がなければ編集を妨げない", () => {
    const tools = join(fixture, "tools");
    mkdirSync(tools);
    for (const tool of ["git", "dirname", "sh"]) {
      const executable = execFileSync("/bin/sh", ["-c", 'command -v "$1"', "lookup", tool], { encoding: "utf8" }).trim();
      symlinkSync(executable, join(tools, tool));
    }
    expect(execFileSync("/bin/sh", ["-c", command], {
      cwd: repo,
      input: patch(repo, "*** Add File: src/file.ts"),
      encoding: "utf8",
      env: { PATH: tools },
    })).toBe("");
  });
});

describe("Claude の doc-router", () => {
  it("Edit または Write から受け取ったファイルを案内する", () => {
    const output = launch(repo, JSON.stringify({ tool_input: { file_path: join(repo, "dst", "edited.ts") } }));
    expect(context(output)).toContain("dst/edited.ts: governed by dst/README.md");
  });

  it("該当する文書がなければ黙って通す", () => {
    expect(launch(repo, JSON.stringify({ tool_input: { file_path: join(repo, "unrouted.ts") } }))).toBe("");
  });
});
