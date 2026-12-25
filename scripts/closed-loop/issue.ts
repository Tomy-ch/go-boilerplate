/**
 * 窓の観測を Feedback Issue の本文へ書き、書いたものを読み返す。
 *
 * @remarks
 * 書く側と読む側をここに対で置きます。週次の統合機構はこの本文を解析して集計するので、
 * 形式が片方だけ変わると集計が黙って空になります。往復が同じモジュールにあれば、
 * 変更したときにテストが両側で落ちます。
 *
 * 本文は 2 層です。人が読む H2 節と、機械が読む YAML ブロック。YAML には決定論的に取れた事実だけを
 * 置きます（`docs/design/closed-loop.md`「Deterministic first, model second」）。
 */

export type SummaryState = "disabled" | "unsupported" | "missing" | "no-candidates" | "failed";

export const SUMMARY_STATES: readonly SummaryState[] = [
  "disabled", "unsupported", "missing", "no-candidates", "failed",
];

/** 機械が読む観測ブロック。決定論的に取れたものだけを置く。 */
export type Observation = {
  readonly windowId: string;
  readonly client: string;
  readonly branch?: string;
  readonly branchState?: "missing" | "ambiguous";
  readonly pr?: number;
  readonly prState?: "missing" | "ambiguous";
  readonly parentIssue?: number;
  readonly kind?: string;
  readonly openedAt?: number;
  readonly closedAt?: number;
  readonly phases: readonly { readonly from: string; readonly to: string; readonly sec: number }[];
  readonly sessions?: number;
  readonly prompts?: number;
  readonly toolCalls?: number;
  readonly toolFailures?: number;
  readonly interrupts?: number;
  readonly summaryState?: SummaryState;
  readonly modelKinds?: readonly string[];
  readonly droppedSections?: number;
  readonly skills?: Readonly<Record<string, number>>;
};

/** 本文に置く H2 節。Outcome から Evidence へ、着地から根拠へと降りる順。 */
export const BODY_SECTIONS: readonly string[] = [
  "Outcome",
  "Friction",
  "AI Misunderstanding",
  "Skill / Rule Gap",
  "Tooling Gap",
  "Human Intervention",
  "Suggested Improvement",
  "Evidence",
] as const;

/**
 * 改善案が書かれる節。
 *
 * @remarks
 * 週次がこの節だけを名指しで拾います。8 つのうち唯一、そのままレトロの議題になる形で書かれる
 * 節だからです。名前を定数にしておくのは、`BODY_SECTIONS` の綴りを変えたときに拾えなくなる側が
 * 黙って空になるためです。
 */
export const IMPROVEMENT_SECTION = "Suggested Improvement";

const FENCE = "```";
const BLOCK_START = `${FENCE}yaml closed-loop`;

/** Issue のタイトル。窓 ID を含めるのは、本文を読まずに突き合わせられるようにするため。 */
export function issueTitle(observation: Observation): string {
  const where = observation.branch ?? observation.client;
  return `[feedback] ${where} (${observation.windowId})`;
}

/**
 * 観測を YAML ブロックへ書き出す。
 *
 * @remarks
 * `undefined` の項目は書きません。「観測できなかった」を空欄で表し、`0` と区別するためです。
 * 依存を増やさないよう、値が単純な型に限られることを前提に手で組み立てます。
 */
export function renderObservation(observation: Observation): string {
  const lines: string[] = [BLOCK_START];
  const put = (key: string, value: string | number | undefined) => {
    if (value !== undefined) lines.push(`${key}: ${value}`);
  };
  put("window_id", observation.windowId);
  put("client", observation.client);
  put("branch", observation.branch);
  put("branch_state", observation.branchState);
  put("pr", observation.pr);
  put("pr_state", observation.prState);
  put("parent_issue", observation.parentIssue);
  put("kind", observation.kind);
  put("opened_at", observation.openedAt);
  put("closed_at", observation.closedAt);
  put("sessions", observation.sessions);
  put("prompts", observation.prompts);
  put("tool_calls", observation.toolCalls);
  put("tool_failures", observation.toolFailures);
  put("interrupts", observation.interrupts);
  put("summary_state", observation.summaryState);
  put("model_kinds", observation.modelKinds && (observation.modelKinds.join(",") || "none"));
  put("dropped_sections", observation.droppedSections);
  if (observation.phases.length > 0) {
    lines.push("phases:");
    for (const p of observation.phases) lines.push(`  - {from: ${p.from}, to: ${p.to}, sec: ${p.sec}}`);
  }
  if (observation.skills !== undefined) {
    const entries = Object.entries(observation.skills);
    lines.push("skills:");
    for (const [name, count] of entries) lines.push(`  ${name}: ${count}`);
  }
  lines.push(FENCE);
  return lines.join("\n");
}

/**
 * Issue 本文を組み立てる。
 *
 * @param sections 読解が得られていれば節名 → 本文。渡さなければ節は空のまま置く。
 *
 * @remarks
 * 空の節を残す形を捨てないのは、読解が得られなかった窓も観測としては成立するからです。
 * 節が空であることが「読解がまだ無い」を表し、後から埋められます。
 */
export function renderBody(observation: Observation, sections?: Readonly<Record<string, string>>): string {
  const parts = [
    "<!-- このブロックは機械が書き換えます。手で編集すると集計から外れます -->",
    renderObservation(observation),
    "",
    ...BODY_SECTIONS.map((s) => `## ${s}\n${sections?.[s] ?? ""}\n`),
  ];
  return parts.join("\n");
}

export function containsObservationBlock(text: string): boolean {
  return text.includes(BLOCK_START);
}

/** 本文から観測ブロックの中身だけを取り出す。囲みが揃っていなければ `undefined`。 */
function extractBlock(body: string): string | undefined {
  const start = body.indexOf(BLOCK_START);
  if (start < 0) return undefined;
  const rest = body.slice(start + BLOCK_START.length);
  const end = rest.indexOf(FENCE);
  return end < 0 ? undefined : rest.slice(0, end);
}

/** 観測ブロックの中身。`parseObservation` が組み立てる前の素の形。 */
type BlockContent = {
  scalars: Record<string, string>;
  phases: { from: string; to: string; sec: number }[];
  skills: Record<string, number>;
};

/**
 * 観測ブロックを行ごとに読み、スカラ・フェーズ・スキルへ振り分ける。
 *
 * @remarks
 * `phases:` / `skills:` の行に入ったあと、次のスカラ行が来るまでその配下として読みます。
 * 形の合わない行は捨てます——1 行のために窓 1 件の観測を落とすより、その行だけを欠いた
 * 観測を返すほうが後から補えます。
 */
function readBlockLines(block: string): BlockContent {
  const out: BlockContent = { scalars: {}, phases: [], skills: {} };
  let mode: "top" | "phases" | "skills" = "top";

  for (const raw of block.split("\n")) {
    const line = raw.replace(/\s+$/, "");
    if (line.trim() === "") continue;
    if (line === "phases:" || line === "skills:") {
      mode = line === "phases:" ? "phases" : "skills";
      continue;
    }
    if (readNestedLine(out, mode, line)) continue;
    const m = /^([a-z_]+):\s*(.+)$/.exec(line);
    if (m) {
      mode = "top";
      out.scalars[m[1] as string] = (m[2] as string).trim();
    }
  }
  return out;
}

/**
 * `phases:` / `skills:` の配下にある 1 行を読む。その配下の行として扱えたら `true`。
 *
 * @remarks
 * `false` を返した行は上位のスカラ行として読み直されます。形の合わない行を捨てるのは
 * 呼び出し側と同じ理由で、1 行のために窓 1 件の観測を落とさないためです。
 */
function readNestedLine(out: BlockContent, mode: "top" | "phases" | "skills", line: string): boolean {
  if (mode === "phases" && line.startsWith("  - ")) {
    const m = /from:\s*(\S+?),\s*to:\s*(\S+?),\s*sec:\s*(-?\d+)/.exec(line);
    if (m) out.phases.push({ from: m[1] as string, to: m[2] as string, sec: Number(m[3]) });
    return true;
  }
  if (mode === "skills" && line.startsWith("  ")) {
    const m = /^\s+(\S+):\s*(\d+)$/.exec(line);
    if (m) out.skills[m[1] as string] = Number(m[2]);
    return true;
  }
  return false;
}

/**
 * 本文から観測ブロックを読み返す。
 *
 * @remarks
 * 解析できない本文は `undefined` を返します。人が手で壊した Issue 1 件で
 * 週次集計全体を落とさないためです。
 */
export function parseObservation(body: string): Observation | undefined {
  const block = extractBlock(body);
  if (block === undefined) return undefined;

  const { scalars, phases, skills } = readBlockLines(block);

  const windowId = scalars.window_id;
  const client = scalars.client;
  if (windowId === undefined || client === undefined) return undefined;

  const num = (key: string): number | undefined => {
    const v = scalars[key];
    if (v === undefined) return undefined;
    const n = Number(v);
    return Number.isFinite(n) ? n : undefined;
  };
  const attributionState = (key: string) => {
    const value = scalars[key];
    return value === "missing" || value === "ambiguous" ? value : undefined;
  };

  return {
    windowId,
    client,
    branch: scalars.branch,
    branchState: attributionState("branch_state"),
    pr: num("pr"),
    prState: attributionState("pr_state"),
    parentIssue: num("parent_issue"),
    kind: scalars.kind,
    openedAt: num("opened_at"),
    closedAt: num("closed_at"),
    phases,
    sessions: num("sessions"),
    prompts: num("prompts"),
    toolCalls: num("tool_calls"),
    toolFailures: num("tool_failures"),
    interrupts: num("interrupts"),
    summaryState: SUMMARY_STATES.find((state) => state === scalars.summary_state),
    modelKinds: scalars.model_kinds === "none" ? [] : scalars.model_kinds?.split(","),
    droppedSections: num("dropped_sections"),
    skills: block.includes("skills:") ? skills : undefined,
  };
}

/**
 * 本文から H2 節を読み返す。
 *
 * @remarks
 * 書く側（`renderBody`）と対で置きます。節見出しの形が片方だけ変われば、週次が読む節が
 * 黙って空になるためです。
 *
 * 知らない見出しは捨て、空の節は返しません。「書かれていない」と「該当なしと書かれた」を
 * 呼び出し側が区別できるようにするためで、空の節を空文字で返すと両者が同じ形になります。
 */
export function parseSections(body: string): Record<string, string> {
  // 見出しは正準表記へ寄せてから照合する。書くのはこちらでも、読む相手はモデルの出力で、
  // `##Outcome`（空白なし）や `## outcome`（小文字）を返してくる。厳密一致にすると、その節は
  // 見出しとして認識されないまま次の既知見出しまでの本文ごと黙って消える。
  //
  // ただし許容するのは `##` ちょうどまで。`###` を見出し候補に含めると、モデルが節の中に書いた
  // サブ見出しが「知らない見出し」として扱われ、そこから次の既知見出しまでが同じように消える
  // ——緩めたことで塞いだはずの穴が別の入口から開く。`(?!#)` はその一段を閉める。
  const canonical = new Map<string, string>(BODY_SECTIONS.map((s) => [s.toLowerCase(), s]));
  const sections: Record<string, string> = {};
  let current: string | undefined;
  let buffer: string[] = [];

  const flush = () => {
    if (current !== undefined) {
      const text = buffer.join("\n").trim();
      if (text !== "") sections[current] = text;
    }
    buffer = [];
  };

  for (const raw of body.split("\n")) {
    const line = raw.replace(/\s+$/, "");
    const heading = /^##(?!#)\s*(.+?)\s*$/.exec(line);
    if (heading !== null) {
      flush();
      current = canonical.get((heading[1] as string).toLowerCase());
      continue;
    }
    if (current !== undefined) buffer.push(line);
  }
  flush();

  return sections;
}
