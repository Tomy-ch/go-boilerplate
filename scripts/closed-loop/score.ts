/**
 * Feedback Issue を横断し、検討課題として並べるためのスコアを付ける。
 *
 * @remarks
 * スコアは順位づけの道具であって、良し悪しの判定ではありません。何を改善するかは
 * レトロで人が決めます（ADR-0008）。ここが担うのは「どれから見るか」だけです。
 *
 * 評価要素は 4 つ。Frequency / Impact / Human Intervention / Recurrence。
 * 重みは運用データで調整する前提なので、既定値を定数に置いて差し替え可能にしてあります。
 */

import type { Observation } from "./issue";
import { MARK_ORDER } from "./windows";

/** 所見の分類。Feedback Issue のラベル `feedback/*` に対応する。 */
export type FindingKind =
  | "skill"
  | "architecture"
  | "documentation"
  | "tooling"
  | "ai-misread"
  | "ci"
  | "developer-experience";

/**
 * Issue のクローズ。開いたままなら、どちらも `undefined`。
 *
 * @remarks
 * 着地に数えるのは close reason が `completed` のものだけです。週次の統合が畳んだ Issue（`duplicate`）を
 * 含め、ほかの理由で閉じたものは着地ではありません。
 */
type Closure = {
  /** Issue が閉じられた epoch(秒)。 */
  readonly resolvedAt?: number;
  /** GitHub の close reason。 */
  readonly closeReason?: string;
};

/** PR の作成と merge の epoch(秒)。merge されていなければ `mergedAt` は `undefined`。 */
export type PullRequestTimes = { readonly createdAt: number; readonly mergedAt?: number };

/** 集計に載せる 1 件の Feedback Issue。 */
export type FeedbackIssue = Closure & {
  readonly number: number;
  readonly kinds: readonly FindingKind[];
  readonly observation: Observation;
  /** Issue が作られた epoch(秒)。窓の `openedAt` とは別物で、こちらは所見が記録された時刻。 */
  readonly createdAt?: number;
  /** この窓の PR の、GitHub 上の時刻。PR が 1 つに定まらなければ `undefined`。 */
  readonly pullRequest?: PullRequestTimes;
  /** 本文の H2 節。読解が無ければ空。 */
  readonly sections?: Readonly<Record<string, string>>;
};

/** 分類ラベルの接頭辞。`feedback/skill` の `feedback/` の部分。 */
export const KIND_LABEL_PREFIX = "feedback/";

/** 分類が付いていない Issue をまとめる鍵。 */
export const UNCLASSIFIED = "unclassified";

/** 取りうる分類の全体。ラベルからの変換で許可リストとして使う。 */
export const FINDING_KINDS: readonly FindingKind[] = [
  "skill",
  "architecture",
  "documentation",
  "tooling",
  "ai-misread",
  "ci",
  "developer-experience",
] as const;

/**
 * Issue のラベル名から分類を取り出す。
 *
 * @remarks
 * 知らない分類は捨てます。ラベルは人が付けるので、綴り違いや将来増えた名前が混ざりえます。
 * ただし捨てた結果が空になっても、それは `unclassified` として集計され消えはしません。
 */
export function labelsToKinds(labels: readonly string[]): FindingKind[] {
  const known = new Set<string>(FINDING_KINDS);
  return labels
    .filter((n) => n.startsWith(KIND_LABEL_PREFIX))
    .map((n) => n.slice(KIND_LABEL_PREFIX.length))
    .filter((n): n is FindingKind => known.has(n));
}

export function kindLabels(kinds: readonly FindingKind[]): string[] {
  return kinds.map((kind) => `${KIND_LABEL_PREFIX}${kind}`);
}

/** スコアの重み。運用データで調整する前提の既定値。 */
export type Weights = {
  readonly frequency: number;
  readonly impact: number;
  readonly humanIntervention: number;
  readonly recurrence: number;
};

export const DEFAULT_WEIGHTS: Weights = {
  frequency: 1,
  impact: 2,
  humanIntervention: 3,
  recurrence: 4,
};

/** 同種の問題をまとめた 1 件。 */
export type Cluster = {
  readonly key: string;
  readonly issues: readonly number[];
  /** 件数。 */
  readonly frequency: number;
  /** 影響。ツール失敗の合計を代理指標とする。 */
  readonly impact: number;
  /** 人間の介入。中断の合計。 */
  readonly humanIntervention: number;
  /** {@link Cluster.isRecurring} を 0/1 にした、スコアの要素。 */
  readonly recurrence: number;
  readonly score: number;
  /** 分類済みのクラスタに Issue が 2 件以上あれば反復事象。 */
  readonly isRecurring: boolean;
};

/**
 * 失敗率。ツール呼出が観測できていなければ `undefined`。
 *
 * @remarks
 * 率を出すのは、規模の違う窓を並べても比較できるようにするためです。失敗 100 件でも
 * 呼出 10,000 件なら 1% であり、失敗 20 件で呼出 200 件の窓の方が苦しんでいます。
 */
export function failureRate(observation: Observation): number | undefined {
  const calls = observation.toolCalls;
  const failures = observation.toolFailures;
  if (calls === undefined || failures === undefined || calls === 0) return undefined;
  return failures / calls;
}

/**
 * PR が開いてからマージされるまでの秒。観測できなければ `undefined`。
 *
 * @remarks
 * 両端とも GitHub の時刻から取ります（ADR-0010 (development-window-as-feedback-unit)）。
 * 実装時間との比較は {@link waitDominated}。
 */
export function mergeWaitSec({ pullRequest }: Pick<FeedbackIssue, "pullRequest">): number | undefined {
  return pullRequest?.mergedAt === undefined ? undefined : pullRequest.mergedAt - pullRequest.createdAt;
}

/**
 * クラスタリングの鍵。分類が複数あれば、そのすべてに属する。
 *
 * @remarks
 * 分類ラベルが付いていればそれを鍵にし、無ければ `unclassified` にまとめます。意味による
 * クラスタリングはここでは行いません（`docs/design/closed-loop.md`
 * 「Deterministic first, model second」）。
 */
export function clusterKeys(issue: Pick<FeedbackIssue, "kinds">): readonly string[] {
  return issue.kinds.length === 0 ? [UNCLASSIFIED] : issue.kinds;
}

/**
 * Issue 群を鍵ごとにまとめ、スコアを付けて降順に並べる。
 *
 * @remarks
 * スコアは 4 要素の重み付き和で、重みは {@link DEFAULT_WEIGHTS}。配分の理由は
 * `scripts/agent/README.md`「AI Feedback Loop」。
 */
export function clusterIssues(issues: readonly FeedbackIssue[], weights: Weights = DEFAULT_WEIGHTS): Cluster[] {
  const groups = new Map<string, FeedbackIssue[]>();
  for (const issue of issues) {
    for (const key of clusterKeys(issue)) groups.set(key, [...(groups.get(key) ?? []), issue]);
  }

  const clusters: Cluster[] = [];
  for (const [key, members] of groups) {
    const frequency = members.length;
    const impact = members.reduce((n, m) => n + (m.observation.toolFailures ?? 0), 0);
    const humanIntervention = members.reduce((n, m) => n + (m.observation.interrupts ?? 0), 0);
    const isRecurring = key !== UNCLASSIFIED && frequency > 1;
    const recurrence = isRecurring ? 1 : 0;
    clusters.push({
      key,
      issues: members.map((m) => m.number).sort((a, b) => a - b),
      frequency,
      impact,
      humanIntervention,
      recurrence,
      isRecurring,
      score:
        frequency * weights.frequency +
        impact * weights.impact +
        humanIntervention * weights.humanIntervention +
        recurrence * weights.recurrence,
    });
  }

  return clusters.sort((a, b) => b.score - a.score || a.key.localeCompare(b.key));
}

/**
 * 待ち時間が実装時間を上回っている Issue を挙げる。
 *
 * @remarks
 * 「PR が早く上がってもマージが遅ければ意味がない」を機械的に言い直したもの。
 * ここに載る窓は、実装を速くしても縮まないため、改善の向きが他と違います。
 */
export function waitDominated(issues: readonly FeedbackIssue[]): number[] {
  const prOpened = MARK_ORDER.indexOf("prOpenedAt");
  return issues
    .filter((i) => {
      const wait = mergeWaitSec(i);
      if (wait === undefined) return false;
      const work = i.observation.phases.filter((p) => {
        const from = MARK_ORDER.indexOf(p.from);
        const to = MARK_ORDER.indexOf(p.to);
        return from >= 0 && from < to && to <= prOpened;
      });
      return work.length > 0 && wait > work.reduce((n, p) => n + Math.max(p.sec, 0), 0);
    })
    .map((i) => i.number)
    .sort((a, b) => a - b);
}

/**
 * 着地から測り直しまでの日数。
 *
 * @remarks
 * ADR-0008 がループの条件に置いた「改善が効いたかを後で判定する」の待ち時間です。短すぎれば
 * 母数が足りず、長すぎれば次の改善と混ざります。14 日は最初の設定値であり、運用データで
 * 動かす前提で定数に置いてあります。
 */
export const REEVALUATION_DAYS = 14;

/** 着地した改善 1 件と、その後の再発。 */
export type Reevaluation = {
  /** 対象の分類。 */
  readonly key: FindingKind;
  /** 着地の合図になった Issue。同じ分類のうち最後に完了したもの。 */
  readonly landedIssue: number;
  /** その Issue が閉じられた epoch(秒)。 */
  readonly landedAt: number;
  /** 着地から {@link REEVALUATION_DAYS} 日の間に、同じ分類で新しく作られた Issue。 */
  readonly recurred: readonly number[];
  /** その期間より後に、同じ分類で新しく作られた Issue。 */
  readonly recurredLater: readonly number[];
  /** 測り直しの時期が来ているか。来ていなければ、再発が無くても判定材料にならない。 */
  readonly due: boolean;
};

/** 統合 Issue 1 件。 */
export type IntegrationIssue = Closure & {
  readonly number: number;
  readonly sources: readonly number[];
  readonly kinds: readonly FindingKind[];
};

type RawClosure = { readonly state: string; readonly closedAt?: number; readonly stateReason: string | null };

export function closureOf({ state, closedAt, stateReason }: RawClosure): Closure {
  return state === "closed" ? { resolvedAt: closedAt, closeReason: stateReason ?? undefined } : {};
}

export function requireCloseReasons(issues: readonly (RawClosure & { readonly number: number })[]): void {
  const unknown = issues.filter(({ state, stateReason }) => state === "closed" && !stateReason);
  if (unknown.length > 0) {
    const numbers = unknown.map(({ number }) => `#${number}`).join(" ");
    throw new Error(`閉じた理由の無い Issue があります: ${numbers}`);
  }
}

/** 集計終端までに閉じられた Issue の内訳。 */
export type ClosureSummary = {
  /** 完了として閉じられた件数。 */
  readonly completed: number;
  /** 完了のうち、分類から着地を決められず、再発と比べられないもの。 */
  readonly incomparable: readonly number[];
  /** 完了のほかの理由で閉じられた件数。鍵は close reason。 */
  readonly otherwise: Readonly<Record<string, number>>;
};

type Completion = { readonly number: number; readonly at: number; readonly kinds: readonly FindingKind[] };

function completedAt({ resolvedAt, closeReason }: Closure, asOf: number): number | undefined {
  return closeReason === "completed" && resolvedAt !== undefined && resolvedAt <= asOf ? resolvedAt : undefined;
}

function completions(
  issues: readonly FeedbackIssue[], integrations: readonly IntegrationIssue[], asOf: number,
): Completion[] {
  const byNumber = new Map(issues.map((issue) => [issue.number, issue]));
  const direct = issues.flatMap((issue) => {
    const at = completedAt(issue, asOf);
    return at === undefined ? [] : [{ number: issue.number, at, kinds: issue.kinds }];
  });
  const integrated = integrations.flatMap((integration) => {
    const at = completedAt(integration, asOf);
    if (at === undefined) return [];
    const supported = new Set(integration.sources.flatMap((source) => {
      const issue = byNumber.get(source);
      return issue?.createdAt !== undefined && issue.createdAt <= at ? issue.kinds : [];
    }));
    return [{ number: integration.number, at, kinds: integration.kinds.filter((kind) => supported.has(kind)) }];
  });
  return [...direct, ...integrated];
}

export function closureSummary(
  issues: readonly FeedbackIssue[], asOf: number, integrations: readonly IntegrationIssue[] = [],
): ClosureSummary {
  const completed = completions(issues, integrations, asOf);
  const otherwise: Record<string, number> = {};
  for (const { resolvedAt, closeReason } of [...issues, ...integrations]) {
    if (resolvedAt === undefined || resolvedAt > asOf || closeReason === undefined || closeReason === "completed") continue;
    otherwise[closeReason] = (otherwise[closeReason] ?? 0) + 1;
  }
  return {
    completed: completed.length,
    incomparable: completed.filter(({ kinds }) => kinds.length === 0).map(({ number }) => number).sort((a, b) => a - b),
    otherwise,
  };
}

/**
 * 着地した改善を、その後の再発と並べて返す。分類が複数ある Issue は、そのすべてで数える。
 *
 * @remarks
 * 「着地」の合図は Feedback Issue か統合 Issue の完了です（`docs/design/closed-loop.md`
 * 「What the loop may not do」）。
 *
 * 分類の無い Issue は除きます。何についての所見か分かっていない以上、「同じものが再発したか」に
 * 答えられないためです。
 *
 * 判定はしません。再発の件数と、測り直しの時期が来たかを並べるだけです。
 */
export function reevaluations(
  issues: readonly FeedbackIssue[], asOf: number, integrations: readonly IntegrationIssue[] = [],
): Reevaluation[] {
  const landings = new Map<FindingKind, Completion>();
  for (const completion of completions(issues, integrations, asOf)) {
    for (const kind of completion.kinds) {
      const latest = landings.get(kind);
      if (latest === undefined || completion.at > latest.at ||
          (completion.at === latest.at && completion.number < latest.number)) landings.set(kind, completion);
    }
  }

  const out = [...landings].map(([key, { number, at }]): Reevaluation => {
    const end = at + REEVALUATION_DAYS * 86_400;
    const createdWithin = (from: number, to: number) => issues
      .filter((i) => i.kinds.includes(key) && i.createdAt !== undefined && i.createdAt > from && i.createdAt <= to)
      .map((i) => i.number)
      .sort((a, b) => a - b);
    return {
      key,
      landedIssue: number,
      landedAt: at,
      recurred: createdWithin(at, Math.min(end, asOf)),
      recurredLater: createdWithin(end, asOf),
      due: asOf >= end,
    };
  });

  return out.sort((a, b) => b.recurred.length - a.recurred.length || a.key.localeCompare(b.key));
}
