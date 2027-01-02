// Every way through the application, as a map rather than a list.
//
// "Every possible flow" has no end once two pages link to each other. What does
// have an end is the set of places somebody can stand and the set of things
// that move them between places, and every flow is a walk over those. So the
// map is built from states and transitions, the aim is to take every transition
// once, and whatever was not taken is named.
//
// A state is more than an address. A dialog, a chosen tab and the third step of
// a wizard are all places at one URL, and a check that goes from page to page
// never stands in them. A state is also less than an address: order 17 and
// order 18 are one place with different contents.
//
// Forms are really submitted, filled and empty. That is safe here and nowhere
// else, because what is being driven is a copy made for this run.

import type { Page as PWPage, Request } from 'playwright';
import { destructive, otherwise } from '../explore.ts';
import { click, everyControl, find, ranOut, reach, StaysOff, type Control } from './control.ts';
import { fnv1a } from '../random.ts';
import { ready, settle } from './conditions.ts';
import { inBatches, type Watched } from './sweep.ts';
import { MACHINE } from './watch.ts';
import type { Reading } from './types.ts';

export interface Action {
  readonly kind: 'press' | 'follow' | 'submit' | 'submit_empty' | 'back';
  readonly name: string;
  /** role is what it was listed as, so that it is found as the same thing. */
  readonly role?: Control['role'];
  /** nth tells apart controls that share a name in one state. */
  readonly nth: number;
  /** closes is set on a press that took something away and brought nothing: the
   *  place it left, where the page stands as well when there was nothing to close. */
  readonly closes?: string;
  /** brings is set on a press that changed the page where it stands: the place, and
   *  the controls that were not there before. */
  readonly brings?: { readonly place: string; readonly controls: readonly string[] };
  /** leads is set on a step that went to another address: the place it ended at. */
  readonly leads?: string;
}
export interface FlowState {
  readonly id: string;
  /** place is the route and what is open on it. It survives a control being
   *  added, so two maps can be compared by it. */
  readonly place: string;
  readonly url: string;
  readonly title: string;
  /** path is the shortest way here from the start. */
  readonly path: readonly Action[];
  readonly start: string;
  /** addressed is true when the step that led here changed the address. */
  readonly addressed?: boolean;
  /** base is the last page before it on the way that has an address of its own. */
  readonly base?: FlowState;
}
export interface Transition {
  readonly from: string;
  readonly action: Action;
  /** to is the state it led to, absent when it could not be taken. */
  readonly to?: string;
  readonly result: 'moved' | 'stayed' | 'left' | 'failed';
  /** reads and writes are the things it asked the server for and changed. Two
   *  places that share one are connected, whether or not a link joins them. */
  readonly reads?: readonly string[];
  readonly writes?: readonly string[];
  readonly detail?: string;
}
export interface Flow { readonly name: string; readonly start: string; readonly steps: readonly Action[]; readonly ends: string }
export interface FlowMap {
  readonly states: readonly FlowState[];
  readonly transitions: readonly Transition[];
  /** flows is the fewest walks that take every transition found. */
  readonly flows: readonly Flow[];
  /** unreached is every route the code declares that no walk stood on. */
  readonly unreached: readonly string[];
  readonly refused: readonly string[];
  /** exits are the controls that sign out. They are pressed after everything
   *  else, because they end the session everything else is using. */
  readonly exits?: readonly { readonly name: string; readonly state: FlowState }[];
  readonly missing: readonly string[];
  /** untaken is every state with known actions the time ran out for, and how many. */
  readonly untaken?: readonly { readonly state: FlowState; readonly actions: number }[];
  /** more is there when no further place fits on the map and known actions are left.
   *  It takes them, for so many milliseconds at most, and gives the whole map. */
  readonly more?: (maxMs: number, forChanged?: number) => Promise<FlowMap>;
}

/** Private replay key only: keep filter values, independent of query name order. */
export function errorPage(url: string): string {
  const page = URL.parse(url, 'http://page.invalid');
  if (!page) return url;
  page.searchParams.sort();
  return page.pathname + page.search;
}

/** template turns the parts of a path that name one record into a stand-in. */
export function template(url: string): string {
  let path = url;
  try { path = new URL(url).pathname; } catch { /* Already a path. */ }
  const parts = path.split('/').filter(Boolean).map((p) => {
    // Somebody's address or name. Other escapes stay, or every page of a site that is
    // not in Latin letters would be one page.
    if (/[@,]|%(?:40|2c|20)/i.test(p)) return ':id';
    if (/^\d+$/.test(p) || /^[0-9a-f]{8}-[0-9a-f-]{27}$/i.test(p) || /^[0-9a-f]{12,}$/i.test(p)) return ':id';
    // A generated key mixes letters and digits; a word with a year in it does not.
    // Two words with an underscore between them are a page, as /account_settings is.
    if (/^[A-Za-z]{1,8}_(?=[\w-]*(?:\d|[a-z][A-Z]))[\w-]{6,}$/.test(p) || (p.length >= 16 && /\d/.test(p) && /[a-z]/i.test(p) && !p.includes('-'))) return ':id';
    return p;
  });
  return `/${parts.join('/')}`;
}

/** Way is an action as it was read off a page. alone is another name it has that
 *  says it destroys something. */
type Way = Action & { readonly to: string; readonly alone?: string };
interface Seen { readonly url: string; readonly title: string; readonly open: string; readonly shape: string; readonly actions: readonly Way[]; readonly away: readonly string[] }

export async function look(pw: PWPage): Promise<Seen> {
  const raw = await pw.evaluate(() => {
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true, opacityProperty: true });
    const dialogs = [...document.querySelectorAll('dialog[open], [role=dialog], [role=alertdialog], [role=menu], [role=listbox]')].filter(vis);
    const top = dialogs.at(-1);
    const heading = (e: Element) => (e.getAttribute('aria-label') ?? (e.querySelector('h1,h2,h3,[role=heading]') as HTMLElement | null)?.innerText ?? e.getAttribute('role') ?? 'dialog').trim().slice(0, 60);
    const on = [...document.querySelectorAll<HTMLElement>('[role=tab][aria-selected=true], [aria-expanded=true], details[open] > summary')].filter(vis).map((e) => (e.getAttribute('aria-label') ?? e.innerText).trim().slice(0, 40));
    const modal = top && (top.matches('dialog[open], [aria-modal=true], [role=alertdialog]')) ? top : document;
    const fields = [...modal.querySelectorAll<HTMLInputElement>('input:not([type=hidden]), select, textarea')].filter(vis).map((e) => `${e.type}:${e.name || e.labels?.[0]?.textContent?.trim() || ''}`);
    return { url: location.href, title: ((document.querySelector('h1') as HTMLElement | null)?.innerText ?? document.title).trim().slice(0, 80), open: top ? heading(top) : '', on, fields };
  });
  const list = (await everyControl(pw)).filter((c) => c.name.length <= 80).map((c) => ({ kind: c.role === 'link' ? 'follow' as const : c.form || c.waits ? 'submit' as const : 'press' as const, waits: c.waits, name: c.name, role: c.role, nth: c.nth, href: c.href, away: c.away, alone: c.alone }));
  const digits = (s: string) => s.replace(/\d+/g, '#');
  const actions: Way[] = [];
  const kinds = new Set<string>();
  for (const a of list) {
    if (a.away) continue;
    // Forty rows that each link to an order are one way to an order. Two links
    // to different places, or two buttons with different names, are two ways.
    const to = a.kind === 'follow' ? template(a.href) + new URL(a.href).hash : '';
    const same = a.kind === 'follow' && to.includes(':id') ? `follow|${to}` : `${a.kind}|${digits(a.name)}|${to}`;
    if (kinds.has(same)) continue;
    kinds.add(same);
    actions.push({ kind: a.kind, name: a.name, role: a.role, nth: a.nth, to, ...(a.alone ? { alone: a.alone } : {}) });
    if (a.kind === 'submit' && !a.waits && raw.fields.length > 0) actions.push({ kind: 'submit_empty', name: a.name, role: a.role, nth: a.nth, to, ...(a.alone ? { alone: a.alone } : {}) });
  }
  const open = [raw.open, ...raw.on].filter(Boolean).join(' + ');
  return { url: raw.url, title: raw.title, open, shape: [...kinds, ...raw.fields.map(digits)].sort().join('\n'), actions, away: list.filter((a) => a.away).map((a) => a.name) };
}

export const place = (s: Seen) => template(s.url) + (s.open ? ` [${s.open}]` : '');
const idOf = (s: Seen) => fnv1a(`${place(s)}\n${s.shape}`).toString(16);

/** PATIENT is how long a second try waits for a control. The first is short,
 *  because most of what cannot be pressed in three seconds never can be, and a
 *  busy machine is the exception that a second try alone tells apart. */
export const PATIENT = 15_000;

/** take does it, and says whether a field on the page did not take its value in time. A
 *  form that is sent without one can be refused, and then nothing seems to happen. */
export async function take(pw: PWPage, a: Action, seed: string, patience = 3_000): Promise<{ readonly unfilled: boolean }> {
  if (a.kind === 'back') { await pw.goBack({ waitUntil: 'load', timeout: 10_000 }); await settle(pw, 6_000, 350); return { unfilled: false }; }
  let unfilled = false;
  if (a.kind === 'submit') {
    const { on, late } = await ready(pw, { name: a.name, role: a.role ?? 'button', nth: a.nth }, seed); unfilled = late.length > 0;
    if (!on) throw new StaysOff(a.name, unfilled);
  }
  const loc = await appear(pw, a, patience);
  await click(loc, patience, { noWaitAfter: true });
  await pw.waitForLoadState('load', { timeout: 10_000 }).catch(() => undefined);
  await settle(pw, 6_000, 350);
  return { unfilled };
}

/** closed is whether a press only took something away: the control itself is
 *  gone, the address is the same, and what was open is not, or nothing is new. */
function closed({ action, here, seen }: { readonly action: Action; readonly here: Seen; readonly seen: Seen }): boolean {
  const [was, is] = [named(here), named(seen)];
  if (action.kind !== 'press' || seen.url !== here.url || is.has(`${action.kind}|${action.name}`)) return false;
  return here.open !== '' && here.open !== seen.open ? seen.open === '' || here.open.endsWith(` + ${seen.open}`) : here.open === seen.open && [...is].every((n) => was.has(n));
}

const named = (s: Seen) => new Set(s.actions.map((a) => `${a.kind}|${a.name}`));
/** brought is what a press left on the page it was made on, "Turn off" where "Turn on"
 *  was. Without the control that was pressed being gone there is nothing to tell. */
function brought({ action, here, seen }: { readonly action: Action; readonly here: Seen; readonly seen: Seen }): Action['brings'] {
  const [was, is] = [named(here), named(seen)];
  if (action.kind === 'follow' || action.kind === 'back' || seen.url !== here.url || seen.open !== here.open || is.has(`${action.kind}|${action.name}`)) return undefined;
  const controls = [...is].filter((n) => !was.has(n)); return controls.length > 0 ? { place: place(seen), controls } : undefined;
}

/** appear is a control once it is there. A page stands still for a moment before
 *  its script has drawn anything, and on a slow machine that moment is long. What is
 *  still missing after a second may be in the menu of a small screen, so that is
 *  opened once. A menu that did not open in time is no control that is missing. */
async function appear(pw: PWPage, a: Action, patience: number): ReturnType<typeof find> {
  const want = { name: a.name, role: a.role ?? (a.kind === 'follow' ? 'link' as const : 'button' as const), nth: a.nth };
  let folded = Date.now() + Math.min(1_000, patience);
  for (const until = Date.now() + patience; ;) {
    const now = Date.now();
    try { return await (now >= folded ? reach(pw, want) : find(pw, want)); } catch (e) { if (now > until || ranOut(e)) throw e; }
    if (now >= folded) folded = Infinity;
    await pw.waitForTimeout(150);
  }
}

/** step takes one step of a recorded way. One that only closes something, a
 *  welcome box or a banner, is done when that is not there and the page already
 *  stands where closing it leads. One whose effect lasts, such as "Turn on", is
 *  done when the page already shows what it brought. One that went to another page is
 *  done when it is not there and that page is: after "Skip for now" the first page of an
 *  application often leads straight to where skipping did. */
async function step(pw: PWPage, a: Action, seed: string, patience: number): Promise<void> {
  // Whoever comes after the first does not wait for a control that is known to be gone.
  if (lasting.has(a) && already(a, await look(pw))) return;
  try { await take(pw, a, seed, patience); } catch (e) {
    const here = / is not on the page$/.test(e instanceof Error ? e.message : '') ? await look(pw) : undefined;
    if (here && already(a, here)) { lasting.add(a); return; }
    if (!here || ![a.closes, a.leads].includes(place(here))) throw e;
  }
}
const lasting = new WeakSet<Action>();
function already(a: Action, here: Seen): boolean {
  const is = named(here); const { brings } = a;
  return brings !== undefined && place(here) === brings.place && !is.has(`${a.kind}|${a.name}`) && brings.controls.every((c) => is.has(c));
}

/** alike is where the address shows the same page as the way does, by the kind of
 *  screen, because a phone folds a menu away that a laptop shows. On a phone it is known
 *  from both having been seen, and anywhere from the way having failed where the address
 *  did not. */
const alike = new WeakMap<object, Set<string>>();
/** unlike counts how often the two were seen to differ. After the second time the
 *  address is asked only when the way fails. */
const unlike = new WeakMap<object, Map<string, number>>();

export type Reached = Pick<FlowState, 'start' | 'path' | 'place'> & Partial<Pick<FlowState, 'id' | 'url' | 'title' | 'base' | 'addressed'>>;

/** wayTo stands a page in a state, or leave steps before it. A page with an
 *  address of its own is opened by it, when that shows the very controls and
 *  fields the map saw there. That is quicker, and what is offered only once, as
 *  "Skip for now" is, is not needed again. Otherwise it goes the way the map
 *  took, and where that cannot be gone any more the address is still good if it
 *  comes to show the same place under the same heading. On foot it goes the way
 *  first, whatever the address would show. */
export async function wayTo(pw: PWPage, state: Reached, seed: string, patience = 3_000, leave = 0, onFoot = false): Promise<void> {
  const steps = state.path.slice(0, state.path.length - leave);
  const base = state.addressed && leave === 0 ? state : state.base;
  const screen = (pw.viewportSize()?.width ?? 1280) < 700 ? 'phone' : 'laptop';
  const rest = async (from: Reached) => { for (const a of steps.slice(from.path.length)) await step(pw, a, seed, patience); };
  const same = (s: string | undefined) => (s ?? '').replace(/\d+/g, '#');
  const note = () => { alike.set(base!, (alike.get(base!) ?? new Set<string>()).add(screen)); };
  const differs = base && unlike.get(base)?.get(screen) || 0;
  let shown: Seen | undefined;
  const byAddress = async (from: Reached, ms = 1_500): Promise<'the same' | 'alike' | 'other'> => {
    await pw.goto(from.url!, { waitUntil: 'load', timeout: 30_000 }); await settle(pw, 6_000, 350);
    for (const asked = Date.now(); ;) {
      const here = shown = await look(pw); const titled = same(here.title) === same(from.title);
      // A page that still loads has the menu of the finished one, so its controls
      // are the same. Only the heading tells them apart, and one that greets by
      // name or counts in words may change, so then the controls decide.
      const known = idOf(here) === from.id; if (known && titled) return 'the same';
      const near = place(here) === from.place && titled;
      if (near && alike.get(from)?.has(screen)) return 'alike';
      if (Date.now() - asked > (near || (known && here.shape !== '') ? 1_500 : ms)) return known && here.shape !== '' ? 'the same' : near ? 'alike' : 'other';
      await pw.waitForTimeout(250);
    }
  };
  let shows: 'the same' | 'alike' | 'other' | undefined;
  const usable = base?.url !== undefined && base.path.length > 0 && base.path.length <= steps.length;
  if (usable && !onFoot && differs < 2) {
    shows = await byAddress(base);
    if (shows === 'the same' || (shows === 'alike' && alike.get(base)?.has(screen))) return rest(base);
  }
  try {
    await pw.goto(state.start, { waitUntil: 'load', timeout: 30_000 }); await settle(pw, 6_000, 350);
    for (const [i, a] of steps.entries()) {
      await step(pw, a, seed, patience);
      // On a phone the way can lead to the very page its address had shown a moment
      // before, under the heading the map saw. Then the next one opens the address. A
      // page that still says "Loading" is not that page, however alike the two are.
      if (!shown || i + 1 !== base!.path.length) continue;
      const here = await look(pw);
      if (screen === 'phone' && here.url === shown.url && idOf(here) === idOf(shown) && same(shown.title) === same(base!.title) && same(here.title) === same(base!.title)) note();
      else unlike.set(base!, (unlike.get(base!) ?? new Map<string, number>()).set(screen, differs + 1));
    }
  } catch (e) {
    // The address is the last way there is, and a busy application is slow to show
    // what it leads to, so it gets the time that a second try gets.
    if (!usable || await byAddress(base!, PATIENT) === 'other') throw e;
    note();
    await rest(base!);
  }
}

/** goTo stands a page in a state, for anything that wants to inspect it. It
 *  answers false when that ended somewhere else. */
export async function goTo(pw: PWPage, state: Reached, seed: string, patience = 3_000): Promise<boolean> {
  await wayTo(pw, state, seed, patience);
  return place(await look(pw)) === state.place;
}

/** arrive is goTo for a check that has to stand there. On a busy computer the last page
 *  of the way can come after the step that leads to it is over, so it is waited for, and
 *  only for that very place. What stood there instead is said. */
export async function arrive(pw: PWPage, state: Reached, seed: string, waitMs = 10_000, patience = 3_000, onFoot = false): Promise<void> {
  await wayTo(pw, state, seed, patience, 0, onFoot);
  let here = place(await look(pw));
  for (const until = Date.now() + waitMs; here !== state.place && Date.now() < until;) { await pw.waitForTimeout(250); here = place(await look(pw)); }
  if (here !== state.place && onFoot) return arrive(pw, state, seed, waitMs, patience);
  if (here !== state.place) throw new Error(`the way to ${state.place} did not lead there again, it ended at ${here}`);
}

/** resourcesOf listens for what a page asks the server for, by the thing it is
 *  about: /api/orders/17/items and /api/orders are both about orders. */
export function resourcesOf(pw: PWPage): { readonly reads: Set<string>; readonly writes: Set<string> } {
  const out = { reads: new Set<string>(), writes: new Set<string>() };
  pw.on('request', (r) => {
    if (!/^(?:fetch|xhr|document)$/.test(r.resourceType())) return;
    const thing = template(r.url()).split('/').find((p) => p && p !== ':id' && !/^(?:api|trpc|rest|graphql|v\d+|_next|data)$/.test(p));
    if (thing) (/^(?:GET|HEAD)$/.test(r.method()) ? out.reads : out.writes).add(thing.toLowerCase());
  });
  return out;
}

/** LOST is why something was not looked at when this machine dropped what it asked for. */
export const LOST = 'the network of the machine that ran this check changed meanwhile, which says nothing about the application';

/** unopenedOn tells afterwards which page a tab set out to open and did not: its address,
 *  why, and whether this machine lost it. The browser then shows an error page of its own,
 *  which is no other site. */
function unopenedOn(pw: PWPage): () => { readonly to: string; readonly why: string; readonly lost: boolean } | undefined {
  let last: { to: string; why: string } | undefined;
  const top = (r: Request) => r.isNavigationRequest() && r.frame() === pw.mainFrame();
  pw.on('request', (r) => { if (top(r)) last = undefined; });
  pw.on('requestfailed', (r) => { if (top(r)) last = { to: r.url(), why: r.failure()?.errorText ?? '' }; });
  return () => {
    const lost = last !== undefined && MACHINE.test(last.why);
    if (!lost && !pw.url().startsWith('chrome-error:')) return undefined;
    return { to: last?.to ?? '', why: last?.why ?? '', lost };
  };
}

/** abroad is whether that page belongs to another site than the application. Then it is where
 *  the step leads, and why it did not open is nothing to say about the application. */
const abroad = (to: string, start: string): boolean => to !== '' && new URL(to).origin !== new URL(start).origin;

/** plain is an action without what was only read off the page around it. */
const plain = ({ kind, name, role, nth }: Action): Action => ({ kind, name, ...(role ? { role } : {}), nth });
const doing = (a: Action): string => `${a.kind.replace('_', ' ')} "${a.name}"`;

/** hear takes one step of the map again and says what went wrong meanwhile. */
export async function hear(open: () => Promise<Watched>, state: FlowState, action: Action, seed: string): Promise<Reading> {
  const p = await open();
  try {
    await arrive(p.pw, state, seed, 10_000, PATIENT);
    p.watch.did(doing(action));
    const unopened = unopenedOn(p.pw);
    await take(p.pw, action, seed, PATIENT);
    const heard = await p.watch.take(); const not = unopened();
    return not?.lost && !abroad(not.to, state.start) ? { ...heard, missing: [...heard.missing, `Did not finish opening ${template(not.to)}: ${LOST}.`] } : heard;
  } finally { await p.close(); }
}

export interface MapRun {
  readonly open: () => Promise<Watched>;
  readonly starts: readonly string[];
  readonly seed: string;
  /** routes is what the code declares, to say what no walk reached. */
  readonly routes?: readonly string[];
  /** wanted picks the states whose actions are all taken before anything is checked. */
  readonly wanted?: (all: readonly FlowState[]) => readonly FlowState[];
  readonly maxStates?: number;
  readonly maxDepth?: number;
  readonly maxMs?: number;
  /** Only actions on changed pages may use this time. */
  readonly moreMs?: number;
  /** atOnce is how many pages are open at the same time. */
  readonly atOnce?: number;
  /** heard is given what went wrong while each transition was taken. */
  readonly heard?: (r: Reading, from: FlowState, action: Action) => void;
}

/** fewer is how many second tries run beside each other when so many first ones did.
 *  One at a time left a machine with eight processors idle for two of ten minutes. With
 *  a quarter, five of the eight were idle and some second tries had no time. */
export const fewer = (atOnce: number): number => Math.max(2, Math.round(atOnce * 0.4));

export async function mapFlows(o: MapRun): Promise<FlowMap> {
  const maxStates = o.maxStates ?? 60; const maxDepth = o.maxDepth ?? 8;
  let end = Date.now() + (o.maxMs ?? 240_000);
  let moreMs = o.moreMs ?? 0;
  const states = new Map<string, FlowState>();
  const transitions: Transition[] = [];
  const refused = new Set<string>(); const exits: { name: string; state: FlowState }[] = []; const gaps: string[] = [];
  const lost: { readonly to: string; readonly name: string; readonly from: string }[] = [];
  let past = 0; let deep = 0; const untaken = new Map<FlowState, number>();
  const why = (e: unknown) => (e instanceof Error ? e.message : String(e)).split('\n')[0]!;

  const learn = (s: Seen, path: readonly Action[], start: string, from?: FlowState): { state?: FlowState; fresh: boolean } => {
    const id = idOf(s);
    const had = states.get(id);
    if (had) return { state: had, fresh: false };
    if (states.size >= maxStates) { past++; return { fresh: false }; }
    const addressed = from !== undefined && (path.at(-1)?.kind === 'follow' || new URL(s.url).pathname !== new URL(from.url).pathname);
    const base = from ? (from.addressed ? from : from.base) : undefined;
    const state: FlowState = { id, place: place(s), url: s.url, title: s.title, path, start, ...(addressed ? { addressed } : {}), ...(base ? { base } : {}) };
    states.set(id, state);
    return { state, fresh: true };
  };

  let frontier: { state: FlowState; actions: readonly Way[] }[] = [];
  const begin = async (start: string, again: boolean): Promise<void> => {
    let p: Watched | undefined; let dropped = false;
    try {
      p = await o.open();
      await p.pw.goto(start, { waitUntil: 'load', timeout: 30_000 }); await settle(p.pw, 6_000, 350);
      const s = await look(p.pw); const l = learn(s, [], start);
      if (l.fresh && l.state) frontier.push({ state: l.state, actions: s.actions });
    } catch (e) {
      dropped = MACHINE.test(why(e));
      if (!dropped) gaps.push(`Could not open ${start}: ${why(e)}`); else if (again) gaps.push(`Did not finish opening ${template(start)}: ${LOST}.`);
    } finally { await p?.close(); }
    if (dropped && !again) await begin(start, true);
  };
  for (const start of o.starts) await begin(start, false);

  interface Job { readonly state: FlowState; readonly action: Way }
  let queue: Job[] = [];
  /** missed is every action the time ran out for. Each is asked again when there is more. */
  let missed: Job[] = [];
  /** known is every action of the places the last level found. */
  const known = (): Job[] => { const all = frontier.flatMap(({ state, actions }) => actions.flatMap((action) => {
    if (destructive(action.name) || action.alone) { refused.add(`"${action.name}" on ${state.place}${otherwise(action.name, action.alone ?? action.name)}`); if (/^(?:sign|log) ?(?:out|off)\b/i.test(action.name) && action.kind !== 'submit_empty') exits.push({ name: action.name, state }); return []; }
    return [{ state, action }];
  })); frontier = []; return all; };
  /** some takes the next actions, a slice of a level at a time. */
  const some = async (only?: ReadonlySet<string>) => {
    if (queue.length === 0) queue = known();
    // Never fewer than keep every window busy, and few enough to stop in time.
    const jobs = (only ? queue.filter((j) => only.has(j.state.id)) : queue).slice(0, only ? undefined : 4 * (o.atOnce ?? 4)); const now = new Set(jobs); queue = queue.filter((j) => !now.has(j));
    // A dialog left open leaves the page under it without an answer too.
    const changed = moreMs > 0 ? o.wanted?.([...states.values()]) : undefined;
    const until = (state: FlowState) => changed?.some((s) => s.url === state.url) ? end + moreMs : end;
    // Every action starts from a fresh page walked to its state, so what one
    // action leaves behind in the page cannot change what the next one finds.
    const attempt = async ({ state, action }: Job, patience?: number) => {
      if (Date.now() > until(state)) return { state, action, late: true as const };
      let p: Watched | undefined;
      try {
        p = await o.open();
        await wayTo(p.pw, state, o.seed, patience); const here = await look(p.pw);
        if (place(here) !== state.place) return { state, action, error: 'the way there did not lead there a second time' };
        p.watch.did(doing(action));
        const used = resourcesOf(p.pw); const unopened = unopenedOn(p.pw);
        const { unfilled } = await take(p.pw, action, o.seed, patience);
        // A field may never take a value, so the second time it counts as it is.
        if (unfilled && patience === undefined) return { state, action, error: 'a field could not be filled in in time' };
        const not = unopened();
        if (not && abroad(not.to, state.start)) return { state, action, left: not.to, unfilled };
        if (not) return { state, action, unfilled, error: not.lost ? LOST : `${not.to ? template(not.to) : 'the page it leads to'} did not open${not.why ? ` (${not.why})` : ''}`, ...(not.lost ? { lost: template(not.to) } : {}) };
        if (new URL(p.pw.url()).origin !== new URL(state.start).origin) return { state, action, left: p.pw.url(), unfilled };
        const seen = await look(p.pw);
        o.heard?.(await p.watch.take(), state, plain(action));
        return { state, action, here, seen, used, unfilled };
      } catch (e) { return { state, action, error: why(e), covered: (e instanceof StaysOff && !e.slow) || /intercepts pointer events/.test(String(e)) }; } finally { await p?.close(); }
    };
    const done = await inBatches(jobs, o.atOnce ?? 4, (j) => attempt(j));
    // One slow click would take everything behind it off the map, so what could
    // not be done in company is tried again in little of it and with more time. A
    // control with something on top of it has had its answer.
    const failed = done.flatMap((d, i) => ('error' in d && !('covered' in d && d.covered) ? [i] : []));
    await inBatches(failed, fewer(o.atOnce ?? 4), async (i) => { if (Date.now() < until(jobs[i]!.state)) done[i] = await attempt(jobs[i]!, PATIENT); });
    // Folded in the order they were asked, not the order they finished, so one
    // application gives one map.
    for (const d of done) {
      const action = plain(d.action);
      const base = { from: d.state.id, action };
      if ('late' in d) { untaken.set(d.state, (untaken.get(d.state) ?? 0) + 1); missed.push({ state: d.state, action: d.action }); continue; }
      if ('unfilled' in d && d.unfilled) gaps.push(`A field on ${d.state.place} could not be filled in in time, so "${action.name}" was tried without it.`);
      if ('left' in d && d.left) { transitions.push({ ...base, result: 'left', detail: new URL(d.left).origin }); continue; }
      if ('lost' in d && d.lost) { transitions.push({ ...base, result: 'failed', detail: LOST }); lost.push({ to: d.lost, name: action.name, from: d.state.place }); continue; }
      if (!('seen' in d) || !d.seen) { transitions.push({ ...base, result: 'failed', detail: d.error ?? '' }); gaps.push(`Could not take "${action.name}" on ${d.state.place}: ${d.error}`); continue; }
      const brings = brought(d);
      const path = [...d.state.path, { ...action, ...(closed(d) ? { closes: place(d.seen) } : {}), ...(brings ? { brings } : {}), ...(d.seen.url !== d.here.url && place(d.seen) !== place(d.here) ? { leads: place(d.seen) } : {}) }];
      const l = learn(d.seen, path, d.state.start, d.state);
      transitions.push({ ...base, ...(l.state ? { to: l.state.id } : {}), result: l.state?.id === d.state.id ? 'stayed' : 'moved', reads: [...d.used.reads].sort(), writes: [...d.used.writes].sort() });
      if (!l.fresh || !l.state) continue;
      if (path.length >= maxDepth) { deep++; continue; }
      frontier.push({ state: l.state, actions: d.seen.actions });
    }
  };
  const rest = () => queue.length > 0 || frontier.length > 0;
  while (rest() && states.size < maxStates) await some();
  // What the time ran out for is asked again in the time the checks leave. It was
  // dropped, and a change to many pages had no answer while longer walks took that time.
  const more = async (ms: number, forChanged = 0) => {
    end = Date.now() + (ms > 0 ? ms : -1); moreMs = Math.max(0, forChanged - Math.max(0, ms));
    queue = [...missed, ...queue]; missed = []; untaken.clear();
    while (rest()) await some();
    return whole();
  };
  if (!rest()) return missed.length > 0 ? { ...whole(), more } : whole();
  // With every place taken, what is left to find is where the other actions lead. The
  // pages are waiting to be checked, and that comes first. Only what leads on from a
  // page of the change is still asked, because that says which pages are near it.
  const wanted = new Set(o.wanted?.([...states.values()]).map((s) => s.id));
  if (wanted.size > 0) { queue.push(...known()); await some(wanted); }
  moreMs = 0;
  return { ...whole(), more };

  function whole(): FlowMap {
  const missing = [...gaps];
  if (past > 0) missing.push(`The map stopped at ${maxStates} states, and ${past} ways led to others.`);
  if (deep > 0) missing.push(`${deep} states are ${maxDepth} steps in, and nothing past them was tried.`);
  const left = [...untaken.values()].reduce((a, b) => a + b, 0);
  if (left > 0) missing.push(`The time ran out with ${left} known ${left === 1 ? 'action' : 'actions'} never taken.`);

  const list = [...states.values()];
  const stood = new Set(list.map((s) => template(s.url)));
  // Another way may have led there since, and then only this one is not known.
  for (const l of lost) missing.push(stood.has(l.to) ? `Could not take "${l.name}" on ${l.from}: ${LOST}.` : `Did not finish opening ${l.to}, where "${l.name}" on ${l.from} leads: ${LOST}.`);
  const unreached = (o.routes ?? []).filter((r) => { const re = new RegExp(`^${r.replace(/[.*+?^${}()|\\]/g, '\\$&').replace(/\[[^\]]+\]|:[A-Za-z_]\w*/g, '[^/]+')}/?$`); return ![...stood].some((s) => re.test(s)); });
  return { states: list, transitions, flows: flowsOf(list, transitions), unreached, refused: [...refused], exits, missing, untaken: [...untaken].map(([state, actions]) => ({ state, actions })) };
  }
}

/** flowsOf is the walks that together take every transition. A walk that is the
 *  beginning of a longer one is left out, since the longer one takes it too. */
export function flowsOf(states: readonly FlowState[], transitions: readonly Transition[]): Flow[] {
  const by = new Map(states.map((s) => [s.id, s]));
  const key = (start: string, steps: readonly Action[]) => JSON.stringify([start, ...steps.map((a) => [a.kind, a.name, a.nth])]);
  const inside = new Set(states.flatMap((s) => s.path.map((_, i) => key(s.start, s.path.slice(0, i)))));
  const out: Flow[] = [];
  for (const t of transitions) {
    const from = by.get(t.from);
    if (!from || t.result === 'failed') continue;
    const steps = [...from.path, t.action];
    if (inside.has(key(from.start, steps))) continue;
    const to = t.to ? by.get(t.to)?.place ?? '' : t.detail ?? '';
    out.push({ name: [template(from.start), ...steps.map((a) => (a.kind === 'submit_empty' ? `${a.name} (left empty)` : a.name))].join(' > '), start: from.start, steps, ends: to });
  }
  return out;
}

/** diffMaps says what somebody could do before and cannot now, and the reverse. */
export function diffMaps(before: FlowMap, after: FlowMap): { readonly gone: readonly string[]; readonly added: readonly string[] } {
  const ways = (m: FlowMap) => {
    const by = new Map(m.states.map((s) => [s.id, s.place]));
    return new Set(m.transitions.filter((t) => t.result === 'moved' && t.to).map((t) => `${by.get(t.from)} > ${t.action.name.replace(/\d+/g, '#')} > ${by.get(t.to!)}`));
  };
  const [a, b] = [ways(before), ways(after)];
  return { gone: [...a].filter((w) => !b.has(w)), added: [...b].filter((w) => !a.has(w)) };
}
