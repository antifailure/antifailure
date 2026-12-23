// What a program is telling somebody, read from what it printed. Every question
// here has two ways to be wrong, so each is tested on text it must not match.

import { saysFailure } from '../ui/words.ts';
import { ends, redact, strip } from './quote.ts';

export { strip };

const lines = (t: string) => t.split(/\r?\n/);

const TRACES: readonly (readonly [string, RegExp])[] = [
  ['Python', /Traceback \(most recent call last\):/],
  ['Node', /^.*(?:Error|Exception|Rejection)\b.*(?:\n.*){0,6}?\n\s+at (?:.+ \()?(?:file:\/\/|node:|\/|[A-Za-z]:\\|<anonymous>|async )?[^\n]*:\d+:\d+\)?\s*$/m],
  ['Node', /^node:(?:internal|events|fs|net)[^\n]*:\d+\s*$/m],
  ['Go', /^(?:panic: |fatal error: )[^\n]*(?:\n[^\n]*){0,6}?\ngoroutine \d+/m],
  ['Rust', /thread '[^']*'(?: \(\d+\))? panicked at /m],
  ['Java', /\bException in thread "[^"]*" [\w.$]+/m],
  ['.NET', /^Unhandled exception\. [\w.]+/m],
  ['Ruby', /^[^\s:]+\.rb:\d+:in [`'][^\n]+: [^\n]+\([\w:]+\)/m],
  ['PHP', /^(?:PHP )?Fatal error: +Uncaught /m],
  ['Perl', /^(?:Can't locate object method|Undefined subroutine) [^\n]+ at \S+ line \d+\.$/m],
];
/** stackTrace is the line that shows a program fell over, with its language. */
export function stackTrace(text: string): { readonly language: string; readonly line: string } | undefined {
  const t = strip(text);
  for (const [language, r] of TRACES) {
    const m = r.exec(t);
    if (!m) continue;
    const found = lines(m[0]);
    // Python and Node put what happened at an end of the trace, not at its top.
    const after = language === 'Python' ? lines(t.slice(m.index)).find((l) => /^[\w.]*(?:Error|Exception|Interrupt|Exit)\b/.test(l)) : undefined;
    return { language, line: (after ?? found.find((l) => /^\s*(?:Uncaught )?(?:[\w.]*(?:Error|Exception)(?::| \[|$)|panic: )/.test(l)) ?? found.find((l) => /Error|Exception|panic/.test(l)) ?? found[0]!).trim().slice(0, 200) };
  }
  return undefined;
}
export const FATAL_SIGNALS: ReadonlySet<string> = new Set(['SIGSEGV', 'SIGABRT', 'SIGBUS', 'SIGILL', 'SIGFPE', 'SIGTRAP', 'SIGSYS']);

const INTERNALS = [
  /\bCannot (?:read|set) propert(?:y|ies) of (?:undefined|null)\b[^\n]*/, /\b[\w.$]+ is not (?:a function|iterable|defined)(?=\s*$|[.)\n])/m,
  /\bUnexpected (?:token|end of JSON input)\b[^\n]*/, /\bis not valid JSON\b/, /'NoneType' object[^\n]*/, /^(?:.*: )?(?:KeyError|TypeError|ValueError|AttributeError|IndexError|ReferenceError|SyntaxError|RangeError)\b[^\n]*/m,
  /\bnil pointer dereference\b/, /\bJSONDecodeError\b|\bExpecting value: line \d+ column \d+/, /\[Errno -?\d+\][^\n]*/, /\bSQLITE_[A-Z]+\b[^\n]*/, /\bSQLSTATE\b[^\n]*/,
  /\binvalid literal for int\(\)[^\n]*/, /\bcould not convert string to float\b[^\n]*/, /\blist index out of range\b/, /\bindex out of range \[\d+\][^\n]*/,
];
/** internals is a message meant for the programmer that a person was given. */
export function internals(text: string): string | undefined {
  const t = strip(text);
  for (const r of INTERNALS) { const m = r.exec(t); if (m) return m[0].trim().slice(0, 200); }
  return undefined;
}

const RAW = [
  /\[object (?:Object|Promise|Undefined|Null)\]/, /\bInvalid Date\b/, /\bNaN\b(?!-)/,
  /(?:^|[:=|(\[$#"'\u2022-]\s?|\s{2})(?:undefined|None|null)(?=\s*(?:$|[|)\],;.%"']|\s{2}|\w+$))/m,
  /\b(?:[Aa]dded|[Cc]reated|[Ss]aved|[Hh]ello,?|[Hh]i,?|[Ww]elcome|[Oo]pened|[Ff]ound|[Uu]sing|[Ff]or|[Oo]f|[Tt]o|by|at) (?:undefined|None|null)\b/,
  /\bundefined (?:items?|notes?|tasks?|files?|results?|entries|rows?|of|\/)\b/,
  /(?<![\w%])%[sd](?![\w%])/, /\$\{[A-Za-z_][\w.]*\}/, /\{\{\s*[A-Za-z_][\w.]*\s*\}\}/, /(?<![\w{])\{[0-9]\}(?!\})/,
  /<(?:function|bound method|generator object|[\w.]+ object at 0x)[^>\n]*>?/,
];
/** rawValue is a value that was never filled in. `typed` is what the check
 *  itself gave the program, which may say any of these. */
export function rawValue(text: string, typed: readonly string[] = []): string | undefined {
  let t = strip(text);
  for (const s of typed) if (s) t = t.replaceAll(s, 'x');
  // JSON says null on purpose, and code says it because that is the code.
  if (parseJSON(t) !== undefined || lines(t).every((l) => !l.trim() || isJSON(l))) t = t.replace(/\bnull\b/g, 'x');
  t = t.replace(/("[^"\n]*"\s*:\s*)null\b/g, '$1x');
  for (const r of RAW) {
    const m = r.exec(t);
    if (m) return lines(t.slice(t.lastIndexOf('\n', m.index + (m[0].startsWith('\n') ? 1 : 0)) + 1))[0]!.trim().slice(0, 160) || m[0].trim();
  }
  return undefined;
}

const isJSON = (l: string) => { try { JSON.parse(l); return true; } catch { return false; } };
export function parseJSON(text: string): unknown {
  const t = text.trim();
  if (!/^[[{"]/.test(t)) return undefined;
  try { return JSON.parse(t) as unknown; } catch { /* Perhaps one object to a line. */ }
  try { const all = lines(t).filter((l) => l.trim()).map((l) => JSON.parse(l) as unknown); return all; } catch { return undefined; }
}

const ERROR_LINE = /^\s*(?:[\w./-]+: )?(?:\u2717|\u2716|\u274c|x|!|\[)?\s*(?:error|fatal|failed|failure|unknown|invalid|unrecogni[sz]ed|unsupported|usage error|no such|missing|cannot|can't|could not|couldn't|unable|not found)\b[^\n]*/i;
const NOT_ERROR = /\b(?:0|no|zero|without) (?:errors?|failures?|failed)\b|^\s*(?:failed|errors?|failures?|missing|invalid)\s*[:=|]?\s*(?:\d+|none|-)\s*$|^\s*(?:error|failed|missing|unknown|invalid)\s*(?:\s{2,}|\t|\|)/i;
/** saysError is the line that tells a person something went wrong. `usual` is
 *  what the program prints when nothing did, so a list with the word failed in
 *  it is not taken for a failure. */
export function saysError(text: string, usual = ''): string | undefined {
  const had = new Set(lines(strip(usual)).map((l) => l.trim()));
  for (const l of lines(strip(text))) {
    const line = l.trim();
    if (!line || had.has(line) || NOT_ERROR.test(line)) continue;
    // A line of help that describes an option says nothing happened.
    if (/^-{1,2}\w/.test(line)) continue;
    if (ERROR_LINE.test(line) || /\b(?:not found|does not exist|no such \w+|is not a (?:valid|known)|is required)\b/i.test(line)) return line.slice(0, 200);
  }
  return undefined;
}
/** admits is weaker: anything that tells a person it did not work. */
export function admits(text: string, usual = ''): boolean {
  if (saysError(text, usual)) return true;
  const had = new Set(lines(strip(usual)).map((l) => l.trim()));
  return saysFailure(lines(strip(text)).filter((l) => !had.has(l.trim())).join('\n')) || /\b(?:unreachable|refused|warning|problem|offline|cached|stale|HTTP 5\d\d|status 5\d\d|\(5\d\d\))/i.test(strip(text)) && !/\b(?:unreachable|refused|warning|problem|offline|cached|stale)\b/i.test(usual);
}

const esc = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const REJECT = /\b(?:unknown|unrecogni[sz]ed|unsupported|unexpected|illegal|bad|invalid|no such|not a valid|not recogni[sz]ed|doesn'?t exist|does not exist|not defined|no option|not an option|wasn't expected)\b/i;
/** rejectsOption is the line in which a program says it has no such option. A
 *  line that turns down the option's VALUE is the option working. */
export function rejectsOption(text: string, name: string): string | undefined {
  const at = new RegExp(`(?<![\\w-])${esc(name)}(?![\\w-])`);
  const bare = new RegExp(`(?:option|flag|argument|switch|parameter)[^\\n]{0,12}(?<![\\w-])-{0,2}${esc(name.replace(/^-+/, ''))}(?![\\w-])`, 'i');
  return lines(strip(text)).map((l) => l.trim()).find((l) => {
    if (!REJECT.test(l) || !(at.test(l) || bare.test(l))) return false;
    if (/\b(?:value|requires?|expects?|expected|must|needs?|missing|between|for (?:option )?['"`]?-)/i.test(l) && !/\b(?:unknown|unrecogni[sz]ed) (?:option|flag|argument|arguments|switch)\b/i.test(l)) return false;
    return !/^-/.test(l);
  })?.slice(0, 200);
}
export function rejectsCommand(text: string, name: string): string | undefined {
  const at = new RegExp(`(?<![\\w-])${esc(name)}(?![\\w-])`);
  return lines(strip(text)).map((l) => l.trim()).find((l) => at.test(l) && (REJECT.test(l) && /\b(?:command|subcommand|action|verb|choice|argument)\b/i.test(l) || new RegExp(`\\b(?:unknown|unrecogni[sz]ed):? ['"\`]?${esc(name)}(?![\\w-])`, 'i').test(l) || /\bis not a (?:valid |known )?\S* ?command\b/i.test(l)))?.slice(0, 200);
}

/** escapes are the codes meant for a screen, in output that is not on one. */
export function escapes(all: string): string | undefined {
  const text = ends(all);
  const m = /\u001b(?:\[[0-?]*[ -/]*[@-~]|\][^\u0007\u001b]*|[()][ -~]|[=>78cDEM])/.exec(text);
  if (m) return JSON.stringify(redact(m[0])).slice(1, -1).slice(0, 40);
  return (text.match(/\r(?!\n)/g)?.length ?? 0) >= 3 ? '\\r, a line drawn over itself' : undefined;
}
/** colours are colours only: bold and reverse are allowed without them. */
export function colours(all: string): string | undefined {
  const text = ends(all);
  for (const m of text.matchAll(/\u001b\[([0-9;:]*)m/g)) if (m[1]!.split(/[;:]/).some((n) => /^(?:3[0-8]|4[0-8]|9[0-7]|10[0-7])$/.test(n))) return JSON.stringify(m[0]).slice(1, -1);
  return undefined;
}

/** mangled is how a value in another language came back, when it came back
 *  damaged. Not coming back at all is a different question. */
export function mangled(sent: string, shown: string): string | undefined {
  const t = strip(shown);
  if (t.includes(sent)) return undefined;
  const line = (i: number) => lines(t.slice(t.lastIndexOf('\n', i) + 1))[0]!.trim().slice(0, 120);
  const bad = t.indexOf('\ufffd');
  if (bad >= 0) return line(bad);
  // Read as Latin 1, the way a program that forgot the encoding reads it.
  const latin = Buffer.from(sent, 'utf8').toString('latin1').replace(/[\u0080-\u009f\u00a0]/g, '');
  const at = latin.length > 3 ? t.replace(/[\u0080-\u009f\u00a0]/g, '').indexOf(latin.slice(0, 6)) : -1;
  if (at >= 0 && /[^\x00-\x7f]/.test(latin.slice(0, 6))) return line(Math.min(at, t.length - 1));
  // Letters replaced or dropped where the plain ones around them are still there.
  const plain = sent.split(/[^\x20-\x7e]+/).map((p) => p.trim()).filter((p) => p.length >= 2);
  if (plain.length >= 2) {
    const m = new RegExp(plain.map(esc).join('([^\\n]{0,40}?)')).exec(t);
    if (m && !/[^\x00-\x7f]/.test(m.slice(1).join(''))) return line(m.index);
  }
  return undefined;
}

/** Things that change from one run to the next without anything being different. */
const tidy = (t: string) => strip(t).split('\n').map((l) => l.trimEnd()).join('\n').trim();
/** steady is what two identical runs agree on: each line they differ in is
 *  taken out, by its place, so a clock or a random id decides nothing. */
export function steady(a: string, b: string): ReadonlySet<number> | undefined {
  const x = tidy(a).split('\n'); const y = tidy(b).split('\n');
  if (x.length !== y.length) return undefined;
  return new Set(x.flatMap((l, i) => (l === y[i] ? [] : [i])));
}
export function same(a: string, b: string, moving: ReadonlySet<number> = new Set()): boolean {
  const x = tidy(a).split('\n'); const y = tidy(b).split('\n');
  return x.length === y.length && x.every((l, i) => l === y[i] || moving.has(i));
}

const NOUNS = 'items|notes|tasks|files|entries|results|records|users|rows|matches|errors|warnings|minutes|hours|days|seconds|lines|words|messages|expenses|habits|books|orders|contacts|projects|changes|people|points|pages|tickets|events|todos|issues|jobs';
/** follows is a program that is meant to run on: a log, a monitor, a server. */
export const follows = (line: string): boolean => /(?:^|[\s/_-])(?:h?top|tail|watch|follow|serve|server|monitor|logs?|stream|listen|daemon|repl|shell|dev|live|less|more|man)(?=$|[\s._-])|(?:^|\s)-{1,2}(?:f|follow|watch|w)(?=$|\s)/i.test(line);

export function plural(text: string): string | undefined {
  return new RegExp(`(?<![\\w.,:/-])1 (?:${NOUNS})\\b(?!/)`, 'i').exec(strip(text))?.[0];
}

