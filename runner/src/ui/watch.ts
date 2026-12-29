// What went wrong while somebody was looking at a page that seemed fine.
//
// A server rendered page whose script never arrived shows every word it was
// meant to and does nothing. A handler that throws after printing "Saved" shows
// "Saved". Neither can be found by reading, so this listens.

import type { BrowserContext, Page as PWPage, Request } from 'playwright';
import { same } from './asked.ts';
import { equip, follow } from './control.ts';
import type { Reading, UIObservation } from './types.ts';

const HYDRATION = /hydrat(?:ion|ing|ed)[^\n]{0,80}(?:fail|mismatch|error|did ?n[o']t match|text content)|(?:fail|mismatch|error)[^\n]{0,60}hydrat|text content does not match server|Minified React error #(?:418|419|421|422|423|425)\b/i;

/** UNANIMATED is what a browser says when it leaves out the animation between two
 *  views, because the next one began or the window changed. The page itself has
 *  changed all the same, so nobody using it is missing anything. */
const UNANIMATED = /^(?:Uncaught (?:\(in promise\) )?)?(?:(?:AbortError|InvalidStateError): )?Transition was (?:skipped|aborted because of invalid state)\b/;

/** MACHINE is a file or an answer the browser dropped because the network of the machine it
 *  runs on changed, as it does whenever another job starts or stops a container.
 *  The application did nothing, and its next visitor gets it. */
export const MACHINE = /ERR_(?:NETWORK_CHANGED|INTERNET_DISCONNECTED)/;
/** CUT is a connection that the other side closed. The browser asks again by itself when
 *  it had only kept an old connection for too long, so one that is heard of here was new. */
const CUT = /ERR_(?:EMPTY_RESPONSE|CONNECTION_(?:RESET|CLOSED))/;
/** BROKEN_BY_IT are the findings that a page without its file brings about. */
const BROKEN_BY_IT: ReadonlySet<string> = new Set(['uncaught_error', 'hydration_mismatch', 'script_failed']);

const watches = new WeakMap<PWPage, Watch>();
/** heldBack says that this inspection let a page wait for an answer longer than the
 *  application would have. How the page moves when it comes is not the page's own. */
export const heldBack = async <T>(pw: PWPage, until: () => Promise<T>): Promise<T> => {
  watches.get(pw)?.waited(); holds.set(pw, (holds.get(pw) ?? 0) + 1);
  try { return await until(); } finally { holds.set(pw, holds.get(pw)! - 1); }
};
const holds = new WeakMap<PWPage, number>();
/** holding says that the page waits for such an answer now, so that nothing happens
 *  after a press may be this inspection's doing. */
export const holding = (pw: PWPage): boolean => (holds.get(pw) ?? 0) > 0;

/** Moves is on which pages an inspection could judge how far the page moves, and on
 *  which it saw it move and could not say whose doing that was. */
export interface Moves { readonly judged: Set<string>; readonly held: Set<string> }

export class Watch {
  readonly #pw: PWPage;
  #found: UIObservation[] = [];
  #action = 'opening the page';
  #injecting = false;
  readonly #ours = new WeakSet<Request>();
  /** answered are the requests whose answer had begun. */
  readonly #answered = new WeakSet<Request>();
  /** from is the page each request was asked by, noted while it was still there. */
  readonly #from = new WeakMap<Request, string>();
  /** parts are the scripts, styles and workers. What one of them asks for names it as
   *  the one that asked, and it is a file of a page and not a page. */
  readonly #parts = new Set<string>();
  #seen = new Set<string>();
  readonly #asked = new Map<string, number[]>();
  #stormed = false;
  /** Which load of a document each finding belongs to, and the loads in which
   *  this machine dropped one of the page's own files. */
  #load = 0;
  readonly #loadOf = new WeakMap<UIObservation, number>();
  readonly #keyOf = new WeakMap<UIObservation, string>();
  readonly #dropped = new Set<number>();
  readonly #unsaid: string[] = [];
  #waited = -1;
  readonly #moves: Moves | undefined;

  private constructor(pw: PWPage, moves?: Moves) { this.#pw = pw; this.#moves = moves; watches.set(pw, this); }

  waited(): void { this.#waited = this.#load; }

  /** While true, failures are the inspection's own and are not reported. A
   *  request is judged by when it STARTED: one that began while we were
   *  failing things and ended after is still ours. */
  get injecting(): boolean { return this.#injecting; }
  set injecting(on: boolean) { this.#injecting = on; }

  did(action: string): void { this.#action = action; }

  /** owns marks a request whose failure this inspection caused. */
  owns(request: Request): void { this.#ours.add(request); }

  static async attach(context: BrowserContext, pw: PWPage, moves?: Moves): Promise<Watch> {
    const w = new Watch(pw, moves);
    await equip(context); follow(pw);
    await context.addInitScript(() => {
      const s = window as unknown as { __afShift: number; __afShifted: string };
      s.__afShift = 0; s.__afShifted = '';
      try {
        new PerformanceObserver((list) => {
          for (const e of list.getEntries() as unknown as { value: number; hadRecentInput: boolean; sources?: { node?: Node }[] }[]) {
            if (e.hadRecentInput) continue;
            s.__afShift += e.value;
            const n = e.sources?.[0]?.node;
            if (!s.__afShifted && n) s.__afShifted = (n.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 80);
          }
        }).observe({ type: 'layout-shift', buffered: true });
      } catch { /* A browser without the entry type measures no shift. */ }
    });
    pw.on('request', (r) => {
      if (r.isNavigationRequest() && r.frame() === pw.mainFrame()) w.#load++;
      if (/^(?:script|stylesheet)$/.test(r.resourceType())) w.#parts.add(r.url());
      w.#from.set(r, w.#asker(r)); if (w.#injecting) w.#ours.add(r); else w.#count(r);
    });
    pw.on('worker', (k) => { w.#parts.add(k.url()); });
    pw.on('pageerror', (e) => { if (!UNANIMATED.test(e.message)) w.#error(e.message, e.stack); });
    pw.on('console', (m) => { if (m.type() === 'error' && HYDRATION.test(m.text())) w.#error(m.text(), undefined); });
    pw.on('response', (r) => {
      w.#answered.add(r.request());
      if (r.status() < 400) return;
      const q = r.request();
      // Being asked too fast is said about this inspection, which is many people
      // from one address. It is counted where the asking is done.
      if (w.#ours.has(q) || !w.#sameOrigin(q) || r.status() === 429) return;
      const type = q.resourceType();
      if (type === 'script' || type === 'stylesheet') w.#asset(q, `answered HTTP ${r.status()}`);
      else if (r.status() >= 500) {
        w.#add({
          kind: 'server_error', severity: 'defect', url: w.#where(q), control: `${q.method()} ${path(q.url())}`, confidence: 'high',
          detail: `${q.method()} ${path(q.url())} answered HTTP ${r.status()} while ${w.#action}, with nothing made to fail on purpose.`,
          fix: 'Read af logs for the request and fix the error behind it.', measured: { status: r.status(), action: w.#action, at: Date.now() },
        });
      }
    });
    pw.on('requestfailed', (q) => {
      const type = q.resourceType();
      // An aborted request is a page that moved on, not a file that is missing.
      if (w.#ours.has(q) || !w.#sameOrigin(q) || /ERR_ABORTED/.test(q.failure()?.errorText ?? '')) return;
      const how = q.failure()?.errorText ?? 'failed to load';
      if (/^(?:document|xhr|fetch)$/.test(type) && CUT.test(how) && !w.#answered.has(q)) {
        w.#add({
          kind: 'server_error', severity: 'defect', url: w.#where(q), control: `${q.method()} ${path(q.url())}`, confidence: 'high',
          detail: `${q.method()} ${path(q.url())} was cut off without an answer while ${w.#action}, with nothing made to fail on purpose.`,
          fix: 'Read af logs for the request. Something closes the connection before an answer is written.', measured: { cut: 1, action: w.#action, at: Date.now() },
        });
      }
      const machine = MACHINE.test(how);
      if (type !== 'script' && type !== 'stylesheet' && !(machine && /^(?:fetch|xhr)$/.test(type))) return;
      if (machine) {
        const what = `${path(w.#where(q))} lost its ${type === 'xhr' || type === 'fetch' ? 'request' : type} ${path(q.url())}`;
        w.#dropped.add(w.#load); if (!w.#unsaid.includes(what)) w.#unsaid.push(what);
        return;
      }
      w.#asset(q, how);
    });
    return w;
  }

  /** take returns what was seen since the last call. */
  async take(): Promise<Reading> {
    const shift = await this.#pw.evaluate(() => {
      const s = window as unknown as { __afShift?: number; __afShifted?: string };
      const out = { value: s.__afShift ?? 0, what: s.__afShifted ?? '' };
      s.__afShift = 0; s.__afShifted = '';
      return out;
    }).catch(() => undefined);
    // A page without one of its files throws and moves because of that, so those
    // findings go with it. An answer of 500 is the server's own and stays.
    const missing = this.#unsaid.splice(0).map((what) => `The network of this machine changed while a page was loading, so what broke on that visit was not judged: ${what}.`);
    const out = this.#found.filter((o) => {
      if (!this.#dropped.has(this.#loadOf.get(o) ?? -1) || !BROKEN_BY_IT.has(o.kind)) return true;
      this.#seen.delete(this.#keyOf.get(o)!);
      return false;
    });
    const whole = !this.#dropped.has(this.#load);
    for (const n of this.#dropped) if (n !== this.#load) this.#dropped.delete(n);
    this.#found = [];
    // Only this load. The next one of the same page is judged again.
    const held = this.#waited === this.#load;
    const judges = shift !== undefined && !this.#injecting && whole;
    if (judges && !held) this.#moves?.judged.add(this.#pw.url());
    if (judges && shift.value > 0.1 && held) this.#moves?.held.add(this.#pw.url());
    if (judges && shift.value > 0.1 && !held) {
      out.push({
        kind: 'layout_shift', severity: shift.value > 0.25 ? 'defect' : 'advice', url: this.#pw.url(), confidence: 'high',
        ...(shift.what ? { control: shift.what } : {}),
        detail: `The page moved under the reader by a layout shift of ${shift.value.toFixed(2)}, where 0.1 is the most that goes unnoticed.`,
        fix: 'Reserve the space for what arrives late.', measured: { shift: Math.round(shift.value * 100) / 100 },
      });
    }
    if (!shift) missing.push(`Layout shift was not measured on ${this.#pw.url()}: the page was gone.`);
    return { observations: out, missing };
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

  /** asker is the page that made a request. By the time anybody here hears of it the
   *  person may be on the next page, so the request's own word is taken. A page that
   *  is itself being opened answers for itself.
   *
   *  A page can choose to name only its site (Referrer-Policy: origin), which reads
   *  exactly like the start page. Nothing tells the two apart, so the start page is
   *  never taken from there and the page that is open now is named. That errs for a
   *  request heard of late whose page is the start page or names no more than its site. */
  #asker(q: Request): string {
    const now = this.#pw.url();
    if (q.frame() !== this.#pw.mainFrame()) return now;
    if (q.isNavigationRequest() && q.method() === 'GET') return q.url();
    const said = q.headers()['referer'];
    if (!said?.startsWith('http') || said === now.split('#')[0] || /^https?:\/\/[^/]+\/?$/.test(said) || this.#parts.has(said)) return now;
    return said;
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
    const thrown = stack?.split('\n').find((l) => /:\d+:\d+/.test(l))?.trim(); const line = thrown?.slice(0, 200);
    const at = wayTo(stack ?? '');
    const hydration = HYDRATION.test(message);
    this.#add({
      kind: hydration ? 'hydration_mismatch' : 'uncaught_error', severity: 'defect', url: this.#pw.url(), control: first, confidence: 'high',
      detail: hydration
        ? `What the server rendered is not what the browser rendered: ${first}`
        : `The page threw an error nothing caught while ${this.#action}: ${first}${line ? ` (${line})` : ''}`,
      fix: hydration ? 'Render the same thing in both places, and move what differs into an effect.' : 'Fix the error, or catch it and tell the person what happened.',
      measured: { action: this.#action }, ...(at ? { place: at } : {}),
    });
  }

  #add(o: UIObservation): void {
    const key = `${o.kind}|${o.url}|${o.control}|${o.place ?? ''}`;
    if (this.#seen.has(key)) return;
    this.#seen.add(key); this.#keyOf.set(o, key);
    this.#loadOf.set(o, this.#load);
    this.#found.push(o);
  }
}

/** placeOf is the file, line and column a line of a stack ends with, and nothing when it
 *  ends otherwise. The page writes that line and can make it as long as it likes, so only
 *  its end is read. */
export function placeOf(thrown: string): string | undefined {
  const end = thrown.slice(-2_000); const spot = /:\d+:\d+\)*$/.exec(end); if (!spot) return undefined;
  const before = end.slice(0, spot.index); const file = before.slice(Math.max(...[' ', '\t', '(', ')'].map((c) => before.lastIndexOf(c))) + 1);
  return file ? `${same(file.split('?')[0]!)}${spot[0].replace(/\)+$/, '')}` : undefined;
}

/** wayTo is where an error was thrown and how the code came there: the last five places
 *  of its stack. Two callers of one helper are two places. Further up is the framework's
 *  own loop, which can differ between two times that one component is drawn. A function
 *  that calls itself is one place, however deep it went. */
export function wayTo(stack: string): string | undefined {
  const places = new Set<string>();
  for (const line of stack.split('\n')) {
    // What the error says can end like a place as well, with the time of the day.
    const place = /^\s*at\s/.test(line) ? placeOf(line.trimEnd()) : undefined;
    if (place) places.add(place);
    if (places.size === 5) break;
  }
  return places.size > 0 ? [...places].join(' < ') : undefined;
}

function path(url: string): string {
  try { return new URL(url).pathname; } catch { return url.split('?')[0]!; }
}
