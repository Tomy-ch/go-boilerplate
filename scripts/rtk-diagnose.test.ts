import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

const script = fileURLToPath(new URL("./rtk-diagnose.sh", import.meta.url));
let fixture: string;
let tools: string;
let hookTools: string;

function executable(file: string, body: string): void {
  writeFileSync(file, `#!/bin/sh\n${body}\n`, { mode: 0o700 });
}

beforeEach(() => {
  fixture = mkdtempSync(join(tmpdir(), "rtk-diagnose-"));
  tools = join(fixture, "tools");
  hookTools = join(fixture, "hook tools");
  mkdirSync(tools);
  mkdirSync(hookTools);
  executable(
    join(tools, "mise"),
    `case "$1" in
      config) printf '%s\\n' '0.51.0' ;;
      which) printf '%s\\n' "$RTK_TEST_MISE_BIN" ;;
      *) exit 1 ;;
    esac`,
  );
  executable(join(tools, "rtk"), '[ "$MISE_AUTO_INSTALL" = false ] || exit 1\nprintf "%s\\n" "rtk 0.51.0"');
});

afterEach(() => {
  rmSync(fixture, { force: true, recursive: true });
});

function diagnose(...args: string[]): string {
  return diagnoseWithPath(tools, args);
}

function diagnoseWithPath(binPath: string, args: string[]): string {
  return execFileSync("/bin/sh", [script, ...args], {
    cwd: fixture,
    encoding: "utf8",
    env: { PATH: `${binPath}:/usr/bin:/bin`, RTK_TEST_MISE_BIN: join(tools, "rtk") },
  });
}

describe("RTK の版診断", () => {
  it("現在の PATH で版の一致を調べ、フック未使用として表示する", () => {
    const report = diagnose();
    expect(report).toContain("リポジトリ固定版: 0.51.0");
    expect(report).toContain(`mise の解決結果: 0.51.0 (${join(tools, "rtk")}、一致)`);
    expect(report).toContain("ホームフック: 未使用として確認");
    expect(report).toContain(`現在の PATH: 0.51.0 (${join(tools, "rtk")}、一致)`);
  });

  it("指定されたフックの PATH が別の版を解決すると不一致になる", () => {
    executable(join(hookTools, "rtk"), 'printf "%s\\n" "rtk 0.49.0"');
    const report = diagnose("--hook-path", hookTools);
    expect(report).toContain(`ホームフックの PATH: 0.49.0 (${join(hookTools, "rtk")}、不一致)`);
  });

  it("相対 PATH から選んだ mise をリポジトリの起点でも使う", () => {
    const report = diagnoseWithPath("tools", []);
    expect(report).toContain(`mise の解決結果: 0.51.0 (${join(tools, "rtk")}、一致)`);
  });

  it("フックの PATH が空のディレクトリなら未導入と判定する", () => {
    expect(diagnose("--hook-path", hookTools)).toContain("ホームフックの PATH: 未導入または解決できません");
  });

  it("実効 PATH が不明な場合は端末の PATH で代用しない", () => {
    const report = diagnose("--hook-path-unknown");
    expect(report).toContain("ホームフック: 実効 PATH 不明");
    expect(report).not.toContain("現在の PATH");
  });

  it("フックが解決した実行ファイルから版を確認できなければ不明とする", () => {
    executable(join(hookTools, "rtk"), "exit 1");
    expect(diagnose("--hook-path", hookTools)).toContain("ホームフックの PATH: 実効版不明");
  });
});
