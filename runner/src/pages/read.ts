// The same pages, as the same people, in one copy of the application.
//
// The engine asks this of the copy with the change, and then of the copy without it
// with the list that came back. This process says what it saw and judges nothing.
// Every page is opened twice, because what differs between the two is not the change.
// Links are followed by their address. No button is pressed and no form is sent.

import type { BrowserContext, Page as PWPage } from 'playwright';
import { BrowserHost, Session } from '../browser.ts';
import { destructive } from '../explore.ts';
import { throughGate } from '../gate.ts';
import type { InboxSource } from '../inbox.ts';
import { credentialsOf, signIn, type Persona } from '../login.ts';
import { retryNetworkChange } from '../navigate.ts';
import { scrubReported } from '../observe.ts';
import { settle } from '../ui/conditions.ts';
import { equip, follow } from '../ui/control.ts';
import { limitCalls } from '../ui/limit.ts';
import { template } from '../ui/map.ts';
import { saysEmpty, saysFailure, saysItBroke } from '../ui/words.ts';
import { factsOf, type Fact } from './facts.ts';

/** enough is how many bytes of text to wait for, up to wait_ms: this page was once seen without. */
export interface Visit { readonly person: string; readonly address: string; readonly enough?: number; readonly wait_ms?: number }
export interface PagesDoc {
  /** visits is the list to open, no more and no less. Without it the pages are looked
   *  for from starts. */
  readonly visits?: readonly Visit[] | null;
  readonly starts?: readonly string[] | null;
  readonly most: number;
  readonly max_ms: number;
  /** commit is what this copy was made from. A page that shows it says nothing else. */
  readonly commit?: string;
}
/** Slowed is where the application asked for fewer requests, so nothing more was opened as
 *  that person: the kinds of page nobody saw, and how many more of the kinds somebody did. */
export interface Slowed { readonly page: string; readonly left: readonly string[]; readonly more: number }
export interface Read {
  /** met is an answer, not_met a server that hung up, none that nobody can say. */
  readonly answer: 'met' | 'not_met' | 'none';
  readonly status: number;
  /** landed is the kind of page it ended on. */
  readonly landed: string;
  readonly text: string;
  readonly facts: readonly Fact[];
  /** failure are the lines that say something broke. empty are those that say there is
   *  nothing, or that somebody may not see it: they can be meant. */
  readonly empty: readonly string[];
  readonly failure: readonly string[];
  readonly links: readonly string[];
  /** ms is how long it took until the page stood still. */
  readonly ms: number;
}
export interface PagesRead {
  /** route is the address without what names a record, as every finding shows it. */
  readonly visits: readonly (Visit & { readonly route: string; readonly reads: readonly Read[] })[];
  /** absent is who could not sign in, with why. */
  readonly absent: Readonly<Record<string, string>>;
  /** too_fast is each person with whom the application asked for fewer requests. */
  readonly too_fast: Readonly<Record<string, Slowed>>;
  /** left are the kinds of page that were known and never opened, alike how many more
   *  there were of the kinds that were, and left_people who was not signed in. */
  readonly left: readonly string[]; readonly alike: number; readonly left_people: readonly string[];
}
export interface PagesJob {
  readonly baseURL: string; readonly artifacts: string; readonly doc: PagesDoc; readonly personas: readonly Persona[];
  readonly inbox?: InboxSource; readonly headless?: boolean;
}

const AT_ONCE = 4; const PATIENCE = 20_000; const MOST_PEOPLE = 4; const MOST_TEXT = 50_000;
const HUNG_UP = /ERR_(?:EMPTY_RESPONSE|CONNECTION_RESET|CONNECTION_CLOSED|INCOMPLETE_CHUNKED_ENCODING|CONTENT_LENGTH_MISMATCH|INVALID_HTTP_RESPONSE|TOO_MANY_REDIRECTS)|socket hang up|ECONNRESET/;
/** ENDS is an address that signs out or destroys by being opened. */
const ENDS = /(?:^|[/_.?=&-])(?:log-?_?out|sign-?_?out|log-?_?off|delete|destroy|remove|revoke|unsubscribe|disconnect|deactivate)(?:$|[/_.?=&-])/i;
export const safe = (name: string, address: string): boolean => !destructive(name) && !ENDS.test(address);

type State = Awaited<ReturnType<BrowserContext['storageState']>>;
const NOTHING = { status: 0, landed: '', text: '', facts: [], empty: [], failure: [], links: [], ms: 0 } as const;

export async function readPages(job: PagesJob): Promise<PagesRead> {
  const until = Date.now() + job.doc.max_ms; const base = new URL(job.baseURL); const local = (u: string) => { const at = new URL(u, base); return at.pathname + at.search; };
  const host = new BrowserHost({ headless: job.headless ?? true });
  const absent: Record<string, string> = {}; const people = new Map<string, State | undefined>([['', undefined]]);
  const asked = job.doc.visits ?? undefined; const everybody = job.personas.filter((p) => p.login !== 'none');
  type Way = Visit & { readonly far: number };
  const waiting: Way[] = []; const known = new Set<string>(); const kinds = new Map<string, number>();
  const add = ({ person, address, ...how }: Visit, far: number) => {
    const key = `${person} ${address}`; if (known.has(key)) return; known.add(key); waiting.push({ person, address, far, ...how });
  };
  const visits: (Visit & { route: string; reads: Read[] })[] = []; const routeOf = (a: string) => { const at = new URL(a, base); return template(at.href) + at.search; }; const tooFast = new Map<string, string>(); const refused = new Set<Visit>();
  const kindOf = (w: Visit) => `${w.person} ${template(new URL(w.address, base).href)}`;
  try {
    // Everybody signs in on both copies, whatever is opened afterwards: a sign in sends
    // mail, and the two are compared by what they sent.
    await Promise.all(everybody.slice(0, MOST_PEOPLE).map(async (p) => {
      const s = await Session.open({ artifacts: job.artifacts, host });
      try {
        const login = await signIn(s.page(), p, { baseURL: job.baseURL, ...(p.signInPath ? { signInPath: p.signInPath } : {}), ...(job.inbox ? { inbox: job.inbox } : {}) });
        if (!login.ok) { absent[p.name] = scrubReported(login.detail, [...credentialsOf(p), ...(login.secrets ?? [])]); return; }
        people.set(p.name, await s.signedInState());
        const at = s.page().url(); if (!asked && at.startsWith(base.origin)) add({ person: p.name, address: local(at) }, 0);
      } catch (e) { absent[p.name] = scrubReported(e instanceof Error ? e.message.split('\n')[0]! : String(e), credentialsOf(p)); } finally { await s.close('pages-sign-in').catch(() => undefined); }
    }));
    if (asked) for (const v of asked) add(v, 0);
    else for (const person of people.keys()) for (const a of job.doc.starts ?? []) add({ person, address: a }, 0);

    const window = async (person: string): Promise<BrowserContext> => {
      const context = await (await host.get()).newContext({ viewport: { width: 1440, height: 900 }, locale: 'en-US', timezoneId: 'UTC', reducedMotion: 'reduce', ignoreHTTPSErrors: true, serviceWorkers: 'block', ...throughGate(), ...(people.get(person) ? { storageState: people.get(person)! } : {}) });
      await equip(context); context.setDefaultTimeout(5_000); return context;
    };
    const open = async (w: Visit): Promise<Read> => {
      const context = await window(w.person);
      try {
        const began = Date.now(); const pw = await context.newPage(); limitCalls(pw); follow(pw);
        let status = 0;
        pw.on('dialog', (d) => { void d.dismiss().catch(() => undefined); });
        pw.on('response', (r) => {
          const q = r.request(); if (new URL(q.url()).origin !== base.origin) return;
          if (r.status() === 429) { refused.add(w); if (!tooFast.has(w.person)) tooFast.set(w.person, routeOf(w.address)); }
          if (q.isNavigationRequest() && q.frame() === pw.mainFrame()) status = r.status();
        });
        try { await retryNetworkChange(() => pw.goto(new URL(w.address, base).href, { waitUntil: 'load', timeout: PATIENCE })); } catch (e) {
          return { ...NOTHING, answer: HUNG_UP.test(String(e)) ? 'not_met' : 'none' };
        }
        await settle(pw, 6_000, 400);
        // A page that is not drawn yet stands still as well: it says nothing, and goes on doing so.
        const says = async () => Buffer.byteLength(await pw.evaluate(() => document.body?.innerText ?? ''));
        while (w.enough && Date.now() - began < (w.wait_ms ?? 0) && await says() < w.enough) await settle(pw, 1_000, 400);
        return { answer: 'met', status, ms: Date.now() - began, ...await read(pw, base.origin, job.doc.commit) };
      } catch { return { ...NOTHING, answer: 'none' }; } finally { await context.close().catch(() => undefined); }
    };
    /** next is the way to go first: the kind of page this person saw least, then the nearest. */
    const next = (): Way | undefined => {
      const rank = (w: Way) => (kinds.get(kindOf(w)) ?? 0) * 1_000 + w.far;
      const at = waiting.reduce((best, w, i) => tooFast.has(w.person) ? best : best < 0 || rank(w) < rank(waiting[best]!) ? i : best, -1);
      if (at < 0) return undefined;
      const [w] = waiting.splice(at, 1); const k = kindOf(w!); kinds.set(k, (kinds.get(k) ?? 0) + 1); return w;
    };
    let begun = 0; let busy = 0;
    const worker = async () => {
      while (Date.now() < until && begun < job.doc.most) {
        const w = next();
        if (!w) { if (busy === 0) return; await new Promise((r) => setTimeout(r, 50)); continue; }
        if (!people.has(w.person)) continue;
        begun++; busy++;
        try {
          const first = await open(w); const reads = [first, ...(refused.has(w) ? [] : [await open(w)])];
          // What it says while it refuses us is no page, so this one was not opened.
          if (refused.has(w)) { waiting.push(w); const k = kindOf(w); if (kinds.get(k) === 1) kinds.delete(k); else kinds.set(k, kinds.get(k)! - 1); continue; }
          visits.push({ person: w.person, address: w.address, route: routeOf(w.address), reads });
          if (!asked) for (const l of first.links) add({ person: w.person, address: l }, w.far + 1);
        } finally { busy--; }
      }
    };
    await Promise.all(Array.from({ length: AT_ONCE }, worker));
  } finally { await host.close(); }
  // Nobody opens the page of a person who could not sign in, and absent says that.
  const leftOf = (ours: (w: Way) => boolean) => {
    const rest = waiting.filter((w) => people.has(w.person) && ours(w)); const never = rest.filter((w) => !kinds.has(kindOf(w)));
    return { left: [...new Set(never.map((w) => routeOf(w.address)))].sort(), more: rest.length - never.length };
  };
  const slowed = Object.fromEntries([...tooFast].map(([who, page]) => [who, { page, ...leftOf((w) => w.person === who) }]));
  const { left, more } = leftOf((w) => !tooFast.has(w.person));
  return { visits, absent, too_fast: slowed, left, alike: more, left_people: everybody.slice(MOST_PEOPLE).map((p) => p.name) };
}

async function read(pw: PWPage, origin: string, commit?: string): Promise<Omit<Read, 'answer' | 'status' | 'ms'>> {
  const got = await pw.evaluate(() => ({
    text: document.body?.innerText ?? '',
    links: [...document.querySelectorAll<HTMLAnchorElement>('a[href]')].filter((a) => a.origin === location.origin && !a.hasAttribute('download'))
      .map((a) => ({ name: (a.getAttribute('aria-label') ?? a.innerText ?? '').trim().slice(0, 80), at: a.pathname + a.search })),
  }));
  const facts = await factsOf(pw, commit); const at = new URL(pw.url());
  const lines = [...new Set(got.text.split('\n').map((l) => l.trim()).filter((l) => l !== '' && l.length <= 200))];
  return {
    landed: at.origin === origin ? template(at.href) : at.origin, text: got.text.slice(0, MOST_TEXT), facts,
    empty: lines.filter((l) => (saysEmpty(l) || saysFailure(l)) && !saysItBroke(l)), failure: lines.filter(saysItBroke),
    links: [...new Set(got.links.filter((l) => safe(l.name, l.at)).map((l) => l.at))].slice(0, 300),
  };
}
