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
import { find } from './control.ts';
import { PageSilent } from './limit.ts';
import { fillForm, judgeUnderFailure, readState, settle, type PageState } from './conditions.ts';
import type { FlowState } from './map.ts';
import { inBatches, listControls, type Watched } from './sweep.ts';
import type { Reading, UIObservation } from './types.ts';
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
  readonly failed: { method: string; path: string }[]; readonly open: Set<Request>;
  /** asked is when the page's own code first asked for something, which is when
   *  its own patience starts. A slow machine gets there later. */
  asked?: number;
}
function listen(pw: PWPage): Listening {
  const l: Listening = { failed: [], open: new Set() };
  const about = (r: Request) => /^(?:document|fetch|xhr)$/.test(r.resourceType());
  const say = (r: Request) => ({ method: r.method(), path: new URL(r.url()).pathname });
  pw.on('request', (r) => { if (!about(r)) return; l.open.add(r); if (r.resourceType() !== 'document') l.asked ??= Date.now(); });
  pw.on('response', (r) => { const q = r.request(); if (about(q)) { l.open.delete(q); if (r.status() >= 500) l.failed.push(say(q)); } });
  pw.on('requestfailed', (r) => { if (about(r)) { l.open.delete(r); if (!/ERR_ABORTED/.test(r.failure()?.errorText ?? '')) l.failed.push(say(r)); } });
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
}

/** OutageReading says as well when a page stopped answering, which leaves the
 *  outage unjudged. What nobody could look at has not passed. */
export interface OutageReading extends Reading { readonly unjudged?: string }

export async function duringOutage(o: OutageRun): Promise<OutageReading> {
  const observations: UIObservation[] = []; const missing: string[] = [];
  const waitMs = o.waitMs ?? 12_000; const recoverMs = o.recoverMs ?? 30_000;
  const why = (e: unknown) => (e instanceof Error ? e.message : String(e)).split('\n')[0]!;
  const silent: string[] = [];
  const unread = (e: unknown, url: string, when: string) => { if (e instanceof PageSilent) silent.push(url); missing.push(`Did not finish watching ${url} ${when}: ${why(e)}`); };
  const urls = [...new Map(o.states.filter((s) => s.path.every((a) => a.kind === 'follow')).map((s) => [s.url, s])).values()].slice(0, 6);
  if (urls.length === 0) return { observations, missing: ['No page could be opened by its address, so none was watched while the database was stopped.'] };

  // Everything that needs a working application is done before it stops: the
  // healthy reading, and one page per form with the form already filled in,
  // the way a person is caught half way through.
  const ready = await inBatches(urls, 3, async (s) => {
    const forms: { name: string; p: Watched }[] = []; let p: Watched | undefined;
    try {
      p = await o.open();
      await p.pw.goto(s.url, { waitUntil: 'load', timeout: 30_000 }); await settle(p.pw);
      const healthy = await readState(p.pw);
      for (const c of (await listControls(p.pw)).filter((c) => c.form && !destructive(c.name)).slice(0, 2)) {
        const f = await o.open();
        await f.pw.goto(s.url, { waitUntil: 'load', timeout: 30_000 }); await settle(f.pw); await fillForm(f.pw, o.seed);
        forms.push({ name: c.name, p: f });
      }
      return { s, healthy, forms };
    } catch (e) { missing.push(`Could not get ${s.url} ready for the outage: ${why(e)}`); await Promise.all(forms.map((f) => f.p.close())); return undefined; } finally { await p?.close(); }
  });
  const pages = ready.filter((r) => r !== undefined);
  const leaks = async (pw: PWPage) => { const r = await o.readText?.(pw).catch(() => undefined); for (const f of r?.observations ?? []) if (f.kind === 'raw_error') observations.push({ ...f, detail: `${f.detail} It appears when ${WHAT}.` }); };

  let touched = 0;
  try {
    try { await o.outage.begin(); } catch (e) { return { observations, missing: [...missing, `The database was not stopped, so nothing was watched during an outage: ${why(e)}`] }; }
    await Promise.all(pages.flatMap(({ s, healthy, forms }) => [
      (async () => {
        const p = await o.open(); p.watch.injecting = true;
        try {
          const heard = listen(p.pw);
          await p.pw.goto(s.url, { waitUntil: 'commit', timeout: waitMs }).catch(() => undefined);
          const after = await waitFor(p.pw, heard, waitMs);
          if (heard.failed.length === 0 && heard.open.size === 0) return;
          touched++;
          const hung = heard.failed.length === 0;
          const failed = hung ? [...heard.open].map((r) => ({ method: r.method(), path: new URL(r.url()).pathname })) : heard.failed;
          observations.push(...judgeUnderFailure(healthy, { before: healthy, after: { ...after, url: s.url }, failed, hung }, WHAT));
          await leaks(p.pw);
        } finally { await p.close(); }
      })(),
      ...forms.map(async ({ name, p }) => {
        p.watch.injecting = true;
        const before = await readState(p.pw); const heard = listen(p.pw);
        await (await find(p.pw, { name })).click({ timeout: 4_000, noWaitAfter: true });
        const after = await waitFor(p.pw, heard, waitMs);
        if (heard.failed.length === 0 && heard.open.size === 0) return;
        touched++;
        const hung = heard.failed.length === 0;
        const failed = hung ? [...heard.open].map((r) => ({ method: r.method(), path: new URL(r.url()).pathname })) : heard.failed;
        observations.push(...judgeUnderFailure(before, { name, before, after: { ...after, url: s.url }, failed, hung }, WHAT));
        await leaks(p.pw);
      }),
    ].map((w) => w.catch((e: unknown) => unread(e, s.url, 'during the outage')))));
  } finally {
    await Promise.all(pages.flatMap((r) => r.forms.map((f) => f.p.close().catch(() => undefined))));
    await o.outage.end().catch((e: unknown) => { missing.push(`The database could not be asked back: ${why(e)}`); });
  }
  if (touched === 0) missing.push('No page noticed the database stopping. Either none of them reads it, or what they show was cached.');

  // Given time, because a pool that reconnects after a few seconds is working.
  await inBatches(pages, 3, async ({ s, healthy }) => {
    const until = Date.now() + recoverMs; let last: { state: PageState; bad: boolean } | undefined;
    do {
      let p: Watched | undefined;
      try {
        p = await o.open(); p.watch.injecting = true;
        const heard = listen(p.pw);
        await p.pw.goto(s.url, { waitUntil: 'load', timeout: 10_000 }).catch(() => undefined); await settle(p.pw, 4_000);
        const state = await readState(p.pw);
        last = { state, bad: heard.failed.length > 0 || heard.open.size > 0 || (saysFailure(state.text) && !saysFailure(healthy.text)) || (saysLoading(state.text) && !saysLoading(healthy.text)) };
      } catch (e) { unread(e, s.url, 'after the database came back'); return; } finally { await p?.close(); }
      if (!last.bad) return;
      await new Promise((r) => setTimeout(r, 1_500));
    } while (Date.now() < until);
    observations.push({
      kind: 'no_recovery', severity: 'defect', url: s.url, confidence: 'high',
      detail: `The database came back and this page did not. ${Math.round(recoverMs / 1000)} seconds later it still fails${last?.state.text.trim() ? `, showing "${last.state.text.trim().split('\n')[0]!.slice(0, 80)}"` : ' and shows nothing'}.`,
      fix: 'Reconnect when a connection is lost, and handle the error event of the database pool, which ends the process when nobody listens.', measured: { failure: WHAT, waitedMs: recoverMs },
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
    if (saysFailure(state.text) || Date.now() >= end) return state;
    // A failed request gets five more seconds to be told to the person.
    if (heard.failed.length > 0 && heard.open.size === 0) { await pw.waitForTimeout(Math.min(5_000, Math.max(0, end - Date.now()))); return readState(pw); }
    await pw.waitForTimeout(250);
  }
}
