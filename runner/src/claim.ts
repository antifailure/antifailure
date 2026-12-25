// Whether a page says a sentence, without understanding either.
//
// Two thirds of the words used to be a pass, so "The order is shipped" passed on
// "Not shipped yet". The first repair kept lists of the words that turn a
// sentence round, and there was always one more: "Order shipped, if you paid",
// "Order shipped: cancelled", "Awaiting: order shipped". So this is the other way
// about, a short list of what counts and nothing besides:
//
// One whole line of the page, or one whole cell of a table, is the sentence and
// nothing else. A cell counts when the others in its row are empty or a plain
// yes. Anything more on the line, whatever it is, leaves the question open.

/** Words that carry nothing: "The order is shipped" is "Order shipped". Never
 *  one that changes a meaning, such as "to", "can" or "after". */
const SILENT = new Set([
  'the', 'a', 'an', 'is', 'are', 'was', 'were', 'be', 'been', 'has', 'have', 'your', 'my', 'our',
  'this', 'that', 'there', 'shown', 'visible', 'displayed', 'appears',
]);

/** "The page shows" in front of what it shows. */
const LEAD_IN =
  /^(?:(?:the|this) )?(?:page|screen|terminal|output|window|app) (?:shows?|says|displays|reads|lists) (?:that )?/;

/** A line that begins like this and says no more is a question without its mark. */
const ASKS = /^(?:is|are|was|were|has|have)$/;

/** The two answers a cell or a line can be by itself. Both lists are closed. */
const YES = new Set(['yes', 'true', 'on', 'ok', '✓', '✔', '✅', '☑']);
const NO = new Set(['no', 'false', 'off', 'not', 'never', '✗', '✘', '❌', '✕', '☐']);

/** The longest line that is read. Nobody writes a longer label, and a program
 *  can print sixteen megabytes without a line break. */
const LONG = 1_000;

/** says reports whether a line or a cell of the text is this sentence. One pass,
 *  a line at a time. */
export function says(sentence: string, text: string): boolean {
  const claim = words(folded(sentence).replace(LEAD_IN, ''));
  // One word is a label a page may show for any reason.
  if (claim.length < 2) return false;
  const wanted = claim.join(' ');
  let before = '';
  let held = false;
  for (const line of linesOf(text)) {
    const now = folded(line);
    if (now === '') continue;
    // A phone shows a label over its answer, so "No" on the next line, or "Not"
    // on the one above, is part of what is said.
    if (held && !NO.has(now)) return true;
    held = is(line, wanted) && !NO.has(before);
    before = now;
  }
  return held;
}

/** is reports whether one line, or one cell with nothing to say beside it, is
 *  the sentence. */
function is(line: string, wanted: string): boolean {
  const own = folded(line);
  if (!ASKS.test(own.split(' ', 1)[0]!) && words(own).join(' ') === wanted) return true;
  const cells = line.trim().split(/\t|\s{2,}/).map(folded);
  return cells.length > 1 && cells.some((cell, at) =>
    words(cell).join(' ') === wanted && cells.every((c, i) => i === at || c === '' || YES.has(c)));
}

/** folded makes one spelling of a text: compatible characters, small letters,
 *  single spaces, without characters nobody sees and without a full stop at the
 *  end. Every other mark stays, because a mark can be the answer. */
function folded(text: string): string {
  return text.normalize('NFKC').replace(/\p{Cf}/gu, '').toLowerCase().replace(/\s+/g, ' ').trim().replace(/(?<!\.)\.$/, '');
}

function words(text: string): string[] {
  return text.split(' ').filter((w) => w !== '' && !SILENT.has(w));
}

/** linesOf walks a text line by line without copying it, and leaves out the ones
 *  that are too long to be a label. */
function* linesOf(text: string): Generator<string> {
  for (let from = 0; from <= text.length;) {
    const at = text.indexOf('\n', from);
    const end = at < 0 ? text.length : at;
    if (end - from <= LONG) yield text.slice(from, end);
    from = end + 1;
  }
}

/** A number that names something: 12, #1042, INV-1987. Not 0, not a part, not a
 *  share. */
const NAMES_IT = /^(?=.*[1-9])#?[a-z]{0,5}-?\d+$/;

/** toQuote is a line of the page that says the sentence in so many words and
 *  names the thing by a number, so that a report can offer it. A line with any
 *  other word on it is never offered, because that word can be what denies it. */
export function toQuote(sentence: string, text: string): string | undefined {
  const claim = words(folded(sentence).replace(LEAD_IN, ''));
  if (claim.length < 1) return undefined;
  let before = '';
  let found: string | undefined;
  for (const line of linesOf(text)) {
    const now = folded(line);
    if (now === '') continue;
    if (found !== undefined && !NO.has(now)) return found;
    found = undefined;
    const said = words(now);
    const rest = said.filter((w) => !NAMES_IT.test(w));
    if (!NO.has(before) && !ASKS.test(now.split(' ', 1)[0]!) && !/\t|\s{2,}/.test(line.trim()) &&
      !line.includes('"') && rest.join(' ') === claim.join(' ')) found = line.trim();
    before = now;
  }
  return found;
}

/** closest is the line that has the most of a sentence's words, for a person to
 *  look at. It may well deny the sentence. */
export function closest(sentence: string, text: string): string | undefined {
  const claim = new Set(words(folded(sentence).replace(LEAD_IN, '')).filter((w) => w.length > 2));
  let best: string | undefined;
  let most = 0;
  for (const line of linesOf(text)) {
    if (line.length > 160) continue;
    const found = new Set(words(folded(line).replace(/[^\p{L}\p{N} ]/gu, ' ')).filter((w) => claim.has(w))).size;
    if (found > most) { most = found; best = line.replace(/\s+/g, ' ').trim(); }
  }
  return best;
}
