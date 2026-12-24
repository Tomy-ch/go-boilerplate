import { selectMaterial } from "../candidates";
import type { Client, Event } from "../events";
import { containsObservationBlock, type Observation, type SummaryState } from "../issue";
import { buildPrompt, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS, parseSummary, type Summary } from "../summarize";
import { publishableSections } from "./publish";

export type Reading =
  | { readonly summary: Summary; readonly dropped?: number; readonly state?: never }
  | { readonly summary?: never; readonly dropped?: never; readonly state: SummaryState };

export function summarizeWindow(
  observation: Observation,
  events: readonly Event[] | undefined,
  runModel: (prompt: string) => string,
  clients: ReadonlySet<Client>,
): Reading {
  const allowed: ReadonlySet<string> = clients;
  if (!allowed.has(observation.client)) return { state: "unsupported" };
  if (events === undefined) return { state: "missing" };

  const candidates = selectMaterial(events, LOCAL_CANDIDATE_LIMIT, LOCAL_EXCERPT_CHARS);
  if (candidates.length === 0) return { state: "no-candidates" };
  try {
    const summary = parseSummary(runModel(buildPrompt(observation, candidates)));
    if (summary === undefined || Object.values(summary.sections).some(containsObservationBlock)) {
      return { state: "failed" };
    }
    const sections = publishableSections(summary.sections, candidates);
    const kept = Object.keys(sections).length;
    if (kept === 0) return { state: "failed" };
    const dropped = Object.keys(summary.sections).length - kept;
    return { summary: { ...summary, sections }, dropped: dropped > 0 ? dropped : undefined };
  } catch {
    return { state: "failed" };
  }
}
