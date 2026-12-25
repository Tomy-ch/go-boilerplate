// graphify の `affected`（変更影響の逆引き）をシンボル名で叩けるようにするラッパー。
//
// `graphify affected` は一意なノード id しか受け付けず、`NormalizeError()` のような
// シンボル名では "No unique node match" で止まる。id は graph.json の中にしか無いため、
// 素の CLI では利用者が 14MB の JSON を自力で漁ることになる。ここで名前→id を解決し、
// 曖昧なときは候補を出して選ばせる。
//
// 使い方:
//   node .claude/scripts/graph-affected.ts <symbol> [--depth N] [--graph PATH] [-- <graphify の追加引数>]
//
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const DEFAULT_GRAPH = "graphify-out/graph.json";
const SHARED_GRAPH = "graphify-out/shared/graph.json";
const COMMIT_ID = /^[0-9a-f]{40}$/u;
/**
 * bootstrap が `python/graphify.txt` から作る venv 内の graphify。`mise exec` 経由は lock とずれるので
 * 使わない（`.claude/README.md`）。
 * パスは `.claude/scripts/bootstrap-external-skills.sh` の `VENV` と対で、片方を動かすなら両方直す。
 */
const PINNED_GRAPHIFY = path.join(
  process.env.XDG_CACHE_HOME ?? path.join(os.homedir(), ".cache"),
  "go-boilerplate",
  "graphify",
  "bin",
  "graphify",
);
const USAGE =
  "使い方: node .claude/scripts/graph-affected.ts <symbol> [--depth N] [--graph PATH] [-- <graphify の追加引数>]";
/** 曖昧なときに並べる候補の上限。全件出すと端末が流れて選べなくなる。 */
const MAX_LISTED_CANDIDATES = 20;

/** 終了コード。2 は使い方・前提の誤り、1 は解決できなかった場合。 */
const EXIT_USAGE = 2;
const EXIT_UNRESOLVED = 1;

/** graph.json のノードのうち、この用途で読む面だけ。 */
type GraphNode = {
  id: string;
  label?: string;
  norm_label?: string;
  source_file?: string;
  source_location?: string;
};

type CliOptions = {
  depth?: string;
  graph?: string;
};

type ParsedArgs = {
  symbol?: string;
  options: CliOptions;
  /** `--` 以降の追加引数。 */
  passThrough: string[];
};

function parseArgs(argv: readonly string[]): ParsedArgs {
  const separator = argv.indexOf("--");
  const extra = separator === -1 ? [] : argv.slice(separator + 1);
  const args = separator === -1 ? argv : argv.slice(0, separator);

  const options: CliOptions = {};
  const positional: string[] = [];
  const passThrough: string[] = [];

  for (let i = 0; i < args.length; i += 1) {
    if (args[i] === "--depth" || args[i] === "--graph") {
      const key = args[i] === "--depth" ? "depth" : "graph";
      options[key] = args[i + 1];
      i += 1;
      continue;
    }
    positional.push(args[i]);
  }

  for (let i = 0; i < extra.length; i += 1) {
    const arg = extra[i];

    if (arg === "--graph" && i + 1 < extra.length) {
      options.graph = extra[++i];
    } else if (arg.startsWith("--graph=")) {
      options.graph = arg.slice("--graph=".length);
    } else {
      passThrough.push(arg);
      if ((arg === "--depth" || arg === "--relation") && i + 1 < extra.length) {
        passThrough.push(extra[++i]);
      }
    }
  }

  return { symbol: positional[0], options, passThrough };
}

/** 末尾の `()` を落とす。`NormalizeError()` と `NormalizeError` を同じ指定として扱う。 */
function stripCallSuffix(value: string | undefined): string {
  return (value ?? "").replace(/\(\)$/, "");
}

function fold(value: string | undefined): string {
  return stripCallSuffix(value).toLowerCase();
}

/**
 * シンボル名に一致するノードを絞り込む。
 *
 * @remarks
 * 3 段で降りていき、最初に当たった段の結果を返します。Go はシンボルをケースで区別する
 * （`NormalizeError` と `normalizeError` は別物）ため、ケースを保った完全一致を最優先します。
 */
function findCandidates(nodes: readonly GraphNode[], symbol: string): GraphNode[] {
  const wanted = stripCallSuffix(symbol);
  const passes: Array<(node: GraphNode) => boolean> = [
    (node) => stripCallSuffix(node.label) === wanted,
    (node) => fold(node.label) === fold(wanted) || fold(node.norm_label) === fold(wanted),
    (node) => fold(node.label).includes(fold(wanted)),
  ];

  for (const matches of passes) {
    const candidates = nodes.filter(matches);

    if (candidates.length > 0) {
      return candidates;
    }
  }

  return [];
}

function describeNode(node: GraphNode): string {
  return `${node.id}  (${node.label} @ ${node.source_file}:${node.source_location})`;
}

function buildGraphifyArgs(
  nodeId: string,
  graphPath: string,
  options: CliOptions,
  passThrough: readonly string[],
): string[] {
  const args = ["affected", nodeId];

  if (options.depth !== undefined) {
    args.push("--depth", options.depth);
  }
  args.push("--graph", graphPath);
  return [...args, ...passThrough];
}

function readGraph(graphPath: string): { nodes: GraphNode[]; source?: string } {
  const graph = JSON.parse(fs.readFileSync(graphPath, "utf8")) as { nodes?: GraphNode[]; built_at_commit?: unknown };
  return {
    nodes: graph.nodes ?? [],
    source: typeof graph.built_at_commit === "string" && COMMIT_ID.test(graph.built_at_commit) ? graph.built_at_commit : undefined,
  };
}

/** `ancestor` が `descendant` の祖先かを返す。Git が比べられなければ `undefined`。 */
function isAncestor(ancestor: string, descendant: string): boolean | undefined {
  const { status } = spawnSync("git", ["merge-base", "--is-ancestor", ancestor, descendant], { stdio: "ignore" });

  if (status === 0) return true;
  return status === 1 ? false : undefined;
}

function hasFullHistory(): boolean {
  const { status, stdout } = spawnSync("git", ["rev-parse", "--is-shallow-repository"], { encoding: "utf8" });

  return status === 0 && stdout.trim() === "false";
}

function compareWithHead(source: string | undefined, head: string): string {
  if (source === undefined || !COMMIT_ID.test(head)) return "不明";
  if (source === head) return "一致";

  const stale = isAncestor(source, head);
  if (stale === undefined) return "不明";
  if (stale) return "古い";

  const ahead = isAncestor(head, source);
  if (ahead === undefined) return "不明";
  if (ahead) return "先行";
  return hasFullHistory() ? "分岐" : "不明";
}

function reportFreshness(source: string | undefined): void {
  const result = spawnSync("git", ["rev-parse", "--verify", "HEAD"], { encoding: "utf8" });
  const head = result.status === 0 ? result.stdout.trim() : "";

  console.error(`Graphify: 生成元 ${source ?? "不明"} / 比較先 HEAD ${head || "不明"} / 鮮度 ${compareWithHead(source, head)}`);
}

function reportMissingGraph(graphPath: string): void {
  console.error(`✘ グラフがありません: ${graphPath}`);
  console.error("    対処: `make graphify-fetch` で共有グラフを取得するか、`make graphify-update` で生成する。");
}

/** 固定版が入っていないときの案内。ここで `mise exec` へ退避すると版のずれが黙って戻る。 */
function reportMissingGraphify(): void {
  console.error(`✘ 固定版の graphify がありません: ${PINNED_GRAPHIFY}`);
  console.error("    対処: `make graphify-install` を実行する。");
}

function reportNoMatch(symbol: string, nodeCount: number): void {
  console.error(`✘ '${symbol}' に一致するノードがありません（${nodeCount} ノードを検索）`);
}

function reportAmbiguous(symbol: string, candidates: readonly GraphNode[]): void {
  console.error(`✘ '${symbol}' が ${candidates.length} 件に一致します。id を指定して再実行してください:`);

  for (const node of candidates.slice(0, MAX_LISTED_CANDIDATES)) {
    console.error(`    ${describeNode(node)}`);
  }

  if (candidates.length > MAX_LISTED_CANDIDATES) {
    console.error(`    ... 他 ${candidates.length - MAX_LISTED_CANDIDATES} 件`);
  }
}

function main(argv: readonly string[]): number {
  const { symbol, options, passThrough } = parseArgs(argv);

  if (symbol === undefined || symbol === "") {
    console.error(USAGE);

    return EXIT_USAGE;
  }

  const graphPath = options.graph ?? (fs.existsSync(DEFAULT_GRAPH) || !fs.existsSync(SHARED_GRAPH) ? DEFAULT_GRAPH : SHARED_GRAPH);

  if (!fs.existsSync(graphPath)) {
    reportMissingGraph(graphPath);

    return EXIT_USAGE;
  }

  const { nodes, source } = readGraph(graphPath);
  reportFreshness(source);
  const candidates = findCandidates(nodes, symbol);

  if (candidates.length === 0) {
    reportNoMatch(symbol, nodes.length);

    return EXIT_UNRESOLVED;
  }

  if (candidates.length > 1) {
    reportAmbiguous(symbol, candidates);

    return EXIT_UNRESOLVED;
  }

  const target = candidates[0];
  console.error(`→ ${describeNode(target)}`);

  if (!fs.existsSync(PINNED_GRAPHIFY)) {
    reportMissingGraphify();

    return EXIT_USAGE;
  }

  const run = spawnSync(PINNED_GRAPHIFY, buildGraphifyArgs(target.id, graphPath, options, passThrough), {
    stdio: "inherit",
    // 既定では、呼び出すだけでホームにある版の古いスキルを書き換える。
    env: { ...process.env, GRAPHIFY_NO_AUTO_REFRESH: "1" },
  });

  return run.status ?? EXIT_UNRESOLVED;
}

process.exit(main(process.argv.slice(2)));
