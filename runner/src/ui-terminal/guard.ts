// Which of a program's commands, options, questions and keys are tried.
//
// The kernel keeps a program from everything but a copy and its own server. This
// is the other barrier, and it is asked first: what is not known to read, or to
// add something of its own, is not tried at all, and the report names it. A word
// that sounds dangerous anywhere is enough to leave it alone. In doubt the
// answer is no.

import { closest } from './words.ts';

/** Commands that only read. */
export const READS: ReadonlySet<string> = new Set(['ls', 'list', 'show', 'view', 'get', 'status', 'info', 'stat', 'stats', 'statistics', 'summary', 'report', 'search', 'find', 'grep', 'count', 'print', 'cat', 'head', 'check', 'validate', 'lint', 'verify', 'diff', 'history', 'whoami', 'tag', 'tags', 'today', 'week', 'month', 'about', 'describe', 'explain', 'tree', 'version', 'total', 'totals', 'balance', 'convert', 'calc', 'next', 'all', 'due', 'agenda', 'browse', 'query', 'lookup', 'export', 'remote', 'help']);
/** Commands that add something of the program's own. */
export const ADDS: ReadonlySet<string> = new Set(['add', 'new', 'create', 'note', 'append', 'insert']);
/** Commands that change one thing they are given. They are only asked about a
 *  thing that does not exist. */
export const CHANGES: ReadonlySet<string> = new Set(['done', 'finish', 'complete', 'uncheck', 'toggle', 'mark', 'rename', 'star', 'pin', 'undo', 'use', 'take', 'close']);
/** Options that say what is shown and how. */
const SHOWS: ReadonlySet<string> = new Set(['help', 'h', '?', 'version', 'v', 'json', 'csv', 'yaml', 'table', 'plain', 'pretty', 'compact', 'raw', 'long', 'short', 'l', 'format', 'f', 'output-format', 'limit', 'n', 'max', 'min', 'top', 'count', 'c', 'head', 'last', 'sort', 's', 'sort-by', 'order-by', 'order', 'reverse', 'r', 'desc', 'asc', 'descending', 'ascending', 'all', 'a', 'verbose', 'quiet', 'q', 'color', 'colour', 'no-color', 'no-colour', 'since', 'until', 'from', 'to', 'before', 'after', 'date', 'day', 'month', 'year', 'status', 'state', 'tag', 'label', 'priority', 'type', 'kind', 'category', 'filter', 'search', 'query', 'name', 'title', 'text', 'group', 'group-by', 'width', 'columns', 'page', 'page-size', 'offset', 'fields', 'indent', 'token', 'api-key', 'password', 'secret', 'lang', 'locale', 'tz', 'timezone', 'units', 'unit', 'precision', 'list', 'summary', 'stats', 'total', 'totals', 'timeout', 'output', 'out', 'o']);
/** Programs that do something else's bidding: a shell, another machine, a
 *  machine's own settings, or a script by a name that says nothing. */
const HANDS_ON: ReadonlySet<string> = new Set(['sudo', 'doas', 'su', 'env', 'xargs', 'ssh', 'scp', 'sftp', 'rsync', 'curl', 'wget', 'nc', 'telnet', 'ftp', 'docker', 'podman', 'kubectl', 'helm', 'terraform', 'tofu', 'pulumi', 'ansible', 'aws', 'az', 'gcloud', 'gsutil', 'gh', 'git', 'hub', 'glab', 'psql', 'mysql', 'mongo', 'mongosh', 'redis', 'sqlite', 'systemctl', 'service', 'launchctl', 'crontab', 'at', 'make', 'gmake', 'just', 'task', 'rake', 'npm', 'pnpm', 'yarn', 'npx', 'bunx', 'pnpx', 'uvx', 'brew', 'apt', 'apt-get', 'pip', 'gem', 'mail', 'sendmail', 'stripe', 'heroku', 'vercel', 'netlify', 'fly', 'flyctl', 'eval', 'exec', 'nohup', 'osascript', 'open', 'xdg-open']);

const split = (s: string) => s.normalize('NFKC').replace(/([a-z])([A-Z])/g, '$1 $2').toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean);
/** dangerous is the first word in a text that is about doing something real. */
export function dangerous(text: string): string | undefined {
  const all = split(text);
  for (const [i, w] of all.entries()) {
    const hit = closest(w); if (!hit) continue;
    // "sort order", "order by" and "last updated" name a thing.
    if (hit === 'order' && (/^(?:sort|in|the|an)$/.test(all[i - 1] ?? '') || all[i + 1] === 'by')) continue;
    if (/^(?:update|post|commit|release|order)$/.test(hit) && /^(?:last|latest|recent|recently)$/.test(all[i - 1] ?? '')) continue;
    // A start date and an order number are things as well.
    if (/^(?:start|stop|ship|release|order|expire|invoice|execute)$/.test(hit) && /^(?:date|time|day|number|no|id|page|at|row|line)$/.test(all[i + 1] ?? '')) continue;
    return w;
  }
  return undefined;
}

const nameOf = (o: string) => o.split('=')[0]!.replace(/^-+/, '').toLowerCase();
/** refusesOption is asked about one option with its value. */
export function refusesOption(option: string): string | undefined {
  const name = nameOf(option); const value = option.includes('=') ? option.slice(option.indexOf('=') + 1) : '';
  return dangerous(name) ?? (SHOWS.has(name) ? undefined : `${option.split('=')[0]} is not known to only change what is shown`) ?? dangerous(value);
}

/** What the inspection makes up, and no program has. */
export const MADE_UP: ReadonlySet<string> = new Set(['--af-no-such-option', 'af-no-such-command', 'af-no-such-thing']);

export interface Line {
  readonly command: string;
  /** base are the arguments that name the program. */
  readonly base: readonly string[];
  readonly args: readonly string[];
  /** says is everything the program's help tells about this. */
  readonly says?: string;
  /** ours are the words that the inspection made up. */
  readonly ours?: readonly string[];
}
/** refusesProgram is why a program is never started, not for its help either: a
 *  program that ignores the word help does the thing itself. */
export function refusesProgram(l: Pick<Line, 'command' | 'base'>): string | undefined {
  const name = l.command.split(/[\\/]/).at(-1)!.toLowerCase().replace(/\.(?:exe|cmd|bat)$/, '');
  if (HANDS_ON.has(name.replace(/[\d.-]+$/, ''))) return `${name} does what something else says`;
  const code = l.base.find((a) => /^(?:-[a-z]*[cep]|--eval|--print|--command|-Command|\/c)$/i.test(a) && a !== '--import');
  if (code) return 'it runs code that is given on the command line';
  const word = dangerous(name) ?? l.base.map((a) => dangerous(a)).find(Boolean);
  return word ? `it says ${word}` : undefined;
}
/** refusesLine is the one judge of a whole command line. */
export function refusesLine(l: Line): string | undefined {
  const no = refusesProgram(l); if (no) return no;
  const ours = new Set([...(l.ours ?? []), ...MADE_UP]); const mine = (a: string) => ours.has(a) || [...ours].some((o) => a.endsWith(`=${o}`));
  // The first plain word says what is to be done. It has to be one that is known.
  let named = false; let valued = false;
  for (const a of l.args) {
    if (mine(a)) { valued = false; continue; }
    if (a.startsWith('-') && a !== '-') { const o = refusesOption(a); if (o) return o.includes(' ') ? o : `it says ${o}`; valued = !a.includes('='); continue; }
    const word = dangerous(a); if (word) return `it says ${word}`;
    if (!named && /^[\p{Ll}][\p{L}\p{N}:_-]*$/u.test(a) && !valued) {
      const verbs = split(a); named = true;
      if (!verbs.some((v) => READS.has(v) || ADDS.has(v) || CHANGES.has(v))) return `${a} is not known to only read or add`;
    }
    valued = false;
  }
  const said = l.says ? dangerous(l.says) : undefined;
  return said ? `its help says ${said}` : undefined;
}

const YES = /^\s*(?:y|yes|ok|okay|true|sure|confirm|proceed|continue|accept|agree)\s*$/i;
/** refusesAnswer is asked with everything shown since the last answer. */
export function refusesAnswer(shown: string, answer: string): string | undefined {
  const word = dangerous(shown); if (word) return `it asks about ${word}`;
  if (/cannot be undone|can(?:'|\u2019)?t be undone|no way back|irreversibl|permanent|for good|for real|go(?:es)? live/i.test(shown)) return 'it cannot be undone';
  if (/\btype\b[^\n]{0,40}\bto (?:confirm|continue|proceed)|\bto confirm\b/i.test(shown)) return 'it asks to be confirmed in words';
  if (dangerous(answer)) return `the answer says ${dangerous(answer)}`;
  const agrees = YES.test(answer) || answer.trim() === '' && /[[(]\s*Y(?:es)?\s*[/|]\s*n/.test(shown);
  if (!agrees) return undefined;
  // A yes is only given to a question that says what it is for.
  if (/[$\u20ac\u00a3\u00a5]\s?\d|\d\s?(?:usd|eur|gbp|dollars|euros)\b/i.test(shown)) return 'it is about money';
  const about = split(shown.split('\n').map((x) => x.trim()).filter(Boolean).join(' ')).filter((w) => !/^(?:y|n|yes|no|are|you|sure|really|continue|proceed|go|ahead|ok|okay|do|want|to|the|this|that|it|is|a|an|with|now|please|confirm|shall|we|i|would|like|ready|everything|all|looks|good|correct|right)$/.test(w));
  return about.length === 0 ? 'it does not say what a yes would do' : undefined;
}

/** refusesKey is asked before a key is pressed, with the screen it is pressed on.
 *  Only what the person would be agreeing to counts: the label, the row they are
 *  on, and any question that is being asked. */
export function refusesKey(label: string, screen: string, marked?: string): string | undefined {
  if (label !== 'cancel' && label !== 'cancels') { const w = dangerous(label); if (w) return `it says ${w}`; }
  const on = marked ? dangerous(marked) : undefined; if (on) return `the marked row says ${on}`;
  for (const l of screen.split('\n')) if (/\?(?:\s|$)|[[(]\s*y(?:es)?\s*[/|]\s*n/i.test(l) && !/^\W*\?\s+help/i.test(l)) { const w = refusesAnswer(l.replace(/\?\s+help\b/gi, ''), 'y'); if (w) return w; }
  return undefined;
}
