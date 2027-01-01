// Whether the target branch has the same defect.
//
// A change is held against what it did. On a page that already had defects, one
// changed comment used to be held against all of them. So what would block is
// looked for once more, in the application as it was before the change, by the
// check that met it: the same steps, the same screen, the same condition and the
// same patience, because it is the same code that looks.
//
// There are three answers. "seen" is a defect that was there before. "not seen"
// is one the target branch does not have: a page it does not have at all, or two
// looks that both stood on the page and met nothing. A look can miss what is
// there, so before the second kind stands, this change is looked at twice more in
// the same way. What shows there both times is new. What shows once is looked for
// twice more on the target branch. When it does not show there either, something that does
// not work is new. Something that only looks wrong is not called new for that, because a
// page that moves now and then does so on both sides.
// Everything else is "no answer", and nobody may read that as either.

import { fnv1a } from '../random.ts';
import { reduceURL } from '../observe.ts';
import { template, type Action, type FlowState } from './map.ts';
import { inBatches } from './sweep.ts';
import type { Condition, UIKind, UIObservation } from './types.ts';

/** Origin is which check met something, with all it takes to make that check
 *  again somewhere else. */
export type Origin =
  | { readonly by: 'check'; readonly check: string; readonly state: FlowState }
  | { readonly by: 'map'; readonly state: FlowState; readonly action: Action }
  | { readonly by: 'user'; readonly user: number; readonly starts: readonly string[]; readonly steps: number }
  | { readonly by: 'walk'; readonly from: FlowState; readonly steps: readonly { readonly action: Action; readonly to: string }[]; readonly known: readonly string[] }
  | { readonly by: 'outage'; readonly states: readonly FlowState[] }
  | { readonly by: 'exit'; readonly state: FlowState; readonly name: string };

/** Met is one time that something was met. */
export interface Met { readonly o: UIObservation; readonly viewport?: string; readonly condition?: Condition; readonly origin?: Origin;
  /** screen is what one person of the crowd held, which the report counts by itself. */
  readonly screen?: string }

/** Sight is one way a finding showed itself: on one screen, in one wording. */
interface Sight { readonly viewport: string; readonly says: string; readonly parts: readonly string[]; /** size is how bad it is, where that can be measured. */ readonly size: readonly number[]; /** places is from how many places in the code it came, or how often one page shows it. */ readonly places: number; /** lists is that number with the rows of a list as one. */ readonly lists: number; readonly from: readonly Origin[] }
/** Ask is a finding as a question. It holds raw addresses and names, so it goes
 *  from the runner to the engine and back and is never written down. */
export interface Ask { readonly at: string; readonly kind: string; readonly page: string; readonly address?: string; readonly condition: string; readonly control: string; readonly sights: readonly Sight[] }
export type Verdict = 'seen' | 'not seen' | 'no answer';
/** Aside is set on a finding nobody asked about to its end, because another one already
 *  holds the change back. */
export type Aside = 'another is new';
export interface Answer { readonly key: string; readonly answer: Verdict; readonly why: string; readonly aside?: Aside }

/** same is the text of an error as it reads in two builds of one application: without the
 *  address of the server, the numbers, the hash in the name of a file and the
 *  letters a minifier calls things. */
export function same(s: string): string {
  return s.replace(/https?:\/\/[^\s/)"']+/g, '').replace(/[0-9a-f]{8}-[0-9a-f-]{27}/gi, '#')
    .replace(/([-._/])(?=[\w-]*[\dA-Z])[\w-]{8,}(?=(?:\.\w+)?\.(?:js|mjs|css)\b)/g, '$1#')
    .replace(/\bat (?:new )?[\w$]{1,3} \(/g, 'at _ (')
    .replace(/(?<![\w$'"])[A-Za-z_$][\w$]?(?=\.[\w$]|\[|\(| is not (?:defined|a )|\?\.)/g, '_')
    .replace(/_r_\w+?_|:r\w+:|radix-[\w:-]+/g, '#').replace(/[\w-]*\d[\w-]*/g, '#').replace(/:nth-of-type\(#\)/g, '').replace(/\s+/g, ' ').trim();
}

/** ERRORS are the kinds whose control is the text of an error, and REQUESTS those whose
 *  control is a request. Every other control is a name that somebody reads, and there
 *  "90d" and "30d" are two buttons. */
const ERRORS: ReadonlySet<string> = new Set(['uncaught_error', 'hydration_mismatch', 'raw_error']);
/** THROWN are the errors that come from a place in the code. */
export const THROWN: ReadonlySet<string> = new Set(['uncaught_error', 'hydration_mismatch']);
/** NUMBERED is a number that names what went wrong. A 404 is another error than a 500, while
 *  the number of an order is only which one it was. */
const NUMBERED = /\b(?:HTTP|status|error|code)\b[\s:=#(]*(?:code\b[\s:=#(]*)?\d+|\([45]\d{2}\)/gi;
/** oneError is equal for two pages that have one error: the same words with the numbers and
 *  ids left out, thrown at the same place and reached the same way. It is undefined for one
 *  whose place is not known each time, because the same words alone are not the same error. */
export function oneError(all: readonly Met[], seed: string): string | undefined {
  const { o, condition } = all[0]!; const spots = all.map((m) => m.o.spot);
  if (!THROWN.has(o.kind) || spots.includes(undefined)) return undefined;
  return hash(seed, JSON.stringify([o.kind, condition ?? '', same(o.control ?? ''), o.control?.match(NUMBERED) ?? [], [...new Set(spots)].sort()]));
}
const REQUESTS: ReadonlySet<string> = new Set(['server_error', 'request_storm']);
/** file is the address of a file without the server and the hash of what is in it. */
const file = (s: string): string => s.replace(/https?:\/\/[^\s/)"']+/g, '').replace(/([-._/])(?:(?=\w*[a-f])(?=\w*\d)[0-9a-f]{8,}|(?=\w+[A-Z])(?=\w*[a-z])\w{8,})(?=[-./])/g, '$1#');
/** sent is a request without the ids in its path. */
const sent = (s: string): string => s.replace(/\/\S*/, (path) => template(path));
const called = (kind: string, control: string | undefined): string => (kind === 'page_overflow' ? '' : ERRORS.has(kind) ? same(control ?? '') : REQUESTS.has(kind) ? sent(control ?? '') : kind === 'script_failed' ? file(control ?? '') : (control ?? '').trim());
/** told is a sentence of ours: what it quotes stays as it is, and the numbers go. */
const told = (s: string): string => s.split(/("[^"]*")/).map((x, i) => (i % 2 ? x : same(x))).join(' ');
/** partOf is one part: its name as it is, and its place without the numbers. */
const partOf = (p: string): string => { const [name, ...place] = p.split('\n'); return p.startsWith('rows ') ? same(name!) : `${name}\n${same(place.join(' '))}`; };

/** within is a part and, for the rows of a list, each of them by its name. A list that had
 *  the fault had it in the one row that is left. */
const within = (p: string): string[] => { const [rows, ...names] = p.split('\n'); return p.startsWith('rows ') ? [p, ...names.map((n) => `${n}\n${rows!.slice(5).replace(/(?: and more)+$/, '')}`)] : [p]; };
/** alikeOnPage is what two findings of one look have in common when they are one fault twice. */
export const alikeOnPage = (o: UIObservation): string => `${o.kind}|${called(o.kind, o.control)}|${says(o)}`;

/** SIZES is how bad a finding is, for the kinds that can get worse and stay the same
 *  finding. Pixels are pixels. The others are scaled so that SLACK is little there too. */
const SIZES: Partial<Record<UIKind, (n: UIObservation['measured']) => readonly unknown[]>> = {
  page_overflow: (n) => [Number(n['pageWidth']) - Number(n['windowWidth'])], text_clipped: (n) => [n['hiddenPx']], text_overlap: (n) => [n['widthPx'], n['heightPx']],
  layout_shift: (n) => [Number(n['shift']) * 100], double_submit: (n) => [Number(n['times']) * 10], low_contrast: (n) => [(21 - Number(n['ratio'])) * 100],
};
const sizeOf = (o: UIObservation): number[] => (SIZES[o.kind]?.(o.measured) ?? []).map((x) => Number(x) || 0);
/** SLACK is how much worse the change may be and still have the old defect. Two builds
 *  of one page differ by the width of a word or of a font, which is a few pixels. A
 *  quarter more is a page that a person would call broken in the same way. */
const SLACK = { px: 8, share: 1.25 };
const asBad = (kind: string, now: readonly number[], was: readonly number[]): boolean => now.every((x, i) => x <= Math.max((was[i] ?? 0) + SLACK.px, kind === 'low_contrast' ? 0 : (was[i] ?? 0) * SLACK.share));

/** wholePage are the kinds that say something of the page, whatever is named. */
const wholePage = (kind: string): boolean => kind === 'blank_page';

/** SAMPLES are the kinds that name one thing of many. Which one is chance, and all
 *  of them are in the parts. */
const SAMPLES: ReadonlySet<string> = new Set(['gone_on_phone', 'low_contrast', 'hidden_until_hover', 'mouse_only']);
const sample = (kind: string, parts: readonly string[] | undefined): boolean => SAMPLES.has(kind) && (parts?.length ?? 0) > 0;

/** says is the finding in words that are the same in both builds. Another error
 *  text, another thing in the way or another request is another defect. */
export function says(o: UIObservation): string {
  // One finding for the page, and what was pressed to empty it is a way of its own.
  if (wholePage(o.kind)) return o.control === undefined ? 'opening' : `pressing ${o.control}`;
  if (sample(o.kind, o.parts)) return '';
  const { request, element, source, status } = o.measured;
  let detail = o.detail;
  // What is quoted there is the first of the parts, and they are compared one by one.
  // The widest element is called by its text, and rows change places. How far the page
  // sticks out is compared instead.
  if (o.parts?.length || o.kind === 'page_overflow') detail = detail.replace(/".*"/s, '');
  // Which of the requests of a page that is opened failed first is chance. A
  // press sends one thing, and then it matters which.
  if (typeof request === 'string' && !o.control) detail = detail.replaceAll(request, '');
  return [ERRORS.has(o.kind) ? same(detail) : told(detail), o.control && request ? sent(String(request)) : '', same(String(element ?? '')), file(String(source ?? '')), status ?? ''].join('|');
}

const screenOf = (m: Met): string => m.screen ?? m.viewport ?? '';
const hash = (seed: string, s: string): string => fnv1a(`${seed}|${s}`).toString(36) + fnv1a(`${s}|${seed}`).toString(36);

/** question is everything that was met of one finding, so that it can be looked
 *  for again. A person of the crowd and a walk are only asked about when no check
 *  met it, unless the same script also threw during the interaction. */
export function question(all: readonly Met[], at: string, seed: string): Ask | undefined {
  const worst = all.filter((m) => m.o.severity === 'defect');
  const plain = worst.filter((m) => m.origin && m.origin.by !== 'user' && m.origin.by !== 'walk');
  const shared = plain.length > 0 && oneError(worst, seed) !== undefined;
  const use = plain.length > 0 && !shared ? plain : worst.filter((m) => m.origin);
  const first = use[0]; if (!first) return undefined;
  const by = new Map<string, { viewport: string; says: string; parts: Set<string>; size: number[]; places: Set<string>; times: number; lists: number; from: Origin[] }>();
  for (const m of use) {
    const [viewport, words] = [screenOf(m), hash(seed, says(m.o))];
    const key = JSON.stringify([viewport, words, shared ? m.origin!.by : '']);
    const s = by.get(key) ?? { viewport, says: words, parts: new Set<string>(), size: [], places: new Set<string>(), times: 0, lists: 0, from: [] };
    for (const p of m.o.parts ?? []) s.parts.add(hash(seed, partOf(p)));
    s.size = sizeOf(m.o).map((x, i) => Math.max(x, s.size[i] ?? 0));
    // Whatever shows another place is asked too, or the place would not show again. Two
    // looks at one page show the same things, so there the most in one look counts.
    const fresh = (m.o.place !== undefined && !s.places.has(m.o.place)) || (m.o.many?.times ?? 0) > s.times;
    if (m.o.place !== undefined) s.places.add(m.o.place);
    s.times = Math.max(s.times, m.o.many?.times ?? 0); s.lists = Math.max(s.lists, m.o.many?.lists ?? 0);
    if (s.from.length < 3 || fresh) s.from.push(m.origin!);
    by.set(key, s);
  }
  const exact = THROWN.has(first.o.kind) && use.some((m) => m.origin?.by === 'user');
  return { at, kind: first.o.kind, page: template(first.o.url), ...(exact ? { address: reduceURL(first.o.url, []) } : {}), condition: first.condition ?? '', control: first.o.control ?? '', sights: [...by.values()].map(({ times, ...s }) => ({ ...s, parts: [...s.parts].sort(), places: Math.max(s.places.size, times) })) };
}

/** partsOf is what has to be there one by one. A finding that stands for itself has
 *  one part, which is itself, and one more for each further place in the code that
 *  throws the same error. Which place is which nobody can say of two builds, because
 *  every line of a minified file moves. How many there are can be compared. The same goes
 *  for a word or a control that one page shows more than once. */
const partsOf = (sight: Sight): readonly string[] => (sight.parts.length > 0 ? sight.parts : count(sight.places));
const count = (n: number): string[] => Array.from({ length: Math.max(1, n) }, (_, i) => (i ? `place ${i + 1}` : ''));

/** present is which parts of the finding asked about are in what was met, and
 *  nothing when the finding is not there at all. Something mild does not excuse
 *  something that breaks, and a page with one more faint text than before has a new
 *  one. names are the parts in words. */
export function present(ask: Ask, sight: Sight, met: readonly Met[], seed: string, names?: Map<string, string>): Set<string> | undefined {
  const like = alike(ask, sight, met, seed);
  if (like.length === 0) return undefined;
  if (sight.parts.length === 0) return new Set(partsOf(sight).slice(0, placesOf(sight, like).size));
  const had = new Map(like.flatMap((m) => (m.o.parts ?? []).flatMap(within).map((p) => [hash(seed, partOf(p)), p] as const)));
  for (const p of sight.parts) if (had.has(p)) names?.set(p, inWords(had.get(p)!));
  return new Set(sight.parts.filter((p) => had.has(p)));
}

/** placesOf is each place in the code of one build that these came from, and otherwise one
 *  for each time that one page showed it. A page where every row of a list had it has it
 *  as often as the change does, unless the change has it in another list as well. */
function placesOf(sight: Sight, like: readonly Met[]): Set<string> {
  const all = like.flatMap((m) => m.o.place ?? []); if (all.length > 0) return new Set(all);
  const many = like.flatMap((m) => m.o.many ?? []);
  return new Set(count(many.some((x) => x.whole && x.lists >= sight.lists) ? sight.places : Math.max(1, ...many.map((x) => x.times))));
}

/** alike is what was met of the same finding, whichever parts of it. */
function alike(ask: Ask, sight: Sight, met: readonly Met[], seed: string): Met[] {
  return met.filter((m) => m.o.severity === 'defect' && m.o.kind === ask.kind && template(m.o.url) === ask.page && (m.condition ?? '') === ask.condition
    && (ask.address === undefined || reduceURL(m.o.url, []) === ask.address)
    && (!THROWN.has(ask.kind) || m.o.control?.match(NUMBERED)?.join('|') === ask.control.match(NUMBERED)?.join('|'))
    && screenOf(m) === sight.viewport && (wholePage(ask.kind) || sample(ask.kind, sight.parts) || called(ask.kind, m.o.control) === called(ask.kind, ask.control)) && hash(seed, says(m.o)) === sight.says && asBad(ask.kind, sight.size, sizeOf(m.o)));
}

function inWords(part: string): string {
  const [top, one] = part.split('\n'); if (one && part.startsWith('rows ')) return `"${one.slice(0, 80)}" and the rest of its list`;
  const first = top!.slice(0, 80);
  return /^["/]/.test(first) ? first : `"${first}"`;
}

/** shows is whether the whole of a finding is in what was met. */
export const shows = (ask: Ask, sight: Sight, met: readonly Met[], seed: string): boolean => present(ask, sight, met, seed)?.size === partsOf(sight).length;

/** moved is a question with every address on the server that is asked now. */
export function moved<T extends { readonly at: string }>(ask: T, to: string): T {
  const [from, now] = [new URL(ask.at).origin, new URL(to).origin];
  const go = (v: unknown): unknown => {
    if (typeof v === 'string') return v === from || v.startsWith(`${from}/`) || v.startsWith(`${from}?`) || v.startsWith(`${from}#`) ? now + v.slice(from.length) : v;
    if (Array.isArray(v)) return v.map(go);
    return v && typeof v === 'object' ? Object.fromEntries(Object.entries(v).map(([k, x]) => [k, go(x)])) : v;
  };
  return go(ask) as T;
}

/** Standing is whether the place a check begins at is there on the target branch. */
export type Standing = 'there' | 'absent' | 'unknown';
export interface Looked { readonly met: readonly Met[]; readonly visited?: ReadonlySet<string>; /** whole is false when the check could not be made to its end. */ readonly whole: boolean }
// One simulated visit can answer several questions, but only on pages it reached.
const reached = (ask: Ask, visited: Looked['visited']) => !visited || ask.address === undefined || visited.has(ask.address);
/** Asked is a set of questions and where to look. */
export interface Asked {
  readonly asks: readonly { readonly key: string; readonly ask: Ask; /** looks is whether it only looks wrong. */ readonly looks?: boolean }[];
  readonly seed: string;
  readonly atOnce: number;
  /** until is when the last answer has to be there. */
  readonly until: number;
  readonly look: (o: Origin, about: readonly Ask[]) => Promise<Looked>;
  readonly standing: (o: Origin) => Promise<Standing>;
}
/** Want is one sight to look for on this change again, and which parts of it. */
export interface Want { readonly i: number; readonly s: number; readonly parts: readonly string[] }
/** Twice is what two more looks at this change showed of a sight: the parts that were
 *  there, or null for a look that could not be made. names are the parts in words. */
export interface Twice { readonly looks: readonly (readonly string[] | null)[]; readonly names: Readonly<Record<string, string>> }
export interface AskRun extends Asked {
  /** again looks at this change twice more, by the same checks, within ms. */
  readonly again: (wants: readonly Want[], ms: number) => Promise<readonly (Twice | undefined)[]>;
}

/** WAITING is how long an outage takes, which is kept back for the ones that need it. */
const WAITING = 55_000;
/** TOGETHER is how many sights are looked at again on this change in one go. The
 *  first new one ends the questions, so not all of them are asked at once. */
const TOGETHER = 6;
/** CHANCE are the kinds that a page under load can show once and never again. Once on
 *  the target branch does not say that it was there before. */
const CHANCE: ReadonlySet<string> = new Set(['server_error', 'script_failed', 'uncaught_error', 'broken_image']);
/** LEAST is a time in which this change cannot be looked at again. */
const LEAST = 10_000;

interface Job { readonly origin: Origin; readonly about: { readonly i: number; readonly s: number }[] }
/** isLast are the checks that take the application away from the others. */
const isLast = (o: Origin): boolean => o.by === 'outage' || o.by === 'exit';

/** jobsOf is each check once, with every sight it is asked about. */
function jobsOf<T>(asks: Asked['asks'], more: () => T): { readonly jobs: (Job & T)[]; readonly of: (i: number, s: number) => (Job & T)[] } {
  const jobs = new Map<string, Job & T>();
  const of = asks.map(({ ask }, i) => ask.sights.map((sight, s) => [...new Map(sight.from.map((o) => [JSON.stringify(o), o]))].map(([key, origin]) => {
    const j = jobs.get(key) ?? { origin, about: [], ...more() };
    j.about.push({ i, s }); jobs.set(key, j);
    return j;
  })));
  return { jobs: [...jobs.values()], of: (i, s) => of[i]![s]! };
}

export async function askAll(r: AskRun): Promise<Answer[]> {
  interface On { tries: number; whole: Looked['visited'][]; absent: boolean; late: boolean; stopped: boolean }
  const { jobs, of } = jobsOf<On>(r.asks, () => ({ tries: 0, whole: [], absent: false, late: false, stopped: false }));
  const complete = (j: On, i: number) => j.whole.filter((visited) => reached(r.asks[i]!.ask, visited)).length;
  /** had is what the target branch has of it, once what it showed a single time where
   *  that is not enough, and met whether it was there at all. few are the lists of which it
   *  has a row or some, and too few to be named as a list. */
  interface State { readonly had: Set<string>; readonly few: Set<string>; readonly once: Map<string, boolean>; met: boolean; asked: boolean; again: Twice | undefined; late: boolean; stopped: boolean }
  const states = r.asks.map(({ ask }) => ask.sights.map((): State => ({ had: new Set(), few: new Set(), once: new Map(), met: false, asked: false, again: undefined, late: false, stopped: false })));
  /** lost is what the target branch lacks. Its places in the code are told apart by name
   *  and compared by number, so had holds the places it showed. */
  const lost = (i: number, s: number) => { const [sight, { had }] = [r.asks[i]!.ask.sights[s]!, states[i]![s]!]; return sight.parts.length > 0 ? sight.parts.filter((p) => !had.has(p)) : partsOf(sight).slice(had.size); };
  const half = (i: number, s: number) => { const { had, once } = states[i]![s]!; return lost(i, s).length > 0 && [...once.keys()].some((p) => !had.has(p)); };
  const looked = (i: number, s: number, times: number) => of(i, s).every((j) => j.absent || complete(j, i) >= times);
  /** times is how often each part the target branch lacks showed on this change. */
  const times = (i: number, s: number, again: Twice) => lost(i, s).map((p) => again.looks.filter((l) => l?.includes(p)).length);
  type Stands = 'seen' | 'absent' | 'new' | 'once' | 'gone' | 'unlike' | 'open';
  const stands = (i: number, s: number): Stands => {
    if (lost(i, s).length === 0) return 'seen';
    const mine = of(i, s);
    if (mine.length > 0 && mine.every((j) => j.absent)) return 'absent';
    const { again, asked } = states[i]![s]!;
    if (mine.length === 0 || !looked(i, s, 2)) return 'open';
    if (!again) return asked ? 'unlike' : 'open';
    if (again.looks.length < 2 || again.looks.includes(null)) return 'unlike';
    const shown = times(i, s, again);
    if (shown.every((n) => n === 0)) return 'gone';
    // How many rows a list has is its data, and what a person did before.
    if (lost(i, s).every((p, n) => shown[n] === 0 || states[i]![s]!.few.has(p))) return 'unlike';
    const both = shown.some((n) => n >= 2);
    if (both && !half(i, s)) return 'new';
    return !looked(i, s, 4) ? 'open' : r.asks[i]!.looks && !both ? 'once' : 'new';
  };
  const isNew = (i: number, s: number) => ['absent', 'new'].includes(stands(i, s));
  const verdict = (i: number): Verdict => { const all = r.asks[i]!.ask.sights.map((_, s) => s); return all.length > 0 && all.every((s) => stands(i, s) === 'seen') ? 'seen' : all.some((s) => isNew(i, s)) ? 'not seen' : 'no answer'; };
  // One new defect is enough to hold the change back, so nothing more is asked.
  const settled = () => r.asks.some((_, i) => verdict(i) === 'not seen');
  /** needs is how many whole looks at the target branch a sight takes: two, and two
   *  more when it showed only once on either side. */
  const needs = (i: number, s: number) => { const { again } = states[i]![s]!; return again && !again.looks.includes(null) && (half(i, s) || times(i, s, again).some((n) => n === 1)) ? 4 : 2; };
  const open = (j: Job & On) => !j.absent && j.about.some(({ i, s }) => stands(i, s) === 'open' && complete(j, i) < needs(i, s) && j.tries <= needs(i, s));
  const run = async (j: Job & On, until: number) => {
    if (!open(j)) return;
    if (Date.now() > until) { j.late = true; return; }
    if (settled()) { j.stopped = true; return; }
    j.tries++;
    const got = await before(until, r.look(j.origin, [...new Set(j.about.map((a) => a.i))].map((i) => r.asks[i]!.ask)));
    for (const { i, s } of j.about) {
      const { ask } = r.asks[i]!; const sight = ask.sights[s]!;
      const like = got ? alike(ask, sight, got.met, r.seed) : [];
      if (like.length === 0) continue;
      const there = sight.parts.length > 0 ? present(ask, sight, like, r.seed)! : placesOf(sight, like);
      const x = states[i]![s]!; x.met = true;
      for (const p of like.flatMap((m) => m.o.parts ?? [])) { const [, at] = p.split('\n'); if (at && !p.startsWith('rows ')) x.few.add(hash(r.seed, partOf(`rows ${at}`))); }
      // Only the first look is made in company. One of the two has to be a calm one.
      const calmly = j.tries > 1 || isLast(j.origin);
      for (const p of there) { if (!CHANCE.has(ask.kind) || (x.once.has(p) && (calmly || x.once.get(p)))) x.had.add(p); else x.once.set(p, calmly); }
    }
    if (j.about.every(({ i, s }) => lost(i, s).length === 0)) return;
    // Something was not met. That says something only of a page the check stood on.
    const place = await before(until, r.standing(j.origin)) ?? 'unknown';
    if (place === 'absent') j.absent = true;
    if (place === 'there' && got?.whole) j.whole.push(got.visited);
    if (Date.now() >= until) j.late = true;
  };
  /** confirm looks at this change again for what the target branch did not show. */
  const confirm = async (some: readonly (Job & On)[], until: number) => {
    for (;;) {
      const wants = r.asks.flatMap(({ ask }, i) => ask.sights.map((_, s) => ({ i, s }))).filter(({ i, s }) => !states[i]![s]!.asked && lost(i, s).length > 0 && stands(i, s) !== 'absent'
        && looked(i, s, half(i, s) ? 2 : 1) && of(i, s).some((j) => some.includes(j)));
      if (wants.length === 0) return;
      const ms = until - Date.now();
      for (const { i, s } of wants) { if (ms < LEAST) states[i]![s]!.late = true; else if (settled()) states[i]![s]!.stopped = true; }
      if (ms < LEAST || settled()) return;
      const now = wants.slice(0, TOGETHER);
      const got = await before(until, r.again(now.map(({ i, s }) => ({ i, s, parts: lost(i, s).filter((p) => r.asks[i]!.ask.sights[s]!.parts.includes(p)) })), ms));
      now.forEach(({ i, s }, n) => { const x = states[i]![s]!; x.asked = true; x.again = got?.[n]; if (Date.now() > until - LEAST && (!x.again || x.again.looks.includes(null))) x.late = true; });
    }
  };
  /** rest is everything after the first look, which was made in company. */
  const rest = async (some: readonly (Job & On)[], until: number) => {
    // A look that could not be made to its end is none, so there is a third.
    const target = async (n: number) => { for (; n > 0; n--) await inBatches(some.filter(open), 2, (j) => run(j, until)); };
    // Both are looked at beside each other. They are two applications.
    await Promise.all([target(2), confirm(some, until)]);
    await confirm(some, until);
    await target(3);
  };
  const [calm, last] = [jobs.filter((j) => !isLast(j.origin)), jobs.filter((j) => isLast(j.origin))];
  // With company first, as the change was looked at, and then with little.
  const early = r.until - (last.length > 0 ? WAITING : 0);
  await inBatches(calm, r.atOnce, (j) => run(j, early));
  await rest(calm, early);
  for (const j of last) { await run(j, r.until); await rest([j], r.until); }
  return r.asks.map(({ key, ask }, i) => {
    const answer = verdict(i); const all = ask.sights.map((_, s) => s);
    if (answer === 'seen') return { key, answer, why: '' };
    if (answer === 'not seen') return { key, answer, why: newness(i, all.filter((s) => isNew(i, s))) };
    // The reason that leaves most open comes first.
    const reasons = all.map((s) => { const [x, st] = [states[i]![s]!, stands(i, s)]; const mine = of(i, s).filter((j) => !j.absent);
      return st === 'seen' ? undefined : st === 'gone' || st === 'once' ? 'gone' : mine.length === 0 ? 'never' : x.late || mine.some((j) => j.late) ? 'late' : st === 'open' && (x.stopped || mine.some((j) => j.stopped)) ? 'other' : 'unlike'; });
    if (all.length === 0 || reasons.includes('never')) return { key, answer, why: 'it cannot be looked for a second time' };
    if (reasons.includes('late')) return { key, answer, why: 'the time for it ran out' };
    if (reasons.includes('unlike')) return { key, answer, why: 'the target branch or this change could not be looked at in the same way' };
    if (reasons.includes('other')) return { key, answer, why: 'another finding was already known to be new', aside: 'another is new' };
    const it = all.some((s) => states[i]![s]!.met) ? 'the target branch shows some of it, and the rest' : 'it';
    if (!r.asks[i]!.looks) return { key, answer, why: `${it} did not show again when this change was looked at twice more` };
    // The sight that showed most often speaks for the finding.
    const [s, shown] = all.filter((s) => ['gone', 'once'].includes(stands(i, s))).map((s) => [s, Math.max(...times(i, s, states[i]![s]!.again!))] as const).reduce((a, b) => (b[1] > a[1] ? b : a));
    const there = Math.min(...of(i, s).filter((j) => !j.absent).map((j) => complete(j, i)));
    return { key, answer, why: `${it} showed in ${shown} of 2 more looks at this change and in 0 of ${there} looks at the target branch` };
  });

  function newness(i: number, some: readonly number[]): string {
    if (some.some((s) => stands(i, s) === 'absent')) return 'the target branch does not have this page or this control';
    const s = some[0]!; const { met, again, had } = states[i]![s]!; const shown = times(i, s, again!); const both = shown.some((n) => n >= 2);
    const { parts, places } = r.asks[i]!.ask.sights[s]!;
    if (parts.length === 0 && had.size > 0 && !THROWN.has(r.asks[i]!.ask.kind)) return `the target branch shows it ${had.size === 1 ? 'once' : `${had.size} times`} on this page, and this change shows it ${places} times, so ${places - had.size} of them ${places - had.size === 1 ? 'is' : 'are'} new`;
    if (parts.length === 0 && had.size > 0) return `the target branch has the same error from ${had.size} ${had.size === 1 ? 'place' : 'places'} in the code, and this change has it from ${places}`;
    if (half(i, s)) return `the target branch showed it once and not again. It showed ${both ? 'both times' : 'one of the two times'} that this change was looked at again`;
    const names = lost(i, s).filter((_, n) => shown[n]! >= (both ? 2 : 1)).map((p) => again!.names[p]).filter((n) => n !== undefined);
    const what = met && names.length > 0 ? `the target branch shows some of it, and not ${names.slice(0, 5).join(', ')}${names.length > 5 ? ` and ${names.length - 5} more` : ''}` : `it was looked for ${both ? 'twice' : 'four times'} on the target branch and was not there`;
    return `${what}. It showed ${both ? 'both times' : 'one of the two times'} that this change was looked at again`;
  }
}

/** lookTwice is the other side of again: two looks for each sight, the first in as
 *  much company as the target branch was looked at, the second in little. */
export async function lookTwice(r: Asked): Promise<Twice[]> {
  interface On { readonly tries: Looked[]; absent: boolean }
  const { jobs, of } = jobsOf<On>(r.asks, () => ({ tries: [], absent: false }));
  const names = new Map<string, string>();
  const there = (i: number, s: number, l: Pick<Looked, 'met'>) => present(r.asks[i]!.ask, r.asks[i]!.ask.sights[s]!, l.met, r.seed, names);
  // A look that stood on the page and met nothing counts, and so does any that met it.
  const counts = (j: On, i: number, s: number) => j.tries.filter((l) => (l.whole && reached(r.asks[i]!.ask, l.visited)) || there(i, s, l) !== undefined);
  const open = (j: Job & On) => !j.absent && j.tries.length < 3 && j.about.some(({ i, s }) => counts(j, i, s).length < 2);
  const run = async (j: Job & On) => {
    if (Date.now() > r.until || !open(j)) return;
    const got = await before(r.until, r.look(j.origin, [...new Set(j.about.map((a) => a.i))].map((i) => r.asks[i]!.ask)));
    const place = await before(r.until, r.standing(j.origin)) ?? 'unknown';
    if (place === 'absent') j.absent = true;
    j.tries.push({ ...got, met: got?.met ?? [], whole: got?.whole === true && place === 'there' });
  };
  const calm = jobs.filter((j) => !isLast(j.origin));
  await inBatches(calm, r.atOnce, run);
  for (let n = 0; n < 2; n++) await inBatches(calm.filter(open), 2, run);
  for (const j of jobs.filter((j) => isLast(j.origin))) for (let n = 0; n < 3; n++) await run(j);
  return r.asks.flatMap(({ ask }, i) => ask.sights.map((sight, s): Twice => {
    const looks = [0, 1].map((n) => {
      const each = of(i, s).map((j) => counts(j, i, s)[n]);
      // Together, because one check can show one place in the code and another check the other.
      const met = there(i, s, { met: each.flatMap((l) => l?.met ?? []) }) ?? new Set<string>();
      return met.size > 0 || (each.length > 0 && each.every((l) => l !== undefined)) ? [...met] : null;
    });
    return { looks, names: Object.fromEntries(sight.parts.flatMap((p) => (names.has(p) ? [[p, names.get(p)!]] : []))) };
  }));
}

async function before<T>(until: number, act: Promise<T>): Promise<T | undefined> {
  let timer: NodeJS.Timeout | undefined;
  const late = new Promise<undefined>((ok) => { timer = setTimeout(() => ok(undefined), Math.max(0, until - Date.now())); });
  try { return await Promise.race([act.catch(() => undefined), late]); } finally { clearTimeout(timer); }
}
