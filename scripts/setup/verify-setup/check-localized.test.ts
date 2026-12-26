import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

const script = fileURLToPath(new URL("./check-localized.sh", import.meta.url));
const mockConfig = "docker/mock-auth-server/config.json";
const runtimeCheck = ".codex/scripts/runtime-check.sh";
const dast = ".github/workflows/zap-api-scan.yaml";
const sonarWorkflow = ".github/workflows/sonarqube.yaml";
let root: string;

function write(file: string, content: string): void {
  mkdirSync(dirname(join(root, file)), { recursive: true });
  writeFileSync(join(root, file), content);
}

function sonar(key: string, organization: string, name: string): string {
  return `sonar.projectKey=${key}\nsonar.organization=${organization}\nsonar.projectName=${name}\n`;
}

function mock(aud: string[], azp: string): string {
  return JSON.stringify({ tokenCallbacks: [{ requestMappings: [{ claims: { aud, azp } }] }] });
}

const missingSecondAzp = JSON.stringify({
  tokenCallbacks: [
    {
      requestMappings: [
        { claims: { aud: ["example-module-api", "example-module-client"], azp: "example-module-client" } },
        { claims: { aud: ["example-module-api", "example-module-client"] } },
      ],
    },
  ],
});

function run() {
  execFileSync("git", ["add", "--all", "--force"], { cwd: root });

  return spawnSync("bash", [script], {
    cwd: root,
    encoding: "utf8",
    env: {
      ...process.env,
      MODULE: "example-module",
      REPOSITORY: "Example-Org/example-repo",
      APP_NAME: "example-app",
    },
  });
}

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "check-localized-"));
  execFileSync("git", ["init", "--quiet"], { cwd: root });
  write("env/.env", "APP_NAME=example-app\nAUTH_AUDIENCE=example-module-api\n");
  write("env/.env.dast", "APP_NAME=example-app\nAUTH_AUDIENCE=example-module-api\n");
  write("env/.env.ci", "APP_NAME=example-app\n");
  write(mockConfig, mock(["example-module-api", "example-module-client"], "example-module-client"));
  write(runtimeCheck, "curl --data 'client_id=example-module-client' \\\n");
  write(dast, "  -d 'client_id=example-module-client' \\\n");
  write(sonarWorkflow, "name: SonarQube\n");
  write("sonar-project.properties", sonar("Example-Org_example-repo", "example-org", "example-repo"));
});

afterEach(() => {
  rmSync(root, { recursive: true, force: true });
});

describe("check-localized.sh", () => {
  describe("正常系", () => {
    it("値が揃っていれば通す", () => {
      const result = run();

      expect(result.stderr).toBe("");
      expect(result.stdout).toBe("localized values: OK\n");
      expect(result.status).toBe(0);
    });

    it("置換しないと決めた場所に残る古い名前は通す", () => {
      for (const file of [
        "docs/guide.md",
        "scripts/setup/tool.ts",
        "internal/api.gen.go",
        "openapi/openapi.gen.yaml",
        ".codex/scripts/gh-pr-merge.sh",
      ]) {
        write(file, "go-boilerplate\n");
      }

      expect(run().status).toBe(0);
    });

    it("SonarQube が撤去済みでも通す", () => {
      rmSync(join(root, sonarWorkflow));
      rmSync(join(root, "sonar-project.properties"));

      expect(run().status).toBe(0);
    });
  });

  describe("異常系", () => {
    it.each([
      ["古い名前が残ったファイル", "tool.mk", "go-boilerplate\n", "tool.mk"],
      ["古い名前が残った初期設定の道具の Go", "scripts/setup/lib/tool.go", "go-boilerplate\n", "scripts/setup/lib/tool.go"],
      ["env の audience の違い", "env/.env", "APP_NAME=example-app\nAUTH_AUDIENCE=example-repo-api\n", "env/.env AUTH_AUDIENCE"],
      ["DAST の env の audience の欠落", "env/.env.dast", "APP_NAME=example-app\n", "env/.env.dast AUTH_AUDIENCE"],
      ["発行者の aud の不足", mockConfig, mock(["example-module-client"], "example-module-client"), "mock provider aud"],
      ["発行者の azp の違い", mockConfig, mock(["example-module-api", "example-module-client"], "example-module-api"), "mock provider azp"],
      ["発行者の設定が空", mockConfig, '{"tokenCallbacks":[]}', "mock provider aud"],
      ["2 つ目の対応だけ azp が無い設定", mockConfig, missingSecondAzp, "mock provider azp"],
      ["ローカルの確認の client_id の違い", runtimeCheck, 'curl --data "client_id=example-repo-client"\n', `${runtimeCheck} client_id`],
      ["DAST の client_id の欠落", dast, "\n", `${dast} client_id`],
      ["client_id の後ろの余分な文字", dast, "-d 'client_id=example-module-client%20'\n", `${dast} client_id`],
      ["アプリ名の違い", "env/.env.ci", "APP_NAME=example-module\n", "env/.env.ci APP_NAME"],
      ["解析の送り先の違い", "sonar-project.properties", sonar("Example-Org_example-module", "example-org", "example-repo"), "sonar.projectKey"],
      ["解析の組織の違い", "sonar-project.properties", sonar("Example-Org_example-repo", "tomy-ch", "example-repo"), "sonar.organization"],
      ["解析の表示名の違い", "sonar-project.properties", sonar("Example-Org_example-repo", "example-org", "example-module"), "sonar.projectName"],
    ])("%s を場所を示して拒む", (_name, file, content, reported) => {
      write(file, content);

      const result = run();

      expect(result.status).toBe(1);
      expect(result.stdout).toContain(reported);
      expect(result.stdout).not.toContain("OK");
    });

    it.each([mockConfig, "sonar-project.properties"])("%s が無ければ拒む", (file) => {
      rmSync(join(root, file));

      expect(run().status).toBeGreaterThan(0);
    });
  });
});
