import { execFileSync, spawnSync } from "node:child_process";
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

const identity = {
  GIT_AUTHOR_NAME: "Fixture", GIT_AUTHOR_EMAIL: "fixture@example.invalid",
  GIT_COMMITTER_NAME: "Fixture", GIT_COMMITTER_EMAIL: "fixture@example.invalid",
};

function git(cwd: string, ...args: string[]): void {
  execFileSync("git", ["-C", cwd, ...args], { stdio: "pipe", env: { ...process.env, ...identity } });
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
  git(repo, "-c", "commit.gpgsign=false", "commit", "-qm", "fixture");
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

function launch(cwd: string, input: string, env: NodeJS.ProcessEnv = process.env): string {
  const { error, status, stdout, stderr } = spawnSync("/bin/sh", ["-c", command], { cwd, input, env, encoding: "utf8" });
  // 対象外と分かったコマンドは、入力を読まずに終わってよい。
  if (error !== undefined && (error as NodeJS.ErrnoException).code !== "EPIPE") throw error;
  expect(status, stderr).toBe(0);
  return stdout;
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

  it("フックの起動場所と異なる作業ディレクトリから未作成の移動先を案内する", () => {
    const output = context(launch(repo, patch(
      join(repo, "src"),
      "*** Update File: ./old name.ts",
      "*** Move to: ../dst/new folder/new name.ts",
    )));
    expect(output).toContain("src/old name.ts: governed by src/README.md");
    expect(output).toContain("dst/new folder/new name.ts: governed by dst/README.md");
  });

  it("同じ相対パスでも別 worktree のファイルを区別し、同じ物理パスの別名はまとめる", () => {
    const linked = join(fixture, "linked checkout");
    git(repo, "worktree", "add", "--quiet", "--detach", linked, "HEAD");
    const alias = join(repo, "linked-alias");
    symlinkSync(linked, alias, "dir");
    const linkedFile = join(linked, "src", "new.ts");
    const output = context(launch(repo, patch(
      repo,
      "*** Add File: src/new.ts",
      `*** Add File: ${linkedFile}`,
      "*** Add File: linked-alias/src/new.ts",
    )));
    expect(output).toContain("Read before editing — src/new.ts: governed by src/README.md");
    expect(output).toContain(`\n${linkedFile}: governed by src/README.md`);
    expect(output.split(linkedFile)).toHaveLength(2);
    expect(output).not.toContain("linked-alias");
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

  it("入力を読み切らずに終わっても黙って通す", () => {
    const foreign = join(fixture, "foreign");
    mkdirSync(foreign);
    git(foreign, "init", "--quiet");
    expect(launch(foreign, patch(foreign, `*** Update File: ${"a".repeat(1 << 20)}`))).toBe("");
  });

  it("入れ子の別リポジトリは案内せず、混在する通常の対象は残す", () => {
    const nested = join(repo, "src", "nested");
    mkdirSync(nested);
    git(nested, "init", "--quiet");
    const output = context(launch(repo, patch(repo, "*** Add File: src/nested/no.ts", "*** Add File: src/yes.ts")));
    expect(output).toContain("src/yes.ts: governed by src/README.md");
    expect(output).not.toContain("nested/no.ts");
  });

  it("Update に続かない移動先と完結していないパッチを案内しない", () => {
    const output = context(launch(repo, patch(repo, "*** Add File: src/yes.ts", "*** Move to: dst/no.ts")));
    expect(output).toContain("src/yes.ts: governed by src/README.md");
    expect(output).not.toContain("dst/no.ts");
    expect(launch(repo, JSON.stringify({
      cwd: repo, tool_input: { command: "*** Begin Patch\n*** Update File: src/unfinished.ts" },
    }))).toBe("");
  });

  it("リモート編集をホスト側の作業ディレクトリに割り当てない", () => {
    const input = JSON.stringify({
      cwd: repo,
      tool_name: "apply_patch",
      tool_target_is_remote: true,
      tool_input: { command: "*** Begin Patch\n*** Update File: src/file.ts\n*** End Patch" },
    });
    expect(launch(repo, input)).toBe("");
  });

  it("jq がなければ編集を妨げない", () => {
    const tools = join(fixture, "tools");
    mkdirSync(tools);
    for (const tool of ["git", "dirname", "sh"]) {
      const executable = execFileSync("/bin/sh", ["-c", 'command -v "$1"', "lookup", tool], { encoding: "utf8" }).trim();
      symlinkSync(executable, join(tools, tool));
    }
    expect(launch(repo, patch(repo, "*** Add File: src/file.ts"), { PATH: tools })).toBe("");
  });
});

describe("Claude の doc-router", () => {
  it.each(["Edit", "Write"])("%s から受け取ったファイルを案内する", (toolName) => {
    const output = launch(repo, JSON.stringify({ tool_name: toolName, tool_input: { file_path: join(repo, "dst", "edited.ts") } }));
    expect(context(output)).toContain("dst/edited.ts: governed by dst/README.md");
  });

  it("該当する文書がなければ黙って通す", () => {
    expect(launch(repo, JSON.stringify({ tool_input: { file_path: join(repo, "unrouted.ts") } }))).toBe("");
  });
});
