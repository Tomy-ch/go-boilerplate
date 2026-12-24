import { selectCandidates } from "../candidates";
import type { Event } from "../events";
import { containsObservationBlock, type Observation, type SummaryState } from "../issue";
import { buildPrompt, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS, parseSummary, type Summary } from "../summarize";

type RunModel = (prompt: string) => string;
export type Reading =
  | { readonly summary: Summary; readonly state?: never }
  | { readonly summary?: never; readonly state: SummaryState };

export function summarizeWindow(
  observation: Observation,
  events: readonly Event[] | undefined,
  runModel: RunModel,
): Reading {
  if (observation.client !== "claude") return { state: "unsupported" };
  if (events === undefined) return { state: "missing" };

  const candidates = selectCandidates(events, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS);
  if (candidates.length === 0) return { state: "no-candidates" };
  try {
    const summary = parseSummary(runModel(buildPrompt(observation, candidates)));
    if (summary === undefined || Object.values(summary.sections).some(containsObservationBlock)) {
      return { state: "failed" };
    }
    return { summary };
  } catch {
    return { state: "failed" };
  }
}

export function previewSummary(
  observation: Observation,
  events: readonly Event[],
  sessionId: string,
  checkout: string,
  runModel: RunModel,
): Summary | undefined {
  const { openedAt, closedAt } = observation;
  if (openedAt === undefined || closedAt === undefined) return undefined;

  const windowEvents = events.filter(({ at }) => at > openedAt && at < closedAt);
  if (windowEvents.some((event) => event.sessionId !== sessionId || event.cwd !== checkout)) return undefined;

  return summarizeWindow(observation, windowEvents, runModel).summary;
}
