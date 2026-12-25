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
      expect(tryFileLock(file)).toBe("acquired");
    });

    it("保持されている間は取れず、別のファイルは取れる", () => {
      expect(tryFileLock(file)).toBe("acquired");
      expect(tryFileLock(file)).toBe("busy");
      expect(tryFileLock(`${file}.other`)).toBe("acquired");
    });
  });

  describe("異常系", () => {
    it("ロックのコマンドが無ければ、使えないと返す", () => {
      vi.stubEnv("PATH", root);
      expect(tryFileLock(file)).toBe("unavailable");
    });

    it("コマンドが想定外の終了コードなら、保持中とみなさない", () => {
      fs.writeFileSync(path.join(root, "flock"), "#!/bin/sh\nexit 64\n", { mode: 0o755 });
      vi.stubEnv("PATH", root);
      expect(tryFileLock(file)).toBe("unavailable");
    });

    it("リンクの先はロックしない", () => {
      fs.symlinkSync(path.join(root, "elsewhere"), file);
      expect(() => tryFileLock(file)).toThrow();
      expect(fs.existsSync(path.join(root, "elsewhere"))).toBe(false);
    });
  });
});
