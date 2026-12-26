import { describe, expect, it, vi } from "vitest";

import { OriginError, parseOrigin, readOrigin, viewOrigin } from "./origin";

const target = "github.com/example/project";

describe("OriginError", () => {
  describe("正常系", () => {
    it("表示する理由を保ち、ほかの失敗と区別できる", () => {
      const error = new OriginError("理由");

      expect(error.message).toBe("理由");
      expect(new Error("理由")).not.toBeInstanceOf(OriginError);
    });
  });
});

describe("parseOrigin", () => {
  describe("正常系", () => {
    it.each([
      "https://github.com/example/project.git\n",
      "https://github.com/example/project",
      "https://github.com/example/project/",
      "https://token@github.com/example/project.git",
      "git@github.com:example/project.git",
      "git@github.com:/example/project.git",
      "github.com:example/project",
      "ssh://git@github.com:22/example/project.git",
      "ssh://git@ssh.github.com:443/example/project.git",
    ])("%j から宛先を読み取る", (remote) => {
      expect(parseOrigin(remote)).toBe(target);
    });

    it("github.com 以外のホストと、点を含む名前を保つ", () => {
      expect(parseOrigin("git@ghe.example.com:team/project.js.git")).toBe("ghe.example.com/team/project.js");
    });
  });

  describe("異常系", () => {
    it.each([
      "",
      "/srv/git/example/project.git",
      "../project.git",
      "file:///srv/example/project.git",
      "http://github.com/example/project.git",
      "https://github.com:8443/example/project.git",
      "https://github.com/example",
      "https://github.com/example/.git",
      "https://github.com/example/..",
      "https://github.com/example/project/extra",
      "https://github.com/example/project?q=1",
      "https://github.com/example/project#main",
      "ssh://-bexample.com/example/project",
      "-bexample.com:example/project",
    ])("%j を拒む", (remote) => {
      expect(() => parseOrigin(remote)).toThrow(OriginError);
    });

    it("SSH の別名は理由を示して拒む", () => {
      expect(() => parseOrigin("git@github-work:example/project.git")).toThrow("SSH の別名");
    });

    it("拒んだ URL の資格情報をエラーに含めない", () => {
      expect(() => parseOrigin("https://user:secret@github.com/example")).toThrow(/^(?!.*secret)/);
    });
  });
});

describe("readOrigin", () => {
  describe("正常系", () => {
    it("origin だけを照会する", () => {
      const git = vi.fn(() => "git@github.com:example/project.git\n");

      expect(readOrigin(git)).toBe(target);
      expect(git.mock.calls).toEqual([[["remote", "get-url", "origin"]]]);
    });
  });

  describe("異常系", () => {
    it("origin が無ければ理由を示す", () => {
      expect(() => readOrigin(() => { throw new Error("no such remote"); })).toThrow("origin がありません");
    });
  });
});

describe("viewOrigin", () => {
  const git = () => "git@github.com:example/project.git\n";

  describe("正常系", () => {
    it("gh に宛先を選ばせず origin を明示する", () => {
      const gh = vi.fn(() => '{"url":"https://github.com/example/renamed"}');

      expect(viewOrigin(git, gh)).toBe('{"url":"https://github.com/example/renamed"}');
      expect(gh.mock.calls).toEqual([[["repo", "view", target, "--json", "url"]]]);
    });
  });

  describe("異常系", () => {
    it("origin を gh で確認できなければ、ほかの宛先を試さず理由を示す", () => {
      const gh = vi.fn(() => { throw new Error("not found"); });

      expect(() => viewOrigin(git, gh)).toThrow(target);
      expect(gh).toHaveBeenCalledTimes(1);
    });

    it("origin が無ければ gh を呼ばない", () => {
      const gh = vi.fn(() => "");

      expect(() => viewOrigin(() => { throw new Error("no such remote"); }, gh)).toThrow(OriginError);
      expect(gh).not.toHaveBeenCalled();
    });
  });
});
