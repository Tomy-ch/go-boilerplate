import { renderCandidateComment, selectCandidates } from "../candidates";
import type { Event } from "../events";
import { needsCandidateComment, type ReadingGap } from "../summarize";

export function sendCandidateComment(
  pending: boolean | undefined,
  gap: ReadingGap,
  events: readonly Event[] | undefined,
  post: (body: string) => boolean,
): boolean | undefined {
  if (events === undefined || !needsCandidateComment(gap)) return pending;

  const candidates = selectCandidates(events);
  if (pending === true && candidates.length === 0) return true;

  return post(renderCandidateComment(candidates)) ? undefined : true;
}
