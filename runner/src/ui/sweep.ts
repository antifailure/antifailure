// What a hurried person does to every control, done once to each on purpose.
//
// The population finds how often something happens. This makes sure it is found
// at all: each control is pressed twice in a hurry and each search box is typed
// into faster than the server answers, whatever the dice say.

import type { Locator, Page as PWPage, Request, Route } from 'playwright';
import { destructive } from '../explore.ts';
import { answered, asking, click, controls, find, orAsleep, patiently, repeats, StaysOff, toldWithin, type Control } from './control.ts';
import { ready, readState, settle } from './conditions.ts';
import type { OpenedPage, Reading, UIObservation } from './types.ts';
import { ofTheBrowser } from './limit.ts';
import { holding, type Watch } from './watch.ts';
import { saysLoading } from './words.ts';

export type Watched = OpenedPage & { readonly watch: Watch };

/** Posted is one request that asks the server to do something again. PUT and
 *  DELETE are left out: sending either twice is the same as sending it once. */
export interface Posted { readonly method: string; readonly path: string; readonly body: string; readonly key: string; readonly began: number; ended?: number;
  /** created is true when the answer said that something was made. */
  created?: boolean;
  /** names is what the answer calls the thing: its address or its id. */
  names?: string }
/** changes is whether a request may change something. A question asked by POST is
 *  known by what it says, where that can be told. */
export function changes(r: Pick<Request, 'method' | 'postData'>): boolean {
  if (/^(?:GET|HEAD|OPTIONS)$/.test(r.method())) return false;
  try {
    const body = JSON.parse(r.postData() ?? '') as unknown; const all = Array.isArray(body) ? body : [body];
    if (all.length > 0 && all.every((b) => typeof (b as { query?: unknown } | null)?.query === 'string' && /^[\s{]|^(?:query|fragment)\b/.test((b as { query: string }).query) && !/\bmutation\b/.test((b as { query: string }).query))) return false;
  } catch { /* Not a question anybody can read. */ }
  return true;
}

export function posted(r: Request): Posted | undefined {
  if (!/^(?:POST|PATCH)$/.test(r.method()) || !changes(r)) return undefined;
  return { method: r.method(), path: new URL(r.url()).pathname, body: r.postData() ?? '', key: r.headers()['idempotency-key'] ?? '', began: Date.now() };
}
/** trackPosts notes when each one began and ended, because the same order sent
 *  after the first was answered is a second order somebody asked for. */
export interface Posts { sent: Posted[]; readonly reading: Set<Promise<void>>; readonly asThePageSawIt: () => Promise<readonly Posted[]> }
export async function trackPosts(pw: PWPage): Promise<Posts> {
  const clock = await clockOf(pw);
  const box: Posts = { sent: [], reading: new Set(), asThePageSawIt: () => clock.times(box.sent) };
  const by = new WeakMap<Request, Posted>();
  pw.on('request', (r) => { const p = posted(r); clock.note(r, p); if (p) { by.set(r, p); box.sent.push(p); } });
  const over = (r: Request) => { const p = by.get(r); if (p) p.ended = Date.now(); };
  pw.on('requestfinished', over); pw.on('requestfailed', over);
  pw.on('response', (r) => {
    const p = by.get(r.request()); if (!p) return;
    const to = r.headers()['location']; p.created = r.status() === 201 || (to !== undefined && r.ok());
    if (to !== undefined) p.names = to;
    const read = r.json().then((body: unknown) => { const id = idIn(body); if (id !== undefined) p.names ??= id; }, () => undefined);
    box.reading.add(read); void read.finally(() => box.reading.delete(read));
  });
  return box;
}
/** clockOf gives requests the times at which the page sent them and was answered, by the
 *  browser's own clock. What is noted here is when we heard of it, and a busy machine
 *  hears late: a page that was answered, and then sent again because somebody pressed
 *  again, looked as if it had sent twice at once. Where the browser and this list do not
 *  hold the same requests, the times noted here stand. */
async function clockOf(pw: PWPage): Promise<{ note: (r: Request, p: Posted | undefined) => void; times: (all: readonly Posted[]) => Promise<readonly Posted[]> }> {
  const name = (method: string, url: string) => `${method} ${url.split('#')[0]}`;
  const heard = new Map<string, number>(); const place = new WeakMap<Posted, readonly [string, number]>();
  const times = new Map<string, { sent: number; told?: number }[]>(); const open = new Map<string, { sent: number; told?: number }>();
  const note = (r: Request, p: Posted | undefined) => { const k = name(r.method(), r.url()); const n = heard.get(k) ?? 0; heard.set(k, n + 1); if (p) place.set(p, [k, n]); };
  try {
    const cdp = await ofTheBrowser('opening a line to a page', pw.context().newCDPSession(pw));
    const told = (e: { requestId: string; timestamp: number }) => { const t = open.get(e.requestId); if (t) t.told ??= e.timestamp * 1_000; };
    cdp.on('Network.requestWillBeSent', (e) => {
      told(e); const t = { sent: e.timestamp * 1_000 }; open.set(e.requestId, t);
      const k = name(e.request.method, e.request.url); times.set(k, [...(times.get(k) ?? []), t]);
    });
    cdp.on('Network.responseReceived', told); cdp.on('Network.loadingFailed', told);
    await ofTheBrowser('listening to the network', cdp.send('Network.enable'));
  } catch { /* Without the browser's clock ours has to do. */ }
  const seen = (p: Posted) => { const [k, n] = place.get(p) ?? ['', 0]; const all = times.get(k); return all && all.length === heard.get(k) ? all[n] : undefined; };
  return { note, times: async (all) => {
    for (const until = Date.now() + 2_000; !all.every(seen) && Date.now() < until;) await new Promise((r) => setTimeout(r, 20));
    if (!all.every(seen)) return all;
    return all.map((p) => { const { ended: _, ...rest } = p; const t = seen(p)!; return { ...rest, began: t.sent, ...(t.told === undefined ? {} : { ended: t.told }) }; });
  } };
}
/** idIn is the id of the thing an answer is about, on the answer itself or on the
 *  one thing in it. An id deeper down belongs to something that was only listed. */
function idIn(body: unknown): string | undefined {
  const own = (o: unknown) => { const id = o && typeof o === 'object' && !Array.isArray(o) ? (o as Record<string, unknown>)['id'] ?? (o as Record<string, unknown>)['uuid'] : undefined; return typeof id === 'string' || typeof id === 'number' ? String(id) : undefined; };
  if (!body || typeof body !== 'object' || Array.isArray(body)) return undefined;
  const inside = Object.values(body); return own(body) ?? (inside.length === 1 ? own(inside[0]) : undefined);
}

/** sentTwice is what one control sent twice, for every check that presses twice.
 *  A tab may ask the same question again and nothing has happened, so for a tab
 *  it counts only when the answers show that something was made. The browser's clock
 *  decides whenever the same thing was sent again: a busy browser tells of everything
 *  at once, and by the times we heard of it nothing was sent during the other. */
export async function sentTwice(posts: Posts, as: Control['role']): Promise<ReturnType<typeof repeated>> {
  const again = posts.sent.some((p, i) => posts.sent.some((o, j) => j > i && alike(o, p)));
  const hit = again ? repeated(await posts.asThePageSawIt()) : undefined;
  if (!hit || as !== 'tab') return hit;
  const same = posts.sent.filter((p) => alike(p, hit.request));
  // A slow server answers the second one late, and what it says decides.
  for (const until = Date.now() + 8_000; same.some((p) => p.ended === undefined) && Date.now() < until;) await new Promise((r) => setTimeout(r, 50));
  await Promise.race([Promise.all(posts.reading), new Promise((r) => setTimeout(r, 1_000))]);
  return same.some((p) => p.created) || new Set(same.flatMap((p) => p.names ?? [])).size > 1 ? hit : undefined;
}
const KEYED = /"(?:idempotency[_-]?key|request[_-]?id|client[_-]?(?:request|mutation)?[_-]?id|nonce|key)"\s*:\s*"[\w-]{8,}"/i;
/** meant is a body without what is made up afresh each time it is sent. */
const meant = (body: string) => body.replace(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/gi, 'id').replace(/\b1[6-9]\d{8}(?:\d{3})?\b/g, 'time');
/** alike says whether two requests ask for the same thing. */
const alike = (a: Posted, b: Posted) => a.method === b.method && a.path === b.path && meant(a.body) === meant(b.body);
/** repeated is the request that was sent again while it was still being
 *  answered, if one was. A request
 *  carrying the same idempotency key twice is one the server can fold. */
export function repeated(all: readonly Posted[]): { readonly request: Posted; readonly times: number } | undefined {
  for (const request of all) {
    if (request.key || KEYED.test(request.body)) {
      // A key that is the same both times is one the server can fold. One made
      // anew for each press is no key at all.
      const folded = all.some((o) => o !== request && o.path === request.path && o.key === request.key && o.body === request.body);
      if (folded || (request.key && !all.some((o) => o !== request && o.key && o.key !== request.key))) continue;
    }
    const again = all.filter((o) => o !== request && o.began >= request.began && o.began < (request.ended ?? Infinity) && alike(o, request)).length;
    if (again > 0) return { request, times: again + 1 };
  }
  return undefined;
}
export function doubleSubmit(url: string, name: string, hit: { readonly request: Posted; readonly times: number }, how: 'press' | 'enter' = 'press'): UIObservation {
  const what = `${hit.request.method} ${hit.request.path}`;
  return {
    kind: 'double_submit', severity: 'defect', url, control: name, confidence: 'high',
    detail: `${how === 'enter' ? `Pressing Enter twice in the form with "${name}"` : `Pressing "${name}" twice quickly`} sent ${what} ${hit.times} times with the same contents, while the first was still being answered.`,
    fix: 'Disable the control while the request is in flight, and give the request an idempotency key so the server can fold a repeat.',
    measured: { request: what, times: hit.times },
  };
}

interface Listed { readonly name: string; readonly role: 'button' | 'link'; readonly as: Control['role']; readonly form: boolean; readonly state: boolean; readonly away: boolean; /** waits is that its form has to be filled in first. */ readonly waits?: true }
/** listControls is what can be pressed now, and with asleep also what can be pressed once
 *  its form is filled in. */
export async function listControls(pw: PWPage, asleep = false): Promise<Listed[]> {
  const out: Listed[] = [];
  for (const c of asleep ? await orAsleep(pw) : await controls(pw)) {
    if (c.name.length > 60 || out.some((o) => o.name === c.name)) continue;
    out.push({ name: c.name, role: c.role === 'link' ? 'link' : 'button', as: c.role, form: c.form, state: c.state, away: c.away, ...(c.waits ? { waits: true as const } : {}) });
  }
  return out;
}

/** effectOf presses once and says whether anything at all came of it. */
async function effectOf(pw: PWPage, press: () => Promise<void>): Promise<boolean> {
  let happened = false;
  const yes = () => { happened = true; };
  const events = ['filechooser', 'request', 'popup', 'download', 'dialog', 'framenavigated'] as const;
  for (const e of events) (pw.on as (n: string, f: () => void) => void)(e, yes);
  const dialog = (d: { dismiss: () => Promise<void> }) => { void d.dismiss().catch(() => undefined); };
  pw.on('dialog', dialog);
  try {
    await pw.evaluate(() => {
      const w = window as unknown as { __afEffect: boolean };
      w.__afEffect = false;
      const yes = () => { w.__afEffect = true; };
      new MutationObserver(yes).observe(document, { subtree: true, childList: true, characterData: true, attributes: true });
      addEventListener('scroll', yes, { capture: true, once: true });
      // A form that refuses to send tells the person in the browser's own
      // bubble, which changes nothing in the document. It is still an answer.
      addEventListener('invalid', yes, { capture: true, once: true });
      // Focus landing on the control is the press itself. Focus landing
      // anywhere else is something the page did.
      addEventListener('focusin', (e) => { if (!(e.target as Element).matches('a, button, summary, input[type=submit], [role=button]')) yes(); }, { capture: true });
      // Copying to the clipboard is an effect nobody can see from the outside.
      if (navigator.clipboard) for (const k of ['writeText', 'write'] as const) { const was = navigator.clipboard[k].bind(navigator.clipboard) as (a: never) => Promise<void>; Object.defineProperty(navigator.clipboard, k, { configurable: true, value: (a: never) => { yes(); return was(a); } }); }
      document.addEventListener('copy', yes, { once: true });
      // Nor a print window, a share sheet or a file picker.
      window.print = yes; if ('share' in navigator) Object.defineProperty(navigator, 'share', { configurable: true, value: async () => { yes(); } });
    });
    await press();
    // An answer this inspection still holds is what the page may be waiting for.
    const last = Date.now() + 40_000;
    for (let i = 0; i < 15 && !happened; i++) {
      await pw.waitForTimeout(100);
      if (holding(pw)) i = -1;
      if (Date.now() > last) throw new Error('the application refused requests for coming too fast (HTTP 429) the whole time');
      if (await pw.evaluate(() => (window as unknown as { __afEffect: boolean }).__afEffect).catch(() => true)) return true;
    }
    return happened;
  } finally {
    for (const e of events) (pw.off as (n: string, f: () => void) => void)(e, yes);
    pw.off('dialog', dialog);
  }
}

/** inBatches runs work a few at a time, because a page each is a lot of pages. */
export async function inBatches<T, R>(items: readonly T[], size: number, act: (t: T) => Promise<R>): Promise<R[]> {
  const out: R[] = new Array<R>(items.length);
  let next = 0;
  await Promise.all(Array.from({ length: Math.min(size, items.length) }, async () => {
    while (next < items.length) { const i = next++; out[i] = await act(items[i]!); }
  }));
  return out;
}

/** answers is whether the page has code of its own on a control. A control nobody wired
 *  may be waiting for a script that never came. One that has code ran it. */
async function answers(pw: PWPage, it: Locator): Promise<boolean> {
  // React listens at the top of the page and keeps what a control does beside it.
  const react = await it.evaluate((el) => {
    (window as unknown as { __afControl: Element }).__afControl = el;
    const props = Object.entries(el).find(([k]) => k.startsWith('__reactProps$'))?.[1] as { onClick?: unknown } | undefined;
    return props?.onClick !== undefined;
  });
  if (react) return true;
  const cdp = await ofTheBrowser('opening a line to a page', pw.context().newCDPSession(pw));
  try {
    const { result } = await ofTheBrowser('finding a control', cdp.send('Runtime.evaluate', { expression: 'window.__afControl' }));
    if (!result.objectId) return false;
    const { listeners } = await ofTheBrowser('reading what a control listens to', cdp.send('DOMDebugger.getEventListeners', { objectId: result.objectId }));
    return listeners.some((l) => /^(?:click|mousedown|mouseup|pointerdown|pointerup)$/.test(l.type));
  } finally { void cdp.detach().catch(() => undefined); }
}

/** ANSWER is how long a page is given for its answers before a control on it is called
 *  dead. A question refused for coming too fast is held for up to 25 seconds. */
const ANSWER = 30_000;

/** LATE is how long two presses are waited for on a slow machine, before it is said that
 *  they could not be compared. */
const LATE = 10_000;
/** HEARD is how long after a change on a page we may still hear of the answer that made it,
 *  and how long before a press an answer may have come that is drawn only after it. */
const HEARD = 500;
const TOO_LATE = 'the first had been answered before the second came';
const pause = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));
/** upTo waits for something, and no longer than a time. */
const upTo = (ms: number, it: Promise<void>) => new Promise<void>((r) => { const t = setTimeout(r, ms); void it.then(() => { clearTimeout(t); r(); }); });

/** hold puts something between a page and what it asks for. */
const hold = (pw: PWPage, act: (route: Route) => Promise<void>) => ofTheBrowser('holding requests', pw.route('**/*', act));

/** works is whether a page says that it is still at work. */
async function works(pw: PWPage): Promise<boolean> { const s = await readState(pw); return s.busy || saysLoading(s.text); }
const NOT_COME = `what a press sends did not come within ${LATE / 1_000} seconds`;
/** listed names them, the first twenty of very many. */
export const listed = (names: readonly string[]) => { const some = names.slice(0, 20).map((n) => `"${n}"`); const last = names.length > 20 ? `${names.length - 20} more` : some.pop()!; return some.length > 0 ? `${some.join(', ')} and ${last}` : last; };
/** Unkept is a control that is named with the others of its kind, in one line. */
class Unkept extends Error {}
/** cameBy waits for what a press sends. Most presses send nothing, so it is over soon,
 *  unless something is known to come: this control has sent before, or the page began to
 *  say that it is at work. When that does not come, nobody can say what the press did.
 *  unkept are the controls that were waited for on the word of the page alone, and for
 *  nothing. After the first of them such a word counts for nothing on that page, or a
 *  page full of them would take minutes. */
async function cameBy(pw: PWPage, name: string, unkept: Set<string>, came: () => boolean, soon: number, expected: boolean, idle: boolean): Promise<boolean> {
  const from = Date.now();
  while (!came()) {
    const over = Date.now() - from;
    if (over >= soon && !expected) {
      if (!(idle && await works(pw))) return came();
      if ((unkept.size > 0 || over >= LATE) && !came()) { unkept.add(name); throw new Unkept(NOT_COME); }
    } else if (over >= LATE) throw new Error(NOT_COME);
    await pause(50);
  }
  return true;
}

export interface SweepRun { readonly open: () => Promise<Watched>; readonly url: string; readonly seed: string; readonly maxControls?: number; /** only narrows it to what is asked about. */ readonly only?: { readonly controls: ReadonlySet<string>; readonly hurried: boolean; readonly search: boolean }; readonly enter?: (pw: PWPage) => Promise<void> }

export async function sweep(o: SweepRun): Promise<Reading> {
  const observations: UIObservation[] = [];
  const missing: string[] = [];
  const visit = async <T>(act: (p: Watched) => Promise<T>): Promise<T> => {
    const p = await o.open();
    try { if (o.enter) await o.enter(p.pw); else await p.pw.goto(o.url, { waitUntil: 'load', timeout: 30_000 }); await settle(p.pw); return await act(p); } finally { await p.close(); }
  };
  const why = (e: unknown) => (e instanceof Error ? e.message : String(e)).split('\n')[0]!;

  const found = await visit(async ({ pw }) => ({ controls: await listControls(pw, true), searches: await searchBoxes(pw) }));
  const safe = found.controls.filter((c) => {
    if (!destructive(c.name)) return true;
    missing.push(`Did not press "${c.name}" on ${o.url}: it looks like it destroys state.`);
    return false;
  });
  const cap = o.maxControls ?? 25;
  const all = safe.filter((c) => !c.away);
  const choices = all.slice(0, cap).filter((c) => c.role === 'button' && !c.form && !c.waits).slice(0, 8);
  // What is asked about is pressed wherever it stands on the page. Two choices in a hurry
  // are pressed by themselves first, because that tells which of them ask something.
  const chosen = (o.only ? all.filter((c) => o.only!.controls.has(c.name) || (o.only!.hurried && choices.includes(c))) : all).slice(0, cap);
  if (safe.length > cap) missing.push(`Only the first ${cap} of ${safe.length} controls on ${o.url} were pressed.`);

  const endless = new Set<string>();
  // What one press of a control sent, by its name: something new, or a question.
  const sends = new Set<string>(); const questions = new Set<string>(); const unkept = new Set<string>();
  // Which of those were not compared, and which were not tried before another choice.
  const notTwice = new Set<string>(); const notChosen = new Set<string>();
  await inBatches(chosen, 4, async (c) => {
    const at = (pw: PWPage) => find(pw, { name: c.name, role: c.as });
    // Once and once more, for a control that does nothing. The form is left
    // empty: a form that refuses to send moves the focus, and that is an answer.
    if (!c.state && !c.waits) {
      try {
        let wired = false;
        const press = (patient: boolean) => visit(async ({ pw }) => {
          if (patient) { await answered(pw, ANSWER, endless); await settle(pw); }
          // Found before the watching begins, because finding it leaves a mark.
          const it = await at(pw);
          const early = asking(pw, endless).length > 0;
          // Whether an answer comes to what was asked before the press, or came just now and
          // may be drawn only after it. What a page asks again and again does not count.
          let told = toldWithin(pw, HEARD); const since = new Set<Request>(); const old = (r: Request) => { if (!since.has(r) && /^(?:fetch|xhr)$/.test(r.resourceType()) && !repeats(pw, r)) told = true; };
          pw.on('request', (r) => { since.add(r); }); pw.on('response', (r) => { old(r.request()); }); pw.on('requestfinished', old);
          // One that is given up, because the press leads to another page, was not answered.
          pw.on('requestfailed', (r) => { if (!/ABORTED/i.test(r.failure()?.errorText ?? '')) old(r); });
          pw.on('request', (r) => { if (!/^(?:fetch|xhr)$/.test(r.resourceType())) return; if (posted(r)) sends.add(c.name); else if (r.method() === 'GET') questions.add(c.name); });
          for (let i = 0; i < 2; i++) if (await effectOf(pw, () => click(it, 3_000, { noWaitAfter: true }))) {
            // What changed may be that answer, and says nothing of the control.
            for (const until = Date.now() + HEARD; early && !told && Date.now() < until;) await pause(50);
            if (!told) return 'alive';
            if (!patient) return 'early';
            throw new Error('an answer the page had asked for before came while it was pressed, so nobody can say what the press did');
          }
          wired = await answers(pw, it).catch(() => false);
          return early ? 'early' : 'dead';
        });
        // A link may have asked for its page before anybody pressed it. Until the
        // answer is there, a press asks nothing more and changes nothing. So it is
        // pressed again on a page that has its answers, and that press decides, also when
        // something changed: it may have been the answer. A new page, because on this one
        // the first press may still open the other.
        let came = await press(false);
        if (came === 'early') came = await press(true);
        if (came !== 'alive') {
          observations.push({
            kind: 'dead_control', severity: 'defect', url: o.url, control: c.name, confidence: 'high',
            detail: `Pressing "${c.name}" twice did nothing at all: no change on the page, no request, no navigation, no message.`,
            fix: 'Wire it up, or remove it. If it cannot be used yet, disable it and say why.', measured: { presses: 2, waitedMs: 1500, wired: wired ? 'yes' : 'no' },
          });
          return;
        }
      } catch (e) { missing.push(`Could not press "${c.name}" on ${o.url}: ${why(e)}`); return; }
    }
    if (c.role === 'link') return;
    try {
      // By hand, and for a form from the keyboard as well: a button that ignores
      // a second press says nothing about a second Enter.
      for (const how of c.form ? ['press', 'enter'] as const : ['press'] as const) if (await visit(async ({ pw }) => {
        if ((c.form || c.waits) && !(await ready(pw, { name: c.name, role: c.as }, o.seed)).on) throw new StaysOff(c.name);
        const posts = await trackPosts(pw);
        // The answer is held back until both presses are made, and then for the length of
        // an ordinary slow one. It would come back between the two on a local machine, and
        // on one that is slow to press, and hide this.
        let twice = false; let late = false; let both: () => void = () => undefined; const made = new Promise<void>((ok) => { both = ok; });
        await hold(pw, async (route) => {
          if (posted(route.request())) { await upTo(LATE, made); late ||= !twice; await pause(700); }
          await route.fallback().catch(() => undefined);
        });
        const it = await at(pw);
        await patiently(it, (timeout) => it.scrollIntoViewIfNeeded({ timeout }), 3_000);
        const box = await it.boundingBox();
        if (!box) throw new Error('it was not to be seen');
        const field = how === 'enter' ? it.locator('xpath=ancestor::form[1]').locator('input:not([type=checkbox]):not([type=radio]):not([type=hidden])').filter({ visible: true }).last() : undefined;
        if (field && await field.count() === 0) return false;
        if (field) await patiently(field, (timeout) => field.focus({ timeout }), 2_000, { by: 'keyboard' });
        const idle = !await works(pw); const begun = Date.now();
        for (let i = 0; i < 2; i++) { if (field) await field.press('Enter', { timeout: 2_000 }); else await pw.mouse.click(box.x + box.width / 2, box.y + box.height / 2); if (i === 0) await pw.waitForTimeout(60); }
        twice = true; both(); const pressed = Date.now();
        await pw.waitForTimeout(1_200);
        // The second press takes as long to send something as the first one did.
        if (await cameBy(pw, c.name, unkept, () => posts.sent.length > 0, 0, sends.has(c.name), idle)) await pause(Math.min(LATE, pressed + 2 * (posts.sent[0]!.began - begun) - Date.now()));
        const hit = await sentTwice(posts, c.as);
        if (!hit && late) throw new Error(TOO_LATE);
        if (hit) observations.push(doubleSubmit(o.url, c.name, hit, how));
        return !!hit;
      })) break;
    } catch (e) { if (e instanceof Unkept) notTwice.add(c.name); else if (e instanceof StaysOff) missing.push(`Did not press "${c.name}" on ${o.url}: it stays disabled with what the agents type.`); else missing.push(`Could not compare two quick presses of "${c.name}" on ${o.url}: ${why(e)}`); }
  });

  // Two choices made one after the other, with the first answered last. What is
  // on the screen has to be about the second.
  try {
    const asks = new Map<string, Listed[]>();
    const some = o.only && !o.only.hurried ? [] : choices;
    const paths = await inBatches(some, 4, (c) => visit(async ({ pw }) => {
      let got: string | undefined; let any = false;
      pw.on('request', (r) => { if (!/^(?:fetch|xhr)$/.test(r.resourceType())) return; any = true; if (r.method() === 'GET') got ??= new URL(r.url()).pathname.replace(/[^/]*\d[^/]*/g, '#'); });
      const it = await find(pw, { name: c.name, role: c.as }); const idle = !await works(pw);
      await click(it, 3_000); await pw.waitForTimeout(250);
      await cameBy(pw, c.name, unkept, () => any, 1_250, questions.has(c.name), idle);
      return got;
    }).catch((e: unknown) => {
      if (e instanceof Unkept) { notChosen.add(c.name); return undefined; }
      // Said once for each control, or the page would count as one that was looked at.
      const not = `Could not press "${c.name}" `; if (!missing.some((m) => m.startsWith(not))) missing.push(`${not}before another choice on ${o.url}: ${why(e)}`);
      return undefined;
    }));
    some.forEach((c, i) => { const path = paths[i]; if (path) asks.set(path, [...(asks.get(path) ?? []), c]); });
    for (const [path, all] of asks) {
      if (all.length < 2) continue;
      const [a, b] = [all[0]!, all[1]!];
      const ask = (hurried: boolean) => visit(async ({ pw }) => {
        let n = 0; let twice = false; let late = false; let second: () => void = () => undefined; const answered = new Promise<void>((ok) => { second = ok; });
        await hold(pw, async (route) => {
          if (!hurried || !/^(?:fetch|xhr)$/.test(route.request().resourceType()) || route.request().method() !== 'GET') { await route.fallback(); return; }
          const mine = n++;
          if (mine === 0) { await upTo(6_000, answered); late ||= !twice; await pause(600); }
          await route.fallback().catch(() => undefined);
        });
        await click(await find(pw, { name: a.name, role: a.as }), 3_000);
        if (hurried) await pw.waitForTimeout(120); else await settle(pw, 6_000);
        const got = pw.waitForResponse((r) => /^(?:fetch|xhr)$/.test(r.request().resourceType()), { timeout: 5_000 }).catch(() => undefined);
        await click(await find(pw, { name: b.name, role: b.as }), 3_000);
        const answer = await got; twice = answer !== undefined || n < 2; second();
        await pw.waitForTimeout(900); await settle(pw, 6_000);
        // The second may also have asked only after the first was let go.
        return { text: await pw.evaluate(() => document.body.innerText), late: late || (hurried && !answer && n > 1) };
      });
      const [{ text: quick, late }, { text: calm }, { text: again }] = await Promise.all([ask(true), ask(false), ask(false)]);
      if (calm !== again) missing.push(`The page shows something different each time "${a.name}" and then "${b.name}" are pressed on ${o.url}, so late answers could not be told apart.`);
      else if (quick === calm && late) missing.push(`Could not compare "${a.name}" and then "${b.name}" pressed quickly on ${o.url}: ${TOO_LATE}.`);
      else if (quick !== calm) observations.push({
        kind: 'stale_response', severity: 'defect', url: o.url, control: b.name, confidence: 'high',
        detail: `Pressing "${a.name}" and then "${b.name}" before the first has been answered leaves the page showing something other than "${b.name}" does by itself, because the late answer is drawn over the later choice.`,
        fix: 'Cancel the earlier request, or ignore an answer that is not to the latest choice.', measured: { request: path, first: a.name },
      });
    }
  } catch (e) { missing.push(`Could not try two choices in a hurry on ${o.url}: ${why(e)}`); }

  // In the order of the page, so that a second try says the same.
  const named = (some: (name: string) => boolean) => chosen.map((c) => c.name).filter(some);
  const work = (names: readonly string[]) => `on ${o.url}: the page says that it is at work, and ${NOT_COME}.${names.length > 1 ? ' After one of them the others were not waited for that long.' : ''}`;
  const pressed = named((n) => notTwice.has(n)); if (pressed.length > 0) missing.push(`Could not compare two quick presses of ${listed(pressed)} ${work(pressed)}`);
  // One that was compared all the same was still not tried here. Alone it has no other choice.
  const before = named((n) => notChosen.has(n) && !notTwice.has(n));
  if (before.length > 0 && chosen.filter((c) => c.role === 'button' && !c.form).length > 1) {
    // Where others had been waited for already, nobody waited for these.
    const not = `on ${o.url}: the page says that it is at work, and after it had sent nothing for ${LATE / 1_000} seconds for another control, ${before.length > 1 ? 'these were' : 'this one was'} not waited for that long.`;
    missing.push(`Could not try ${listed(before)} before another choice ${notTwice.size > 0 ? not : work(before)}`);
  }

  for (const index of o.only && !o.only.search ? [] : found.searches) {
    try {
      // A word from the page whose first letters find something else. Where the two
      // find the same, an answer that comes too late looks like the right one.
      const words = await visit(async ({ pw }) => pw.evaluate(() => { const of = (s: string) => [...document.querySelectorAll(s)].filter((e) => e.checkVisibility()).flatMap((e) => (e as HTMLElement).innerText.split(/[^\p{L}]+/u)); const all = [...of('main li h2, main li h3, main li strong, main li a, main td:first-child, main article h2, main article h3'), ...of('main li, main td, main h2, main h3, li, td')]; return [...new Set(all.filter((w) => w.length >= 5 && w.length <= 10).map((w) => w.toLowerCase()))].slice(0, 4); }));
      const word = await visit(async ({ pw }) => {
        const box = pw.locator(SEARCH).nth(index); const found = async (w: string) => { await box.fill(w); await pw.waitForTimeout(350); await settle(pw, 4_000, 400); return pw.evaluate(() => document.body.innerText); };
        for (const w of [...words, 'order']) if (await found(w) !== await found(w.slice(0, 2))) return w;
        return 'order';
      });
      const ask = (type: boolean) => visit(async ({ pw }) => {
        const box = pw.locator(SEARCH).nth(index);
        let n = 0; let open = 0;
        await hold(pw, async (route) => {
          if (!/^(?:fetch|xhr)$/.test(route.request().resourceType())) { await route.fallback(); return; }
          open++;
          // The first question is held the longest, which is the order answers
          // come back in when a short search matches more rows.
          await new Promise((r) => setTimeout(r, type ? Math.max(0, 2_600 - n++ * 1_500) : 0));
          await route.fallback().catch(() => undefined);
          open--;
        });
        // The way people do: the first letters, a look, and the rest. Typed in one
        // breath, a page that waits for a pause asks only once.
        if (type) { await box.pressSequentially(word.slice(0, 2), { delay: 60 }); await pw.waitForTimeout(450); await box.pressSequentially(word.slice(2), { delay: 60 }); } else await box.fill(word);
        await pw.waitForTimeout(400);
        for (let i = 0; i < 40 && open > 0; i++) await pw.waitForTimeout(100);
        await settle(pw, 5_000, 900);
        return pw.evaluate(() => document.body.innerText);
      });
      const [typed, once, again] = await Promise.all([ask(true), ask(false), ask(false)]);
      if (once !== again) missing.push(`The search on ${o.url} answers the same question differently each time, so late answers could not be told apart.`);
      else if (typed !== once) {
        observations.push({
          kind: 'stale_response', severity: 'defect', url: o.url, control: 'search', confidence: 'high',
          detail: 'Typed quickly, the search ends up showing the answer to an earlier, shorter search. Entered in one go, it shows the right one.',
          fix: 'Cancel the earlier request, or ignore an answer that is not to the latest question.', measured: { typed: word },
        });
      }
    } catch (e) { missing.push(`Could not try the search on ${o.url}: ${why(e)}`); }
  }
  return { observations, missing };
}

const SEARCH = 'input[type=search], [role=searchbox], input[name*="search" i], input[placeholder*="search" i], input[aria-label*="search" i]';
async function searchBoxes(pw: PWPage): Promise<number[]> {
  return pw.locator(SEARCH).evaluateAll((all) => all.map((e, i) => (e.checkVisibility() ? i : -1)).filter((i) => i >= 0).slice(0, 3));
}
