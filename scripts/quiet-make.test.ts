import { execFile } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const root = resolve(import.meta.dirname, "..");
const wrapper = join(root, ".codex/scripts/make-ai.sh");
const logDirectory = "logs with spaces";

let directory: string;

beforeEach(() => {
  directory = mkdtempSync(join(tmpdir(), "quiet-make-"));
  copyFileSync(join(root, ".makefiles/agents/quiet.mk"), join(directory, "quiet.mk"));
  copyFileSync(join(root, ".makefiles/go/test.mk"), join(directory, "test.mk"));
  writeFileSync(join(directory, "Makefile"), [
    "AI_LOG_DIR := " + logDirectory,
    "include quiet.mk test.mk",
    ".PHONY: probe scripts-test",
    "probe scripts-test:",
    "\t@printf '出力 %s\\n' '$(RUN)'; printf '診断 %s\\n' '$(RUN)' >&2",
    "\t@if [ -n '$(WAIT)' ]; then touch 'ready-$(RUN)'; while [ ! -f 'release-$(RUN)' ]; do sleep 0.02; done; fi",
    "\t@exit $(if $(FAIL),7,0)",
    "",
  ].join("\n"));
});

afterEach(() => { rmSync(directory, { recursive: true, force: true }); });

function run(command: string, args: string[], input?: string) {
  const env = { ...process.env };
  for (const name of ["MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS", "MAKEFILES", "MAKEOVERRIDES", "MAKELEVEL"]) {
    delete env[name];
  }

  return new Promise<{ code: number; stdout: string; stderr: string }>((done, fail) => {
    const child = execFile(command, args, { cwd: directory, env, encoding: "utf8", timeout: 8_000 },
      (error, stdout, stderr) => {
        const code = error ? error.code : 0;
        if (typeof code !== "number") {
          fail(error);
          return;
        }
        done({ code, stdout, stderr });
      });
    child.stdin?.end(input);
  });
}

function make(...args: string[]) {
  return run("make", ["--no-print-directory", ...args]);
}

function expectRunLog(result: Awaited<ReturnType<typeof make>>, target: string, name: string, code: number) {
  expect(result.code).toBe(code);
  const lines = result.stdout.trimEnd().split("\n");
  expect(lines).toHaveLength(1);
  const [log, diagnostic] = lines[0].split(" を読み込んでください");
  expect(log).toMatch(new RegExp("^" + logDirectory + "/" + target + "\\.[A-Za-z0-9]+$"));
  expect(diagnostic).toBe("（make " + target + " が exit " + String(code) + " で失敗）");
  const output = readFileSync(join(directory, log), "utf8");
  expect(output).toContain("出力 " + name + "\n");
  expect(output).toContain("診断 " + name + "\n");
  return { log, output };
}

describe("静音 Make のログ", () => {
  it("同時実行のログを分離し、完了した実行だけで固定パスを更新する", async () => {
    const direct = await make("probe", "RUN=直接", "FAIL=1");
    expect(direct.code).not.toBe(0);

    const latest = join(directory, logDirectory, "probe.txt");
    mkdirSync(join(directory, logDirectory));
    writeFileSync(latest, "従来のログ\n");

    const first = make("ai-probe", "RUN=一", "WAIT=1", "FAIL=1");
    const second = make("ai-probe", "RUN=二", "WAIT=1", "FAIL=1");
    const release = (name: string) => writeFileSync(join(directory, "release-" + name), "");
    try {
      await vi.waitFor(() => {
        expect(existsSync(join(directory, "ready-一"))).toBe(true);
        expect(existsSync(join(directory, "ready-二"))).toBe(true);
      }, { timeout: 4_000 });

      expect(readFileSync(latest, "utf8")).toBe("従来のログ\n");
      release("一");
      const one = expectRunLog(await first, "probe", "一", direct.code);
      expect(one.output).not.toContain("出力 二");
      expect(one.output).not.toContain("診断 二");
      expect(readFileSync(latest, "utf8")).toBe(one.output);

      release("二");
      const two = expectRunLog(await second, "probe", "二", direct.code);
      expect(two.log).not.toBe(one.log);
      expect(two.output).not.toContain("出力 一");
      expect(two.output).not.toContain("診断 一");
      expect(readFileSync(latest, "utf8")).toBe(two.output);
      expect(readFileSync(join(directory, one.log), "utf8")).toBe(one.output);
    } finally {
      release("一");
      release("二");
      await Promise.allSettled([first, second]);
    }
  });

  it("成功時の出力を端末に表示せず、実行ログと固定パスの両方を残す", async () => {
    expect(await make("ai-probe", "RUN=成功")).toEqual({ code: 0, stdout: "", stderr: "" });
    const logs = join(directory, logDirectory);
    const runLogs = readdirSync(logs).filter(name => name !== "probe.txt");
    expect(runLogs).toHaveLength(1);
    expect(readFileSync(join(logs, runLogs[0]), "utf8")).toBe("出力 成功\n診断 成功\n");
    expect(readFileSync(join(logs, "probe.txt"), "utf8")).toBe("出力 成功\n診断 成功\n");
  });

  it("ログの準備に失敗した場合はターゲットを起動しない", async () => {
    writeFileSync(join(directory, logDirectory), "通常ファイル\n");
    const result = await make("ai-probe", "RUN=起動しない", "WAIT=1");

    expect(result.code).not.toBe(0);
    expect(result.stdout).toBe("");
    expect(result.stderr).not.toBe("");
    expect(existsSync(join(directory, "ready-起動しない"))).toBe(false);
  });

  it("固定パスを更新できなくても失敗した実行のログを残す", async () => {
    const latest = join(directory, logDirectory, "probe.txt");
    mkdirSync(latest, { recursive: true });
    const direct = await make("probe", "FAIL=1");
    const result = await make("ai-probe", "RUN=失敗", "FAIL=1");

    expectRunLog(result, "probe", "失敗", direct.code);
    expect(readdirSync(latest)).toEqual([]);
  });

  it.each(["clean-ai-logs", "ai-clean-ai-logs"])("%s はログを削除して再作成しない", async target => {
    await make("ai-probe", "RUN=削除");
    expect(existsSync(join(directory, logDirectory, "probe.txt"))).toBe(true);
    expect(await make(target)).toEqual({ code: 0, stdout: "", stderr: "" });
    expect(existsSync(join(directory, logDirectory))).toBe(false);
  });

  it("Codex ラッパー経由でも成功は無出力で、失敗時に実行ログを案内する", async () => {
    expect(await run("sh", [wrapper, "ai-scripts-test"])).toEqual({ code: 0, stdout: "", stderr: "" });
    writeFileSync(join(directory, "Makefile"), "\nRUN := ラッパー\nFAIL := 1\n", { flag: "a" });
    const direct = await make("scripts-test");

    expectRunLog(await run("sh", [wrapper, "ai-scripts-test"]), "scripts-test", "ラッパー", direct.code);
  });

  it("Go の失敗ログ抽出は既定パスと空白のある指定パスと標準入力を読める", async () => {
    const logs = join(directory, logDirectory);
    mkdirSync(logs);
    writeFileSync(join(logs, "go-test.txt"), "ok\tpkg\nFAIL 既定\n");
    writeFileSync(join(logs, "指定 ログ.txt"), "ok\tpkg\nFAIL 指定\n");
    expect(await make("go-test-fails")).toEqual({ code: 0, stdout: "FAIL 既定\n", stderr: "" });
    expect(await make("go-test-fails", "LOG=" + logDirectory + "/指定 ログ.txt"))
      .toEqual({ code: 0, stdout: "FAIL 指定\n", stderr: "" });
    expect(await run("make", ["--no-print-directory", "go-test-fails", "LOG=-"], "FAIL 標準入力\n"))
      .toEqual({ code: 0, stdout: "FAIL 標準入力\n", stderr: "" });
  });
});
