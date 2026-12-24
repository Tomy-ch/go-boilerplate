import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

const script = fileURLToPath(new URL("./markdown-format-needed.sh", import.meta.url));
let fixture: string;

function git(...args: string[]): string {
  return execFileSync("git", [
    "-c", "user.name=Fixture", "-c", "user.email=fixture@example.com",
    "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", ...args,
  ], { cwd: fixture, encoding: "utf8" }).trim();
}

function write(file: string): void {
  const dest = path.join(fixture, file);
  fs.mkdirSync(path.dirname(dest), { recursive: true });
  fs.writeFileSync(dest, "fixture\n");
}

function merge(change: () => void): string {
  git("switch", "--quiet", "-c", "pr");
  change();
  git("add", "--all");
  git("commit", "--quiet", "-m", "change");
  const head = git("rev-parse", "HEAD");
  git("switch", "--quiet", "base");
  git("merge", "--quiet", "--no-ff", "--no-edit", "pr");
  return head;
}

function formatNeeded(head?: string): boolean {
  const result = spawnSync("sh", [script, ...(head === undefined ? [] : [head])], { cwd: fixture, encoding: "utf8" });
  expect(result.status).toBe(0);
  return result.stdout.trim() !== "skip";
}

beforeEach(() => {
  fixture = fs.mkdtempSync(path.join(os.tmpdir(), "markdown-format-needed-"));
  git("init", "--quiet", "-b", "base");
  write("guide.md");
  git("add", "guide.md");
  git("commit", "--quiet", "-m", "initial");
});

afterEach(() => {
  fs.rmSync(fixture, { recursive: true, force: true });
});

describe("Markdown 書式検査の起動条件", () => {
  it.each(["README.md", "docs/sub/guide.md", ".markdownlint-cli2.yaml", "mise.tool.toml",
    "scripts/pnpm-workspace.yaml", ".github/actions/setup-mise/action.yaml", "scripts/lib/fs.ts"])(
    "書式検査の入力 %s に差分があれば実行する",
    (file) => expect(formatNeeded(merge(() => write(file)))).toBe(true),
  );

  it("既存 Markdown の削除も書式検査の入力とみなす", () => {
    expect(formatNeeded(merge(() => fs.rmSync(path.join(fixture, "guide.md"))))).toBe(true);
  });

  it("入力に差分がないことを確認できた場合だけ書式検査を省く", () => {
    const head = merge(() => write("internal/example.go"));
    expect(formatNeeded(head)).toBe(false);
    expect(formatNeeded(git("rev-parse", "HEAD"))).toBe(true);
    expect(formatNeeded()).toBe(true);
  });

  it("マージコミットを取得できない場合は書式検査を実行する", () => {
    expect(formatNeeded(git("rev-parse", "HEAD"))).toBe(true);
  });
});
