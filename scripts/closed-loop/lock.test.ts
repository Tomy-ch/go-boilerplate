import { spawn } from "node:child_process";
import { once } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { tryFileLock } from "./lock";

let root: string;
let file: string;

beforeEach(() => {
  root = fs.mkdtempSync(path.join(os.tmpdir(), "closed-loop-lock-"));
  file = path.join(root, "fixture.flock");
});

afterEach(() => {
  vi.unstubAllEnvs();
  fs.rmSync(root, { recursive: true, force: true });
});

describe("tryFileLock", () => {
  describe("正常系", () => {
    it("前に使ったファイルが残っていても取れる", () => {
      fs.writeFileSync(file, "");
      expect(tryFileLock(file).state).toBe("acquired");
    });

    it("保持されている間は取れず、別のファイルは取れる", () => {
      expect(tryFileLock(file).state).toBe("acquired");
      expect(tryFileLock(file).state).toBe("busy");
      expect(tryFileLock(`${file}.other`).state).toBe("acquired");
    });

    it("取った側が fd を閉じても、渡した子が終わるまで続く", async () => {
      const lock = tryFileLock(file);
      if (lock.state !== "acquired") throw new Error(lock.state);
      const child = spawn(process.execPath, ["-e", "process.stdin.resume()"], { stdio: ["pipe", "ignore", "ignore", lock.fd] });
      const exited = once(child, "exit");
      fs.closeSync(lock.fd);
      expect(tryFileLock(file).state).toBe("busy");
      child.kill("SIGKILL");
      await exited;
      expect(tryFileLock(file).state).toBe("acquired");
    });
  });

  describe("異常系", () => {
    it("ロックのコマンドが無ければ、使えないと返す", () => {
      vi.stubEnv("PATH", root);
      expect(tryFileLock(file).state).toBe("unavailable");
    });

    it("コマンドが想定外の終了コードなら、保持中とみなさない", () => {
      fs.writeFileSync(path.join(root, "flock"), "#!/bin/sh\nexit 64\n", { mode: 0o755 });
      vi.stubEnv("PATH", root);
      expect(tryFileLock(file).state).toBe("unavailable");
    });

    it("リンクの先はロックしない", () => {
      fs.symlinkSync(path.join(root, "elsewhere"), file);
      expect(() => tryFileLock(file)).toThrow();
      expect(fs.existsSync(path.join(root, "elsewhere"))).toBe(false);
    });
  });
});
