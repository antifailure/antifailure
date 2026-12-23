// Whether a page holds still while what it asked for arrives.
//
// A page moves when an answer lands above something that is already there, so
// whether it was seen to move used to depend on which answers were late that
// time. On a fast machine they all arrive before the first picture and nothing
// ever moves. Here nothing is left to that. The answers are kept back until the
// page has been drawn without them and is still, and then they are let in one at
// a time, first in one order and then in the other. Any two of them have then
// arrived both ways round, so one that pushes the other is always seen to.
//
// The page's own clock is held as well, and moved on by hand. A page may hide
// what is not ready for three seconds and then show it anyway, and whether three
// seconds had gone by would again be a matter of how fast the machine is.

import type { Page as PWPage, Request } from 'playwright';
import { fillForm } from './conditions.ts';
import { appear, hasAddress, look, place, wayTo, type FlowState } from './map.ts';
import type { Watched } from './sweep.ts';
import type { Reading } from './types.ts';
import { MACHINE } from './watch.ts';

/** NOTICED is the most a reader does not notice, and BROKEN is where moving
 *  becomes a defect. Both are the limits browsers are judged by. */
export const NOTICED = 0.1;
export const BROKEN = 0.25;

/** LATER is what a page asks for and can be shown without: its data and its
 *  pictures. Its document, its styles and its scripts are let through. */
const LATER = /^(?:fetch|xhr|image)$/;
/** WATCHED is how long a page is looked at, for what it moves by a timer, and
 *  SOON how long passes between one answer and the next. Both are by its own
 *  clock, which stands still in between. */
const WATCHED = 2_000;
const SOON = 60;
/** AFTER_A_PRESS is past the half second in which a browser takes a movement to
 *  be what the person asked for. */
const AFTER_A_PRESS = 700;

interface Held { readonly key: string; readonly request: Request; readonly go: () => void; readonly gone: Promise<void> }
interface Visit { readonly before: number; readonly after: number; readonly what: string; readonly asked: number;
  /** cut is true when this machine lost a request, so nothing was measured. */
  readonly cut: boolean }

export interface ShiftRun {
  readonly open: () => Promise<Watched>;
  readonly state: FlowState;
  readonly seed: string;
}

export async function holdsStill(o: ShiftRun): Promise<Reading> {
  const one = await whole(o, 1);
  // A page that asked for nothing and held still is done. Any other is looked at
  // twice, in both orders where there are two, and once is enough to be caught.
  if (one.asked === 0 && one.before + one.after <= NOTICED) return { observations: [], missing: [] };
  const two = await whole(o, -1);
  // What moved before anything was let in did so by itself, and has to do it
  // both times. What an answer moved was moved by that answer.
  const worse = two.after > one.after ? two : one;
  const shift = Math.min(one.before, two.before) + worse.after;
  if (shift <= NOTICED) return { observations: [], missing: [] };
  const what = worse.what || one.what || two.what;
  return {
    observations: [{
      kind: 'layout_shift', severity: shift > BROKEN ? 'defect' : 'advice', url: o.state.url, confidence: 'high',
      detail: `The page moved under the reader by a layout shift of ${shift.toFixed(2)} as what it asked for arrived, where ${NOTICED} is the most that goes unnoticed.${what ? ` The first thing to move was "${what}".` : ''}`,
      fix: 'Reserve the space for what arrives late.', measured: { shift: Math.round(shift * 100) / 100 },
    }],
    missing: [],
  };
}

/** whole is a visit in which every answer that was let in could arrive. */
async function whole(o: ShiftRun, order: 1 | -1): Promise<Visit> {
  for (let i = 0; i < 3; i++) { const v = await visit(o, order); if (!v.cut) return v; }
  throw new Error('the network of this machine changed each time the page was measured');
}

async function visit(o: ShiftRun, order: 1 | -1): Promise<Visit> {
  const p = await o.open();
  const { pw, watch } = p;
  let holding = false; let asked = 0; let cut = false;
  const held = new Map<string, Held>(); const passed = new Set<string>(); const busy = new Map<Request, number>();
  const over = (r: Request) => { busy.delete(r); };
  const letIn = () => { for (const h of held.values()) h.go(); held.clear(); };
  pw.on('request', (r) => { busy.set(r, Date.now()); }); pw.on('requestfinished', over); pw.on('requestfailed', (r) => { over(r); if (MACHINE.test(r.failure()?.errorText ?? '')) cut = true; });
  try {
    // Kept from before the clock is replaced, to count what is really drawn.
    await pw.addInitScript(() => { Object.defineProperty(window, '__afDraw', { value: requestAnimationFrame.bind(window), enumerable: false }); });
    // Set back by a minute, so that it can be stopped at the right time however
    // long the machine takes over the two.
    const start = Date.now();
    await pw.clock.install({ time: start - 60_000 });
    await pw.route('**/*', async (route) => {
      const request = route.request(); const u = new URL(request.url()); const key = `${request.method()} ${u.pathname}${u.search}`;
      // The same thing asked again is a poll. It is let in with the first, and a
      // page that never stops asking is not waited for.
      const first = held.get(key);
      if (first || passed.has(key)) over(request);
      if (first) await first.gone;
      else if (holding && !passed.has(key) && LATER.test(request.resourceType())) {
        over(request);
        let go = () => undefined as void; const gone = new Promise<void>((ok) => { go = ok; });
        held.set(key, { key, request, go, gone });
        await gone;
      }
      await route.fallback().catch(() => undefined);
    });
    const quiet = async (forMs: number) => {
      for (let i = 0; i < 20; i++) {
        const waiting = held.size;
        await still(pw, forMs);
        const now = Date.now();
        // One that has been out for long is a stream, and nobody waits for it.
        if (held.size === waiting && ![...busy.values()].some((t) => now - t < 4_000)) return;
      }
    };
    const inOrder = () => [...held.values()].sort((a, b) => (a.key < b.key ? -order : a.key > b.key ? order : 0));
    const answer = async (h: Held) => {
      passed.add(h.key); held.delete(h.key);
      const answered = done(pw, h.request);
      h.go();
      await answered; await still(pw, 50); await pw.clock.runFor(SOON); await still(pw, 50);
    };
    const last = o.state.path.at(-1);
    if (!last || hasAddress(o.state)) {
      holding = true;
      await pw.clock.pauseAt(start);
      await pw.goto(last ? o.state.url : o.state.start, { waitUntil: 'domcontentloaded', timeout: 30_000 });
    } else {
      await wayTo(pw, o.state, o.seed, { leave: 1 });
      if (last.kind === 'submit') await fillForm(pw, o.seed);
      const control = await appear(pw, last);
      await watch.shifted();
      holding = true;
      await stop(pw);
      await control.click({ timeout: 5_000, noWaitAfter: true });
      await pw.waitForTimeout(AFTER_A_PRESS);
      // The press may ask for the place it leads to. Whatever moves until that is
      // there is what the person asked for, however long it took to come.
      const asks = (url: string) => [...new URL(url).searchParams.keys()].sort().join();
      const there = async () => asks(pw.url()) === asks(o.state.url) && place(await look(pw)) === o.state.place;
      for (let i = 0; ; i++) {
        await quiet(100);
        if (await there()) break;
        if (i === 20) throw new Error(`the way to ${o.state.place} did not lead there again`);
        const next = inOrder()[0];
        if (next) await answer(next); else await pw.clock.runFor(250);
      }
      await pw.clock.runFor(SOON); await quiet(100); await watch.shifted();
    }
    await quiet(150);
    for (let i = 0; i < 4; i++) { await pw.clock.runFor(100); await quiet(100); }
    const before = await watch.shifted();
    // An answer can lead to the next question, so there are several rounds, and
    // an end to them for a page that never stops asking.
    for (let round = 0; round < 6 && held.size > 0; round++) {
      const all = inOrder();
      asked += all.length;
      for (const h of all) await answer(h);
      await quiet(150);
    }
    holding = false;
    letIn();
    for (let t = 0; t < WATCHED; t += 250) { await pw.clock.runFor(250); await still(pw, 0); }
    const after = await watch.shifted();
    return { before: before.value, after: after.value, what: after.what || before.what, asked, cut };
  } finally { holding = false; letIn(); await p.close(); }
}

/** stop holds a clock that is running, a second from now, or later on a machine
 *  that needs more than that second to do it. */
async function stop(pw: PWPage): Promise<void> {
  for (const ahead of [1_000, 5_000, 20_000]) {
    try { await pw.clock.pauseAt(await pw.evaluate(() => Date.now()) + ahead); return; } catch (e) { if (ahead === 20_000) throw e; }
  }
}

/** done is when a request has been answered in full, or has had long enough. */
function done(pw: PWPage, request: Request): Promise<void> {
  return new Promise((ok) => {
    const end = () => { clearTimeout(timer); pw.off('requestfinished', on); pw.off('requestfailed', on); ok(); };
    const on = (r: Request) => { if (r === request) end(); };
    const timer = setTimeout(end, 5_000);
    pw.on('requestfinished', on); pw.on('requestfailed', on);
  });
}

/** still waits until the page has been the same for a while and has been drawn
 *  that way several times over. Counted in pictures as well as in time, because
 *  a machine that is slow to draw has not shown anybody a page that is still. */
async function still(pw: PWPage, forMs: number): Promise<void> {
  await pw.evaluate((forMs) => new Promise<void>((ok) => {
    let from: number | undefined; let since = 0; let drawn = 0; let last = '';
    const draw = (window as unknown as { __afDraw?: typeof requestAnimationFrame }).__afDraw ?? requestAnimationFrame;
    const clock = () => document.timeline.currentTime as number;
    const look = () => {
      const now = clock(); const d = document.documentElement;
      from ??= now;
      const is = `${d.scrollHeight}|${d.getElementsByTagName('*').length}|${d.textContent?.length ?? 0}`;
      if (is === last) drawn++; else { last = is; since = now; drawn = 0; }
      if ((drawn >= 4 && now - since >= forMs) || now - from > 5_000) ok(); else draw(look);
    };
    draw(look);
  }), forMs);
}
