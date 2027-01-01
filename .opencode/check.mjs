import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import plugin from "./plugins/repository/index.js";
import { registerClosedLoop } from "./plugins/repository/closed-loop.js";

const configDirectory = fileURLToPath(new URL(".", import.meta.url));
const root = resolve(configDirectory, "..");
const config = JSON.parse(readFileSync(join(configDirectory, "opencode.jsonc"), "utf8"));
assert(config.instructions.every((path) => existsSync(resolve(root, path))));

function matches(pattern, resource) {
  const parts = pattern.split("*").map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  return new RegExp(`^${parts.join(".*")}$`).test(resource)
    || (pattern.endsWith(" *") && matches(pattern.slice(0, -2), resource));
}

function denied(resource) {
  return config.policies.findLast((rule) =>
    rule.action === "tool.use" && matches(rule.resource, resource))?.effect === "deny";
}

for (const [command, expected] of [
  ["git diff --no-ext-diff --no-textconv -- .agents/closed-loop/marks.sh", "allow"],
  ["git diff -- .agents/closed-loop/marks.sh", "ask"],
  ["git diff --stat", "allow"],
  ["git diff --no-ext-diff --no-textconv --stat", "allow"],
  ["git diff --no-ext-diff --no-textconv --name-status", "allow"],
  ["git diff --no-ext-diff --no-textconv --stat -- .opencode", "allow"],
  ["git diff --no-ext-diff --no-textconv --name-status -- .opencode", "allow"],
  ["git diff --cached --no-ext-diff --no-textconv --stat -- .opencode", "allow"],
  ["git diff --cached --no-ext-diff --no-textconv --name-status -- .opencode", "allow"],
  ["git diff --cached --no-ext-diff --no-textconv --stat --output=example -- .opencode", "ask"],
  ["git diff --stat --output=example", "ask"],
  ["git diff --no-ext-diff --no-textconv origin/release/v3.0.0...HEAD --name-status", "allow"],
  ["git diff --no-ext-diff --no-textconv origin/release/v3.0.0...HEAD --name-status -- .claude .codex AGENTS.md CLAUDE.md CODEX.md", "allow"],
  ["git diff --no-ext-diff --no-textconv origin/release/v3.0.0...HEAD --name-status --output=example", "ask"],
  ["rg --no-config -n -- 'func ownedBy' scripts/agent/closed-loop/send/preview.go", "allow"],
  ["rg -n --pre example pattern scripts", "ask"],
  ["sed -n '1,120p' .opencode/plugins/repository/closed-loop.js", "ask"],
  ["make ai-opencode-check", "allow"],
  ["git ls-tree --name-only origin/release/v3.0.0 -- .opencode", "allow"],
  ["make load-status", "allow"],
  ["make -s load-status", "allow"],
  ["make ci-queue", "allow"],
  ["make ai-slot-status", "allow"],
  ["make serve-stop", "allow"],
  ["make ai-serve-stop", "allow"],
  ["make ai-tool-runners-build", "allow"],
  ["make -s base-branch", "allow"],
  ["make load-status GOBP_LOAD=full", "ask"],
  ["make ai-gate-fix", "allow"],
  ["make ai-gate-fix GOBP_LOAD=ci-first", "allow"],
  ["make ai-gate-fix GOBP_LOAD=full", "ask"],
  ["make ai-secret-scan", "allow"],
  ["git diff --cached --raw --no-abbrev", "allow"],
  ["git diff --cached --check", "allow"],
  ["git diff --cached --check -- .opencode", "allow"],
  ["git --no-optional-locks status --short --branch", "allow"],
  ["git diff --check", "allow"],
  ["git check-ignore tmp/example", "allow"],
  ["git check-ignore -- .opencode/opencode.jsonc", "allow"],
  ["git for-each-ref --contains HEAD --count=1 refs/remotes/origin/release/v3.0.0", "allow"],
  ["git for-each-ref --contains HEAD --format='%(refname)' refs/remotes/origin", "allow"],
  ["git for-each-ref --contains HEAD --format='%(refname)' -- refs/remotes/origin/release/v3.0.0", "allow"],
  ["git for-each-ref --contains HEAD --format='%(refname)' -- refs/heads/example", "ask"],
  ["test ! -e .gobp-db-slot", "allow"],
  ["test ! -L .gobp-db-slot", "allow"],
  ["test ! -e tmp/closed-loop", "allow"],
  ["test ! -L tmp/closed-loop", "allow"],
  ["test -d vendor", "allow"],
  ["test -f .opencode/skills/cluster-worker/SKILL.md", "allow"],
  ["lsof -a -d cwd +D /Users/tomy/dev/src/go-boilerplate.worktrees/gbp-opencode-smoke-example -Fn", "allow"],
  ["ps -A -o pid=,comm=", "allow"],
  ["ps -A -o pid=,args=", "ask"],
  ["sh .opencode/archive-cluster-record.sh", "allow"],
  ["sh .opencode/archive-cluster-record.sh arbitrary", "ask"],
  ["cp -n tmp/cluster-record.md /Users/tomy/dev/src/go-boilerplate/tmp/worktree-records/gbp-worker1/cluster-record.md", "ask"],
  ["opencode --help", "allow"],
  ["opencode --version", "allow"],
  ["opencode debug --help", "allow"],
  ["opencode debug config", "deny"],
  ["opencode session --help", "allow"],
  ["opencode session list", "allow"],
  ["opencode session delete ses_example", "deny"],
  ["opencode session export ses_example", "deny"],
  ["codex exec --help", "allow"],
  ["codex exec example", "ask"],
  ["mkdir -p tmp", "allow"],
  ["test -d tmp", "allow"],
  ["test ! -L tmp", "allow"],
  ["sh .agents/closed-loop/marks.sh --worker-start", "allow"],
  ["sh .agents/closed-loop/marks.sh --worker-start extra", "ask"],
  ["gh pr view 2660 --json state", "allow"],
  ["sh .codex/scripts/gh-read.sh api-get 'repos/CompBaseline/go-boilerplate/code-scanning/alerts?ref=refs/pull/2660/merge&state=open'", "allow"],
  ["gh api --method DELETE repos/example/example", "deny"],
  ["gh api -X DELETE repos/example/example", "deny"],
  ["gh auth status", "allow"],
  ["gh auth token", "deny"],
  ["gh auth status --show-token", "deny"],
  ["printenv", "deny"],
  ["env", "deny"],
  ["cat .env.local", "deny"],
  ["cat /home/example/.ssh/id_ed25519", "deny"],
  ["cat /home/example/.aws/credentials", "deny"],
  ["rg --no-config -n -- EXAMPLE config/.env.local", "deny"],
  ["cat example.txt", "ask"],
  ["jq . example.json", "ask"],
  ["head -40", "allow"],
  ["tail -85", "allow"],
  ["tail -45", "allow"],
  ["tail -65", "allow"],
  ["tail -65 .env.local", "ask"],
  ["jq length", "allow"],
  ["jq length .env.local", "ask"],
  ["sh -n .opencode/archive-cluster-record.sh", "allow"],
  ["sh -n -- .opencode/archive-cluster-record.sh", "allow"],
  ["sh -- .opencode/example.sh", "ask"],
  ["shellcheck .opencode/archive-cluster-record.sh", "allow"],
  ["shellcheck -x .opencode/archive-cluster-record.sh", "ask"],
  [
    `gh api graphql -f query='query { repository(owner:"CompBaseline", name:"go-boilerplate") { pullRequest(number:2671) { reviewThreads(first:100) { nodes { isResolved } pageInfo { hasNextPage } } } } }' --jq '.data.repository.pullRequest.reviewThreads | {unresolved:([.nodes[] | select(.isResolved|not)] | length),hasNextPage:.pageInfo.hasNextPage}'`,
    "allow",
  ],
  ["gh api graphql -f query='query { viewer { login } }'", "ask"],
  ["gh pr checks 2660", "allow"],
  ["gh run view 123 --log-failed", "allow"],
  ["gh pr create --draft", "allow"],
  ["gh pr edit 2660 --title example", "ask"],
  ["gh run rerun 123", "allow"],
  ["make ai-go-test-scripts", "allow"],
  ["make ai-go-test-scripts MAKEFLAGS=-i", "ask"],
  ["sh .codex/scripts/git-switch-new.sh feature/example origin/release/v3.0.0", "allow"],
  ["sh .codex/scripts/git-switch-new.sh release/v3.0.0 origin/release/v3.0.0", "ask"],
  ["git push -u origin feature/example", "allow"],
  ["git push origin release/v3.0.0", "ask"],
  ["git add -- .opencode/opencode.jsonc", "allow"],
  ["git commit -m example", "allow"],
  ["git fetch origin release/v3.0.0", "allow"],
  ["git switch feature/example", "allow"],
  ["git worktree add --detach /path origin/release/v3.0.0", "allow"],
  ["git worktree remove /path", "ask"],
  ["git worktree remove --force /path", "deny"],
  ["git clean -n", "allow"],
  ["git clean --dry-run", "allow"],
  ["git clean -n -f", "deny"],
  ["git clean -fd", "deny"],
  ["git restore -- example.go", "deny"],
  ["git restore --staged -- example.go", "ask"],
  ["git restore --staged --worktree -- example.go", "deny"],
  ["rm -r example", "deny"],
  ["gh repo delete example/example", "deny"],
  ["go test ./scripts/agent/closed-loop/...", "allow"],
  ["gofmt -w scripts/agent/closed-loop/report.go", "allow"],
]) {
  const effect = denied(`shell:${command}`) ? "deny" : config.permissions.findLast((rule) =>
    rule.action === "shell" && matches(rule.resource, command))?.effect;
  assert.equal(effect, expected, command);
}

for (const [action, resource, expected] of [
  ["external_directory", "~/.agents/COMMAND.md", "allow"],
  ["external_directory", "~/.local/share/opencode/log/opencode.log", "allow"],
  ["external_directory", "~/.config/example", "ask"],
  ["external_directory", "~", "ask"],
  ["read", "~/.agents/COMMAND.md", "allow"],
  ["read", "~/.agents/other.md", "ask"],
  ["read", "~/.local/share/opencode/log/opencode.log", "ask"],
  ["read", "~/.config/example", undefined],
  ["edit", "~/.agents/COMMAND.md", "ask"],
  ["edit", "~/.local/share/opencode/log/opencode.log", "ask"],
]) {
  assert.equal(config.permissions.findLast((rule) =>
    rule.action === action && matches(rule.resource, resource))?.effect, expected, `${action}:${resource}`);
}

for (const resource of [
  "edit:AGENTS.md", "edit:CLAUDE.md", "edit:internal/domain/example.gen.go",
  "edit:pkg/example_mock.go", "edit:openapi/openapi.gen.yaml",
  "edit:docs/portal/guides/example.md", "edit:.makefiles/github/setting/example.mk",
  "read:.env", "read:config/.env.local",
  "read:/home/example/.ssh/id_ed25519", "read:/home/example/.aws/credentials",
  "shell:git push origin main --force-with-lease", "shell:git push origin :feature/example",
  "shell:git -C checkout reset --hard",
  "shell:git switch -C feature/example",
  "shell:git worktree add --force /path feature/example",
  "shell:git worktree add -B feature/example /path",
  "shell:git commit --amend", "shell:git clean", "shell:rm -rf example",
  "shell:make serve", "shell:make -C checkout ai-infra-up", "shell:make ai-all",
  "shell:make help ai-db-local-migrate-down load-status", "shell:make db-reinit DB=example",
]) {
  assert(denied(resource), resource);
}

for (const resource of [
  "edit:internal/domain/example.go", "edit:.opencode/README.md",
  "read:env/.env", "read:env/.env.dev", "read:env/.env.prd",
  "shell:git status", "shell:git reset --mixed HEAD", "shell:git push origin feature/example",
  "shell:make ai-dev-up", "shell:make ai-infra-start", "shell:make ai-serve-stop",
  "shell:make ai-slot-acquire", "shell:make ai-opencode-check", "shell:make ai-go-test-scripts",
]) {
  assert(!denied(resource), resource);
}

for (const entry of readdirSync(configDirectory, { recursive: true })) {
  if (!entry.endsWith(".md")) continue;
  const path = join(configDirectory, entry);
  const text = readFileSync(path, "utf8");
  for (const [, link] of text.matchAll(/\]\(([^)]+)\)/g)) {
    if (link.startsWith("https://")) continue;
    const [target] = link.split("#");
    if (target) assert(existsSync(resolve(dirname(path), target)), `${entry}: ${link}`);
  }
}

const hooks = new Map();
const tools = new Map();
const hook = async (name, callback) => {
  if (name === "prompt") {
    hooks.set(name, [...(hooks.get(name) ?? []), callback]);
  } else {
    hooks.set(name, callback);
  }
};
await plugin.setup({
  location: { directory: join(root, "internal") },
  session: { hook, async get() { return { parentID: "fixture-parent" }; } },
  event: { async *subscribe() {} },
  permission: { hook },
  tool: { async transform(callback) { callback({ add: (tool) => tools.set(tool.name, tool) }); } },
});

for (const prompt of hooks.get("prompt")) await prompt({ sessionID: "environment" });
const environment = { sessionID: "environment", system: [] };
hooks.get("context")(environment);
assert(environment.system.some(({ text }) => text.startsWith("[agent-env]")));

const governed = "internal/domain/README.md";
const path = "internal/domain/example/placeholder.go";
const tool = tools.get("governing_docs");
assert.match((await tool.execute({ paths: [path, "../"] })).content, /internal\/domain\/README\.md/);
assert.doesNotMatch((await tool.execute({ paths: ["../"] })).content, /governed by/);
const edit = { sessionID: "editor", action: "edit", effect: "ask", resources: [path] };
await hooks.get("evaluate")(edit);
assert.equal(edit.effect, "ask");
assert(edit.message.includes(governed));
const other = { sessionID: "other", system: [] };
hooks.get("context")(other);
assert(!other.system.some(({ text }) => text.includes(governed)));
const editor = { sessionID: "editor", system: [] };
hooks.get("context")(editor);
assert(editor.system.some(({ text }) => text.includes(governed)));

const lifecycle = [];
const location = { directory: root };
let openOnPrompt;
let finishEvents;
const eventsFinished = new Promise((resolve) => { finishEvents = resolve; });
const stop = await registerClosedLoop({
  location,
  session: {
    async hook(name, callback) { assert.equal(name, "prompt"); openOnPrompt = callback; },
    async get({ sessionID }) { return sessionID === "ses_child" ? { parentID: "ses_root" } : {}; },
  },
  event: {
    async *subscribe() {
      yield { type: "session.compaction.started", location, data: { sessionID: "ses_root", reason: "auto" } };
      yield { type: "session.compaction.started", location, data: { sessionID: "ses_root", reason: "manual" } };
      yield { type: "session.archived", location: { directory: "/other" }, data: { sessionID: "ses_other" } };
      yield { type: "session.archived", location, data: { sessionID: "ses_root" } };
      finishEvents();
    },
  },
}, root, async (_directory, _script, [, name, client], { env }) => {
  assert.equal(client, "opencode");
  lifecycle.push([name, env.GBP_OPENCODE_SESSION_ID]);
});
await eventsFinished;
await openOnPrompt({ sessionID: "ses_child" });
await openOnPrompt({ sessionID: "ses_root" });
stop();
assert.deepEqual(lifecycle, [
  ["pre-compact", "ses_root"], ["session-end", "ses_root"], ["session-start", "ses_root"],
]);
console.log("OpenCode の権限ルール、参照リンク、環境確認、文書案内を確認しました。");
