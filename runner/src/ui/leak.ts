// Text no person was meant to read: a value that never arrived, and the
// application's own internals. Pure, so both sides of every rule are tested on
// strings rather than on pages.

const ERROR_SHAPES: readonly RegExp[] = [
  // A response body printed as it came.
  /\{\s*"(?:error|errors|message|code|statusCode|detail)"\s*:[^\n]{0,120}/,
  /\bSQLSTATE\b[^\n]{0,80}/,
  /\b(?:relation|column|table|function) "[^"\n]{1,80}" does not exist/i,
  /\bduplicate key value violates unique constraint\b[^\n]{0,80}/i,
  /\bTraceback \(most recent call last\)/,
  /\bat (?:async )?(?:[\w$.<>\[\] ]+ \()?(?:\/|[A-Za-z]:\\|file:|webpack|node:)[^\s()]+:\d+:\d+/,
  /(?:\/[\w.-]+)+\.(?:[cm]?[jt]sx?|py|rb|go|java|php):\d+(?::\d+)?/,
  /\b(?:ECONNREFUSED|ECONNRESET|ETIMEDOUT|ENOTFOUND)\b[^\n]{0,60}/,
  /\bgoroutine \d+ \[/,
  /\bUncaught (?:\w+)?Error\b[^\n]{0,80}/,
  /\b(?:TypeError|ReferenceError|SyntaxError|NullPointerException|PrismaClient\w+Error): [^\n]{1,80}/,
];

/** rawErrorIn is the internal error a text shows, or undefined. */
export function rawErrorIn(text: string): string | undefined {
  for (const shape of ERROR_SHAPES) {
    const m = shape.exec(text);
    if (m) return m[0].trim().slice(0, 160);
  }
  return undefined;
}

/** placeholderIn is the unfilled value one text node shows, or undefined.
 *
 * undefined and null are ordinary words in prose about software, so they count
 * only where a value goes: alone, after a greeting, or after a colon or a
 * currency sign. */
export function placeholderIn(text: string): string | undefined {
  const t = text.trim();
  const sure = /\[object [A-Z]\w+\]|\{\{\s*[\w.]+\s*\}\}|\$\{[\w.]+\}|(?<![\w-])NaN(?![\w-])|\bInvalid Date\b/.exec(t);
  if (sure) return sure[0];
  // An escape that was escaped again, and arithmetic nobody rounded.
  const raw = /&(?:amp|lt|gt|quot|nbsp|#\d{2,5}|#x[0-9a-f]{2,5});/i.exec(t) ?? /(?<![\w.])\d+\.\d{7,}(?!\w)/.exec(t);
  if (raw) return raw[0];
  // Text saved in one alphabet and read in another: an apostrophe as three
  // letters, an accent as two, or the mark that stands for a lost letter.
  const garbled = /\u00e2\u20ac[\u2122\u0153\u009d\u00a6\u201c\u201d\u02dc\u00a2]|\u00c3[\u00a9\u00a8\u00bc\u00b6\u00a4\u00b1\u00a1\u00ad\u00b3\u00a7\u00a0]|\u00c2[\u00a3\u00a0\u00a9\u00b0\u00b7]|\ufffd/.exec(t);
  if (garbled) return garbled[0];
  if (/^(?:undefined|null)$/.test(t)) return t;
  const placed = /(?:^(?:hello|hi|hey|dear|welcome(?: back)?),? |: ?|[$\u20ac\u00a3] ?)(undefined|null)(?=$|[\s,.!%])/i.exec(t);
  // "the default: undefined is returned" is prose. A value ends the phrase.
  if (placed && /(?:undefined|null)(?:$|[,.!%]| ?(?:$|you\b))/.test(t.slice(placed.index))) return placed[1];
  return undefined;
}
