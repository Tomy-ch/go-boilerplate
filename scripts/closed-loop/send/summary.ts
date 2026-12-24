import { selectCandidates, selectContext } from "../candidates";
import type { Event } from "../events";
import { containsObservationBlock, type Observation, type SummaryState } from "../issue";
import { buildPrompt, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS, parseSummary, type Summary } from "../summarize";
import { publishableSections } from "./publish";

export type Reading =
  | { readonly summary: Summary; readonly state?: never }
  | { readonly summary?: never; readonly state: SummaryState };

export function summarizeWindow(
  observation: Observation,
  events: readonly Event[] | undefined,
  runModel: (prompt: string) => string,
): Reading {
  if (observation.client !== "claude") return { state: "unsupported" };
  if (events === undefined) return { state: "missing" };

  const friction = selectCandidates(events, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS);
  const candidates = friction.length > 0
    ? friction : selectContext(events, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS);
  if (candidates.length === 0) return { state: "no-candidates" };
  try {
    const summary = parseSummary(runModel(buildPrompt(observation, candidates)));
    if (summary === undefined || Object.values(summary.sections).some(containsObservationBlock)) {
      return { state: "failed" };
    }
    const sections = publishableSections(summary.sections, candidates);
    return Object.keys(sections).length === 0 ? { state: "failed" } : { summary: { ...summary, sections } };
  } catch {
    return { state: "failed" };
  }
}
