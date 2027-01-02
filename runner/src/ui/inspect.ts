// One inspection of an interface, from the change outward.
//
// The order is the budget. What the change touches is mapped, measured, broken
// and hurried first, and the walks through the rest of the application take
// whatever time is left. No model is asked anything, so the only cost is the
// browser's time, and a run that is stopped early has spent it on the part most
// likely to matter and says what it did not get to.

import { availableParallelism } from 'node:os';
import { chromium, devices, type CDPSession, type Page as PWPage, type Request, type Route } from 'playwright';
import { Session, CALLS } from '../browser.ts';
import { signIn, credentialsOf, type Persona } from '../login.ts';
import { sameHouse } from '../house.ts';
import { gateArgs, MEASURES, names, throughGate, watchRefusals } from '../gate.ts';
import type { InboxSource } from '../inbox.ts';
import type { Viewport } from '../explore.ts';
import { reduceURL, hideCut, scrubReported } from '../observe.ts';
import { hasLoaded, runCondition, STILL_LOADING, type Patience } from './conditions.ts';
import { askAll, lookTwice, oneError, question, THROWN, type Answer, type Ask, type AskRun, type Looked, type Met, moved, type Origin, type Standing, type Twice } from './asked.ts';
import { arrive, fewer, hear, mapFlows, PATIENT, template, type FlowMap, type FlowState } from './map.ts';
import { population, describeUser, drawUser, walkAs, type Crowd } from './population.ts';
import { focusWalk, probe } from './probe.ts';
import { stress } from './stress.ts';
import { sweep, type Watched } from './sweep.ts';
import { fontEnv } from './fonts.ts';
import { sense, signOutHolds } from './sense.ts';
import { habits } from './habits.ts';
import { looks, preview } from './looks.ts';
import { acceptedAnswers, answerRefused, type Accepted } from './refused.ts';
import { onPhones, use } from './use.ts';
import { UI_KINDS, type OpenOptions, type Reading, type UIFinding, type UIJobDoc, type UIObservation, type UIReport, type UserRate } from './types.ts';
import { answerOf, begin } from './start.ts';
import { tell } from '../others.ts';
import { rate } from './stats.ts';
import { changedStates, knownKey, takeWalks, walkAgain, type WalkReport } from './walks.ts';
import { duringOutage, outageOver, watched } from './outage.ts';
import { FILES, Kept, unpacked } from './kept.ts';
import { heldBack, type Moves, Watch } from './watch.ts';
import { answerWithin, limitCalls, NotOpened, openWindow, PageSilent, shut, silences, whileItLasts } from './limit.ts';

export const VIEWPORTS: readonly Viewport[] = [
  { name: 'phone', width: 390, height: 844, mobile: true },
  { name: 'laptop', width: 1280, height: 800, mobile: false },
  { name: 'desktop', width: 1512, height: 982, mobile: false },
];
const LAPTOP = VIEWPORTS[1]!;
const NETWORK = ['api_error', 'api_hang', 'offline'] as const;
const TEXT = ['text_long', 'text_large'] as const;
/** FINISH is how long past its time an inspection may take for what is done once
 *  at the end: the outage and signing out. Then it is stopped from outside. */
const FINISH = 5 * 60_000;
/** WRONG is how long wrong answers are typed into the forms, past the time of everything
 *  else. It is spent only when the change touches code that runs on the server. */
const WRONG = 45_000;

export interface UIJob {
  readonly baseURL: string;
  readonly artifacts: string;
  readonly doc: UIJobDoc;
  readonly personas: readonly Persona[];
  readonly inbox?: InboxSource;
  readonly headless?: boolean;
  /** browserArgs are handed to the browser as they are. */
  readonly browserArgs?: readonly string[];
  /** finishMs is FINISH, for a test that cannot wait that long. */
  readonly finishMs?: number;
  /** leastWalksMs is the five minutes of walksFor, for the same reason. */
  readonly leastWalksMs?: number;
}

export interface Found extends Met { readonly path: readonly string[]; readonly users?: UserRate; readonly devices?: string }
/** Keep takes a reading in: what it could not look at, and what it found. */
type Keep = (r: Reading, more: Omit<Found, 'o'>) => Found[];
/** STEPS is how many things one person of the crowd does. */
const STEPS = 8;

/** checksAtOnce is how many checks run beside each other on a machine with so
 *  many processors. Five on a machine with four reached 115 checks of a wide
 *  application, ten reached 164 and sixteen 165, with the same findings. */
export const checksAtOnce = (processors: number): number => Math.max(3, Math.min(30, Math.round(processors * 2.5)));

/** Only page checks may spend the extra time. */
export function inspectionTimes(began: number, maxMs: number, moreMs = 0) {
  const target = began + maxMs;
  const end = target + moreMs;
  return {
    end,
    mapEnd: (now: number) => Math.min(target, now + (target - now) * 0.3),
    restOfMap: (now: number) => checksEnd(now, target),
    // When the checks took all of it, the crowd and walks still share half a minute.
    afterChecks: (now: number) => moreMs > 0 ? Math.max(target, now + 30_000) : target,
  };
}

/** checksEnd is when the last check of a page begins. */
export const checksEnd = (now: number, end: number, reserve = 90_000): number => end - Math.min((end - now) * 0.3, reserve);

/** checksCut is when a check that is still running is given up. The slowest take
 *  about forty seconds. */
export const checksCut = (stop: number, end: number): number => Math.max(stop + 15_000, Math.min(stop + 45_000, end - 15_000));

/** walksFor is how long the longer walks may go on. There is always another one, so
 *  without an end a fast machine takes as long as the slowest that the time was set for. */
export const walksFor = (left: number, whole: number, least = 300_000): number => Math.max(0, Math.min(left, Math.max(least, whole / 3)));

export async function inspectUI(job: UIJob): Promise<UIReport> {
  const began = Date.now();
  const { doc } = job;
  const { maxMs = 600_000, moreMs = 0 } = doc;
  const times = inspectionTimes(began, maxMs, moreMs);
  const { end } = times;
  const lacking = new Map<string, Map<string, Lacked>>();
  const found: Found[] = []; const missing: string[] = []; const secrets: string[] = [];
  const conditions = doc.conditions ?? [...NETWORK, ...TEXT];
  const viewports = doc.viewports?.length ? doc.viewports : VIEWPORTS;
  let tooFast = 0; let stillTooFast = 0; const moves: Moves = { judged: new Set(), held: new Set() };
  let map: FlowMap = { states: [], transitions: [], flows: [], unreached: [], refused: [], missing: [] };
  // The pages every check of a page was finished on. What is not on one of them
  // any more is gone. What is not on another page was not looked for.
  let inspected: string[] = []; let looked: string[] = [];
  let walks: WalkReport | undefined; let crowd: Crowd | undefined; let signedInAs = ''; let blocked: string | undefined; let skipped: string | undefined; let absent: number | undefined; let answers: Answer[] | undefined; let twice: Twice[] | undefined; let taken: Accepted[] = [];

  const into = (gaps: string[]): Keep => (r, more) => { gaps.push(...r.missing); return r.observations.map((o) => ({ o, ...more })); };
  const keep = into(missing);
  const add = (r: Reading, more: Omit<Found, 'o'>) => { found.push(...keep(r, more)); };
  // Most of a check is waiting for a page to settle, so more of them than there
  // are processors fit at once. The application is usually on the same machine.
  const atOnce = checksAtOnce(availableParallelism());
  const fonts = fontEnv();
  const browser = await chromium.launch({ headless: job.headless ?? true, args: [...gateArgs(), ...(job.browserArgs ?? [])], ...(fonts ? { env: { ...process.env, ...fonts } as Record<string, string> } : {}) });
  // What is still to be looked at, so that a run that is stopped can say so.
  const ahead = new Set(['the map of the application', 'the checks of each page', 'the crowd', 'the longer walks', 'what people see while the database is stopped', 'signing out']);
  const kept = new Kept({ ignoreHTTPSErrors: true, ...throughGate() });
  /** silent are the pages that did not answer, wherever it happened. */
  const silent = silences();
  /** unopened is every tab that was never opened, whoever asked for it. */
  const unopened: string[] = [];
  /** opened are the addresses that answered well, for the check between two users. */
  const opened = new Map<string, boolean>();
  /** aside is a look that leaves no trace in the report but what it hands over. The windows
   *  opened for it are held here, so that none is left when it is over. */
  let aside: Set<Watched> | undefined;
  const inspect = async (): Promise<void> => {
    let state: Awaited<ReturnType<Session['signedInState']>> | undefined;
    const persona = doc.persona ? job.personas.find((p) => p.name === doc.persona) : job.personas[0];
    if (doc.persona && !persona) throw new Error(`The inspection runs as ${doc.persona}, and no persona by that name is declared.`);
    if (persona) {
      secrets.push(...credentialsOf(persona));
      const s = await Session.open({ artifacts: job.artifacts, ...(job.headless === undefined ? {} : { headless: job.headless }) });
      try {
        const login = await signIn(s.page(), persona, { baseURL: job.baseURL, ...(doc.startPaths?.[0] ? { signInPath: doc.startPaths[0] } : {}), ...(job.inbox ? { inbox: job.inbox } : {}) });
        secrets.push(...(login.secrets ?? []));
        if (!login.ok) throw new Error(login.detail);
        state = await s.signedInState();
        signedInAs = persona.name;
      } finally { await s.close('ui-sign-in').catch(() => undefined); }
    }

    // Everything here fills forms and presses buttons, and some buttons lead to
    // somebody else: a payment page, a sign in, a partner. Nothing is ever sent
    // there. The person is seen to have left, onto an empty page.
    const ours = sameHouse(job.baseURL);
    // What a page asks for by itself. A link that was followed is not a part of the
    // page it was on.
    const lacks = (host: string, r: Request) => {
      try {
        if (r.isNavigationRequest() && r.frame().parentFrame() === null) return;
        const at = new URL(r.frame().page().url()).pathname;
        lacking.set(at, (lacking.get(at) ?? new Map<string, Lacked>()).set(r.url(), { host, script: r.resourceType() === 'script' }));
      } catch { /* The page closed in the meantime. */ }
    };
    const elsewhere = (route: Route, onward: () => Promise<void>) => {
      const r = route.request();
      if (leadsAway(r)) return route.fulfill({ contentType: 'text/html', body: ELSEWHERE });
      return /^(?:GET|HEAD|OPTIONS)$/.test(r.method()) ? onward() : route.abort('blockedbyclient');
    };
    // The rule above is asked once for each request, and a redirect is not a new
    // one. The application's own checkout answering "go to the payment company"
    // would pass it. The browser itself is asked at every hop.
    // Many people at once from one address is what a rate limit is there to
    // refuse, and here they are all this inspection. What only asked to read is
    // asked again after the wait the application names, so the page is judged
    // with the files it has for a person. A refusal that lasts is let through,
    // and the watch says what could not be judged.
    const files = kept; const sends = (r: Request) => !/^(?:GET|HEAD|OPTIONS)$/.test(r.method());
    const early = (e: Paused) => e.responseStatusCode === 429 && e.request.method === 'GET' && ours(new URL(e.request.url));
    const slower = async (pw: PWPage, cdp: CDPSession, e: Paused) => {
      const { requestId } = e; const until = Date.now() + 25_000;
      let after = e.responseHeaders?.find((h) => h.name.toLowerCase() === 'retry-after')?.value;
      if (early(e)) {
        tooFast++;
        for (let turn = 0; ; turn++) {
          const wait = Math.max(500, (Number(after) || 1) * 1_000) + 250 * turn;
          if (Date.now() + wait > until) break;
          await new Promise((r) => setTimeout(r, wait));
          const { host: _, cookie: __, ...headers } = Object.fromEntries(Object.entries(e.request.headers).map(([k, v]) => [k.toLowerCase(), v]));
          const got = await pw.context().request.get(e.request.url, { headers, maxRedirects: 0, timeout: 10_000 }).catch(() => undefined);
          if (!got) break;
          if (got.status() === 429) { after = got.headers()['retry-after']; continue; }
          // The body arrives here already unpacked, so what described it packed goes.
          await cdp.send('Fetch.fulfillRequest', { requestId, responseCode: got.status(), responseHeaders: unpacked(got.headersArray()), body: (await got.body()).toString('base64') });
          return;
        }
        stillTooFast++;
      }
      await cdp.send('Fetch.continueRequest', { requestId });
    };
    const hops = new WeakMap<PWPage, Promise<void>>();
    const keepIn = (pw: PWPage): Promise<void> => { const had = hops.get(pw) ?? watchHops(pw); hops.set(pw, had); return had; };
    const watchHops = async (pw: PWPage) => {
      const cdp = await pw.context().newCDPSession(pw);
      // Only when all of it has arrived. A file that was cut off begins like a whole one.
      pw.on('requestfinished', (r) => { if (!ours(new URL(r.url()))) return; if (sends(r)) files.changed(); void files.take(r).catch(() => undefined); });
      pw.on('request', (r) => { if (sends(r) && ours(new URL(r.url()))) files.changed(); });
      cdp.on('Fetch.requestPaused', (e) => {
        if (e.responseStatusCode !== undefined || e.responseErrorReason !== undefined) { const answer = () => slower(pw, cdp, e); void (early(e) ? heldBack(pw, answer) : answer()).catch(() => undefined); return; }
        const [requestId, method] = [e.requestId, e.request.method]; let u: URL | undefined; try { u = new URL(e.request.url); } catch { /* Not an address, so not a place. */ }
        const stranger = u !== undefined && !ours(u);
        const done = !stranger || (e.resourceType !== 'Document' && /^(?:GET|HEAD|OPTIONS)$/.test(method)) ? cdp.send('Fetch.continueRequest', { requestId })
          : e.resourceType === 'Document' ? cdp.send('Fetch.fulfillRequest', { requestId, responseCode: 200, responseHeaders: [{ name: 'content-type', value: 'text/html' }], body: Buffer.from(ELSEWHERE).toString('base64') })
            : cdp.send('Fetch.failRequest', { requestId, errorReason: 'BlockedByClient' });
        // A page that closed in the meantime has nothing left to answer.
        void done.catch(() => undefined);
      });
      await cdp.send('Fetch.enable', { patterns: [
        ...(['Document', 'XHR', 'Fetch', 'Ping', 'Other'] as const).map((resourceType) => ({ urlPattern: '*', resourceType })),
        ...(['Document', 'XHR', 'Fetch', ...FILES] as const).map((resourceType) => ({ urlPattern: '*', resourceType, requestStage: 'Response' as const })),
      ] });
    };
    const open = async (o: OpenOptions): Promise<Watched> => { const by = aside; const w = await openAs(o, by !== undefined); if (!by) return w; if (by !== aside) { await w.close(); throw new Error('the look it was for is over'); } by.add(w); return w; };
    const openAs = (o: OpenOptions, quiet: boolean): Promise<Watched> => openWindow(
      () => browser.newContext({
        viewport: { width: o.viewport.width, height: o.viewport.height }, ignoreHTTPSErrors: true, ...throughGate(),
        // One of these answers and asks where nothing here can see it.
        serviceWorkers: 'block',
        ...(o.viewport.mobile ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2, userAgent: devices['iPhone 13']!.userAgent } : {}),
        ...(o.colorScheme ? { colorScheme: o.colorScheme } : {}), ...(o.reducedMotion ? { reducedMotion: o.reducedMotion } : {}), ...(o.timezone ? { timezoneId: o.timezone } : {}),
        ...(state ? { storageState: state } : {}),
      }), async (context, step) => {
      // The browser's own patience is half a minute for anything that is not
      // there, which is most of a budget spent on one missing field.
      await step('getting a window ready', context.route((u) => !ours(u), whileItLasts((route) => elsewhere(route, () => route.fallback()))));
      // A window the page opens asks before anything can be attached to it. Its
      // first request is made here, and a hop that leads to somebody else is not
      // taken.
      await step('getting a window ready', context.route((u) => ours(u), whileItLasts(async (route) => {
        const r = route.request();
        if (!r.isNavigationRequest()) return await files.give(route) ? undefined : route.fallback();
        try { r.frame(); return await route.fallback(); } catch { /* A window that is not there yet. */ }
        const answer = await route.fetch({ maxRedirects: 0 }).catch(() => undefined);
        if (!answer) return route.abort();
        const to = answer.status() >= 300 && answer.status() < 400 ? answer.headers()['location'] : undefined;
        if (to === undefined) return route.fulfill({ response: answer });
        const next = new URL(to, r.url());
        // Asked for afresh, which brings it through here again.
        return route.fulfill({ contentType: 'text/html', body: ours(next) ? `<!doctype html><script>location.replace(${JSON.stringify(next.href).replaceAll('<', '\\u003c')})</script>` : ELSEWHERE });
      })));
      watchRefusals(context, lacks);
      context.on('response', (r) => { if (r.request().method() === 'GET' && r.ok() && r.url().startsWith(`${base}/`)) opened.set(r.url().slice(base.length), CALLS.has(r.request().resourceType())); });
      await step('getting a window ready', context.routeWebSocket((u) => !ours(u), (ws) => ws.close()));
      context.setDefaultTimeout(5_000); context.setDefaultNavigationTimeout(30_000);
      // A window the page opens by itself as well, or it is shut.
      context.on('page', (p) => { void keepIn(p).catch(() => p.close().catch(() => undefined)); });
      const pw = await step('opening a tab', context.newPage()); limitCalls(pw, (url, back) => { if (!quiet) silent.hear(template(url), back); });
      await step('listening to a tab', keepIn(pw));
      return { pw, watch: await step('listening to a tab', Watch.attach(context, pw, quiet ? { judged: new Set(), held: new Set() } : moves)), close: () => shut(context) };
    }).catch((e: unknown) => { if (e instanceof NotOpened && !quiet) unopened.push(e.message); throw e; });
    const laptop = () => open({ viewport: LAPTOP });
    const base = job.baseURL.replace(/\/+$/, '');
    const to = (p: string) => `${base}/${p.replace(/^\/+/, '')}`;
    let starts: readonly string[] = (doc.startPaths?.length ? doc.startPaths : ['/']).map(to);

    // Questions name the pages themselves.
    if (!doc.asks && !doc.refusals) {
      const first = await begin((url) => using(laptop(), (p) => answerOf(p, url)), starts, (doc.workflowStarts ?? []).map(to), doc.home === true || (doc.routes ?? []).includes('/'), (doc.routes ?? []).map(to));
      for (const o of first.observations) found.push({ o, viewport: LAPTOP.name, path: [`Open ${template(o.url)}`] });
      missing.push(...first.missing); absent = first.absent;
      if (first.skipped !== undefined) { skipped = first.skipped; return; }
      if (first.blocked !== undefined) throw new Error(first.blocked);
      if (first.starts.length === 0) {
        if (first.observations.length === 0) throw new Error('No page to begin at was found, and nothing says why.');
        return;
      }
      starts = first.starts;
    }

    const enter = (s: FlowState, onFoot = false) => (pw: Watched['pw']) => arrive(pw, s, doc.seed, undefined, undefined, onFoot);
    const patience: Patience = { endless: new Set(), until: new Map() };
    /** measured stands a window on a page for a check that reads how it looks. The check runs
     *  when the page has what it shows, and is named when that never came. */
    const measured = async (p: Watched, s: FlowState, name: string, check: () => Promise<Reading>): Promise<Reading> => {
      await enter(s)(p.pw);
      return await hasLoaded(p.pw, template(s.url), patience) ? check() : { observations: [], missing: [`${STILL_LOADING}${name}.`] };
    };
    const main = viewports.find((v) => !v.mobile) ?? viewports[0]!; const hand = viewports.find((v) => v.mobile);
    const steps = stepsTo;
    // What to do first when there is not time for everything: tier 0 is how a page
    // looks and works for most people, tier 1 what happens when things go wrong,
    // tier 2 the same again in another size or colour. The pages the change
    // touches get all of it before the others get any, and get it to the end. How the
    // others are ordered is told at sooner.
    interface Work extends Order { readonly id: string; readonly state: FlowState; readonly name: string; readonly twice?: boolean; readonly run: (keep: Keep) => Promise<Found[]> }
    const checksOf = (s: FlowState, near: boolean, kind: boolean, only?: { readonly controls: ReadonlySet<string>; readonly hurried: boolean; readonly search: boolean }): Work[] => {
      const work: Work[] = []; const path = steps(s);
      for (const v of viewports) work.push({ id: `on ${v.name}`, state: s, name: `${s.place} on ${v.name}`, tier: v === main || v === hand ? 0 : 2, near, kind, ...(v === main ? { look: 1 as const } : {}), run: (keep) => using(open({ viewport: v }), async (p) => {
        // The other checks on a phone may open the address. This one goes the way a
        // person goes, so that each page has been reached by it once.
        await enter(s, v === hand)(p.pw);
        const more = { viewport: v.name, path };
        const out = [...keep(await p.watch.take(), more), ...keep(await probe(p.pw, { touch: v.mobile }), more), ...keep(await looks(p.pw, { touch: v.mobile }), more)];
        if (v === main && !state && s.path.length === 0) out.push(...keep(await preview(p.pw), more));
        if (v === main) { out.push(...keep(await focusWalk(p.pw), more)); await p.watch.listen(); }
        // Again at the end, for what went wrong after the page had settled.
        return [...out, ...keep(await p.watch.take(), more)];
      }) });
      // In the other colours, when the page has them.
      work.push({ id: 'in the dark', state: s, name: `${s.place} in the dark`, tier: 0, near, kind, run: (keep) => using(open({ viewport: LAPTOP, colorScheme: 'dark' }), async (p) => keep(await measured(p, s, `${s.place} in the dark`, async () => {
        const bg = () => p.pw.evaluate(() => [document.documentElement, document.body].map((e) => { const c = getComputedStyle(e); return c.backgroundColor + c.color; }).join());
        const dark = await bg(); await p.pw.emulateMedia({ colorScheme: 'light' }); const same = await bg() === dark; await p.pw.emulateMedia({ colorScheme: 'dark' });
        if (same) return { observations: [], missing: [] };
        const r = await probe(p.pw, { touch: false });
        return { missing: r.missing, observations: r.observations.filter((x) => x.kind === 'low_contrast') };
      }), { viewport: 'laptop in dark mode', path })) });
      work.push({ id: 'using', state: s, name: `using ${s.place}`, tier: 0, near, kind, long: true, twice: true, run: async (keep) => keep(await use({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed }), { viewport: LAPTOP.name, path }) });
      work.push({ id: 'says', state: s, name: `what ${s.place} says`, tier: 0, near, kind, look: 2, twice: true, run: async (keep) => keep(await sense({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed, ...(hand ? { phone: hand } : {}) }), { viewport: LAPTOP.name, path }) });
      work.push({ id: 'other ways', state: s, name: `other ways of using ${s.place}`, tier: 1, near, kind, twice: true, run: async (keep) => keep(await habits({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed, ...(hand ? { phone: hand } : {}) }), { viewport: LAPTOP.name, path }) });
      if (hand && s.path.every((a) => a.kind === 'follow')) work.push({ id: 'phone against laptop', state: s, name: `${s.place} on a phone against a laptop`, tier: 0, near, kind, twice: true, run: async (keep) => keep(await onPhones({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed, phone: hand }), { viewport: hand.name, path }) });
      work.push({ id: 'every control', state: s, name: `every control on ${s.place}`, tier: 0, near, kind, long: true, twice: true, run: async (keep) => keep(await sweep({ open: laptop, url: s.url, seed: doc.seed, enter: enter(s), ...(only ? { only } : {}) }), { path }) });
      for (const c of NETWORK.filter((c) => conditions.includes(c))) work.push({ id: `under ${c}`, state: s, name: `${s.place} under ${c}`, tier: c === 'api_error' ? 0 : 1, near, kind, twice: true, run: async (keep) => keep(await runCondition({ open: laptop, url: s.url, condition: c, seed: doc.seed, ...(s.path.some((a) => a.kind !== 'follow') ? { enter: enter(s) } : {}), readText: (pw) => probe(pw, { touch: false }) }), { condition: c, path }) });
      for (const c of TEXT.filter((c) => conditions.includes(c))) work.push({ id: `under ${c}`, state: s, name: `${s.place} under ${c}`, tier: 2, near, kind, run: (keep) => using(open({ viewport: viewports[0]! }), async (p) => keep(await measured(p, s, `${s.place} with ${c === 'text_long' ? 'longer' : 'larger'} text`, () => stress(p.pw, c)), { viewport: viewports[0]!.name, condition: c, path })) });
      return work;
    };
    /** ask looks for findings of another build in this one. */
    const ask = async (asks: NonNullable<UIJobDoc['asks']>): Promise<void> => {
      const until = doc.twice ? end : Date.now() + (doc.maxMs ?? 120_000);
      const reach = new Map<string, Promise<Standing>>();
      const stands = (s: FlowState) => { const key = JSON.stringify(s); const had = reach.get(key) ?? standing(laptop, s, doc.seed); reach.set(key, had); return had; };
      // An application whose database did not start again fails everywhere, and that says
      // nothing of the build. What was seen before it still counts.
      let gone = false;
      const look = async (origin: Origin, about: readonly Ask[]): Promise<Looked> => {
        let visited: ReadonlySet<string> | undefined;
        if (gone) return { met: [], whole: false };
        const gaps: string[] = []; const tabs = unopened.length; const hold = into(gaps); let met: Met[] = []; let whole = true;
        switch (origin.by) {
          case 'check': {
            const late = about.filter((a) => a.kind === 'stale_response'); const typed = late.filter((a) => a.control === 'search').length;
            const only = { controls: new Set(about.map((a) => a.control)), hurried: late.length > typed, search: typed > 0 };
            const w = checksOf(origin.state, true, true, only).find((x) => x.id === origin.check);
            if (!w) return { met, whole: false };
            met = await w.run(hold);
            break;
          }
          case 'map': met = hold(await hear(laptop, origin.state, origin.action, doc.seed), { viewport: LAPTOP.name, path: [] }); break;
          case 'user': {
            const user = drawUser(doc.seed, origin.user);
            const went = await walkAs({ open, starts: origin.starts, seed: doc.seed, steps: origin.steps, inspect: (pw, touch) => probe(pw, { touch }) }, user);
            // Whoever could not press something went another way from there.
            visited = went.visited;
            gaps.push(...went.missing); whole = !went.choices.some((c) => c.startsWith('could not press '));
            met = went.found.map((o) => ({ o, screen: user.viewport.name })); break;
          }
          case 'walk': { const seen = await walkAgain({ open: laptop, seed: doc.seed, known: new Set(origin.known), inspect: (pw) => probe(pw, { touch: false }) }, origin.from, origin.steps); whole = seen !== undefined; met = (seen ?? []).map((o) => ({ o, viewport: LAPTOP.name })); break; }
          case 'outage': {
            if (!doc.outage) return { met, whole: false };
            files.dataEnds();
            const seen = await duringOutage({ outage: outageOver(doc.outage), open: laptop, states: origin.states, seed: doc.seed, readText: (pw) => probe(pw, { touch: false }) });
            met = hold(seen, { condition: 'database_down', path: [] }); gone = seen.stillGone !== undefined; whole = seen.unjudged === undefined; break;
          }
          case 'exit': met = hold(await signOutHolds({ open: laptop, state: origin.state, name: origin.name, seed: doc.seed }), { viewport: LAPTOP.name, path: [] }); break;
        }
        // A page that was refused files for coming too fast says nothing of how it moves.
        const unmoved = about.some((a) => a.kind === 'layout_shift' && [...moves.held].some((u) => template(u) === a.page));
        // A check that says it could not do its part has not found nothing, and one that
        // carried on without a tab does not always say so.
        return { met, ...(visited ? { visited } : {}), whole: whole && !unmoved && unopened.length === tabs && !undone(gaps, about) };
      };
      const run = {
        asks: asks.map((a) => ({ ...a, ask: moved(a.ask, job.baseURL) })), seed: doc.seed, atOnce, until, look,
        standing: (o: Origin): Promise<Standing> => (gone ? Promise.resolve('unknown') : o.by === 'user' ? Promise.resolve('there') : o.by === 'walk' ? stands(o.from) : o.by === 'outage' ? stands(o.states[0]!) : stands(o.state)),
      };
      if (doc.twice) { twice = await lookTwice(run); return; }
      answers = await askAll({ ...run, again: async (wants, ms) => (doc.again ? lookedAgain(doc.again, wants.map(({ i, s, parts }) => ({ key: `${i}`, ask: { ...asks[i]!.ask, sights: [{ ...asks[i]!.ask.sights[s]!, parts }] } })), ms) : []) });
    };
    if (doc.asks) { await ask(doc.asks); return; }
    if (doc.refusals) { answers = await answerRefused(doc.refusals.map((r) => ({ key: r.key, ask: moved(r.ask, job.baseURL) })), { open: laptop, seed: doc.seed, atOnce: 3, until: Date.now() + (doc.maxMs ?? 60_000) }); return; }

    const mapEnd = times.mapEnd(Date.now());
    map = await mapFlows({ open: laptop, starts, seed: doc.seed, ...(doc.routes ? { routes: doc.routes } : {}), maxMs: mapEnd - Date.now(), moreMs, atOnce, wanted: (states) => changedStates({ states }, doc.changed ?? []), heard: (r, state, action) => add(r, { viewport: LAPTOP.name, path: [], origin: { by: 'map', state, action } }) });
    const spare = mapEnd - Date.now();
    if (!map.more) ahead.delete('the map of the application');
    if (map.states.length === 0) throw new Error(map.missing[0] ?? 'No page could be read.');

    const near = oneOfEach(nearest(map, doc.changed ?? []), changedStates(map, doc.changed ?? []).length);
    const cap = doc.maxPages ?? 20;
    const chosen = near.slice(0, cap);
    if (near.length > cap) missing.push(`${near.length - cap} of ${near.length} states were mapped and not inspected, because the limit is ${cap}: ${near.slice(cap, cap + 5).map((s) => s.place).join(', ')}.`);
    const at = (s: FlowState) => reduceURL(s.url, secrets);
    const unsure = new Set(near.slice(cap).map(at));
    // The checks that make something fail press only some controls, so they never show one gone.
    const pageOf = (w: Work): string | undefined => (w.id.startsWith('under ') ? undefined : at(w.state));
    const touched = new Set(changedStates(map, doc.changed ?? []).map((s) => s.id));
    const kinds = new Set<string>();
    const work = chosen.flatMap((s) => { const url = template(s.url); const kind = !kinds.has(url); kinds.add(url); return checksOf(s, touched.has(s.id), kind); });
    work.sort(sooner);
    const over = new Set(near.slice(cap).map((s) => s.id));
    /** later pages of the change, which the map found after the checks were chosen. They
     *  are checked like the others, and one that is not is named, never left out in
     *  silence. Only pages of the change use up their places. */
    const foundSince = (): Work[] => {
      const all = changedStates(map, doc.changed ?? []).filter((s) => !over.has(s.id) && !chosen.some((c) => c.id === s.id));
      const room = Math.max(0, cap - chosen.filter((s) => touched.has(s.id)).length);
      const left = all.slice(room);
      for (const s of left) { over.add(s.id); unsure.add(at(s)); }
      if (left.length > 0) missing.push(`${left.length} changed ${left.length === 1 ? 'state was' : 'states were'} found late and not inspected, because the limit is ${cap}: ${left.slice(0, 5).map((s) => s.place).join(', ')}.`);
      const more = all.slice(0, room).flatMap((s) => { const url = template(s.url); const kind = !kinds.has(url); kinds.add(url); chosen.push(s); touched.add(s.id); return checksOf(s, true, kind); }).sort(sooner);
      work.push(...more);
      return more;
    };
    const unfinished = (w: Work) => { const page = pageOf(w); if (page !== undefined) unsure.add(page); };
    const late: string[] = [];
    // Some of the time is kept for the crowd and the walks, or a wide application
    // would never have either. They fill whatever they are given, and a check that is
    // left out for them leaves its page without an answer, so it is never much.
    const later = checksEnd(Date.now(), end);
    const mapStop = times.restOfMap(Date.now());
    const go = async (w: Work): Promise<Found[]> => {
      const origin: Origin = { by: 'check', check: w.id, state: w.state };
      // A reading that says it missed something leaves its page unsure.
      return (await w.run((r, more) => { if (r.missing.length > 0 && (!more.condition || r.missing.some((m) => m.startsWith(STILL_LOADING)))) unsure.add(at(w.state)); return keep(r, more); })).map((f) => ({ ...f, origin }));
    };
    const judge = async (some: readonly Work[], stop: number) => {
      // One that began at the last moment is seen to its end, where there is time for it.
      const cut = checksCut(stop, end);
      await inTwoRounds(some, atOnce, fewer(atOnce), async (w) => {
        if (Date.now() > stop) { late.push(w.name); unfinished(w); return undefined; }
        // One that could not be made at all is tried once more: a machine that is
        // out of sockets for a moment has said nothing about the page.
        const got = await within(cut, go(w).catch(async () => { await new Promise((r) => setTimeout(r, 1_000)); return go(w); }))
          .catch((e: unknown): Found[] => { missing.push(`Did not finish ${w.name}: ${why(e)}`); unfinished(w); return []; });
        if (w.twice && got.some((f) => f.o.severity === 'defect')) return { w, first: got };
        found.push(...got); return undefined;
      // Whatever was judged by what did or did not happen in time is done once
      // more in less company. A defect is there the second time. A slow moment on a
      // busy machine is not, and it is named rather than reported.
      }, async ({ w, first }, took) => {
        const both = await onceMore(first, () => go(w), Math.min(end - 5_000, Date.now() + againFor(took)), w.near);
        found.push(...both.kept);
        if (both.once.length > 0) unfinished(w);
        const what = (f: Found) => `${f.o.kind.replaceAll('_', ' ')} was seen once on ${template(f.o.url)}${f.o.control ? ` ("${f.o.control}")` : ''}`;
        if (both.stopped !== undefined) missing.push(`Did not finish the second try of ${w.name}: ${both.stopped}. ${w.near ? 'Reported all the same, because the page is one of this change' : 'Not reported for that'}: ${[...new Set(both.once.map(what))].join(', ')}.`);
        else missing.push(...both.once.map((f) => `${what(f)} and not when it was tried again, so it is not reported.`));
      }, ({ w }) => w.long === true);
    };
    // Nothing of the others begins before the last check of these has ended, its
    // second try with it. Half a minute is kept, so that the report is written, and
    // less of a short time, or no check would ever begin in it.
    await judge(work.filter((w) => w.near), checksEnd(Date.now(), end, 30_000));
    const others = work.filter((w) => !w.near);
    // What the map had no time for on the pages of the change comes before the other
    // pages, which fill whatever they are given. They keep half of what is left.
    const { more } = map;
    if (more && touched.size > 0) {
      map = await more(0, Math.max(0, later - Date.now()) * (others.length > 0 ? 0.5 : 1));
      await judge(foundSince(), checksEnd(Date.now(), end, 30_000));
    }
    await judge(others, later);

    // The rest of the map, in what the checks have left and never more than it would
    // have had at first, or a fast machine takes as long as a slow one. Only the pages of
    // the change have all of what is left: without them there is no answer, and the longer
    // walks that come next have no end.
    if (more) {
      const room = Math.max(0, mapStop - Date.now());
      map = await more(Math.max(0, Math.min(spare, room)), room);
      ahead.delete('the map of the application');
      await judge(foundSince(), checksEnd(Date.now(), end, 30_000));
    }
    // What nobody pressed may be where an old error is, so its page is not read to the end.
    const untaken = map.untaken ?? []; for (const { state } of untaken) unsure.add(at(state));
    const mine = untaken.filter(({ state }) => touched.has(state.id)); const many = mine.reduce((n, u) => n + u.actions, 0);
    const advice = 'For more time, set ui.duration in antifailure.yaml.';
    if (many > 0) missing.push(`The time ran out before the map had taken ${many} known ${many === 1 ? 'action' : 'actions'} on the changed pages, starting with ${mine[0]!.state.place}. ${advice}`);
    if (late.length > 0) missing.push(`The time ran out before ${late.length} of ${work.length} checks, starting with ${late[0]}. ${advice}`);

    ahead.delete('the checks of each page');
    inspected = [...new Set(chosen.map(at))].filter((page) => !unsure.has(page));
    looked = [...new Set(chosen.map(at))];
    const stop = times.afterChecks(Date.now());
    const left = () => stop - Date.now();
    const users = doc.users ?? 12;
    if (users > 0) {
      const from = [...new Set(chosen.filter((s) => s.path.every((a) => a.kind === 'follow')).slice(0, 6).map((s) => s.url))];
      const begin = from.length ? from : starts; const walked = doc.stepsPerUser ?? STEPS;
      crowd = await population({ open, starts: begin, seed: doc.seed, users, steps: walked, until: Date.now() + left() * 0.5, inspect: (pw, touch) => probe(pw, { touch }) });
      missing.push(...crowd.missing);
      for (const [i, r] of crowd.rates.entries()) for (const user of crowd.who[i]!) found.push({ o: r.observation, screen: user.viewport.name, origin: { by: 'user', user: user.index, starts: begin, steps: walked }, users: r.users, devices: r.devices, path: [`Follow user ${r.users.first} of seed ${doc.seed}: ${describeUser(drawUser(doc.seed, r.users.first))}`] });
    }
    ahead.delete('the crowd');
    walks = await takeWalks({ open: laptop, map, changed: doc.changed ?? [], seed: doc.seed, atOnce,
      // What only the crowd met is still to be explained: they had been elsewhere
      // first. A walk that meets it says what led there.
      known: new Set(found.filter((f) => !f.users).map((f) => knownKey(f.o))), inspect: (pw) => probe(pw, { touch: false }), maxMs: walksFor(left(), maxMs, job.leastWalksMs), ...(doc.maxWalks === undefined ? {} : { maxWalks: doc.maxWalks }) });
    missing.push(...walks.missing);
    const known = [...new Set(found.filter((f) => !f.users).map((f) => knownKey(f.o)))];
    const named = new Map(map.states.map((s) => [s.id, s.place]));
    for (const [i, o] of walks.observations.entries()) { const w = walks.taken[i]!; found.push({ o, viewport: LAPTOP.name, path: [String(o.measured['walk'])], origin: { by: 'walk', from: w.from, steps: w.steps.map((t) => ({ action: t.action, to: named.get(t.to!) ?? '' })), known } }); }
    ahead.delete('the longer walks');
    // After everything that looks at the pages, because what it leaves in the data is wrong.
    if (doc.wrongAnswers) {
      const had = [tooFast, stillTooFast] as const; aside = new Set(); const held = aside;
      try { taken = await acceptedAnswers({ open: laptop, states: chosen, seed: doc.seed, at: job.baseURL, atOnce, until: Math.min(Date.now() + WRONG, end + 60_000) }); } catch { /* It is a question less, and nothing is wrong. */ }
      aside = undefined; await Promise.all([...held].map((w) => w.close().catch(() => undefined)));
      [tooFast, stillTooFast] = had;
    }
    // Last, because an application that does not survive it would fail every
    // check that came after for a reason that is not theirs.
    files.dataEnds();
    let noData = false;
    if (doc.outage) { const seen = await duringOutage({ outage: outageOver(doc.outage), open: laptop, states: chosen, seed: doc.seed, readText: (pw) => probe(pw, { touch: false }) }); add(seen, { condition: 'database_down', path: [], origin: { by: 'outage', states: watched(chosen) } }); blocked = seen.unjudged; noData = seen.stillGone !== undefined; }
    else missing.push('The real database was not stopped, because this runtime does not offer it. Requests were failed in the browser instead.');
    ahead.delete('what people see while the database is stopped');
    // The very last, because it ends the session.
    const exits = [...new Map((map.exits ?? []).map((e) => [template(e.state.url), e])).values()].slice(0, 3);
    if (noData && exits.length > 0) missing.push('Did not check signing out, because the database could not be started again.');
    else for (const exit of exits) add(await signOutHolds({ open: laptop, ...exit, seed: doc.seed }), { viewport: LAPTOP.name, path: steps(exit.state), origin: { by: 'exit', ...exit } });
    ahead.delete('signing out');
  };
  // Enforced here and not in any page: whatever a page, a server or the browser
  // itself does not answer, this returns, and says what it did not look at.
  const most = end - Date.now() + (job.finishMs ?? FINISH);
  try { await answerWithin('the whole inspection', most, inspect()); } catch (e) {
    blocked = e instanceof PageSilent && Date.now() >= end ? `it was still waiting after ${Math.round((Date.now() - began) / 1_000)} seconds.` : why(e);
    if (ahead.size > 0) missing.push(`Did not finish the inspection, which was stopped. Not looked at: ${[...ahead].join(', ')}.`);
  } finally { if (signedInAs) tell(signedInAs, opened); kept.close(); await answerWithin('closing the browser', 15_000, browser.close()).catch(() => undefined); }
  // The engine reads what begins like this as unfinished, so a page nobody could
  // look at is not one that passed.
  for (const url of silent.named()) missing.push(`Did not finish ${url}: the page did not answer.`);
  // Said here for all of them, because most of who asks for a tab carries on without it.
  if (unopened.length > 0) missing.push(`Did not finish every check, because ${unopened[0]}${unopened.length === 1 ? '' : `, ${unopened.length} times`}.`);
  const quiet = new Set(silent.named().map(template));
  inspected = inspected.filter((page) => !quiet.has(template(page)));
  looked = looked.filter((page) => !quiet.has(template(page)));

  const steady = new Set([...moves.judged].map(template)); const unsure = [...new Set([...moves.held].map(template))].filter((u) => !steady.has(u));
  if (unsure.length > 0) missing.push(`How far ${unsure.length === 1 ? 'a page moves' : `${unsure.length} pages move`} while loading was not judged, because the application refused requests for coming too fast (HTTP 429) every time and their answers came later than a person would get them: ${unsure.join(', ')}.`);
  if (tooFast > 0) missing.push(`The application refused ${tooFast} ${tooFast === 1 ? 'request' : 'requests'} for coming too fast (HTTP 429). They were this inspection's, which is many people from one address, so each was asked again after a wait.${stillTooFast > 0 ? ` ${stillTooFast} ${stillTooFast === 1 ? 'was' : 'were'} refused to the end, and what the page does with ${stillTooFast === 1 ? 'it' : 'them'} was not judged.` : ''} A higher limit where changes are tested leaves more time for checks.`);
  // By its whole path, because the name of a built file looks like the number of a record.
  const unkept = [...new Set(kept.unkept().map((url) => new URL(url).pathname))];
  if (unkept.length > 0) missing.push(`${unkept.length === 1 ? 'A file' : `${unkept.length} files`} that the application says may be kept could not be kept, so the windows of this inspection fetched ${unkept.length === 1 ? 'it' : 'them'} again and again: ${unkept.slice(0, 3).join(', ')}${unkept.length > 3 ? ' and more' : ''}. That took time from the checks.`);
  return report();

  function report(): UIReport {
  const say = (t: string) => hideCut(scrubReported(t, secrets), secrets);
  const findings = merge(found, { at: job.baseURL, seed: doc.seed }).map(({ parts: _parts, place: _place, spot: _spot, many: _many, ...f }): UIFinding => ({
    ...f, url: reduceURL(f.url, secrets), detail: say(f.detail), fix: say(f.fix),
    ...(f.control !== undefined ? { control: say(f.control) } : {}),
    measured: {
      ...Object.fromEntries(Object.entries(f.measured).map(([k, v]) => [k, typeof v === 'string' ? say(v) : v])),
      ...without(f, lacking),
    },
    reproduction: f.reproduction.map(say),
  }));
  const took = taken.map(({ observation: { url, detail, fix, control = '', ...o }, ask, state }) => ({
    ...o, url: reduceURL(url, secrets), detail: say(detail), fix: say(fix), control: say(control), ask, viewports: [LAPTOP.name],
    reproduction: [...stepsTo(state), ask.value === '' ? `Leave "${control}" empty` : `Type "${ask.value}" into "${control}"`, `Press "${ask.submit}"`].map(say),
  }));
  const defects = findings.filter((f) => f.severity === 'defect').length;
  return {
    seed: doc.seed, persona: signedInAs,
    // A defect that was seen is still one when the run stopped later on.
    verdict: skipped ? 'skipped' : defects > 0 ? 'fail' : blocked ? 'blocked' : 'pass',
    detail: say(skipped ?? `${blocked ? `The inspection stopped: ${blocked} ` : ''}${defects} ${defects === 1 ? 'defect' : 'defects'} and ${findings.length - defects} smaller things in ${map.states.length} states, ${map.transitions.length} transitions and ${walks?.walks ?? 0} longer walks.`),
    findings, ...(took.length > 0 ? { taken: took } : {}), pages: [...new Set(map.states.map((s) => s.place))].map(say), inspected, looked, conditions, users: crowd?.users ?? 0,
    map: { states: map.states.length, transitions: map.transitions.length, flows: map.flows.map((f) => say(f.name)), unreached: map.unreached, refused: map.refused.map(say) },
    walks: { taken: walks?.walks ?? 0, longest: walks?.longest ?? 0, unseen: walks?.unseen ?? 1, ended: walks?.ended ?? 'not started' },
    missing: [...new Set([...map.missing, ...missing].map(say))], ...(absent === undefined ? {} : { homeMissing: absent }), ...(answers ? { answers: answers.map((a) => ({ ...a, why: say(a.why) })) } : {}), ...(twice ? { looks: twice.map((t) => ({ ...t, names: Object.fromEntries(Object.entries(t.names).map(([k, v]) => [k, say(v)])) })) } : {}), ...(blocked ? { stopped: say(blocked) } : {}), durationMs: Date.now() - began,
  };
  }
}

/** stepsTo is how a person gets to a state. */
const stepsTo = (s: FlowState): string[] => [`Open ${template(s.start)}`, ...s.path.map((a) => `${a.kind === 'follow' ? 'Follow' : 'Press'} "${a.name}"${a.kind === 'submit_empty' ? ' with the form empty' : ''}`)];

/** lookedAgain asks the engine to have this change looked at twice more. It ends a
 *  little before the time does, so that what it saw arrives. */
async function lookedAgain(at: NonNullable<UIJobDoc['again']>, asks: NonNullable<UIJobDoc['asks']>, ms: number): ReturnType<AskRun['again']> {
  const r = await fetch(at.url, { method: 'POST', headers: { authorization: `Bearer ${at.token}`, 'content-type': 'application/json' }, body: JSON.stringify({ asks, maxMs: ms - 4_000 }), signal: AbortSignal.timeout(ms) });
  const got: unknown = r.ok ? await r.json() : [];
  // One that cannot be read is one that was not made.
  return Array.isArray(got) && got.length === asks.length ? got.map((t: Partial<Twice> | null) => (Array.isArray(t?.looks) ? { looks: t.looks.map((l) => (Array.isArray(l) ? l.map(String) : null)), names: t.names ?? {} } : undefined)) : [];
}

/** Lacked is one thing a page asked for and did not get. */
export interface Lacked { readonly host: string; readonly script: boolean }

/** without names the host a page was kept from, on a finding that may come from
 *  nothing else: an error that names what its script provides, a picture it serves, or
 *  a control without any code of its own on a page whose script never came. Every other
 *  finding stands, whatever was refused. The engine knows the rules, and decides what
 *  this means for it. */
export function without(f: { readonly kind: string; readonly url: string; readonly detail: string; readonly measured: Readonly<Record<string, unknown>> }, lacking: ReadonlyMap<string, ReadonlyMap<string, Lacked>>): { without?: string } {
  let at: string;
  try { at = new URL(f.url).pathname; } catch { return {}; }
  const from = f.measured['source'];
  const hosts = [...lacking.get(at) ?? []].filter(([url, l]) => {
    switch (f.kind) {
      case 'broken_image': return typeof from === 'string' && from !== '' && url.startsWith(from);
      case 'uncaught_error': return l.script && names(f.detail, url);
      case 'dead_control': return l.script && f.measured['wired'] === 'no' && !MEASURES.test(l.host);
      default: return false;
    }
  }).map(([, l]) => l.host);
  return hosts.length > 0 ? { without: [...new Set(hosts)].sort().join(', ') } : {};
}

/** Paused is what is read of an answer the browser is holding. */
interface Paused {
  readonly requestId: string; readonly responseStatusCode?: number;
  readonly responseHeaders?: readonly { readonly name: string; readonly value: string }[];
  readonly request: { readonly url: string; readonly method: string; readonly headers: Readonly<Record<string, string>> };
}

export { sameHouse };
/** leadsAway is a request that opens a page, and not a frame in one. A window's first
 *  request has no frame yet, and asking for it is an error that ended the inspection. */
export function leadsAway(r: Request): boolean {
  if (!r.isNavigationRequest()) return false;
  try { return r.frame().parentFrame() === null; } catch { return true; }
}
const ELSEWHERE = '<!doctype html><title>Another site</title><p>This is somebody else, and was not opened.</p>';

/** within gives a check until a moment and no longer. What it left open is closed
 *  with the browser. */
async function within<T>(until: number, act: Promise<T>): Promise<T> {
  let timer: NodeJS.Timeout | undefined;
  const late = new Promise<never>((_, no) => { timer = setTimeout(() => no(new Error('the time for it ran out')), Math.max(0, until - Date.now())); });
  try { return await Promise.race([act, late]); } finally { clearTimeout(timer); }
}

/** UNDONE is a check saying that it could not do what it set out to do. */
export const UNDONE = /\bcould not be\b|\bso (?:the form was not sent|it was not tried in other ways)\.$|^(?:Could not|Did not finish|Still loading after|The network of this machine)|did not answer|\bwas not stopped, so nothing was watched\b|\bso what is left open after it was not checked\.$/;
/** undone is whether a check left out what it was asked about. "Not looked at" is never
 *  "not there". A line about another control or another kind says nothing of this one. */
export const undone = (gaps: readonly string[], about: readonly Pick<Ask, 'kind' | 'control'>[]): boolean => gaps.some((g) => UNDONE.test(g)
  || about.some((a) => (a.control !== '' && g.startsWith(`Did not press "${a.control}" on `)) || (a.kind === 'layout_shift' && g.startsWith('Layout shift was not measured on ')) || (a.kind === 'mouse_only' && g.startsWith('Only the first ') && g.endsWith(' were pressed.'))));

/** standing is whether a place is there in this build. An error of the server or a
 *  page that is slow says nothing about that. A page that is not found does, and so
 *  does a control on the way that a page which answered does not have. */
export async function standing(open: () => Promise<Watched>, s: FlowState, seed: string): Promise<Standing> {
  const p = await open();
  try {
    const start = await p.pw.goto(s.start, { waitUntil: 'load', timeout: 30_000 });
    if (start && NOT_FOUND.has(start.status())) return 'absent';
    if (start && start.status() >= 400) return 'unknown';
    try { await arrive(p.pw, s, seed, 10_000, PATIENT); return 'there'; } catch (e) {
      const said = e instanceof Error ? e.message : '';
      if (/ is not on the page$/.test(said)) return 'absent';
      if (!/ did not lead there again, /.test(said)) return 'unknown';
    }
    if (!s.addressed) return 'unknown';
    const by = await p.pw.goto(s.url, { waitUntil: 'load', timeout: 30_000 });
    return by && NOT_FOUND.has(by.status()) ? 'absent' : 'unknown';
  } catch { return 'unknown'; } finally { await p.close(); }
}
const NOT_FOUND: ReadonlySet<number> = new Set([404, 410]);

async function using<T>(opening: Promise<Watched>, act: (p: Watched) => Promise<T>): Promise<T> {
  const p = await opening;
  try { return await act(p); } finally { await p.close(); }
}

/** sooner is which of two checks begins first. A changed page has all of its checks before
 *  any other page has one, the long ones first. Every other page is looked at once and
 *  read before one of them has more, and the long checks come last: on a small machine a
 *  short look at each finds more than a long one at a few. */
export function sooner(a: Order, b: Order): number {
  const turn = (x: Order) => (x.near ? 0 : x.look ?? (x.long ? 4 : 3));
  return Number(b.near) - Number(a.near) || turn(a) - turn(b) || Number(b.kind) - Number(a.kind) || a.tier - b.tier || Number(b.long ?? false) - Number(a.long ?? false);
}
interface Order { readonly tier: number; readonly near: boolean; readonly kind: boolean; readonly long?: boolean; /** look is 1 for the first look at a page and 2 for what it says. */ readonly look?: 1 | 2 }

/** inTwoRounds does everything once, many at a time. What the first round hands on is
 *  done again with only a few at a time, the longest first. That begins as soon as
 *  nothing is left to begin and only so few are still going, because one long check
 *  used to hold up all the second tries. While shorter ones wait, heavy ones
 *  have half of the places, or five of them take the last minute from twelve others. */
export async function inTwoRounds<T, A>(items: readonly T[], many: number, few: number, first: (t: T) => Promise<A | undefined>, second: (a: A, took: number) => Promise<void>, heavy: (a: A) => boolean = () => false): Promise<void> {
  const again: { a: A; took: number }[] = []; let next = 0; let going = 0; let heavies = 0;
  await new Promise<void>((over, broke) => {
    const start = (act: () => Promise<void>) => { going++; void act().then(() => { going--; pump(); }, broke); };
    const pump = () => {
      while (next < items.length && going < many) { const t = items[next++]!; const from = Date.now(); start(async () => { const a = await first(t); if (a !== undefined) again.push({ a, took: Date.now() - from }); }); }
      while (next >= items.length && going < few && again.length > 0) {
        again.sort((x, y) => y.took - x.took);
        const { a, took } = again.splice(heavies < Math.max(1, Math.floor(few / 2)) ? 0 : Math.max(0, again.findIndex((x) => !heavy(x.a))), 1)[0]!; const one = heavy(a) ? 1 : 0;
        heavies += one; start(async () => { await second(a, took); heavies -= one; });
      }
      if (going === 0) over();
    };
    pump();
  });
}

const why = (e: unknown) => (e instanceof Error ? e.message : String(e)).split('\n')[0]!;

/** againFor is how long a second try may take: a minute, or twice what the first took.
 *  With two processors a long check takes 100 seconds, the second time as well. */
export const againFor = (took: number): number => Math.max(60_000, 2 * took);

/** onceMore does a check again and says what held. A second try that did not come to
 *  its end has shown nothing, and a defect seen once on a busy machine is not blamed on
 *  the application. So it is not kept, and why there was no answer is told. On a page of
 *  the change it is kept with less confidence: a small machine often has no time for a
 *  second try, and the fault may be what the change did. */
export async function onceMore(first: readonly Found[], run: () => Promise<readonly Found[]>, until: number, near: boolean): Promise<ReturnType<typeof seenTwice> & { readonly stopped?: string }> {
  try {
    if (until <= Date.now()) throw new Error('there was no time left for it');
    return seenTwice(first, await within(until, run()));
  } catch (e) {
    const { kept, once } = seenTwice(first, []);
    return { kept: near ? seenTwice(first, undefined).kept.map((f) => (once.includes(f) ? { ...f, o: { ...f.o, confidence: 'medium' as const } } : f)) : kept, once, stopped: why(e) };
  }
}

/** seenTwice parts what happened both times from what happened once. A second try
 *  that could not be made has shown nothing, so it takes nothing away. */
export function seenTwice(first: readonly Found[], second: readonly Found[] | undefined): { readonly kept: Found[]; readonly once: Found[] } {
  const id = (f: Found) => `${f.o.kind}|${f.o.control ?? ''}`;
  const seen = second && new Set(second.map(id));
  const holds = (f: Found) => f.o.severity !== 'defect' || !seen || seen.has(id(f));
  return { kept: first.filter(holds), once: first.filter((f) => !holds(f)) };
}

/** nearest is every state, the changed ones first and then by how many steps
 *  they are from one, because that is the order a change breaks things in. */
export function nearest(map: FlowMap, changed: readonly string[]): FlowState[] {
  const far = new Map(changedStates(map, changed).map((s) => [s.id, 0]));
  for (const [id, d] of far) for (const t of map.transitions) if (t.from === id && t.to && !far.has(t.to)) far.set(t.to, d + 1);
  return map.states.map((s, i) => ({ s, i, d: far.get(s.id) ?? Infinity })).sort((a, b) => (a.d === b.d ? a.i - b.i : a.d - b.d)).map((x) => x.s);
}

/** oneOfEach leaves the first so many states where they are, and puts one of every
 *  other kind of page before a second of any. An order with its menu open is the same
 *  kind as an order, and there may not be a place or the time for both. */
export function oneOfEach(all: readonly FlowState[], first: number): FlowState[] {
  const seen = new Set(all.slice(0, first).map((s) => template(s.url))); const more: FlowState[] = [];
  const one = all.slice(first).filter((s) => { const k = template(s.url); if (!seen.has(k)) { seen.add(k); return true; } more.push(s); return false; });
  return [...all.slice(0, first), ...one, ...more];
}

/** WHOLE_PAGE are the kinds that are about the page, whatever was pressed on it. */
const WHOLE_PAGE: ReadonlySet<string> = new Set(['blank_page']);
/** merge folds one problem seen many times into one finding. */
export function merge(found: readonly Found[], asking?: { readonly at: string; readonly seed: string }): UIFinding[] {
  const by = new Map<string, Found[]>();
  // Two pages can share a route. Keep each reportable address until the engine lists them.
  const page = (o: UIObservation) => asking && THROWN.has(o.kind) ? o.url : template(o.url);
  for (const f of found) { const k = [f.o.kind, page(f.o), WHOLE_PAGE.has(f.o.kind) ? '' : f.o.control ?? '', f.condition ?? ''].join('|'); by.set(k, [...(by.get(k) ?? []), f]); }
  // An error that names an order has another number each time, and was a finding and a
  // question to the target branch each time. On one page it is one.
  const once = new Map<string, Found[]>();
  for (const [k, all] of by) { const one = asking && oneError(all, asking.seed); const key = one ? `${page(all[0]!.o)}|${one}` : k; once.set(key, [...(once.get(key) ?? []), ...all]); }
  const kinds = Object.keys(UI_KINDS);
  return gather([...once.values()].map((all): UIFinding => {
    const worst = all.find((f) => f.o.severity === 'defect') ?? all[0]!;
    const told = all.find((f) => f.path.length > 0) ?? worst;
    const users = all.find((f) => f.users); const people = new Set(all.flatMap((f) => (f.origin?.by === 'user' ? [f.origin.user] : [])));
    const ask = asking && question(all, asking.at, asking.seed); const same = asking && oneError(all, asking.seed);
    const others = WHOLE_PAGE.has(worst.o.kind) ? new Set(all.flatMap((f) => (f.o.control && f.o.control !== worst.o.control ? [f.o.control] : []))).size : 0;
    return {
      ...worst.o, ...(ask ? { ask } : {}), ...(same ? { same } : {}), ...(others > 0 ? { detail: `${worst.o.detail} So ${others === 1 ? 'does one other control' : `do ${others} other controls`} there.` } : {}), viewports: [...new Set(all.flatMap((f) => (f.viewport ? [f.viewport] : [])))],
      ...(worst.condition ? { condition: worst.condition } : {}), ...(users?.users ? { users: people.size > users.users.affected ? { ...rate([...people], users.users.exposed), first: users.users.first } : users.users } : {}),
      measured: { ...all.find((f) => f.o.measured['walk'])?.o.measured, ...worst.o.measured, ...(users?.devices ? { devices: users.devices } : {}) }, reproduction: told.path,
    };
  })).sort((a, b) => (a.severity === b.severity ? kinds.indexOf(a.kind) - kinds.indexOf(b.kind) || (a.url < b.url ? -1 : 1) : a.severity === 'defect' ? -1 : 1));
}

/** EVERYWHERE are the kinds that come from something every page shares: the
 *  router, the document's head, the stylesheet. */
const EVERYWHERE: ReadonlySet<string> = new Set(['new_tab_ignored', 'back_ignored', 'not_sized_for_phones', 'zoom_locked', 'focus_invisible', 'thin_small_text', 'almost_a_token']);
/** gather says one thing once when three pages or more have it, on the page
 *  nearest the change, with how many others there are. */
export function gather(all: readonly UIFinding[]): UIFinding[] {
  const pages = (k: string) => new Set(all.filter((f) => f.kind === k).map((f) => template(f.url))).size;
  const said = new Set<string>();
  return all.flatMap((f) => {
    const n = EVERYWHERE.has(f.kind) ? pages(f.kind) : 0;
    if (n < 3) return [f];
    if (said.has(f.kind)) return [];
    said.add(f.kind);
    return [{ ...f, detail: `${f.detail} ${n - 1} other pages have the same.`, measured: { ...f.measured, pages: n } }];
  });
}

export { hideCut };
