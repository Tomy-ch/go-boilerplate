import { looksSecret, type Candidate } from "../candidates";
import { SUMMARY_STATES } from "../issue";
import { FINDING_KINDS } from "../score";
import { MARK_ORDER } from "../windows";

const MIN_QUOTE = 10;
const MAX_QUOTE = 40;
const OMITTED_URL = "（URL 省略）";

const GITHUB_THREAD = /(?<![\w.-])(?:www\.)?github\.com(?=\/[\w.-]+\/[\w.-]+\/(?:issues|pull|discussions)\/\d)/gi;
const GITHUB_URL = /https?:\/\/(?:redirect\.)?github\.com\/[\w./#-]*/gi;
const OTHER_URL = /(?!https?:\/\/(?:redirect\.)?github\.com\/(?![\w./#-]*\?))\b[a-z][a-z0-9+.-]*:\/\/[^\s()<>`"'\u0080-\uffff]+/gi;
const SHORT_REFERENCE = /(?<![\w./-])([\w-]+\/[\w.-]+)#(\d+)(?![\w-])/g;
const FILE_EXTENSION = /\.(?:md|ya?ml|[jt]sx?|json|go|sh|sql)$/;
const MENTION = /(?<![A-Za-z0-9])@(?=[A-Za-z0-9])/g;
const FENCE_LINE = /^[ \t>]*(?:```|~~~).*/gm;
const HTML_BLOCK = /^([ \t>*+-]*)<(?=[A-Za-z/!?])/gm;
const FILE_PATH = /(?<![\w.-])[\w.-]+(?:\/[\w.-]+)+/g;

const KIND = `(?:${FINDING_KINDS.join("|")})`;
const MARK = `(?:${MARK_ORDER.join("|")})`;
const OBSERVATION_LINES: readonly RegExp[] = [
  /^(?:phases|skills):$/,
  /^window_id: [A-Za-z0-9][\w-]*$/,
  /^client: (?:claude|codex)$/,
  /^branch: [A-Za-z0-9][\w./-]*$/,
  /^(?:branch_state|pr_state): (?:missing|ambiguous)$/,
  /^(?:pr|parent_issue|opened_at|closed_at|sessions|prompts|tool_calls|tool_failures|interrupts|dropped_sections): \d+$/,
  new RegExp(`^summary_state: (?:${SUMMARY_STATES.join("|")})$`),
  new RegExp(`^model_kinds: (?:none|${KIND}(?:,${KIND})*)$`),
  new RegExp(`^  - \\{from: ${MARK}, to: ${MARK}, sec: -?\\d+\\}$`),
  /^ {2}[A-Za-z0-9][\w-]*: \d+$/,
];

// 鍵の検査は `pk-` などで始まる並びを鍵とみなす。英字だけの短い語と短い数字をつないだものだけを、枝やスキルの名前として外す。
const WORDED_NAME = /\b[spr]k(?:[-_](?:[a-z]{1,15}|\d{1,4}))+(?![\w-])/g;

/** 観測ブロックが決めた形の行だけででき、秘密情報らしき形を含まないか。1 行でも外れたら公開しない。 */
export function publishableObservation(block: string): boolean {
  const lines = block.split("\n");
  return lines[0] === "```yaml closed-loop" && lines.length > 2 && lines[lines.length - 1] === "```"
    && lines.slice(1, -1).every((line) => OBSERVATION_LINES.some((form) => form.test(line)))
    && !looksSecret(block.replace(WORDED_NAME, ""));
}

function neutralize(text: string): string {
  return text
    .replace(FENCE_LINE, "")
    .replaceAll("<!--", "&lt;!--")
    .replace(HTML_BLOCK, "$1&lt;")
    .replace(GITHUB_THREAD, "redirect.github.com")
    .replace(OTHER_URL, OMITTED_URL)
    .replace(SHORT_REFERENCE, (reference, repository: string, number: string) =>
      FILE_EXTENSION.test(repository) ? reference : `https://redirect.github.com/${repository}/issues/${number}`)
    .replace(MENTION, "＠")
    .trim();
}

function comparable(published: string): string {
  return published
    .replaceAll(OMITTED_URL, "")
    .replace(GITHUB_URL, "")
    .replace(FILE_PATH, "")
    .replace(/[\s>`]+/g, "");
}

function isProse(text: string): boolean {
  return /[^\x21-\x7e\s]/.test(text) || text.trim().split(/\s+/).length >= 5;
}

function quotes(section: string, excerpt: string): boolean {
  const compared = comparable(excerpt);
  const length = Math.min(compared.length, MAX_QUOTE);
  if (length < MIN_QUOTE || (length < MAX_QUOTE && !isProse(excerpt))) return false;
  for (let start = 0; start + length <= compared.length; start += 1) {
    if (section.includes(compared.slice(start, start + length))) return true;
  }
  return false;
}

export function publishableSections(
  sections: Readonly<Record<string, string>>,
  candidates: readonly Candidate[],
): Record<string, string> {
  const excerpts = candidates.map(({ text }) => neutralize(text));
  return Object.fromEntries(Object.entries(sections).flatMap(([name, text]) => {
    const published = neutralize(text);
    if (published === "" || looksSecret(published)) return [];
    const compared = comparable(published);
    return excerpts.some((excerpt) => quotes(compared, excerpt)) ? [] : [[name, published]];
  }));
}
