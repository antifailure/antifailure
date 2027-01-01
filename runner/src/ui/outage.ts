// What people see when the database really stops.
//
// Refusing a request in the browser tests the page. It does not test the
// server, and most of what goes wrong in an outage goes wrong there: a stack
// trace rendered into the document, a pool that never reconnects, a process
// that dies on the lost connection and stays dead after the database is back.
//
// The engine owns the fault. This asks for it over a loopback address and asks
// for it to be lifted, and the engine lifts it anyway when this process ends.

import type { Page as PWPage, Request } from 'playwright';
import { destructive } from '../explore.ts';
import { find, type Control } from './control.ts';
import { PageSilent } from './limit.ts';
import { ready as woken, judgeUnderFailure, loaded, readState, settle, type PageState } from './conditions.ts';
import { LOST, type FlowState } from './map.ts';
import { inBatches, listControls, type Watched } from './sweep.ts';
import type { Reading, UIObservation } from './types.ts';
import { MACHINE } from './watch.ts';
import { saysFailure, saysLoading } from './words.ts';

export interface Outage { readonly begin: () => Promise<void>; readonly end: () => Promise<void> }

/** outageOver speaks to the engine. The token keeps anything else on this
 *  machine from being able to stop the database. */
export function outageOver(gate: { readonly url: string; readonly token: string }): Outage {
  const ask = async (what: string) => {
    const r = await fetch(`${gate.url}/${what}`, { method: 'POST', headers: { authorization: `Bearer ${gate.token}` }, signal: AbortSignal.timeout(90_000) });
    if (!r.ok) throw new Error((await r.text()).trim() || `the engine answered ${r.status}`);
  };
  return { begin: () => ask('break'), end: () => ask('mend') };
}

const WHAT = 'the database had stopped';

interface Listening {
  readonly failed: { method: string; path: string }[]; readonly open: Set<Request>; readonly answered: Set<string>;
  /** asked is when the page's own code first asked for something, which is when
   *  its own patience starts. A slow machine gets there later. */
  asked?: number;
  /** lost is set when this machine dropped something the page needs. What the page shows
   *  then may come from that, so that visit decides nothing. */
  lost?: true;
}
/** Lost is a look that this machine spoiled twice. */
class Lost extends Error { constructor() { super(LOST); } }
const say = (r: Request) => ({ method: r.method(), path: new URL(r.url()).pathname });
/** same tells two requests apart by what they ask, with the numbers left out,
 *  because a time or a counter in one changes with every visit. One address can
 *  answer everything, so the address alone does not say which request it is. */
const exact = (r: Request): string => `${r.method()} ${new URL(r.url()).pathname} ${r.postData() ?? ''}`;
const same = (asked: string): string => asked.replace(/\d+/g, '0');
/** Well is what a page asked for when all was well: what was held open, and what
 *  was answered. */
interface Well { readonly held: readonly string[]; readonly answered: ReadonlySet<string> }
/** notHeld is what is on its way and was not held open when all was well. One
 *  held request excuses one, and not every other like it, and never one that had
 *  its own answer then: /items/2 is not /items/1. */
function notHeld(open: Iterable<Request>, well: Well): { waits: Request[]; held: Request[] } {
  const left = well.held.map(same); const out = { waits: [] as Request[], held: [] as Request[] };
  for (const r of open) { const own = well.answered.has(exact(r)) && !well.held.includes(exact(r)); const at = own ? -1 : left.indexOf(same(exact(r))); if (at >= 0) left.splice(at, 1); (at >= 0 ? out.held : out.waits).push(r); }
  return out;
}
function listen(pw: PWPage): Listening {
  const l: Listening = { failed: [], open: new Set(), answered: new Set() };
  const about = (r: Request) => /^(?:document|fetch|xhr)$/.test(r.resourceType());
  pw.on('request', (r) => { if (!about(r)) return; l.open.add(r); if (r.resourceType() !== 'document') l.asked ??= Date.now(); });
  pw.on('response', (r) => { const q = r.request(); if (about(q)) { l.open.delete(q); l.answered.add(exact(q)); if (r.status() >= 500) l.failed.push(say(q)); } });
  pw.on('requestfailed', (r) => {
    if ((about(r) || r.resourceType() === 'script') && MACHINE.test(r.failure()?.errorText ?? '')) { l.open.delete(r); l.lost = true; return; }
    if (about(r)) { l.open.delete(r); if (!/ERR_ABORTED/.test(r.failure()?.errorText ?? '')) l.failed.push(say(r)); }
  });
  return l;
}

export interface OutageRun {
  readonly outage: Outage;
  readonly open: () => Promise<Watched>;
  readonly states: readonly FlowState[];
  readonly seed: string;
  readonly readText?: (pw: PWPage) => Promise<Reading>;
  /** waitMs is how long a page gets to say something while the database is gone. */
  readonly waitMs?: number;
  /** recoverMs is how long the application gets to come back afterwards. */
  readonly recoverMs?: number;
  /** heldMs is how long a request has to stay open, when all is well, to be one
   *  that waits for news. */
  readonly heldMs?: number;
}

/** OutageReading says as well when a page stopped answering, which leaves the
 *  outage unjudged. What nobody could look at has not passed.
 *
 *  stillGone is why the database did not start again. That is this machine's
 *  doing and not the application's, and nothing that needs the application can be
 *  judged after it. */
export interface OutageReading extends Reading { readonly unjudged?: string; readonly stillGone?: string }

/** watched are the pages that are looked at while the database is gone. */
export const watched = (states: readonly FlowState[]): FlowState[] => [...new Map(states.filter((s) => s.path.every((a) => a.kind === 'follow')).map((s) => [s.url, s])).values()].slice(0, 6);

export async function duringOutage(o: OutageRun): Promise<OutageReading> {
  const observations: UIObservation[] = []; const missing: string[] = [];
  const waitMs = o.waitMs ?? 12_000; const recoverMs = o.recoverMs ?? 30_000;
  const why = (e: unknown) => (e instanceof Error ? e.message : String(e)).split('\n')[0]!;
  const silent: string[] = []; let spoiled = false;
  const unread = (e: unknown, url: string, when: string) => { if (e instanceof PageSilent) silent.push(url); if (e instanceof Lost) spoiled = true; missing.push(`Did not finish watching ${url} ${when}: ${why(e)}`); };
  const urls = watched(o.states);
  if (urls.length === 0) return { observations, missing: ['No page could be opened by its address, so none was watched while the database was stopped.'] };

  // Everything that needs a working application is done before it stops: the
  // healthy reading, and one page per form with the form already filled in,
  // the way a person is caught half way through.
  const prepare = async (s: FlowState, again = false) => {
    const forms: { name: string; role: Control['role']; p: Watched }[] = []; let p: Watched | undefined; const all: Listening[] = []; const off: string[] = [];
    const hears = (pw: PWPage) => { const l = listen(pw); all.push(l); return l; };
    try {
      p = await o.open(); const heard = hears(p.pw);
      await p.pw.goto(s.url, { waitUntil: 'load', timeout: 30_000 }); await settle(p.pw);
      // A request that is held until there is news never ends, and one that is slow
      // does. Only time tells them apart, and only a page that has one waits for it.
      for (const end = Date.now() + (o.heldMs ?? 15_000); heard.open.size > 0 && Date.now() < end;) await p.pw.waitForTimeout(250);
      const healthy = await readState(p.pw); const well: Well = { held: [...heard.open].map(exact), answered: heard.answered };
      for (const c of (await listControls(p.pw, true)).filter((c) => (c.form || c.waits) && !destructive(c.name)).sort((a, b) => Number(a.waits ?? false) - Number(b.waits ?? false)).slice(0, 2)) {
        const f = await o.open(); forms.push({ name: c.name, role: c.as, p: f }); hears(f.pw);
        await f.pw.goto(s.url, { waitUntil: 'load', timeout: 30_000 }); await settle(f.pw);
        if ((await woken(f.pw, { name: c.name, role: c.as }, o.seed)).on) continue;
        // A button can stay off because this machine lost what its page asked for.
        if (all.some((l) => l.lost)) throw new Lost();
        off.push(`The form with "${c.name}" on ${s.url} was not sent during the outage, because it stays disabled with what the agents type.`);
        forms.pop(); await f.close();
      }
      if (all.some((l) => l.lost)) throw new Lost();
      missing.push(...off);
      return { s, healthy, well, forms };
    } catch (e) {
      await Promise.all(forms.map((f) => f.p.close()));
      if (!all.some((l) => l.lost)) missing.push(`Could not get ${s.url} ready for the outage: ${why(e)}`); else if (again) unread(new Lost(), s.url, 'during the outage'); else return 'again';
      return undefined;
    } finally { await p?.close(); }
  };
  const ready = await inBatches(urls, 3, async (s) => { const r = await prepare(s); const twice = r === 'again' ? await prepare(s, true) : r; return twice === 'again' ? undefined : twice; });
  const pages = ready.filter((r) => r !== undefined);
  const leaks = async (pw: PWPage) => { const r = await o.readText?.(pw).catch(() => undefined); for (const f of r?.observations ?? []) if (f.kind === 'raw_error') observations.push({ ...f, detail: `${f.detail} It appears when ${WHAT}.` }); };

  let touched = 0; let stillGone: string | undefined;
  /** press sends a form and judges what follows, unless this machine lost some of it. */
  const press = async (s: FlowState, name: string, p: Watched, before: PageState): Promise<void> => {
    const heard = listen(p.pw);
    await (await find(p.pw, { name })).click({ timeout: 4_000, noWaitAfter: true });
    let after = await waitFor(p.pw, heard, waitMs);
    if (!heard.lost && heard.failed.length === 0 && heard.open.size === 0) return;
    const hung = heard.failed.length === 0;
    if (!heard.lost && !hung) after = await loaded(p.pw, after, before);
    if (heard.lost) throw new Lost();
    touched++;
    const failed = hung ? [...heard.open].map((r) => ({ method: r.method(), path: new URL(r.url()).pathname })) : heard.failed;
    observations.push(...judgeUnderFailure(before, { name, before, after: { ...after, url: s.url }, failed, hung }, WHAT));
    await leaks(p.pw);
  };
  try {
    try { await o.outage.begin(); } catch (e) { return { observations, missing: [...missing, `The database was not stopped, so nothing was watched during an outage: ${why(e)}`] }; }
    await Promise.all(pages.flatMap(({ s, healthy, forms }) => [
      (async () => { let lost = false; for (const ms of [waitMs, Math.max(waitMs, 20_000)]) {
        lost = false; const p = await o.open(); p.watch.injecting = true;
        try {
          const heard = listen(p.pw);
          await p.pw.goto(s.url, { waitUntil: 'commit', timeout: ms }).catch(() => undefined);
          let after = await waitFor(p.pw, heard, ms);
          if (heard.lost) { lost = true; continue; }
          if (heard.failed.length === 0 && heard.open.size === 0) {
            // A page that has loaded and asked for nothing noticed nothing. One that has not
            // loaded never came to asking, so it is looked at once more, with more time.
            if (await p.pw.evaluate(() => location.href !== 'about:blank' && document.readyState === 'complete')) return;
            continue;
          }
          touched++;
          const hung = heard.failed.length === 0;
          if (!hung) after = await loaded(p.pw, after, healthy);
          if (heard.lost) { lost = true; continue; }
          const failed = hung ? [...heard.open].map((r) => ({ method: r.method(), path: new URL(r.url()).pathname })) : heard.failed;
          observations.push(...judgeUnderFailure(healthy, { before: healthy, after: { ...after, url: s.url }, failed, hung }, WHAT));
          await leaks(p.pw); return;
        } finally { await p.close(); }
      } if (lost) throw new Lost(); throw new PageSilent('loading the page', Math.max(waitMs, 20_000)); })(),
      ...forms.map(async ({ name, role, p }) => {
        p.watch.injecting = true;
        const before = await readState(p.pw);
        try { await press(s, name, p, before); } catch (e) {
          if (!(e instanceof Lost)) throw e;
          // What the first press left on the page would be judged with the second. A new
          // page is good for it only when it reads as the first did before the outage.
          const next = await o.open(); next.watch.injecting = true;
          try {
            const heard = listen(next.pw);
            await next.pw.goto(s.url, { waitUntil: 'load', timeout: 10_000 }).catch(() => undefined); await settle(next.pw);
            if (!(await woken(next.pw, { name, role }, o.seed)).on) throw e;
            const now = await readState(next.pw);
            if (heard.lost || now.text !== before.text) throw e;
            await press(s, name, next, now);
          } finally { await next.close(); }
        }
      }),
    ].map((w) => w.catch((e: unknown) => unread(e, s.url, 'during the outage')))));
  } finally {
    await Promise.all(pages.flatMap((r) => r.forms.map((f) => f.p.close().catch(() => undefined))));
    await o.outage.end().catch((e: unknown) => { stillGone = why(e) || 'no reason was given'; });
  }
  if (touched === 0 && silent.length === 0 && !spoiled) missing.push('No page noticed the database stopping. Either none of them reads it, or what they show was cached.');

  if (stillGone !== undefined) return { observations, missing, stillGone, unjudged: `the database that was stopped for the check could not be started again (${stillGone}), so whether the pages come back is not known.` };

  // Given time, because a pool that reconnects after a few seconds is working.
  await inBatches(pages, 3, async ({ s, healthy, well }) => {
    const back = Date.now(); const until = back + recoverMs; let last: { state: PageState; fails: boolean; waits: boolean; heard: Listening } | undefined;
    for (let patient = false; ;) {
      let p: Watched | undefined;
      let heard: Listening;
      try {
        p = await o.open(); p.watch.injecting = true;
        heard = listen(p.pw); const end = Date.now() + (patient ? 20_000 : 0);
        await p.pw.goto(s.url, { waitUntil: 'load', timeout: patient ? 20_000 : 10_000 }).catch(() => undefined); await settle(p.pw, 4_000);
        const out = () => notHeld(heard.open, well).waits.length > 0;
        while (out() && Date.now() < end) await p.pw.waitForTimeout(250);
        if (patient) await settle(p.pw, 4_000);
        const state = await readState(p.pw);
        last = { state, heard, fails: heard.failed.length > 0 || (saysFailure(state.text) && !saysFailure(healthy.text)),
          // A request that is held open when all is well is one that listens.
          waits: out() || (saysLoading(state.text) && !saysLoading(healthy.text)) };
      } catch (e) { unread(e, s.url, 'after the database came back'); return; } finally { await p?.close(); }
      if (heard.lost) {
        if (patient) { unread(new Lost(), s.url, 'after the database came back'); return; }
        if (Date.now() >= until) patient = true; else await new Promise((r) => setTimeout(r, 1_500));
        continue;
      }
      if (!last.fails && !last.waits) {
        for (const r of new Set(notHeld(last.heard.open, well).held.map(say).map((r) => `${r.method} ${r.path}`))) missing.push(`${r} on ${s.url} had no answer after the database came back. A request like it had none before either, so it was taken for one that waits for news.`);
        return;
      }
      // A page that is still on its way each time may only be on a slow machine, so
      // it gets one look that is long enough to tell.
      if (Date.now() >= until) { if (last.fails || patient) break; patient = true; } else await new Promise((r) => setTimeout(r, 1_500));
    }
    const lost = last?.heard.failed[0] ?? notHeld(last?.heard.open ?? [], well).waits.map(say)[0];
    const after = Date.now() - back;
    observations.push({
      kind: 'no_recovery', severity: 'defect', url: s.url, confidence: 'high',
      detail: `The database came back and this page did not. ${Math.round(after / 1000)} seconds later it still fails${last?.state.text.trim() ? `, showing "${last.state.text.trim().split('\n')[0]!.slice(0, 80)}"` : ' and shows nothing'}.${lost ? ` ${lost.method} ${lost.path} ${last?.fails ? 'fails' : 'is not answered'}.` : ''}`,
      fix: 'Reconnect when a connection is lost, and handle the error event of the database pool, which ends the process when nobody listens.', measured: { failure: WHAT, waitedMs: after },
    });
  });
  const pagesSilent = [...new Set(silent)];
  return { observations, missing, ...(pagesSilent.length > 0 ? { unjudged: `${pagesSilent.join(', ')} stopped answering when the database was stopped and started again, so what people see then is not known.` } : {}) };
}

/** waitFor ends as soon as the page has said something, and otherwise gives it
 *  the whole wait, because "nothing yet" is only an answer at the end. */
async function waitFor(pw: PWPage, heard: Listening, ms: number): Promise<PageState> {
  const began = Date.now();
  await pw.waitForTimeout(500);
  for (;;) {
    const end = Math.max(began, heard.asked ?? 0) + ms; const state = await readState(pw);
    if (heard.lost || saysFailure(state.text) || Date.now() >= end) return state;
    // A failed request gets five more seconds to be told to the person.
    if (heard.failed.length > 0 && heard.open.size === 0) { await pw.waitForTimeout(Math.min(5_000, Math.max(0, end - Date.now()))); return readState(pw); }
    await pw.waitForTimeout(250);
  }
}
