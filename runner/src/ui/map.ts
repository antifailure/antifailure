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

import type { Frame, Page as PWPage, Request } from 'playwright';
import { destructive } from '../explore.ts';
import { bareLinks, controls, find, type Control, whyNot } from './control.ts';
import { fnv1a } from '../random.ts';
import { fillForm, settle } from './conditions.ts';
import { inBatches, OutOfTime, within, type Watched } from './sweep.ts';
import type { Reading } from './types.ts';

export interface Action {
  readonly kind: 'press' | 'follow' | 'submit' | 'submit_empty' | 'back';
  readonly name: string;
  /** role is what it was listed as, so that it is found as the same thing. */
  readonly role?: Control['role'];
  /** nth tells apart controls that share a name in one state. */
  readonly nth: number;
  /** at is the address of a link that has no name to be found by. */
  readonly at?: string;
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
  /** base is the page a press on it led from here, the last one on the way that
   *  has an address of its own. */
  readonly base?: FlowState;
  /** addressed is true when the step that led here changed the address. */
  readonly addressed?: boolean;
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
  /** untaken is how many known controls the time did not reach. */
  readonly untaken?: number;
  /** past is how many ways led past the end of the map. */
  readonly past?: number;
  /** lost is every page a link leads to that was never stood on because the link
   *  could not be followed, with the reason. Nobody has looked at those. */
  readonly lost?: readonly { readonly what: string; readonly from: string; readonly covered: boolean }[];
  /** reach counts the places linked from any page that was read, the ones stood
   *  on, and the rest by the reason. The three always add up. */
  readonly reach?: { readonly linked: number; readonly opened: number; readonly notOpened: readonly { readonly why: string; readonly places: number }[] };
}

/** template turns the parts of a path that name one record into a stand-in. */
export function template(url: string): string {
  let path = url;
  try { path = new URL(url).pathname; } catch { /* Already a path. */ }
  const parts = path.split('/').filter(Boolean).map((p) => {
    if (/^\d+$/.test(p) || /^[0-9a-f]{8}-[0-9a-f-]{27}$/i.test(p) || /^[0-9a-f]{12,}$/i.test(p)) return ':id';
    // A generated key mixes letters and digits; a word with a year in it does not.
    if (/^[a-z]{1,8}_[\w-]{6,}$/i.test(p) || (p.length >= 16 && /\d/.test(p) && /[a-z]/i.test(p) && !p.includes('-'))) return ':id';
    return p;
  });
  return `/${parts.join('/')}`;
}

/** routeLike is whether a path stands on a route as the code declares it. */
export function routeLike(route: string): (path: string) => boolean {
  const re = new RegExp(`^${route.replace(/[.*+?^${}()|\\]/g, '\\$&').replace(/\[[^\]]+\]|:[A-Za-z_]\w*/g, '[^/]+')}/?$`);
  return (path) => re.test(path);
}

/** Way is an action as it was read off a page. link is where it leads in full,
 *  so that the same link on two pages is known to be one. */
type Way = Action & { readonly to: string; readonly link: string; readonly leads: string };
interface Seen { readonly url: string; readonly title: string; readonly open: string; readonly shape: string; readonly actions: readonly Way[]; readonly away: readonly string[]; readonly linked: readonly string[] }

export async function look(pw: PWPage): Promise<Seen> {
  const raw = await pw.evaluate(() => {
    const vis = (e: Element) => e.checkVisibility({ visibilityProperty: true, opacityProperty: true });
    const dialogs = [...document.querySelectorAll('dialog[open], [role=dialog], [role=alertdialog], [role=menu], [role=listbox]')].filter(vis);
    const top = dialogs.at(-1);
    const heading = (e: Element) => (e.getAttribute('aria-label') ?? (e.querySelector('h1,h2,h3,[role=heading]') as HTMLElement | null)?.innerText ?? e.getAttribute('role') ?? 'dialog').trim().slice(0, 60);
    const on = [...document.querySelectorAll<HTMLElement>('[role=tab][aria-selected=true], [aria-expanded=true], details[open] > summary')].filter(vis).map((e) => (e.getAttribute('aria-label') ?? e.innerText).trim().slice(0, 40));
    const modal = top && (top.matches('dialog[open], [aria-modal=true], [role=alertdialog]')) ? top : document;
    const fields = [...modal.querySelectorAll<HTMLInputElement>('input:not([type=hidden]), select, textarea')].filter(vis).map((e) => `${e.type}:${e.name || e.labels?.[0]?.textContent?.trim() || ''}`);
    const linked = [...document.querySelectorAll<HTMLAnchorElement>('a[href]')].filter((a) => a.origin === location.origin && !a.hasAttribute('download')).map((a) => a.href);
    return { url: location.href, title: ((document.querySelector('h1') as HTMLElement | null)?.innerText ?? document.title).trim().slice(0, 80), open: top ? heading(top) : '', on, fields, linked };
  });
  // A long name is a card with its words in it. As a button that is rarely one
  // thing to press, and as a link it still leads to a page.
  const list = (await controls(pw)).filter((c) => c.role === 'link' || c.name.length <= 80).map((c) => ({ kind: c.role === 'link' ? 'follow' as const : c.form ? 'submit' as const : 'press' as const, name: c.name, role: c.role, nth: c.nth, href: c.href, away: c.away, at: undefined as string | undefined }));
  const digits = (s: string) => s.replace(/\d+/g, '#');
  // One place is opened once, by a link with a name where there is one.
  const own = new Set([raw.url.split('#')[0]!, ...list.map((c) => c.href.split('#')[0]!)]);
  const bare = (await bareLinks(pw)).map((h) => h.split('#')[0]!).filter((h) => !own.has(h));
  const actions: Way[] = [];
  const kinds = new Set<string>();
  // One without a name cannot be found by it, and still has an address.
  for (const href of new Set(bare)) list.push({ kind: 'follow', name: `the link without a name to ${template(href)}`, role: 'link', nth: 0, href, away: false, at: href });
  for (const a of list) {
    if (a.away) continue;
    // Forty rows that each link to an order are one way to an order. Two links
    // to different places, or two buttons with different names, are two ways.
    const to = a.kind === 'follow' ? template(a.href) + new URL(a.href).hash : ''; const link = a.kind === 'follow' ? `${a.name}|${to}|${new URL(a.href).search}` : '';
    const same = a.kind === 'follow' && to.includes(':id') ? `follow|${to}` : `${a.kind}|${digits(a.name)}|${to}`;
    if (kinds.has(same)) continue;
    kinds.add(same);
    const leads = a.href && /^https?:/.test(a.href) ? template(a.href) : ''; actions.push({ kind: a.kind, name: a.name, role: a.role, nth: a.nth, to, link, leads, ...(a.at ? { at: a.at } : {}) });
    if (a.kind === 'submit' && raw.fields.length > 0) actions.push({ kind: 'submit_empty', name: a.name, role: a.role, nth: a.nth, to, link, leads: '' });
  }
  const open = [raw.open, ...raw.on].filter(Boolean).join(' + ');
  return { url: raw.url, title: raw.title, open, shape: [...kinds, ...raw.fields.map(digits)].sort().join('\n'), actions, away: list.filter((a) => a.away).map((a) => a.name), linked: [...new Set(raw.linked.map(template))] };
}

export const place = (s: Seen) => template(s.url) + (s.open ? ` [${s.open}]` : '');
const idOf = (s: Seen) => fnv1a(`${place(s)}\n${s.shape}`).toString(16);

/** PATIENT is how long a second try waits for a control. The first is short,
 *  because most of what cannot be pressed in three seconds never can be, and a
 *  busy machine is the exception that a second try alone tells apart. */
export const PATIENT = 15_000;

/** appear is a control once it is there. A page is still for a moment before its
 *  script has asked for anything, and on a slow machine that moment is long. */
export async function appear(pw: PWPage, a: Action, patience = 3_000): ReturnType<typeof find> {
  const want = { name: a.name, role: a.role ?? (a.kind === 'follow' ? 'link' as const : 'button' as const), nth: a.nth };
  for (const until = Date.now() + patience; ;) {
    try { return await find(pw, want); } catch (e) { if (Date.now() > until) throw e; }
    await pw.waitForTimeout(150);
  }
}

/** take does what an action says and answers whether anything came of it. A link
 *  is waited for until the page it leads to has begun: on a slow machine the page
 *  it was on stands still for a while first, and that was once read as the page
 *  it led to, so the real one was never looked at and nothing said so. */
export async function take(pw: PWPage, a: Action, seed: string, patience = 3_000): Promise<boolean> {
  if (a.kind === 'back') { await pw.goBack({ waitUntil: 'load', timeout: 10_000 }); await settle(pw, 6_000, 350); return true; }
  if (a.at) { await pw.goto(a.at, { waitUntil: 'load', timeout: 30_000 }); await settle(pw, 6_000, 350); return true; }
  if (a.kind === 'submit') await fillForm(pw, seed);
  const loc = await appear(pw, a, patience);
  let went = a.kind !== 'follow'; let asked = false; const top = pw.mainFrame();
  const moved = (f: Frame) => { if (f === top) went = true; }; const leaves = (r: Request) => { if (r.isNavigationRequest() && r.frame() === top) asked = true; };
  const shown = () => pw.evaluate(() => document.body?.innerText ?? '').catch(() => undefined);
  const before = went ? undefined : await shown();
  pw.on('framenavigated', moved); pw.on('request', leaves);
  try {
    await loc.click({ timeout: patience, noWaitAfter: true });
    const began = Date.now();
    while (!went && Date.now() - began < (asked ? 30_000 : patience)) {
      await pw.waitForTimeout(50);
      // A link may open something on the page it is on.
      if (!asked && Date.now() - began > 1_000) { const now = await shown(); if (now !== undefined && now !== before) went = true; }
    }
  } finally { pw.off('framenavigated', moved); pw.off('request', leaves); }
  await pw.waitForLoadState('load', { timeout: 10_000 }).catch(() => undefined);
  await settle(pw, 6_000, 350);
  return went;
}

/** address is what is known of a state's own address: that it shows the state, or
 *  that it was seen to show something else. */
const address = new WeakMap<object, 'right' | 'wrong'>();

type Reached = Pick<FlowState, 'start' | 'path' | 'place'> & Partial<Pick<FlowState, 'url' | 'title' | 'base' | 'addressed'>>;
/** hasAddress is whether a state can be tried by its address alone. */
export const hasAddress = (s: Pick<FlowState, 'path'> & Partial<Pick<FlowState, 'addressed'>>): boolean => s.path.length === 0 || (s.addressed ?? s.path.at(-1)!.kind === 'follow');

/** wayTo takes the way to a state up to its last few steps. A page with an address
 *  of its own is opened by it. That is quicker, and it is the only way there once
 *  an earlier check has pressed something that is offered only once, or
 *  where a phone keeps the menu out of sight. When the address shows
 *  something else, it goes the way the map says to. */
export async function wayTo(pw: PWPage, state: Reached, seed: string, o: { readonly patience?: number; readonly leave?: number } = {}): Promise<void> {
  const steps = state.path.slice(0, state.path.length - (o.leave ?? 0));
  const base = hasAddress(state) ? state : state.base;
  if (base?.url && base.path.length > 0 && base.path.length <= steps.length && address.get(base) !== 'wrong') {
    await pw.goto(base.url, { waitUntil: 'load', timeout: 30_000 });
    await settle(pw, 6_000, 350);
    const same = (s: string | undefined) => (s ?? '').replace(/\d+/g, '#');
    const right = async () => { const here = await look(pw); return place(here) === base.place && same(here.title) === same(base.title); };
    // Giving up on an address is for good, so it is given time first, and one
    // that was right before is only slow.
    let ok = await right();
    for (const until = Date.now() + (address.has(base) ? PATIENT : 1_500); !ok && Date.now() < until;) { await pw.waitForTimeout(250); ok = await right(); }
    if (ok || address.get(base) === 'right') {
      address.set(base, 'right');
      for (const a of steps.slice(base.path.length)) await take(pw, a, seed, o.patience);
      return;
    }
    address.set(base, 'wrong');
  }
  await pw.goto(state.start, { waitUntil: 'load', timeout: 30_000 });
  await settle(pw, 6_000, 350);
  for (const a of steps) await take(pw, a, seed, o.patience);
}

/** goTo stands a page in a state, for anything that wants to inspect it. It
 *  answers false when the way there ends somewhere else. */
export async function goTo(pw: PWPage, state: Reached, seed: string, patience = 3_000): Promise<boolean> {
  await wayTo(pw, state, seed, { patience });
  return place(await look(pw)) === state.place;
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

/** NOT_OPENED is every reason a linked place was not stood on. */
const NOT_OPENED = {
  refused: 'their control signs out or destroys something', past: 'they are past the end of the map', time: 'they are left for the time left over',
  elsewhere: 'their address leads to another place', failed: 'their link could not be followed', nowhere: 'their link does nothing',
  unseen: 'nobody can see their link', unknown: 'nothing says why',
} as const;

export interface MapRun {
  readonly open: () => Promise<Watched>;
  readonly starts: readonly string[];
  readonly seed: string;
  /** routes is what the code declares, to say what no walk reached. */
  readonly routes?: readonly string[];
  readonly maxStates?: number;
  readonly maxDepth?: number;
  readonly maxMs?: number;
  /** atOnce is how many pages are open at the same time. */
  readonly atOnce?: number;
  /** heard is given what went wrong while each transition was taken. */
  readonly heard?: (r: Reading) => void;
}

export async function mapFlows(o: MapRun): Promise<FlowMap> {
  const m = mapper(o);
  await m.rest(Date.now() + (o.maxMs ?? 240_000));
  return m.map();
}

/** Mapper draws the map in two parts. What core does follows from the
 *  application and the change alone, so it is the same on every machine. rest
 *  goes on from there for as long as it is given. */
export interface Mapper {
  /** core uses every control where the inspection starts and on every page the
   *  change touches. On the way there it only follows links, and only for as
   *  long as one of those pages has not been found. It answers what it had not
   *  done when the time was up, which is nothing on a run that counts. */
  readonly core: (changed: readonly string[], until: number, everywhere?: boolean) => Promise<readonly string[]>;
  readonly rest: (until: number) => Promise<void>;
  readonly map: () => FlowMap;
}

export function mapper(o: MapRun): Mapper {
  const maxStates = o.maxStates ?? 60; const maxDepth = o.maxDepth ?? 8;
  const states = new Map<string, FlowState>();
  const transitions: Transition[] = [];
  const refused = new Set<string>(); const exits: { name: string; state: FlowState }[] = []; const missing: string[] = [];
  let past = 0; let deep = 0; let began = false;
  const astray = new Map<string, { readonly how: string; readonly from: string; readonly covered: boolean }>();
  /** linked is where every link in a page leads, those no one can see as well. */
  const linked = new Map<string, string>();
  const link = (s: Seen) => { for (const to of s.linked) if (!linked.has(to)) linked.set(to, place(s)); };
  /** ends is what became of following each address, for the ones never stood on. */
  const ends = new Map<string, keyof typeof NOT_OPENED>();
  const ended = (w: Way, how: keyof typeof NOT_OPENED) => { if (w.leads) ends.set(w.leads, how); };
  /** ways is where the links of each state lead. A page can show one later than
   *  it was first read, so each visit adds what the ones before did not have. */
  const known = new Map<string, Set<string>>();
  const more = (state: FlowState, ways: readonly Way[]): void => {
    const had = known.get(state.id) ?? new Set<string>(); const first = !known.has(state.id); known.set(state.id, had);
    const fresh = ways.filter((w) => first || (w.kind === 'follow' && !had.has(w.to)));
    for (const w of ways) if (w.kind === 'follow') had.add(w.to);
    if (first || fresh.length > 0) open.push({ state, ways: fresh });
  };
  const why = whyNot;
  /** open is what every known state still has to be tried. */
  const open: { readonly state: FlowState; ways: readonly Way[] }[] = [];
  /** led is where each link went the first time. A menu is on every page, and
   *  following it from each of them is one answer paid for many times. */
  const led = new Map<string, { readonly state: FlowState; readonly reads: readonly string[]; readonly writes: readonly string[] }>();

  const learn = (s: Seen, path: readonly Action[], start: string, from?: FlowState): { state?: FlowState; fresh: boolean } => {
    link(s);
    const id = idOf(s);
    const had = states.get(id);
    if (had) return { state: had, fresh: false };
    if (states.size >= maxStates) { past++; return { fresh: false }; }
    const addressed = from !== undefined && (path.at(-1)?.kind === 'follow' || new URL(s.url).pathname !== new URL(from.url).pathname);
    const base = from && !addressed ? (from.path.length > 0 && hasAddress(from) ? from : from.base) : undefined;
    const state: FlowState = { id, place: place(s), url: s.url, title: s.title, path, start, ...(from ? { addressed } : {}), ...(base ? { base } : {}) };
    states.set(id, state);
    return { state, fresh: true };
  };

  const begin = async (until: number) => {
    if (began) return;
    began = true;
    for (const start of o.starts) {
      const p = await o.open();
      try {
        const s = await within(until, (async () => {
          await p.pw.goto(start, { waitUntil: 'load', timeout: 30_000 });
          // Everything else is found from here, so it is read until nothing more
          // comes for a while, and longer while there is nothing to press at all.
          await settle(p.pw, 20_000, 1_000);
          let got = await look(p.pw);
          for (let still = Date.now(), t0 = Date.now(); Date.now() - still < (got.actions.length > 0 ? 3_000 : 12_000) && Date.now() - t0 < 30_000;) {
            await p.pw.waitForTimeout(250);
            const now = await look(p.pw); if (now.shape !== got.shape) still = Date.now(); got = now;
          }
          return got;
        })());
        const l = learn(s, [], start);
        if (l.fresh && l.state) more(l.state, s.actions);
      } catch (e) { missing.push(`Could not open ${start}: ${why(e)}`); } finally { await p.close(); }
    }
  };

  type Job = { readonly state: FlowState; readonly way: Way };
  type Done = Job & { readonly late?: true; readonly here?: Seen; readonly nowhere?: boolean; readonly left?: string; readonly seen?: Seen; readonly used?: ReturnType<typeof resourcesOf>; readonly heard?: Reading; readonly error?: string; readonly covered?: boolean };

  /** level uses the controls picked from every open state, a level at a time. */
  const level = async (pick: (state: FlowState, ways: readonly Way[]) => readonly Way[], until: number): Promise<{ readonly any: boolean; readonly late: readonly string[] }> => {
    const jobs: Job[] = [];
    for (const at of open) {
      const ways = pick(at.state, at.ways);
      at.ways = at.ways.filter((w) => !ways.includes(w));
      for (const way of ways) {
        if (destructive(way.name)) { ended(way, 'refused'); refused.add(`"${way.name}" on ${at.state.place}`); if (/^(?:sign|log) ?(?:out|off)\b/i.test(way.name) && way.kind !== 'submit_empty') exits.push({ name: way.name, state: at.state }); continue; }
        jobs.push({ state: at.state, way });
      }
    }
    // Every action starts from a fresh page walked to its state, so what one
    // action leaves behind in the page cannot change what the next one finds.
    const attempt = async (job: Job, patience?: number): Promise<Done> => {
      if (Date.now() > until) return { ...job, late: true };
      const { state, way } = job;
      const p = await o.open();
      try {
        return await within(until, (async (): Promise<Done> => {
          await wayTo(p.pw, state, o.seed, { ...(patience ? { patience } : {}) });
          const here = await look(p.pw);
          if (place(here) !== state.place) return { ...job, error: 'the way there did not lead there a second time' };
          p.watch.did(`${way.kind.replace('_', ' ')} "${way.name}"`);
          const used = resourcesOf(p.pw);
          const went = await take(p.pw, way, o.seed, patience);
          if (/^chrome-error:/.test(p.pw.url())) return { ...job, here, heard: await p.watch.take(), error: 'the page it leads to did not load' };
          // Nothing for a moment can be a slow machine. Nothing for as long as a
          // second try waits is what the link does.
          const nowhere = !went && way.to.split('#')[0] !== template(p.pw.url());
          if (nowhere && patience === undefined) return { ...job, here, error: 'nothing came of it' };
          if (new URL(p.pw.url()).origin !== new URL(state.start).origin) return { ...job, here, left: p.pw.url() };
          const seen = await look(p.pw);
          return { ...job, here, seen, used, nowhere, heard: await p.watch.take() };
        })());
      } catch (e) {
        if (e instanceof OutOfTime) return { ...job, late: true };
        return { ...job, error: why(e), covered: /intercepts pointer events/.test(String(e)) };
      } finally { await p.close(); }
    };
    // One link is followed once, by the first that has it. The rest are told.
    const leader = new Map<string, Job>();
    for (const j of jobs) if (j.way.link && !led.has(j.way.link) && !leader.has(j.way.link)) leader.set(j.way.link, j);
    const goes = (j: Job) => !j.way.link || leader.get(j.way.link) === j;
    const done = new Map<Job, Done>();
    const run = async (some: readonly Job[]) => {
      const got = await inBatches(some, o.atOnce ?? 4, (j) => attempt(j));
      // One slow click would take everything behind it off the map, so what could
      // not be done in company is tried again alone and with more time. A button
      // with something on top of it has had its answer, and a link has not: the
      // page it leads to would be one nobody looked at.
      for (const [i, d] of got.entries()) done.set(some[i]!, d.error !== undefined && (!d.covered || some[i]!.way.kind === 'follow') ? await attempt(some[i]!, PATIENT) : d);
    };
    // What only looks goes before what changes something, so that a list is read
    // before the row that somebody else is about to add to it.
    const writes = (j: Job) => /^submit/.test(j.way.kind);
    await run(jobs.filter((j) => goes(j) && !writes(j)));
    await run(jobs.filter((j) => goes(j) && writes(j)));
    // One that did not arrive says nothing about the same link elsewhere.
    await run(jobs.filter((j) => !goes(j) && !led.has(j.way.link) && !done.get(leader.get(j.way.link)!)?.seen));

    // Folded in the order they were asked, not the order they finished, so one
    // application gives one map.
    const late: string[] = [];
    for (const j of jobs) {
      const { kind, name, role, nth } = j.way; const action: Action = { kind, name, ...(role ? { role } : {}), nth, ...(j.way.at ? { at: j.way.at } : {}) };
      const base = { from: j.state.id, action }; const d = done.get(j);
      if (!d) {
        const known = led.get(j.way.link);
        if (known) transitions.push({ ...base, to: known.state.id, result: known.state.id === j.state.id ? 'stayed' : 'moved', reads: known.reads, writes: known.writes });
        else { past++; ended(j.way, 'past'); }
        continue;
      }
      if (d.here) { link(d.here); more(j.state, d.here.actions); }
      if (d.late) { ended(j.way, 'time'); late.push(`${kind === 'follow' ? 'following' : 'pressing'} "${name}" on ${j.state.place}`); continue; }
      if (d.heard) o.heard?.(d.heard);
      if (d.left) { ended(j.way, 'elsewhere'); transitions.push({ ...base, result: 'left', detail: new URL(d.left).origin }); continue; }
      if (!d.seen || !d.used) { ended(j.way, 'failed'); transitions.push({ ...base, result: 'failed', detail: d.error ?? '' }); missing.push(`Could not take "${name}" on ${j.state.place}: ${d.error}`); if (kind === 'follow') astray.set(j.way.to.split('#')[0]!, { how: `"${name}" on ${j.state.place}: ${d.error}`, from: template(j.state.url), covered: d.covered === true }); continue; }
      if (d.nowhere) missing.push(`Following "${name}" on ${j.state.place} led nowhere, so ${j.way.to} was not seen from there.`);
      const path = [...j.state.path, action];
      const l = learn(d.seen, path, j.state.start, j.state);
      ended(j.way, d.nowhere ? 'nowhere' : l.state ? 'elsewhere' : 'past');
      const used = { reads: [...d.used.reads].sort(), writes: [...d.used.writes].sort() };
      transitions.push({ ...base, ...(l.state ? { to: l.state.id } : {}), result: l.state?.id === j.state.id ? 'stayed' : 'moved', ...used });
      if (l.state && j.way.link && !led.has(j.way.link)) led.set(j.way.link, { state: l.state, ...used });
      if (!l.fresh || !l.state) continue;
      if (path.length >= maxDepth) { deep++; for (const w of d.seen.actions) ended(w, 'past'); continue; }
      more(l.state, d.seen.actions);
    }
    return { any: jobs.length > 0, late };
  };

  let untaken = 0;
  return {
    core: async (changed, until, everywhere) => {
      await begin(until);
      const like = changed.map(routeLike); const out: string[] = [];
      const on = (s: FlowState, l: (p: string) => boolean) => l(template(s.url));
      for (;;) {
        const lost = like.some((l) => ![...states.values()].some((s) => on(s, l)));
        const { any, late } = await level((s, ways) => (everywhere || s.path.length === 0 || like.some((l) => on(s, l)) ? ways : lost ? ways.filter((w) => w.kind === 'follow') : []), until);
        out.push(...late);
        if (!any || Date.now() > until) return out;
      }
    },
    rest: async (until) => {
      await begin(until);
      while (Date.now() < until) { const { any, late } = await level((_, ways) => ways, until); untaken += late.length; if (!any) return; }
      untaken += open.reduce((n, at) => n + at.ways.filter((w) => !destructive(w.name)).length, 0);
    },
    map: () => {
      const said = [...missing];
      if (past > 0) said.push(`The map stopped at ${maxStates} states, and ${past} ways led to others.`);
      if (deep > 0) said.push(`${deep} states are ${maxDepth} steps in, and nothing past them was tried.`);
      if (untaken > 0) said.push(`The time ran out with ${untaken} known actions never taken.`);
      const list = [...states.values()];
      const stood = new Set(list.map((s) => template(s.url)));
      const lost = [...astray].filter(([to]) => !stood.has(to)).map(([to, a]) => ({ what: `${to}, which nobody looked at (${a.how})`, from: a.from, covered: a.covered }));
      const unreached = (o.routes ?? []).filter((r) => ![...stood].some(routeLike(r)));
      const waits = new Set(open.flatMap((at) => at.ways.map((w) => w.leads))); const offered = new Set([...known.values()].flatMap((tos) => [...tos].map((to) => to.split('#')[0]!)));
      const notOpened = new Map<string, string[]>();
      for (const [to, from] of linked) if (!stood.has(to)) {
        const how = ends.get(to) ?? (waits.has(to) ? 'time' : offered.has(to) ? 'unknown' : 'unseen');
        notOpened.set(NOT_OPENED[how], [...(notOpened.get(NOT_OPENED[how]) ?? []), `${to} from ${from}`]);
        // Every way a page can be left out has its reason above. One without is a
        // way nobody thought of, and a page nobody looked at.
        if (how === 'unknown') lost.push({ what: `${to}, linked from ${from}, which nobody looked at and nothing says why`, from, covered: false });
      }
      for (const [how, some] of notOpened) said.push(`${some.length} linked ${some.length === 1 ? 'place was' : 'places were'} not opened (${how}): ${some.slice(0, 5).join(', ')}${some.length > 5 ? ' and others' : ''}.`);
      const reach = { linked: linked.size, opened: [...linked.keys()].filter((to) => stood.has(to)).length, notOpened: [...notOpened].map(([how, some]) => ({ why: how, places: some.length })) };
      return { states: list, transitions: [...transitions], flows: flowsOf(list, transitions), unreached, refused: [...refused], exits: [...exits], missing: said, untaken, past, lost, reach };
    },
  };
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
