// What went wrong while somebody was looking at a page that seemed fine.
//
// A server rendered page whose script never arrived shows every word it was
// meant to and does nothing. A handler that throws after printing "Saved" shows
// "Saved". Neither can be found by reading, so this listens.

import type { BrowserContext, Page as PWPage, Request, Response } from 'playwright';
import { equip, follow } from './control.ts';
import { hostHashes, safeWords } from './said.ts';
import type { Reading, UIObservation } from './types.ts';

const HYDRATION = /hydrat(?:ion|ing|ed)[^\n]{0,80}(?:fail|mismatch|error|did ?n[o']t match|text content)|(?:fail|mismatch|error)[^\n]{0,60}hydrat|text content does not match server|Minified React error #(?:418|419|421|422|423|425)\b/i;

/** MACHINE is a request that failed because the network of this machine went away or
 *  was changed under the browser, which starting a container beside it does. It
 *  says nothing about the application. */
export const MACHINE = /ERR_(?:NETWORK_CHANGED|INTERNET_DISCONNECTED)/;
/** BROKEN_BY_IT are the findings that a page without its file brings about. */
const BROKEN_BY_IT: ReadonlySet<string> = new Set(['uncaught_error', 'hydration_mismatch', 'script_failed']);

/** CUT is a connection the server's side closed before it answered. */
const CUT = /ERR_(?:EMPTY_RESPONSE|CONNECTION_(?:RESET|CLOSED))/;

interface Shifts { __afShift: number; __afShifted: string; __afCount?: () => void }

export class Watch {
  readonly #pw: PWPage;
  #found: UIObservation[] = [];
  #action = 'opening the page';
  #injecting = false;
  readonly #ours = new WeakSet<Request>();
  /** from is the page each request was asked by, noted while it was still there. */
  readonly #from = new WeakMap<Request, string>();
  /** reading are the answers still being read for what they say. */
  readonly #reading = new Set<Promise<void>>();
  /** lost is true once this machine dropped something the application asked for,
   *  which spoils whatever was being judged. It stays true when another page is
   *  opened, because what was judged before that was spoiled all the same. */
  lost = false;
  #seen = new Set<string>();
  readonly #asked = new Map<string, number[]>();
  #stormed = false;
  /** Which load of a document each finding belongs to, and the loads in which
   *  this machine dropped one of the page's own files. */
  #load = 0;
  readonly #loadOf = new WeakMap<UIObservation, number>();
  readonly #dropped = new Set<number>();
  readonly #unsaid: string[] = [];

  private constructor(pw: PWPage) { this.#pw = pw; }

  /** While true, failures are the inspection's own and are not reported. A
   *  request is judged by when it STARTED: one that began while we were
   *  failing things and ended after is still ours. */
  get injecting(): boolean { return this.#injecting; }
  set injecting(on: boolean) { this.#injecting = on; }

  did(action: string): void { this.#action = action; }

  /** owns marks a request whose failure this inspection caused. */
  owns(request: Request): void { this.#ours.add(request); }

  static async attach(context: BrowserContext, pw: PWPage, known: Known = {}): Promise<Watch> {
    const w = new Watch(pw);
    await equip(context); follow(pw);
    await context.addInitScript(() => {
      const s = window as unknown as Shifts;
      s.__afShift = 0; s.__afShifted = '';
      type Entry = { value: number; hadRecentInput: boolean; sources?: { node?: Node }[] };
      const count = (all: PerformanceEntryList) => {
        for (const e of all as unknown as Entry[]) {
          if (e.hadRecentInput) continue;
          s.__afShift += e.value;
          const n = e.sources?.[0]?.node;
          if (!s.__afShifted && n) s.__afShifted = (n.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 80);
        }
      };
      try {
        const seen = new PerformanceObserver((list) => count(list.getEntries()));
        seen.observe({ type: 'layout-shift', buffered: true });
        // What was drawn and not yet handed over, which on a busy page is late.
        s.__afCount = () => count(seen.takeRecords());
      } catch { /* A browser without the entry type measures no shift. */ }
    });
    pw.on('request', (r) => {
      if (r.isNavigationRequest() && r.frame() === pw.mainFrame()) w.#load++;
      w.#from.set(r, asker(r, pw)); if (w.#injecting) w.#ours.add(r); else w.#count(r);
    });
    pw.on('pageerror', (e) => w.#error(e.message, e.stack));
    pw.on('console', (m) => { if (m.type() === 'error' && HYDRATION.test(m.text())) w.#error(m.text(), undefined); });
    pw.on('response', (r) => {
      if (r.status() < 400) return;
      const q = r.request();
      // Being asked too fast is said about this inspection, which is many people
      // from one address. It is counted where the asking is done.
      if (w.#ours.has(q) || !w.#sameOrigin(q) || r.status() === 429) return;
      const type = q.resourceType();
      if (type === 'script' || type === 'stylesheet') w.#asset(q, `answered HTTP ${r.status()}`);
      else if (r.status() >= 500) {
        const at = w.#where(q); const began = q.timing().startTime; const measured: Record<string, string | number> = { status: r.status(), action: w.#action, at: Date.now(), ...(began > 1e12 ? { started: Math.round(began) } : {}) };
        w.#add({
          kind: 'server_error', severity: 'defect', url: at, control: `${q.method()} ${path(q.url())}`, confidence: 'high',
          detail: `${q.method()} ${path(q.url())} answered HTTP ${r.status()} while ${w.#action}, with nothing made to fail on purpose.`,
          fix: 'Read af logs for the request and fix the error behind it.', measured,
        });
        const reading = readAnswer(r, known, measured);
        w.#reading.add(reading); void reading.finally(() => w.#reading.delete(reading));
      }
    });
    pw.on('requestfailed', (q) => {
      const type = q.resourceType();
      // An aborted request is a page that moved on, not a file that is missing.
      if (w.#ours.has(q) || !w.#sameOrigin(q) || /ERR_ABORTED/.test(q.failure()?.errorText ?? '')) return;
      if (MACHINE.test(q.failure()?.errorText ?? '')) {
        w.lost = true;
        if (type === 'script' || type === 'stylesheet') { w.#dropped.add(w.#load); w.#unsaid.push(`${path(w.#where(q))} lost its ${type} ${path(q.url())}`); }
        return;
      }
      const how = q.failure()?.errorText ?? 'failed to load';
      if (type === 'script' || type === 'stylesheet') w.#asset(q, how);
      else if (/^(?:document|xhr|fetch)$/.test(type) && CUT.test(how)) w.#add({
        kind: 'server_error', severity: 'defect', url: w.#where(q), control: `${q.method()} ${path(q.url())}`, confidence: 'high',
        detail: `${q.method()} ${path(q.url())} was cut off without an answer while ${w.#action}, with nothing made to fail on purpose.`,
        fix: 'Read af logs for the request. Something closes the connection before an answer is written.', measured: { action: w.#action, at: Date.now(), cut: 1 },
      });
    });
    return w;
  }

  /** take returns what was seen since the last call. A page that moved is not in
   *  it: how far one moves depends on which answers happened to be late, so that
   *  is measured by itself, with the answers held. */
  async take(): Promise<Reading> {
    await Promise.race([Promise.all(this.#reading), new Promise((r) => setTimeout(r, 1_000))]);
    // A page without one of its files throws because of that, so those findings go
    // with it. An answer of 500 is the server's own and stays. This is about what
    // is reported, and ends with the next document. `lost` does not end.
    const missing = this.#unsaid.splice(0).map((what) => `The network of this machine changed while a page was loading, so what broke on that visit was not judged: ${what}.`);
    const out = this.#found.filter((o) => {
      if (!this.#dropped.has(this.#loadOf.get(o) ?? -1) || !BROKEN_BY_IT.has(o.kind)) return true;
      this.#seen.delete(`${o.kind}|${o.url}|${o.control}`);
      return false;
    });
    for (const n of this.#dropped) if (n !== this.#load) this.#dropped.delete(n);
    this.#found = [];
    return { observations: out, missing };
  }

  /** shifted is how far the page has moved since it was last asked. */
  async shifted(): Promise<{ readonly value: number; readonly what: string }> {
    // Two frames, because a movement is only counted once it has been drawn.
    return this.#pw.evaluate(async () => {
      const draw = (window as unknown as { __afDraw?: typeof requestAnimationFrame }).__afDraw ?? requestAnimationFrame;
      await new Promise((r) => draw(() => draw(() => { const c = new MessageChannel(); c.port1.onmessage = r; c.port2.postMessage(0); })));
      const s = window as unknown as Partial<Shifts>;
      s.__afCount?.();
      const out = { value: s.__afShift ?? 0, what: s.__afShifted ?? '' };
      s.__afShift = 0; s.__afShifted = '';
      return out;
    });
  }

  /** listen stays with a page that keeps asking the same thing until it has
   *  either stopped or been counted. A page that asks once costs no time. */
  async listen(): Promise<void> {
    const often = () => { const now = Date.now(); return [...this.#asked.values()].some((all) => all.filter((t) => now - t < 1_500).length >= 3); };
    for (let i = 0; i < 16 && often() && !this.#stormed; i++) await this.#pw.waitForTimeout(200);
  }

  /** count notices one question asked over and over. A poll every few seconds is
   *  a design; fifteen in three seconds is a loop that is still running. */
  #count(q: Request): void {
    if (!/^(?:fetch|xhr)$/.test(q.resourceType()) || !this.#sameOrigin(q)) return;
    const at = this.#where(q); const what = `${q.method()} ${path(q.url())}`; const key = `${at.split('#')[0]} ${what}`; const now = Date.now();
    const recent = (this.#asked.get(key) ?? []).filter((t) => now - t < 3_000); recent.push(now); this.#asked.set(key, recent);
    if (recent.length < 15) return;
    this.#stormed = true;
    this.#add({
      kind: 'request_storm', severity: 'defect', url: at, control: what, confidence: 'high',
      detail: `The page asked for ${what} ${recent.length} times in three seconds and did not stop, while ${this.#action}.`,
      fix: 'Look for a request whose answer starts the next one, or a timer set again on every render.', measured: { times: recent.length },
    });
  }

  #where(q: Request): string {
    const at = this.#from.get(q) ?? this.#pw.url();
    return at.startsWith('http') ? at : q.url();
  }

  #sameOrigin(q: Request): boolean {
    try { return new URL(q.url()).origin === new URL(this.#where(q)).origin; } catch { return false; }
  }

  #asset(q: Request, how: string): void {
    this.#add({
      kind: 'script_failed', severity: 'defect', url: this.#where(q), control: path(q.url()), confidence: 'high',
      detail: `The page asked for its own ${q.resourceType()} ${path(q.url())}, which ${how}. The words are on the page and what that file does is not.`,
      fix: 'Serve the file, or stop asking for it.', measured: { resource: q.resourceType() },
    });
  }

  #error(message: string, stack: string | undefined): void {
    const first = message.split('\n')[0]!.slice(0, 200);
    const line = stack?.split('\n').find((l) => /:\d+:\d+/.test(l))?.trim().slice(0, 200);
    const hydration = HYDRATION.test(message);
    this.#add({
      kind: hydration ? 'hydration_mismatch' : 'uncaught_error', severity: 'defect', url: this.#pw.url(), control: first, confidence: 'high',
      detail: hydration
        ? `What the server rendered is not what the browser rendered: ${first}`
        : `The page threw an error nothing caught while ${this.#action}: ${first}${line ? ` (${line})` : ''}`,
      fix: hydration ? 'Render the same thing in both places, and move what differs into an effect.' : 'Fix the error, or catch it and tell the person what happened.',
      measured: { action: this.#action },
    });
  }

  #add(o: UIObservation): void {
    const key = `${o.kind}|${o.url}|${o.control}`;
    if (this.#seen.has(key)) return;
    this.#seen.add(key);
    this.#loadOf.set(o, this.#load);
    this.#found.push(o);
  }
}

function path(url: string): string {
  try { return new URL(url).pathname; } catch { return url.split('?')[0]!; }
}

/** asker is the page that made a request. By the time anybody here hears of it
 *  the person may be on the next page, so the request's own word is taken. A page
 *  that is itself being opened answers for itself. */
function asker(q: Request, pw: PWPage): string {
  if (q.isNavigationRequest() && q.method() === 'GET') return q.url();
  const said = q.headers()['referer']; const now = pw.url();
  return said?.startsWith('http') && said !== now.split('#')[0] ? said : now;
}

/** Known is what the engine hands over to read an error by: the hosts it may name,
 *  and the key under which any other is hashed. */
export interface Known { readonly hosts?: readonly string[]; readonly hostKey?: string }

/** readAnswer adds what a failed answer says, in safe words, and when it ended.
 *  at is the end of the very request that started is the start of. */
async function readAnswer(r: Response, known: Known, into: Record<string, string | number>): Promise<void> {
  const body = await r.text().catch(() => '');
  const { startTime, responseEnd } = r.request().timing();
  if (into['started'] !== undefined && responseEnd > 0) into['at'] = Math.round(startTime + responseEnd);
  if (/html/i.test(r.headers()['content-type'] ?? '')) return;
  const said = safeWords(body, known.hosts); if (said) into['said'] = said;
  const hashes = hostHashes(body, known.hostKey); if (hashes.length > 0) into['saidHosts'] = hashes.join(',');
}
