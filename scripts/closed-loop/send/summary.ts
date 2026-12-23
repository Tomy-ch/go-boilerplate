import { selectCandidates } from "../candidates";
import type { Event } from "../events";
import type { Observation } from "../issue";
import { buildPrompt, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS, parseSummary, type Summary } from "../summarize";

export function previewSummary(
  observation: Observation,
  events: readonly Event[],
  sessionId: string,
  checkout: string,
  runModel: (prompt: string) => string,
): Summary | undefined {
  const { openedAt, closedAt } = observation;
  if (observation.client !== "claude" || openedAt === undefined || closedAt === undefined) return undefined;

  const windowEvents = events.filter(({ at }) => at > openedAt && at < closedAt);
  if (windowEvents.some((event) => event.sessionId !== sessionId || event.cwd !== checkout)) return undefined;

  const candidates = selectCandidates(windowEvents, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS);
  if (candidates.length === 0) return undefined;
  try {
    return parseSummary(runModel(buildPrompt(observation, candidates)));
  } catch {
    return undefined;
  }
}
