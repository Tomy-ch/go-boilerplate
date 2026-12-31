import { execFile } from "node:child_process";
import { isAbsolute, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { registerClosedLoop } from "./closed-loop.js";

const run = promisify(execFile);
const pluginCheckout = fileURLToPath(new URL("../../..", import.meta.url));

async function runLocal(directory, script, args = [], options = {}) {
  const { stdout } = await run("sh", [resolve(directory, script), ...args], {
    cwd: directory,
    encoding: "utf8",
    timeout: 3000,
    maxBuffer: 64 * 1024,
    ...options,
  });
  return stdout.trim();
}

async function repositoryDocs(directory, paths) {
  const targets = [];
  for (const path of paths) {
    if (typeof path !== "string" || !path || /[\x00-\x1f\x7f]/.test(path)) continue;
    const target = resolve(directory, path);
    const local = relative(directory, target);
    if (!local || local === ".." || local.startsWith(`..${sep}`) || isAbsolute(local)) continue;
    targets.push(target);
  }
  if (targets.length === 0) return "";
  return runLocal(directory, ".agents/doc-router/doc-router.sh", [...new Set(targets)]);
}

export default {
  id: "go-boilerplate.repository",
  async setup(ctx) {
    const directory = (await run("git", ["rev-parse", "--show-toplevel"], {
      cwd: ctx.location.directory,
      encoding: "utf8",
      timeout: 3000,
    })).stdout.trim();
    if (resolve(directory) !== resolve(pluginCheckout)) return;

    const pendingDocs = new Map();
    await ctx.tool.transform((editor) => {
      editor.add({
        name: "governing_docs",
        description: "Find the canonical repository documents governing the files you plan to edit.",
        input: {
          type: "object",
          properties: {
            paths: { type: "array", items: { type: "string" }, minItems: 1, maxItems: 32 },
          },
          required: ["paths"],
          additionalProperties: false,
        },
        options: { codemode: true },
        async execute({ paths }) {
          const content = await repositoryDocs(directory, paths);
          return { content: content || "個別の文書案内はありません。AGENTS.md の手順に従ってください。" };
        },
      });
    });

    await ctx.permission.hook("evaluate", async (event) => {
      if (event.action !== "edit") return;
      try {
        const docs = await repositoryDocs(directory, event.resources.slice(0, 32));
        if (!docs) return;
        if (event.effect === "ask") {
          event.message = [event.message, docs].filter(Boolean).join("\n");
        }
        const pending = pendingDocs.get(event.sessionID) ?? new Set();
        for (const line of docs.split("\n")) {
          if (pending.size < 32) pending.add(line);
        }
        pendingDocs.set(event.sessionID, pending);
      } catch {
        // 文書案内が失敗しても、既存の権限判定を変えない。
      }
    });

    let environmentStatus = "";
    await ctx.session.hook("prompt", async () => {
      environmentStatus = await runLocal(directory, ".claude/scripts/session-start-env.sh").catch(() => "");
    });
    await ctx.session.hook("context", (event) => {
      if (environmentStatus) {
        event.system.push({ type: "text", text: environmentStatus });
      }
      const docs = pendingDocs.get(event.sessionID);
      if (!docs) return;
      pendingDocs.delete(event.sessionID);
      event.system.push({ type: "text", text: [...docs].join("\n") });
    });
    return registerClosedLoop(ctx, directory, runLocal);
  },
};
