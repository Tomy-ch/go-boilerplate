import type { Observation } from "../issue";

type SendMode = { readonly mode: "send" | "dry-run"; readonly transcripts?: string };
type PreviewMode = { readonly mode: "preview"; readonly windowId: string; readonly sessionId: string };

const ID = /^[a-zA-Z0-9][a-zA-Z0-9_-]*$/;
const SKILL_NAME = /^[a-zA-Z0-9][a-zA-Z0-9_-]*$/;

function parsePreviewMode(args: readonly string[]): PreviewMode | undefined {
  const [, windowId, sessionId] = args;
  if (args.length !== 3 || !ID.test(windowId) || !ID.test(sessionId)) return undefined;
  return { mode: "preview", windowId, sessionId };
}

export function parseSendMode(args: readonly string[]): SendMode | PreviewMode | undefined {
  if (args[0] === "--preview-summary") return parsePreviewMode(args);

  let transcripts: string | undefined;
  let dryRun = false;
  let noSummary = false;
  for (let i = 0; i < args.length; i += 1) {
    const arg = args[i];
    if (arg === "--transcripts" && transcripts === undefined) {
      const value = args[i + 1];
      if (!value || value.startsWith("--")) return undefined;
      transcripts = value;
      i += 1;
    } else if (arg === "--dry-run" && !dryRun) {
      dryRun = true;
    } else if (arg === "--no-summary" && !noSummary) {
      noSummary = true;
    } else {
      return undefined;
    }
  }
  return { mode: dryRun ? "dry-run" : "send", transcripts };
}

export function publicSkillCounts(
  skills: Observation["skills"],
  declaredSkills: ReadonlySet<string>,
): Observation["skills"] {
  if (skills === undefined || declaredSkills.size === 0) return undefined;
  return Object.fromEntries(
    Object.entries(skills).filter(([name]) => SKILL_NAME.test(name) && declaredSkills.has(name)),
  );
}
