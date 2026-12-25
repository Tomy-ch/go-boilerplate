/**
 * セッションの事実を期間で切り、横断して畳む。
 *
 * @remarks
 * 期間は絶対日付で受け取ります。過去分の取り直しが主目的である以上、「いつ基準の 1 週間か」が
 * 実行時刻に依存してはならないためです（相対指定は入口側の糖衣にとどめます）。
 */

import { parseClaudeLine, parseCodexLine, summarizeSession, type Client, type Event, type SessionFacts } from "./events";

/** 集計対象の期間。両端とも epoch 秒で、`from` を含み `to` を含みます。 */
export type Period = {
  readonly from: number;
  readonly to: number;
};

/** 期間内のセッションを畳んだ結果。観測できない指標は `undefined` のまま残します。 */
export type PeriodSummary = {
  readonly period: Period;
  readonly sessions: number;
  readonly byClient: Readonly<Record<string, number>>;
  readonly prompts?: number;
  readonly toolCalls: number;
  readonly interrupts: number;
  readonly compactions: number;
  /** 成否を観測できたセッションが 1 つも無ければ `undefined`。 */
  readonly toolFailures?: number;
  /** 失敗率。分母となる観測ができなければ `undefined`。 */
  readonly toolFailureRate?: number;
  /** スキル名 → 呼出回数。観測できたセッションが無ければ `undefined`。 */
  readonly skillCalls?: Readonly<Record<string, number>>;
  readonly branches: readonly string[];
};

const DAY_SEC = 86_400;

/**
 * 日の境界をどのタイムゾーンで切るか。UTC からの秒。
 *
 * @remarks
 * このリポジトリの運用は JST です。UTC で日を切ると `--to 2026-08-19` が実際には
 * JST 8/19 09:00 〜 8/20 08:59 を指し、**その日の午前が丸ごと落ちます**。指定した日と
 * 集計された範囲が 9 時間ずれるのは、数字が出てしまうぶん静かな失敗になります。
 *
 * 固定値にしてあるのは、実行環境の `TZ` に従わせると同じ引数が機械によって別の期間を
 * 指すためです。期間は絶対日付で指定する設計なので、その解釈も固定でなければ意味がありません。
 */
export const DAY_BOUNDARY_OFFSET_SEC = 9 * 3600;

/**
 * 期間を解決する。
 *
 * @param from `YYYY-MM-DD`。省略時は `to` の 7 日前。
 * @param to `YYYY-MM-DD`。省略時は `now` の日。
 * @param now 基準時刻（epoch 秒）。呼び出し側が渡すことで、同じ入力が常に同じ期間になる。
 * @returns 解決された期間。境界は {@link DAY_BOUNDARY_OFFSET_SEC} のタイムゾーンで切り、
 *   `to` はその日の終端まで含む。
 * @throws 日付として解釈できない、または `from` が `to` より後の場合。
 */
export function resolvePeriod(from: string | undefined, to: string | undefined, now: number): Period {
  const endDay = to === undefined ? startOfDay(now) : parseDay(to);
  const startDay = from === undefined ? endDay - 7 * DAY_SEC : parseDay(from);
  const end = endDay + DAY_SEC - 1;
  // 逆転しうるのは `from` が明示された場合だけ。省略時は `to` の 7 日前を置くので、
  // 構造上そちらが後ろに来ることはない。前提を条件に書いておくことで、
  // 到達しない分岐をメッセージ側に抱えずに済む。
  if (from !== undefined && startDay > end) {
    throw new Error(`期間が逆転している: from=${from} to=${to ?? "(既定)"}`);
  }
  return { from: startDay, to: end };
}

/**
 * 週次集計の期間を、JST の完了済み日付で両端込みに解決する。
 *
 * @param from `YYYY-MM-DD`。`to` だけを指定した場合は `to` を含む 7 日間の初日。
 * @param to `YYYY-MM-DD`。`from` だけを指定した場合は `now` の前日。
 * @param now 基準時刻（epoch 秒）。
 * @returns 解決された期間。どちらも省略した場合は、直近に完了した月曜から日曜。
 * @throws 日付として解釈できない、終了日が完了していない、または期間が逆転している場合。
 */
export function resolveWeeklyPeriod(from: string | undefined, to: string | undefined, now: number): Period {
  const today = startOfDay(now);
  if (from === undefined && to === undefined) {
    const thisMonday = startOfWeek(today);
    return { from: thisMonday - 7 * DAY_SEC, to: thisMonday - 1 };
  }
  const lastDay = to === undefined ? today - DAY_SEC : parseDay(to);
  if (lastDay >= today) throw new Error("週次集計の終了日は完了済みの日を指定してください");
  const firstDay = from === undefined ? lastDay - 6 * DAY_SEC : parseDay(from);
  if (firstDay > lastDay) throw new Error("週次集計の期間が逆転しています");
  return { from: firstDay, to: lastDay + DAY_SEC - 1 };
}

/** epoch 秒を JST の日付として返す。 */
export function formatJstDay(epochSec: number): string {
  return new Date((epochSec + DAY_BOUNDARY_OFFSET_SEC) * 1000).toISOString().slice(0, 10);
}

function parseDay(day: string): number {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(day)) throw new Error(`日付は YYYY-MM-DD で指定する: ${day}`);
  const ms = Date.parse(`${day}T00:00:00Z`);
  if (!Number.isFinite(ms) || new Date(ms).toISOString().slice(0, 10) !== day) {
    throw new Error(`日付として解釈できない: ${day}`);
  }
  return Math.floor(ms / 1000) - DAY_BOUNDARY_OFFSET_SEC;
}

function startOfDay(epochSec: number): number {
  const shifted = epochSec + DAY_BOUNDARY_OFFSET_SEC;
  return shifted - (shifted % DAY_SEC) - DAY_BOUNDARY_OFFSET_SEC;
}

function startOfWeek(dayStart: number): number {
  const weekday = new Date((dayStart + DAY_BOUNDARY_OFFSET_SEC) * 1000).getUTCDay();
  return dayStart - ((weekday + 6) % 7) * DAY_SEC;
}

/**
 * ある時刻が期間に入るか。両端を含む。
 *
 * @remarks
 * 期間の端の扱いを 1 箇所に集めるために置いています。同じ判定を呼び出し側が書き直すと、
 * 等号の有無が食い違って週境界の記録が静かに落ちたり二重に数えられたりします。
 */
export function withinPeriod(at: number, period: Period): boolean {
  return at >= period.from && at <= period.to;
}

/**
 * セッションが期間に掛かるか。
 *
 * @remarks
 * 開始と終了のどちらかが期間に入っていれば対象とします。セッションは 1 週間の期間を跨ぐ
 * 長さになりうるので（ADR-0010 (development-window-as-feedback-unit)）、跨ぐものを落とすと
 * 長い作業ほど集計から消えるという逆向きの偏りが出ます。
 */
export function overlapsPeriod(facts: SessionFacts, period: Period): boolean {
  const start = facts.startedAt;
  const end = facts.endedAt;
  if (start === undefined || end === undefined) return false;
  return start <= period.to && end >= period.from;
}

function sumSkillCalls(sessions: readonly SessionFacts[]): Readonly<Record<string, number>> | undefined {
  let total: Record<string, number> | undefined;
  for (const { skillCalls } of sessions) {
    if (skillCalls === undefined) continue;
    total ??= {};
    for (const [name, count] of Object.entries(skillCalls)) {
      total[name] = (total[name] ?? 0) + count;
    }
  }
  return total;
}

/**
 * 期間内のセッションを横断して畳む。
 *
 * @remarks
 * `prompts` は発話数が未観測のセッションを含むと `undefined` です。
 * `toolFailures` と `skillCalls` は、それぞれ観測できたセッションを集計します。
 */
export function summarizePeriod(all: readonly SessionFacts[], period: Period): PeriodSummary {
  const inPeriod = all.filter((f) => overlapsPeriod(f, period));
  const byClient: Record<string, number> = {};
  const branches = new Set<string>();
  let prompts = 0;
  let missingPromptObservation = false;
  let toolCalls = 0;
  let interrupts = 0;
  let compactions = 0;
  let failures = 0;
  let sawFailureObservation = false;

  for (const f of inPeriod) {
    byClient[f.client] = (byClient[f.client] ?? 0) + 1;
    if (f.prompts === undefined) missingPromptObservation = true;
    else prompts += f.prompts;
    toolCalls += f.toolCalls;
    interrupts += f.interrupts;
    compactions += f.compactions;
    for (const b of f.branches) branches.add(b);
    if (f.toolFailures !== undefined) {
      sawFailureObservation = true;
      failures += f.toolFailures;
    }
  }

  return {
    period,
    sessions: inPeriod.length,
    byClient,
    prompts: missingPromptObservation ? undefined : prompts,
    toolCalls,
    interrupts,
    compactions,
    toolFailures: sawFailureObservation ? failures : undefined,
    toolFailureRate: sawFailureObservation && toolCalls > 0 ? failures / toolCalls : undefined,
    skillCalls: sumSkillCalls(inPeriod),
    branches: [...branches].sort((a, b) => a.localeCompare(b)),
  };
}

/**
 * 宣言されているのに期間内で一度も呼ばれなかったスキルを挙げる。
 *
 * @remarks
 * 返すのは候補の母集合であって、削除の根拠ではありません。呼出ゼロを何と併せて読むかは
 * `docs/design/closed-loop.md`「Skills are judged against their class」にあります。
 */
export function uncalledSkills(declared: readonly string[], summary: PeriodSummary): string[] {
  if (summary.skillCalls === undefined) return [];
  const called = new Set(Object.keys(summary.skillCalls));
  return declared.filter((s) => !called.has(s)).sort((a, b) => a.localeCompare(b));
}

/** 窓に属するイベントと、それを畳んだ事実。 */
export type WindowEvents = {
  readonly facts: SessionFacts;
  readonly sessions: number;
  readonly events: readonly Event[];
};

/**
 * トランスクリプトの中身を、期間に落ちるぶんだけ畳む。
 *
 * @param contents 各トランスクリプトファイルの中身。読み取りは入口が行う。
 *
 * @remarks
 * ディレクトリ全体を畳むと、窓 1 件の本文に全期間の合計が載ります。窓ごとの数字であることが
 * 前提の集計なので、期間で絞るのはここの責務です。
 *
 * 解析できない行は捨てます。1 行のために窓ぶんの集計を落とすと、観測できたはずの窓が
 * まるごと消えます。
 */
export function foldWindowEvents(
  contents: readonly string[],
  period: Period,
  client: Client = "claude",
  belongs: (event: Event) => boolean = () => true,
): WindowEvents {
  const events: Event[] = [];
  const sessions = new Set<string>();
  const parseLine = client === "codex" ? parseCodexLine : parseClaudeLine;
  const eventsInPeriod = (line: string) => parseLine(line)
    .filter((event) => withinPeriod(event.at, period) && belongs(event));
  for (const [index, content] of contents.entries()) {
    for (const event of content.split("\n").flatMap(eventsInPeriod)) {
      events.push(event);
      const session = client === "codex" ? String(index) : event.sessionId;
      if (session !== undefined) sessions.add(session);
    }
  }
  return { facts: summarizeSession(client, events), sessions: sessions.size, events };
}
