import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

const entry = fileURLToPath(new URL("../.claude/scripts/graph-affected.ts", import.meta.url));
const localGraph = "graphify-out/graph.json";
const sharedGraph = "graphify-out/shared/graph.json";
let fixture: string;
let initial: string;
let head: string;

function git(...args: string[]): string {
  return execFileSync("git", args, { cwd: fixture, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
}

function commit(message: string): string {
  git("-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", message);
  return git("rev-parse", "HEAD");
}

function writeGraph(file: string, source?: string, id = "symbol-id"): void {
  const filename = join(fixture, file);
  mkdirSync(dirname(filename), { recursive: true });
  writeFileSync(filename, JSON.stringify({ built_at_commit: source, nodes: [{ id, label: "Symbol" }] }));
}

function run(...args: string[]) {
  return spawnSync(process.execPath, [entry, "Symbol", ...args], {
    cwd: fixture,
    encoding: "utf8",
    env: { ...process.env, XDG_CACHE_HOME: join(fixture, "cache") },
  });
}

beforeEach(() => {
  fixture = mkdtempSync(join(tmpdir(), "graph-affected-"));
  git("init", "--quiet", "--object-format=sha1");
  git("config", "user.name", "Fixture");
  git("config", "user.email", "fixture@example.com");
  initial = commit("initial");
  head = commit("head");
  const bin = join(fixture, "cache", "go-boilerplate", "graphify", "bin");
  mkdirSync(bin, { recursive: true });
  writeFileSync(join(bin, "graphify"), '#!/bin/sh\nprintf "%s\\n" "$@"\n', { mode: 0o700 });
});

afterEach(() => {
  rmSync(fixture, { recursive: true, force: true });
});

describe("固定版 CLI の呼び出し", () => {
  it("環境を引き継ぎ、ホームのスキルの自動更新を止める", () => {
    writeGraph(localGraph, head);
    const bin = join(fixture, "cache", "go-boilerplate", "graphify", "bin");
    writeFileSync(join(bin, "graphify"), '#!/bin/sh\necho "$GRAPHIFY_NO_AUTO_REFRESH:$XDG_CACHE_HOME"\n', { mode: 0o700 });
    const result = run();
    expect(result.status).toBe(0);
    expect(result.stdout).toBe(`1:${join(fixture, "cache")}\n`);
  });
});

describe("Graphify の生成元と鮮度", () => {
  it("ローカルを優先し、stdout は固定版 CLI の結果だけを返す", () => {
    writeGraph(localGraph, head);
    writeGraph(sharedGraph, initial, "shared-id");
    const result = run("--depth", "2");
    expect(result.status).toBe(0);
    expect(result.stdout).toBe(`affected\nsymbol-id\n--depth\n2\n--graph\n${localGraph}\n`);
    expect(result.stderr).toContain(`生成元 ${head} / 比較先 HEAD ${head} / 鮮度 一致`);
  });

  it("生成元が HEAD の祖先なら古いと報告する", () => {
    writeGraph(localGraph, initial);
    expect(run().stderr).toContain(`生成元 ${initial} / 比較先 HEAD ${head} / 鮮度 古い`);
  });

  it("生成元がない --graph 指定には既定グラフや他の出所を混ぜない", () => {
    writeGraph(localGraph, head);
    writeGraph("another/graph.json");
    writeFileSync(join(fixture, "another", "provenance.json"), JSON.stringify({ graphCommit: head }));
    const result = run("--graph", "another/graph.json");
    expect(result.stdout).toContain("--graph\nanother/graph.json\n");
    expect(result.stderr).toContain(`生成元 不明 / 比較先 HEAD ${head} / 鮮度 不明`);
  });

  it("明示されたグラフのノード ID と生成元を使う", () => {
    writeGraph(localGraph, head);
    writeGraph(sharedGraph, initial, "shared-id");
    const result = run("--graph", sharedGraph);
    expect(result.stdout).toBe(`affected\nshared-id\n--graph\n${sharedGraph}\n`);
    expect(result.stderr).toContain(`生成元 ${initial} / 比較先 HEAD ${head} / 鮮度 古い`);
  });

  it("-- 以降のグラフ指定も子プロセスの参照先と揃える", () => {
    writeGraph(localGraph, head);
    writeGraph(sharedGraph, initial, "shared-id");
    const result = run("--graph", localGraph, "--", "--relation", "calls", `--graph=${sharedGraph}`);
    expect(result.stdout).toBe(`affected\nshared-id\n--graph\n${sharedGraph}\n--relation\ncalls\n`);
    expect(result.stderr).toContain(`生成元 ${initial} / 比較先 HEAD ${head} / 鮮度 古い`);
  });

  it("生成元が HEAD の子孫なら先行と報告する", () => {
    writeGraph(localGraph, head);
    git("switch", "--quiet", "--detach", initial);
    expect(run().stderr).toContain(`生成元 ${head} / 比較先 HEAD ${initial} / 鮮度 先行`);
  });

  it("生成元と HEAD が枝分かれしていれば分岐と報告する", () => {
    writeGraph(localGraph, head);
    git("switch", "--quiet", "--detach", initial);
    const other = commit("other");
    expect(run().stderr).toContain(`生成元 ${head} / 比較先 HEAD ${other} / 鮮度 分岐`);
  });

  it("浅い clone でつながりが切れていれば分岐と断定しない", () => {
    writeFileSync(join(fixture, ".git", "shallow"), `${head}\n`);
    writeGraph(localGraph, initial);
    expect(run().stderr).toContain(`生成元 ${initial} / 比較先 HEAD ${head} / 鮮度 不明`);
  });

  it("Git で生成元を比較できない場合は古いとも分岐とも断定しない", () => {
    writeGraph(localGraph, "a".repeat(40));
    expect(run().stderr).toContain("鮮度 不明");
  });

  it("ローカルグラフがなければ共有成果物を参照する", () => {
    writeGraph(sharedGraph, head);
    const result = run();
    expect(result.stdout).toContain(`--graph\n${sharedGraph}\n`);
    expect(result.stderr).toContain("鮮度 一致");
  });
});
