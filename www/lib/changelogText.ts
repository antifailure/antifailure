/**
 * Pure text-processing utilities for the public changelog.
 *
 * No imports from next or react. The only import is the Span type from
 * ./changelog, which is erased at build time, so there is no runtime cycle.
 */

import type { Span } from "./changelog";

/* -------------------------------------------------------------------------
 * Sentences
 * ---------------------------------------------------------------------- */

/**
 * Split raw markdown-ish text into sentences.
 *
 * A boundary is `.`, `!` or `?` followed by whitespace and then an uppercase
 * letter, digit, backtick, quote, `(` or a masked code span. Code spans are
 * masked before splitting, so a full stop inside backticks never splits, and
 * they are restored afterwards with a function replacement, so a `$&` or `$1`
 * inside a code span is kept as written. Abbreviations (`e.g.`, `i.e.`, `vs.`,
 * `etc.`) and version numbers such as `1.0.5` keep their full stops.
 *
 * Whitespace is normalized, so `splitSentences(x).join(" ")` equals x with its
 * whitespace collapsed. No sentence is empty.
 */
export function splitSentences(text: string): string[] {
  const normalized = text.replace(/[\s\x00]+/g, " ").trim();
  if (!normalized) return [];

  const codeSpans: string[] = [];
  let masked = normalized.replace(/`[^`]+`/g, (match) => {
    codeSpans.push(match);
    return `\x00C${codeSpans.length - 1}\x00`;
  });

  masked = masked.replace(/\b(?:e\.g\.|i\.e\.|vs\.|etc\.)(?=\s+[A-Z0-9`"'(\x00])/g, (m) =>
    m.replace(/\./g, "\x00D\x00"),
  );
  masked = masked.replace(/\b\d+\.\d+\.\d+(?=\s+[A-Z0-9`"'(\x00])/g, (m) =>
    m.replace(/\./g, "\x00D\x00"),
  );

  const parts: string[] = [];
  let last = 0;
  for (const match of masked.matchAll(/[.!?](?=\s+[A-Z0-9`"'(\x00])/g)) {
    const end = (match.index ?? 0) + 1;
    parts.push(masked.slice(last, end).trim());
    last = end;
  }
  parts.push(masked.slice(last).trim());

  const restore = (s: string): string =>
    s
      .replace(/\x00D\x00/g, ".")
      .replace(/\x00C(\d+)\x00/g, (_whole, index: string) => codeSpans[Number(index)]);

  return parts.map(restore).filter((s) => s.length > 0);
}

/**
 * Unconditional process patterns: a sentence matching any of these is always
 * internal, whatever else it says.
 */
const UNCONDITIONAL_PROCESS: RegExp[] = [
  /\b(?:written|typed|reviewed|verified|authored) by\b/i,
  /\bhand[- ]typed\b/i,
  /\bmutation[- ]check(?:s|ed)?\b/i,
  /\bsubagents?\b/i,
  /\bOpenCode\b/i,
  /\bNemotron\b/i,
  /\bbuild box\b/i,
  // Test tallies: "Suite 2695 passed", "suite of 2695 tests passed".
  /\bsuite\b[^.]{0,30}?\b\d+\b[^.]*?\bpassed\b/i,
  // Test tallies: "2695 passed", "2695 tests passed".
  /\b\d+\s+(?:tests?\s+)?passed\b/i,
  /\bpass(?:es|ed)?\s+on\s+the\s+build\s+box\b/i,
];

/** "by hand" only counts as process when the sentence also says work was done that way. */
const BY_HAND = /\bby hand\b/i;
const HAND_WORK =
  /\b(?:reviewed|fixed|typed|written|rewritten|checked|verified|corrected|patched|done|made|wrote)\b/i;

/** Rate limit and 429 words only count as process next to a tool name or a process cue. */
const RATE_OR_429 = /\b429\b|\brate[- ]limit(?:ed|s|ing)?\b/i;
const TOOL_NAMES = /\b(?:Haiku|Sonnet|Opus|Claude|OpenCode|Nemotron|NVIDIA|subagents?)\b/i;

/**
 * Process cues, without the 429 and rate limit words themselves. Those words
 * are the thing being tested, so they cannot also count as the cue.
 */
const PROCESS_CUE =
  /\b(?:written|typed|reviewed|verified|authored|drafted|wrote|generated|rewritten|returned|endpoint|session|subagent|by hand)\b/i;
const ANY_CUE = /\b(?:429|rate limit)\b/i;

/**
 * Vendor and model names. The product tests AI agents, so Claude and its
 * siblings are legitimate product words. They count as process only with a
 * process cue: "af init writes a CLAUDE.md that Claude Code reads." stays, and
 * "Written by Haiku" goes.
 */
const VENDOR_NAMES = /\b(?:Haiku|Sonnet|Opus|Claude|NVIDIA)\b/i;

/**
 * True when the sentence talks about who or what typed or reviewed the change,
 * or about tooling process. Case-insensitive.
 */
export function isProcessSentence(sentence: string): boolean {
  const s = sentence.trim();
  if (!s) return false;

  if (UNCONDITIONAL_PROCESS.some((pattern) => pattern.test(s))) return true;

  // "by hand" alone is ordinary ("edit the file by hand"); with a verb of
  // work done that way it is process ("reviewed by hand, fixed by hand").
  if (BY_HAND.test(s) && HAND_WORK.test(s)) return true;

  // "returns 429" is ordinary; "OpenCode on NVIDIA returned 429" is process.
  if (RATE_OR_429.test(s) && (TOOL_NAMES.test(s) || PROCESS_CUE.test(s))) return true;

  if (VENDOR_NAMES.test(s) && (PROCESS_CUE.test(s) || ANY_CUE.test(s))) return true;

  return false;
}

/**
 * Split into sentences, drop the process ones, rejoin with a single space.
 * Empty string if all dropped.
 */
export function withoutProcessSentences(text: string): string {
  return splitSentences(text)
    .filter((sentence) => !isProcessSentence(sentence))
    .join(" ");
}

/**
 * Group sentences into paragraphs of two or three sentences, once the text is
 * longer than `max`. Three at a time while more than four remain; with exactly
 * four left, two and two; otherwise whatever remains. A sentence is never cut,
 * and a paragraph of one sentence stays one paragraph.
 *
 * Examples: 7 sentences give 3, 2, 2; 10 give 3, 3, 2, 2; 3 give 3 (even if
 * over `max`); 2 give 2.
 */
export function splitLongParagraph(text: string, max = 320): string[] {
  if (text.length <= max) return [text];

  const sentences = splitSentences(text);
  if (sentences.length <= 1) return [text];

  const paragraphs: string[] = [];
  let i = 0;
  while (i < sentences.length) {
    const remaining = sentences.length - i;
    const take = remaining > 4 ? 3 : remaining === 4 ? 2 : remaining;
    paragraphs.push(sentences.slice(i, i + take).join(" "));
    i += take;
  }
  return paragraphs;
}

/* -------------------------------------------------------------------------
 * Identifiers
 * ---------------------------------------------------------------------- */

/** Commands of the af CLI. Whole words only. */
const COMMANDS = (
  "change chaos ci cron doctor down env eval explain explore fidelity github golden inbox " +
  "incident init insights invariants license load login logout logs mask mcp model net oracle " +
  "personas provider replay runner secret start status support test token traffic up update " +
  "version volume watch webhook whoami"
).split(" ");

/** Command and subcommand pairs. A pair is chipped whole; a bare command chips alone. */
const PAIRS = (
  "cron list|cron run|env extend|env list|env prune|env pull|env reap|eval run|github init|" +
  "golden gc|golden list|golden pull|golden refresh|golden verify|inbox get|inbox list|" +
  "inbox wait|incident import|incident inspect|incident list|incident save|license install|" +
  "license remove|license status|load compare|load run|load scenario|load smoke|load sql|" +
  "mask apply|mask crossstore|mask init|mask plan|mask preview|mask verify|model rm|model set|" +
  "model show|model test|net explain|net log|net policy|personas session|provider budget|" +
  "provider list|provider rm|provider set|replay inspect|replay recover|replay retire|" +
  "runner check|runner install|secret list|secret rm|secret set|support bundle|token create|" +
  "token list|token rm|traffic record|traffic show|volume record|volume show|webhook list|" +
  "webhook trigger"
).split("|");

/** Longest first, so a pair wins over the command it starts with. */
const AF_NAMES = [...PAIRS, ...COMMANDS].sort((a, b) => b.length - a.length).join("|");

/** A --flag token, with an optional =value of non-space characters. */
const FLAG = "--[a-z][a-z0-9]*(?:-[a-z0-9]+)*(?:=\\S+)?";

/**
 * `af <command>`, with an optional subcommand pair and any --flags that
 * follow it directly, one space each. The lookahead stops a longer word from
 * matching a shorter command ("af upgrade" is not "af up").
 */
const AF_CHIP = new RegExp(`\\baf (?:${AF_NAMES})(?: ${FLAG})*(?![\\w-])`, "g");

/** A --flag on its own. Not a spaced double hyphen, and not inside a word. */
const FLAG_CHIP = new RegExp(`(?<![\\w-])${FLAG}`, "g");

/** SCREAMING_SNAKE environment names. At least one underscore, so HTTP and TLS stay text. */
const ENV_CHIP = /\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+\b/g;

/** snake_case config keys. */
const SNAKE_CHIP = /\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b/g;

/** Dotted keys: two or more lowercase segments joined by full stops, underscores allowed. */
const DOTTED_CHIP = /(?<![\w./-])[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)+(?![\w/-])/g;

/** Last segments that mark a domain or a file, never a config key. */
const DOTTED_EXTENSIONS = new Set([
  "dev", "com", "org", "io", "md", "go", "ts", "tsx", "js", "mjs", "json", "yaml", "yml",
  "sh", "html", "css", "txt", "toml", "app", "ai", "net", "sum", "mod",
]);

/** First segments that are ordinary English in a sentence, such as "e.g" and "i.e". */
const SHORT_WORDS = new Set(["e", "i", "a", "etc", "vs"]);

/**
 * Whether a dotted token is a config key. A key with an underscore is always
 * one. Without an underscore, only two or three segments of letters qualify
 * (`process.env`), so a version or a sentence fragment does not.
 */
function isDottedKey(token: string): boolean {
  const segments = token.split(".");
  if (DOTTED_EXTENSIONS.has(segments[segments.length - 1])) return false;
  if (SHORT_WORDS.has(segments[0])) return false;
  if (token.includes("_")) return true;
  return segments.length <= 3 && segments.every((segment) => /^[a-z]{2,20}$/.test(segment));
}

/**
 * Every range in the text that should be chipped. All rules are collected
 * first, then ordered by start and by length, and any range that overlaps a
 * kept one is dropped. So a --flag inside an af chip, or a snake_case word
 * inside a dotted key, never makes a second chip.
 */
function identifierRanges(text: string): Array<{ start: number; end: number }> {
  const hits: Array<{ start: number; end: number }> = [];
  const add = (start: number, length: number) => hits.push({ start, end: start + length });

  for (const m of text.matchAll(AF_CHIP)) add(m.index ?? 0, m[0].length);
  for (const m of text.matchAll(FLAG_CHIP)) add(m.index ?? 0, m[0].length);
  for (const m of text.matchAll(ENV_CHIP)) add(m.index ?? 0, m[0].length);
  for (const m of text.matchAll(SNAKE_CHIP)) add(m.index ?? 0, m[0].length);
  for (const m of text.matchAll(DOTTED_CHIP)) {
    if (isDottedKey(m[0])) add(m.index ?? 0, m[0].length);
  }

  hits.sort((a, b) => a.start - b.start || b.end - a.end);
  const kept: Array<{ start: number; end: number }> = [];
  let keptEnd = 0;
  for (const hit of hits) {
    if (hit.start < keptEnd) continue;
    kept.push(hit);
    keptEnd = hit.end;
  }
  return kept;
}

/** One text string, split around its identifiers. */
function chipText(text: string): Span[] {
  if (!text) return [];
  const ranges = identifierRanges(text);
  const out: Span[] = [];
  let at = 0;
  for (const range of ranges) {
    if (range.start > at) out.push({ kind: "text", text: text.slice(at, range.start) });
    out.push({ kind: "code", text: text.slice(range.start, range.end) });
    at = range.end;
  }
  if (at < text.length) out.push({ kind: "text", text: text.slice(at) });
  return out;
}

/**
 * Walk text spans (also inside strong and em, recursively) and turn obvious
 * identifiers into code spans, splitting the text around them. Code and link
 * spans are never touched. The rules are conservative: each has false-positive
 * tests on ordinary prose.
 *
 * Chipped: `af <command>` (with a known subcommand pair and directly following
 * flags), --flags, SCREAMING_SNAKE env names, snake_case keys and dotted keys
 * such as `auth.site_url`. Not chipped: domains, file names, versions, `e.g`,
 * `i.e`, `HTTP`, `API`, a double hyphen set off by spaces, or a bare `af`.
 */
export function chipIdentifiers(spans: Span[]): Span[] {
  return spans.flatMap((span): Span[] => {
    if (span.kind === "text") return chipText(span.text);
    if (span.kind === "strong") return [{ kind: "strong", spans: chipIdentifiers(span.spans) }];
    if (span.kind === "em") return [{ kind: "em", spans: chipIdentifiers(span.spans) }];
    return [span];
  });
}

/* -------------------------------------------------------------------------
 * Headline
 * ---------------------------------------------------------------------- */

/** The plain words of a span tree, with its markup taken off. A link contributes its text. */
function plainText(spans: Span[]): string {
  return spans
    .map((span) => (span.kind === "strong" || span.kind === "em" ? plainText(span.spans) : span.text))
    .join("");
}

/**
 * Append a full stop to a headline that does not already end in `.`, `!`, `?`
 * (optionally followed by one closing quote, paren or bracket) or `:`.
 * A headline that ends in a code span gets the full stop as its own text span
 * after it. Returns a new array.
 */
export function endHeadline(spans: Span[]): Span[] {
  const text = plainText(spans).trimEnd();
  if (!text) return [...spans];
  if (/(?:[.!?]["')\]]?|:)$/.test(text)) return [...spans];

  const last = spans[spans.length - 1];
  if (last.kind === "text") {
    return [...spans.slice(0, -1), { kind: "text", text: `${last.text.trimEnd()}.` }];
  }
  return [...spans, { kind: "text", text: "." }];
}
