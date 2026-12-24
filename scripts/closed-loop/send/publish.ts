import type { Candidate } from "../candidates";

const MIN_QUOTE = 10;
const MAX_QUOTE = 40;

const GITHUB_THREAD = /(?<![\w.-])(?:www\.)?github\.com(?=\/[\w.-]+\/[\w.-]+\/(?:issues|pull|discussions)\/\d)/gi;
const SHORT_REFERENCE = /(?<![\w./-])([\w-]+\/[\w.-]+)#(\d+)/g;
const MENTION = /(?<![\w/])@(?=[A-Za-z0-9])/g;
const FENCE_LINE = /^[ \t>]*(?:`{3,}|~{3,}).*$/gm;

function comparable(text: string): string {
  return text.replace(/https?:\/\/[\x21-\x7e]+/g, "").replace(/[\s>]+/g, "");
}

function quotes(section: string, excerpt: string): boolean {
  const length = Math.min(excerpt.length, MAX_QUOTE);
  if (length < MIN_QUOTE) return false;
  for (let start = 0; start + length <= excerpt.length; start += 1) {
    if (section.includes(excerpt.slice(start, start + length))) return true;
  }
  return false;
}

function neutralize(text: string): string {
  return text
    .replace(FENCE_LINE, "")
    .replaceAll("<!--", "&lt;!--")
    .replace(GITHUB_THREAD, "redirect.github.com")
    .replace(SHORT_REFERENCE, "https://redirect.github.com/$1/issues/$2")
    .replace(MENTION, "＠")
    .trim();
}

export function publishableSections(
  sections: Readonly<Record<string, string>>,
  candidates: readonly Candidate[],
): Record<string, string> {
  const excerpts = candidates.map(({ text }) => comparable(text));
  return Object.fromEntries(Object.entries(sections).flatMap(([name, text]) => {
    const compared = comparable(text);
    if (excerpts.some((excerpt) => quotes(compared, excerpt))) return [];
    const published = neutralize(text);
    return published === "" ? [] : [[name, published]];
  }));
}
