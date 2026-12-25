import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

const script = fileURLToPath(new URL("./entrypoint-boot-check.sh", import.meta.url));
let fixture: string;

function run(args: string[], go: { status: number; output: string }): { status: number | null; stdout: string; stderr: string; called: string | null } {
  const calls = path.join(fixture, "calls");
  const result = spawnSync("bash", [script, ...args], {
    encoding: "utf8",
    env: {
      ...process.env,
      PATH: `${fixture}${path.delimiter}${process.env.PATH}`,
      FAKE_GO_CALLS: calls,
      FAKE_GO_OUTPUT: go.output,
      FAKE_GO_STATUS: String(go.status),
    },
  });

  return {
    status: result.status,
    stdout: result.stdout,
    stderr: result.stderr,
    called: fs.existsSync(calls) ? fs.readFileSync(calls, "utf8").trim() : null,
  };
}

beforeEach(() => {
  fixture = fs.mkdtempSync(path.join(os.tmpdir(), "entrypoint-boot-check-"));
  fs.writeFileSync(
    path.join(fixture, "go"),
    '#!/usr/bin/env bash\necho "$*" >> "$FAKE_GO_CALLS"\necho "$FAKE_GO_OUTPUT" >&2\nexit "$FAKE_GO_STATUS"\n',
    { mode: 0o755 },
  );
});

afterEach(() => {
  fs.rmSync(fixture, { recursive: true, force: true });
});

describe("entrypoint-boot-check.sh", () => {
  describe.each([
    ["job", "worker"],
    ["worker", "job"],
  ])("%s", (entrypoint, other) => {
    describe("正常系", () => {
      it("存在しない名前を渡し、想定した拒否だけを成功とする", () => {
        const result = run([entrypoint], { status: 1, output: `unknown ${entrypoint}: x` });

        expect(result.called).toBe(`run ./cmd/ ${entrypoint} __ci_boot_check_no_such_${entrypoint}__`);
        expect(result.stdout).toContain(`unknown ${entrypoint}: x`);
        expect(result.status).toBe(0);
      });
    });

    describe("異常系", () => {
      it("拒否の文言があっても、終了コードが 0 なら失敗する", () => {
        const result = run([entrypoint], { status: 0, output: `unknown ${entrypoint}: x` });

        expect(result.stderr).toContain("exit 0 returned");
        expect(result.status).toBe(1);
      });

      it("別の起動エラーで終わったら、その出力を見せて失敗する", () => {
        const result = run([entrypoint], { status: 1, output: "failed to ping DB" });

        expect(result.stdout).toContain("failed to ping DB");
        expect(result.stderr).toContain(`not via the 'unknown ${entrypoint}' path`);
        expect(result.status).toBe(1);
      });

      it("もう一方の入口の拒否では失敗する", () => {
        const result = run([entrypoint], { status: 1, output: `unknown ${other}: x` });

        expect(result.stderr).toContain(`not via the 'unknown ${entrypoint}' path`);
        expect(result.status).toBe(1);
      });
    });
  });

  describe("異常系", () => {
    it.each([
      ["入口が無い", []],
      ["知らない入口", ["server"]],
    ])("%s: 使い方を出し、go を呼ばずに失敗する", (_name, args) => {
      const result = run(args, { status: 1, output: "unknown server" });

      expect(result.stderr).toContain("usage:");
      expect(result.called).toBeNull();
      expect(result.status).toBe(2);
    });
  });
});
