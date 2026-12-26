import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { load } from "js-yaml";
import { describe, expect, it } from "vitest";
import { z } from "zod";

const hooks = z
  .object({
    "pre-push": z.object({
      commands: z.record(z.string(), z.object({ files: z.string().optional(), run: z.string(), use_stdin: z.boolean().optional() })),
    }),
  })
  .parse(load(readFileSync(resolve(import.meta.dirname, "..", ".lefthook.yaml"), "utf8")));

describe("pre-push の秘密の検査", () => {
  it.each(["secret-scan", "secret-scan-push"])(
    "%s は、正味の差分が無い push でも飛ばされない形で定義されている",
    (name) => {
      const command = hooks["pre-push"].commands[name];

      expect(command?.files).toBe("echo .lefthook.yaml");
      expect(command?.run).toContain("{files}");
    },
  );

  it("secret-scan-push は、push する参照の一覧を標準入力で、remote の名前を引用して受け取る", () => {
    const command = hooks["pre-push"].commands["secret-scan-push"];

    expect(command?.use_stdin).toBe(true);
    expect(command?.run).toContain("REMOTE='{1}'");
  });
});
