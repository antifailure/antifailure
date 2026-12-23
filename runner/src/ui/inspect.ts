// One inspection of an interface, from the change outward.
//
// The work comes in two parts. What is done where the inspection starts and on
// every page the change touches follows from the application and the change, so
// it is the same on a fast machine and a slow one, it is always done to the end,
// and it alone decides the verdict. Whatever time is left goes to the rest of
// the application: other pages, a crowd, longer walks. How far that gets does
// depend on the machine, so what it finds is reported and decides nothing.
//
// Behind both is a hard stop. A run that meets it before the first part is done
// has not judged the change, and says so instead of passing.
//
// No model is asked anything, so the only cost is the browser's time.

import { AsyncLocalStorage } from 'node:async_hooks';
import { availableParallelism } from 'node:os';
import { chromium, devices, type CDPSession, type Page as PWPage, type Route } from 'playwright';
import { Session } from '../browser.ts';
import { signIn, credentialsOf, type Persona } from '../login.ts';
import { retryNetworkChange } from '../navigate.ts';
import type { InboxSource } from '../inbox.ts';
import type { Viewport } from '../explore.ts';
import { reduceURL, scrubReported } from '../observe.ts';
import { runCondition } from './conditions.ts';
import { goTo, hasAddress, mapper, PATIENT, routeLike, template, type FlowMap, type FlowState } from './map.ts';
import { population, describeUser, drawUser, type Crowd } from './population.ts';
import { focusWalk, probe } from './probe.ts';
import { stress } from './stress.ts';
import { inBatches, OutOfTime, sweep, within, type Watched } from './sweep.ts';
import { holdsStill } from './shift.ts';
import { fontEnv } from './fonts.ts';
import { sense, signOutHolds } from './sense.ts';
import { habits } from './habits.ts';
import { looks, preview } from './looks.ts';
import { onPhones, use } from './use.ts';
import { UI_KINDS, type Condition, type OpenOptions, type Reading, type UIFinding, type UIJobDoc, type UIObservation, type UIReport, type UIKind, type UserRate } from './types.ts';
import { changedStates, knownKey, walker, type Walker } from './walks.ts';
import { askAgain, changesOf, type Paused } from './dropped.ts';
import { unhurried, whyNot } from './control.ts';

import { duringOutage, outageOver } from './outage.ts';
import { Watch } from './watch.ts';

export const VIEWPORTS: readonly Viewport[] = [
  { name: 'phone', width: 390, height: 844, mobile: true },
  { name: 'laptop', width: 1280, height: 800, mobile: false },
  { name: 'desktop', width: 1512, height: 982, mobile: false },
];
const LAPTOP = VIEWPORTS[1]!;
const NETWORK = ['api_error', 'api_hang', 'offline'] as const;
const TEXT = ['text_long', 'text_large'] as const;
/** WALKS is how many longer walks from the change are always taken. */
const WALKS = 24;
/** ANSWERED is what the browser says was in the way of a press, and the findings
 *  that say the same about the page. A reason alone is no answer: it is one when
 *  the page was reported for it, and otherwise the check has not looked. */
const ANSWERED: readonly (readonly [RegExp, readonly UIKind[]])[] = [
  [/intercepts pointer events/, ['control_covered']],
  [/element is not (?:enabled|editable)/, ['never_enabled']],
  [/element is (?:not visible|outside of the viewport)/, ['hidden_until_hover', 'control_covered', 'page_overflow']],
];
/** LONGER is how much more time a check has when it is made again. */
const LONGER = 5;
/** HARD is how many times its time an inspection may take before it is stopped
 *  with the work that decides the verdict unfinished. */
const HARD = 3;

export interface UIJob {
  readonly baseURL: string;
  readonly artifacts: string;
  readonly doc: UIJobDoc;
  readonly personas: readonly Persona[];
  readonly inbox?: InboxSource;
  readonly headless?: boolean;
  /** browserArgs are handed to the browser as they are. */
  readonly browserArgs?: readonly string[];
}

export interface Found { readonly o: UIObservation; readonly viewport?: string; readonly condition?: Condition; readonly path: readonly string[]; readonly users?: UserRate; readonly devices?: string;
  /** extra is true for what only the time left over found. */
  readonly extra?: boolean }

export async function inspectUI(job: UIJob): Promise<UIReport> {
  const began = Date.now();
  const { doc } = job;
  const budget = doc.maxMs ?? 600_000; const end = began + budget; const stop = began + budget * HARD;
  const found: Found[] = []; const missing: string[] = []; const secrets: string[] = [];
  /** unfinished is what the verdict needs and does not have. */
  const unfinished: string[] = []; let leftOut = ''; let decidedMs = 0; let redone = 0; let asked = 0; let core: string[] = [];
  const conditions = doc.conditions ?? [...NETWORK, ...TEXT];
  const viewports = doc.viewports?.length ? doc.viewports : VIEWPORTS;
  const why = whyNot;
  let tooFast = 0; let stillTooFast = 0;
  let map: FlowMap = { states: [], transitions: [], flows: [], unreached: [], refused: [], missing: [] };
  let walks: Walker | undefined; let crowd: Crowd | undefined; let signedInAs = ''; let blocked: string | undefined; let skipped: string | undefined;

  const keep = (r: Reading, more: Omit<Found, 'o'>): Found[] => {
    const none = notLooked(r); const saw = r.observations.map((o) => ({ o, ...more }));
    if (none) throw new NotLooked(none, r.missing.filter(shut), saw);
    missing.push(...r.missing); return saw;
  };
  const add = (r: Reading, more: Omit<Found, 'o'>) => { found.push(...keep(r, more)); };
  // Most of a check is waiting for a page to settle, so more of them than there
  // are processors fit at once. The application is usually on the same machine.
  const cores = availableParallelism();
  const atOnce = Math.max(3, Math.min(20, Math.round(cores * 1.25)));
  const fonts = fontEnv();
  const browser = await chromium.launch({ headless: job.headless ?? true, ...(job.browserArgs ? { args: [...job.browserArgs] } : {}), ...(fonts ? { env: { ...process.env, ...fonts } as Record<string, string> } : {}) });
  try {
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
    const elsewhere = (route: Route, onward: () => Promise<void>) => {
      const r = route.request();
      if (r.isNavigationRequest() && r.frame().parentFrame() === null) return route.fulfill({ contentType: 'text/html', body: ELSEWHERE });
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
    // One file refused to the end twice is not waited for again: every page asks
    // for it, and the answer has been had.
    const refusedFor = new Map<string, number>();
    const changes = await changesOf(browser);
    const slower = async (pw: PWPage, cdp: CDPSession, e: Paused) => {
      if (ours(new URL(e.request.url)) && await askAgain(pw, cdp, e, changes)) { asked++; return; }
      const { requestId } = e; const until = Date.now() + 25_000;
      let after = e.responseHeaders?.find((h) => h.name.toLowerCase() === 'retry-after')?.value;
      if (e.responseStatusCode === 429 && e.request.method === 'GET' && ours(new URL(e.request.url))) {
        tooFast++;
        const gaveUp = refusedFor.get(e.request.url) ?? 0;
        for (let turn = 0; gaveUp < 2; turn++) {
          const wait = Math.max(500, (Number(after) || 1) * 1_000) + 250 * turn;
          if (Date.now() + wait > until) break;
          await new Promise((r) => setTimeout(r, wait));
          const { host: _, cookie: __, ...headers } = Object.fromEntries(Object.entries(e.request.headers).map(([k, v]) => [k.toLowerCase(), v]));
          const got = await pw.context().request.get(e.request.url, { headers, maxRedirects: 0, timeout: 10_000 }).catch(() => undefined);
          if (!got) break;
          if (got.status() === 429) { after = got.headers()['retry-after']; continue; }
          // The body arrives here already unpacked, so what described it packed goes.
          const responseHeaders = got.headersArray().filter((h) => !/^(?:content-encoding|content-length|transfer-encoding)$/i.test(h.name));
          await cdp.send('Fetch.fulfillRequest', { requestId, responseCode: got.status(), responseHeaders, body: (await got.body()).toString('base64') });
          return;
        }
        stillTooFast++; refusedFor.set(e.request.url, gaveUp + 1);
      }
      await cdp.send('Fetch.continueRequest', { requestId });
    };
    /** inCheck is every page a check has opened, to see what it lost on the way. */
    const inCheck = new AsyncLocalStorage<Watch[]>();
    const kept = new WeakMap<PWPage, Promise<void>>();
    const keepIn = (pw: PWPage): Promise<void> => { const had = kept.get(pw) ?? watchHops(pw); kept.set(pw, had); return had; };
    const watchHops = async (pw: PWPage) => {
      const cdp = await pw.context().newCDPSession(pw);
      cdp.on('Fetch.requestPaused', (e) => {
        if (e.responseStatusCode !== undefined || e.responseErrorReason !== undefined) { void slower(pw, cdp, e).catch(() => undefined); return; }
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
        ...(['Document', 'Script', 'Stylesheet', 'XHR', 'Fetch', 'Image', 'Font'] as const).map((resourceType) => ({ urlPattern: '*', resourceType, requestStage: 'Response' as const })),
      ] });
    };
    const open = async (o: OpenOptions): Promise<Watched> => {
      const context = await browser.newContext({
        viewport: { width: o.viewport.width, height: o.viewport.height }, ignoreHTTPSErrors: true,
        // One of these answers and asks where nothing here can see it.
        serviceWorkers: 'block',
        ...(o.viewport.mobile ? { isMobile: true, hasTouch: true, deviceScaleFactor: 2, userAgent: devices['iPhone 13']!.userAgent } : {}),
        ...(o.colorScheme ? { colorScheme: o.colorScheme } : {}), ...(o.reducedMotion ? { reducedMotion: o.reducedMotion } : {}), ...(o.timezone ? { timezoneId: o.timezone } : {}),
        ...(state ? { storageState: state } : {}),
      });
      // The browser's own patience is half a minute for anything that is not
      // there, which is most of a budget spent on one missing field.
      await context.route((u) => !ours(u), (route) => elsewhere(route, () => route.fallback()));
      // A window the page opens asks before anything can be attached to it. Its
      // first request is made here, and a hop that leads to somebody else is not
      // taken.
      await context.route((u) => ours(u), async (route) => {
        const r = route.request();
        if (!r.isNavigationRequest()) return route.fallback();
        try { r.frame(); return await route.fallback(); } catch { /* A window that is not there yet. */ }
        const answer = await route.fetch({ maxRedirects: 0 }).catch(() => undefined);
        if (!answer) return route.abort();
        const to = answer.status() >= 300 && answer.status() < 400 ? answer.headers()['location'] : undefined;
        if (to === undefined) return route.fulfill({ response: answer });
        const next = new URL(to, r.url());
        // Asked for afresh, which brings it through here again.
        return route.fulfill({ contentType: 'text/html', body: ours(next) ? `<!doctype html><script>location.replace(${JSON.stringify(next.href).replaceAll('<', '\\u003c')})</script>` : ELSEWHERE });
      });
      await context.routeWebSocket((u) => !ours(u), (ws) => ws.close());
      context.setDefaultTimeout(5_000); context.setDefaultNavigationTimeout(30_000);
      // A window the page opens by itself as well, or it is shut.
      context.on('page', (p) => { void keepIn(p).catch(() => p.close().catch(() => undefined)); });
      const pw = await context.newPage();
      await keepIn(pw);
      // Every load there is goes through here, so that a network which changed
      // under the browser is asked again wherever the load was made.
      const [go, again] = [pw.goto.bind(pw), pw.reload.bind(pw)];
      pw.goto = (url, how) => retryNetworkChange(() => go(url, how)); pw.reload = (how) => retryNetworkChange(() => again(how));
      const watch = await Watch.attach(context, pw, doc); inCheck.getStore()?.push(watch);
      return { pw, watch, close: () => context.close() };
    };
    const laptop = () => open({ viewport: LAPTOP });
    const left = () => end - Date.now();
    const base = job.baseURL.replace(/\/+$/, '');
    const starts = (doc.startPaths?.length ? doc.startPaths : ['/']).map((p) => `${base}/${p.replace(/^\/+/, '')}`);

    // An application that answers with data has no interface to inspect, and
    // judging its JSON as a page would invent defects.
    const type = await using(laptop(), async (p) => { await p.pw.goto(starts[0]!, { waitUntil: 'domcontentloaded', timeout: 30_000 }); return p.pw.evaluate(() => document.contentType); });
    if (type !== 'text/html' && type !== 'application/xhtml+xml') { skipped = `${template(starts[0]!)} answers with ${type} rather than a page, so there is no interface to inspect.`; return report(); }

    // What the time left over finds is marked, because it was luck to find it.
    let spare = false;
    const mark = () => (spare ? { extra: true } : {});
    const mapping = mapper({ open: laptop, starts, seed: doc.seed, ...(doc.routes ? { routes: doc.routes } : {}), atOnce, heard: (r) => add(r, { viewport: LAPTOP.name, path: [], ...mark() }) });
    unfinished.push(...await mapping.core(doc.changed ?? [], stop, doc.everywhere));
    map = mapping.map();
    if (map.states.length === 0) throw new Error(map.missing[0] ?? 'No page could be read.');

    const cap = doc.maxPages ?? 20;
    const touched = changedStates(map, doc.changed ?? []);
    const entry = map.states.filter((s) => s.path.length === 0);
    // A route the change touches that is past the end of the map was not seen.
    const unseen = (doc.changed ?? []).filter((r) => !map.states.some((s) => routeLike(r)(template(s.url))) && (doc.routes ?? []).includes(r));
    if (map.past && unseen.length > 0) unfinished.push(`${unseen.join(', ')}, because the map ended first`);
    const barred = map.transitions.filter((t) => t.result === 'failed');
    if (barred.length > 1 && barred.length > map.transitions.length / 10) unfinished.push(`${barred.length} of ${map.transitions.length} controls, such as "${barred[0]!.action.name}" (${barred[0]!.detail})`);
    unfinished.push(...map.missing.filter((m) => m.startsWith('Could not open ')));
    unfinished.push(...(map.lost ?? []).filter((l) => !l.covered).map((l) => l.what));
    /** full are the places that get every check, nearest first, and always is
     *  every place that decides the verdict. The others in it get the core ones. */
    const full = [...touched.filter((s) => !entry.includes(s)).slice(0, Math.max(0, cap - entry.length)), ...entry];
    const always = [...full, ...(doc.everywhere ? map.states : touched).filter((s) => !full.includes(s))];
    const coreOnly = always.slice(full.length);
    const steps = (s: FlowState) => [`Open ${template(s.start)}`, ...s.path.map((a) => `${a.kind === 'follow' ? 'Follow' : 'Press'} "${a.name}"${a.kind === 'submit_empty' ? ' with the form empty' : ''}`)];
    const enter = (s: FlowState, patience?: number) => async (pw: Watched['pw']) => { if (!await goTo(pw, s, doc.seed, patience)) throw new Error(`the way to ${s.place} did not lead there again`); };
    // Tier 0 is how a page looks and works for most people, tier 1 what happens
    // when things go wrong, tier 2 the same again in another size. It
    // is the order for what is done with the time left over.
    interface Work { readonly name: string; readonly at: string; readonly tier: 0 | 1 | 2;
      /** core is true for what every place that decides is given. */
      readonly core?: boolean; readonly twice?: boolean;
      /** waits is true for one that spends its time waiting for answers. */
      readonly waits?: boolean; readonly run: (patience?: number) => Promise<Found[]> }
    const main = viewports.find((v) => !v.mobile) ?? viewports[0]!; const hand = viewports.find((v) => v.mobile);
    const checksOf = (s: FlowState): Work[] => {
      const work: Omit<Work, 'at'>[] = [];
      const path = steps(s);
      const followed = new Set(map.transitions.filter((t) => t.from === s.id && t.action.kind === 'follow' && t.result === 'moved').map((t) => t.action.name));
      for (const v of viewports) work.push({ name: `${s.place} on ${v.name}`, tier: v === main || v === hand ? 0 : 2, core: v === main || v === hand, run: (patience) => using(open({ viewport: v }), async (p) => {
        await enter(s, patience)(p.pw);
        const more = { viewport: v.name, path };
        const out = [...keep(await p.watch.take(), more), ...keep(await probe(p.pw, { touch: v.mobile }), more), ...keep(await looks(p.pw, { touch: v.mobile }), more)];
        if (v === main && !state && s.path.length === 0) out.push(...keep(await preview(p.pw), more));
        if (v === main) { out.push(...keep(await focusWalk(p.pw), more)); await p.watch.listen(); }
        // Again at the end, for what went wrong after the page had settled.
        out.push(...keep(await p.watch.take(), more));
        // And with other words in it, which leaves it changed, so that is last.
        if (v === viewports[0]) for (const c of ['text_large', 'text_long'] as const) if (conditions.includes(c)) out.push(...keep(await stress(p.pw, c), { ...more, condition: c }));
        return out;
      }) });
      // In the other colours, when the page has them.
      work.push({ name: `${s.place} in the dark`, tier: 0, run: (patience) => using(open({ viewport: LAPTOP, colorScheme: 'dark' }), async (p) => {
        await enter(s, patience)(p.pw);
        const bg = () => p.pw.evaluate(() => [document.documentElement, document.body].map((e) => { const c = getComputedStyle(e); return c.backgroundColor + c.color; }).join());
        const dark = await bg(); await p.pw.emulateMedia({ colorScheme: 'light' }); const same = await bg() === dark; await p.pw.emulateMedia({ colorScheme: 'dark' });
        if (same) return [];
        const r = await probe(p.pw, { touch: false });
        return keep({ missing: r.missing, observations: r.observations.filter((x) => x.kind === 'low_contrast') }, { viewport: 'laptop in dark mode', path });
      }) });
      work.push({ name: `using ${s.place}`, tier: 0, twice: true, run: async () => keep(await use({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed }), { viewport: LAPTOP.name, path }) });
      work.push({ name: `what ${s.place} says`, tier: 0, twice: true, run: async () => keep(await sense({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed, ...(hand ? { phone: hand } : {}) }), { viewport: LAPTOP.name, path }) });
      work.push({ name: `other ways of using ${s.place}`, tier: 1, twice: true, run: async () => keep(await habits({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed, ...(hand ? { phone: hand } : {}) }), { viewport: LAPTOP.name, path }) });
      if (hand && hasAddress(s)) work.push({ name: `${s.place} on a phone against a laptop`, tier: 0, twice: true, run: async () => keep(await onPhones({ open: (x) => open({ viewport: LAPTOP, ...x }), state: s, seed: doc.seed, phone: hand }), { viewport: hand.name, path }) });
      work.push({ name: `every control on ${s.place}`, tier: 0, twice: true, run: async (patience) => keep(await sweep({ open: laptop, url: s.url, seed: doc.seed, enter: enter(s, patience), followed }), { path }) });
      for (const c of NETWORK.filter((c) => conditions.includes(c))) work.push({ name: `${s.place} under ${c}`, tier: c === 'api_error' ? 0 : 1, core: c === 'api_error', twice: true, ...(c === 'api_hang' ? { waits: true } : {}), run: async (patience) => keep(await runCondition({ open: laptop, url: s.url, condition: c, seed: doc.seed, ...(!hasAddress(s) ? { enter: enter(s, patience) } : {}), readText: (pw) => probe(pw, { touch: false }) }), { condition: c, path }) });
      // Held still for a phone as well, where the page can be reached by its address.
      for (const v of hand && hasAddress(s) ? [main, hand] : [main]) work.push({ name: `whether ${s.place} holds still on ${v.name}`, tier: 0, core: true, waits: true, run: async () => keep(await holdsStill({ open: () => open({ viewport: v }), state: s, seed: doc.seed }), { viewport: v.name, path }) });
      return work.map((w) => ({ ...w, at: template(s.url) }));
    };

    const made = async (w: Work, patience?: number): Promise<Found[]> => {
      let pages: Watch[] = [];
      const r = await undisturbed(() => { pages = []; return inCheck.run(pages, () => w.run(patience)); }, () => { const lost = pages.some((p) => p.lost); if (lost) redone++; return lost; });
      // Few checks ask what went wrong beside what they were looking at. A request
      // the server cut off is one in many, so it counts wherever it was met.
      const beside = (await Promise.all(pages.map((p) => p.take()))).flatMap((x) => x.observations).filter((o) => o.measured['cut']);
      return [...r, ...beside.map((o) => ({ o, viewport: LAPTOP.name, path: [] }))];
    };

    /** judge does the work and answers what it had not done when the time was up. */
    const judge = async (work: readonly Work[], until: number): Promise<string[]> => {
      const met: { readonly i: number; readonly f: Found }[] = [];
      const stuck: { readonly i: number; readonly e: NotLooked }[] = [];
      const not: string[] = []; const got: Found[][] = work.map(() => []); const again: number[] = []; const failed: number[] = [];
      const gone = (i: number, e: unknown) => { if (!(e instanceof OutOfTime)) return false; not.push(work[i]!.name); return true; };
      const all = work.map((_, i) => i);
      const keepOne = (i: number, r: Found[]) => { got[i] = r; if (work[i]!.twice && r.some((f) => f.o.severity === 'defect')) again.push(i); };
      // The ones that only wait go beside the rest, or they would hold up places
      // that others could work in.
      const first = async (i: number) => {
        if (Date.now() > until) { not.push(work[i]!.name); return; }
        await within(until, made(work[i]!)).then((r) => keepOne(i, r), (e: unknown) => { if (!gone(i, e)) failed.push(i); });
      };
      await Promise.all([inBatches(all.filter((i) => !work[i]!.waits), atOnce, first), inBatches(all.filter((i) => work[i]!.waits), Math.max(2, Math.min(8, Math.round(cores / 2))), first)]);
      // One that could not be made at all is made once more, in less company and
      // with more time: a machine that is out of breath has said nothing about
      // the page.
      const calm = Math.max(2, Math.round(atOnce / 3));
      await inBatches(failed, calm, async (i) => {
        if (Date.now() > until) { not.push(work[i]!.name); return; }
        await within(until, unhurried.run(LONGER, () => made(work[i]!, PATIENT))).then((r) => keepOne(i, r), (e: unknown) => {
          if (gone(i, e)) return;
          if (e instanceof NotLooked) { got[i] = [...e.saw]; stuck.push({ i, e }); return; }
          missing.push(`Did not finish ${work[i]!.name}: ${why(e)}`);
          // Whatever the reason, there is no answer, and no answer is not a pass.
          not.push(`${work[i]!.name} (${why(e)})`);
        });
      });
      // Whatever was judged by what did or did not happen in time is done once
      // more in less company. A defect is there the second time. A slow moment on a
      // busy machine is not, and it is named rather than reported.
      await inBatches(again, calm, async (i) => {
        const first = got[i]!;
        // Nobody could ask a second time, so it is shown and decides nothing.
        const once = () => first.map((f): Found => (f.o.severity === 'defect' ? { ...f, extra: true, o: { ...f.o, confidence: 'medium' } } : f));
        if (Date.now() > until) { got[i] = once(); not.push(work[i]!.name); return; }
        const second = await within(until, made(work[i]!)).catch((e: unknown) => (gone(i, e) ? 'late' as const : undefined));
        if (second === 'late') { got[i] = once(); return; }
        const both = seenTwice(first, second);
        const facts = both.once.filter((f) => FACT.test(f.o.kind)); met.push(...facts.map((f) => ({ i, f })));
        got[i] = both.kept;
        missing.push(...both.once.filter((f) => !facts.includes(f)).map((f) => `${f.o.kind.replaceAll('_', ' ')} was seen once on ${template(f.o.url)}${f.o.control ? ` ("${f.o.control}")` : ''} and not when it was tried again, so it is not reported.`));
      });
      // A server that fails one request in twenty hardly ever fails the same one
      // twice running. What it answered was answered, so it is not taken back:
      // two checks that met it are as good as one that met it twice, and a single
      // one is shown and decides nothing.
      const alike = new Map<string, { readonly i: number; readonly f: Found }[]>();
      for (const m of met.sort((a, b) => a.i - b.i)) { const key = m.f.o.measured['cut'] ? 'cut' : `${m.f.o.kind}|${m.f.o.control ?? ''}`; alike.set(key, [...(alike.get(key) ?? []), m]); }
      for (const same of alike.values()) {
        const { i, f } = same[0]!; const often = same.length > 1;
        const told = `${f.o.detail} ${often ? `${same.length} checks met this, each once, and not when they were tried again.` : 'It was met once, and not when it was tried again.'}`;
        got[i]!.push(often ? { ...f, o: { ...f.o, detail: told } } : { ...f, extra: true, o: { ...f.o, detail: told, confidence: 'medium' } });
      }
      // In the order they were asked for, whichever finished first.
      found.push(...got.flat().map((f): Found => ({ ...f, ...mark() })));
      // Judged when everything about the page is known, because what was in the way
      // is found by another check.
      for (const { i, e } of stuck) {
        if (answered(e.failed, found, work[i]!.at)) { missing.push(...e.failed); continue; }
        missing.push(`Did not finish ${work[i]!.name}: ${e.message}`); not.push(`${work[i]!.name} (${e.message})`);
      }
      return not;
    };
    unfinished.push(...await judge([...full.flatMap(checksOf), ...coreOnly.flatMap(checksOf).filter((w) => w.core)], stop));
    unfinished.push(...(map.lost ?? []).filter((l) => l.covered && !answered([l.what], found, l.from)).map((l) => l.what));

    // What only the crowd met is still to be explained: they had been elsewhere
    // first. A walk that meets it says what led there.
    const known = () => new Set(found.filter((f) => !f.users).map((f) => knownKey(f.o)));
    walks = walker({ open: laptop, map, changed: doc.changed ?? [], seed: doc.seed, atOnce, known: known(), inspect: (pw) => probe(pw, { touch: false }) });
    const walk = async (part: Parameters<Walker['take']>[0]) => {
      const got = await walks!.take(part);
      for (const o of got.observations) found.push({ o, viewport: LAPTOP.name, path: [String(o.measured['walk'])], ...mark() });
      return got.short;
    };
    const most = doc.maxWalks ?? Infinity;
    const short = await walk({ maxMs: Math.max(0, stop - Date.now()), maxWalks: Math.min(WALKS, most) });
    if (short > 0) unfinished.push(`${short} of ${Math.min(WALKS, most)} longer walks from the change`);

    // From here on it is the time left over, and nothing found in it decides.
    core = coreOnly.map((s) => s.place);
    spare = true; decidedMs = Date.now() - began;
    if (left() > 0) await mapping.rest(Date.now() + left() * 0.3);
    map = mapping.map();
    missing.push(...map.missing);
    const near = [...full, ...nearest(map, doc.changed ?? []).filter((s) => !full.includes(s))];
    const chosen = near.slice(0, cap);
    const over = near.slice(cap).filter((s) => !always.includes(s));
    if (over.length > 0) missing.push(`${over.length} of ${near.length} states were mapped and not inspected, because the limit is ${cap}: ${over.slice(0, 5).map((s) => s.place).join(', ')}.`);
    const more = chosen.filter((s) => !full.includes(s)).flatMap((s) => checksOf(s).filter((w) => !w.core || !coreOnly.includes(s))).sort((a, b) => a.tier - b.tier);
    const passed = await judge(more, Date.now() + left() * 0.7);
    const parts = [...(passed.length > 0 ? [`${passed.length} of ${more.length} further checks`] : []), ...(map.untaken ? [`${map.untaken} controls on other pages`] : [])];
    if (parts.length > 0) leftOut = `The time left over did not reach ${parts.join(' or ')}.`;

    const users = doc.users ?? 12;
    if (users > 0) {
      const from = [...new Set(chosen.filter((s) => s.path.every((a) => a.kind === 'follow')).slice(0, 6).map((s) => s.url))];
      crowd = await population({ open, starts: from.length ? from : starts, seed: doc.seed, users, steps: doc.stepsPerUser ?? 8, until: Date.now() + left() * 0.5, inspect: (pw, touch) => probe(pw, { touch }) });
      missing.push(...crowd.missing);
      for (const r of crowd.rates) found.push({ o: r.observation, users: r.users, devices: r.devices, path: [`Follow user ${r.users.first} of seed ${doc.seed}: ${describeUser(drawUser(doc.seed, r.users.first))}`] });
    }
    if (left() > 0) await walk({ map, known: known(), maxMs: left(), ...(doc.maxWalks === undefined ? {} : { maxWalks: Math.max(0, most - WALKS) }) });
    missing.push(...walks.report().missing);
    spare = false;
    // Last, because an application that does not survive it would fail every
    // check that came after for a reason that is not theirs.
    const sure = new Set(always.map((s) => template(s.url)));
    const asFound = (r: Reading, more: Omit<Found, 'o'>) => { found.push(...keep(r, more).map((f): Found => (sure.has(template(f.o.url)) ? f : { ...f, extra: true }))); };
    if (doc.outage && Date.now() > stop) unfinished.push('stopping the real database');
    else if (doc.outage) {
      const r = await duringOutage({ outage: outageOver(doc.outage), open: laptop, states: chosen, seed: doc.seed, readText: (pw) => probe(pw, { touch: false }) });
      asFound(r, { condition: 'database_down', path: [] });
      unfinished.push(...r.missing.filter((m) => /^(?:The database (?:was not stopped|could not be asked)|Could not (?:get|watch) )/.test(m)));
    }
    else missing.push('The real database was not stopped, because this runtime does not offer it. Requests were failed in the browser instead.');
    // The very last, because it ends the session.
    for (const exit of [...new Map((map.exits ?? []).map((e) => [template(e.state.url), e])).values()].slice(0, 3)) {
      if (Date.now() > stop) { unfinished.push(`signing out from ${exit.state.place}`); continue; }
      try { asFound(await signOutHolds({ open: laptop, ...exit, seed: doc.seed }), { viewport: LAPTOP.name, path: steps(exit.state) }); } catch (e) { unfinished.push(`signing out from ${exit.state.place} (${why(e)})`); }
    }
  } catch (e) { blocked = why(e); unfinished.push('everything after that'); } finally { await browser.close(); }

  if (asked > 0) missing.push(`${asked} ${asked === 1 ? 'request was' : 'requests were'} dropped before an answer came and asked again from outside the browser. A network that appears on this machine or goes does that.`);
  if (tooFast > 0) missing.push(`The application refused ${tooFast} ${tooFast === 1 ? 'request' : 'requests'} for coming too fast (HTTP 429). They were this inspection's, which is many people from one address, so each was asked again after a wait.${stillTooFast > 0 ? ` ${stillTooFast} ${stillTooFast === 1 ? 'was' : 'were'} refused to the end, and what the page does with ${stillTooFast === 1 ? 'it' : 'them'} was not judged.` : ''} A higher limit where changes are tested leaves more time for checks.`);
  return report();

  function report(): UIReport {
  const say = (t: string) => hideCut(scrubReported(t, secrets), secrets);
  const findings = merge(found).map((f): UIFinding => ({
    ...f, url: reduceURL(f.url, secrets), detail: say(f.detail), fix: say(f.fix),
    ...(f.control !== undefined ? { control: say(f.control) } : {}),
    measured: Object.fromEntries(Object.entries(f.measured).map(([k, v]) => [k, typeof v === 'string' && k !== 'saidHosts' ? say(v) : v])),
    reproduction: f.reproduction.map(say),
  }));
  const defects = findings.filter((f) => f.severity === 'defect' && !f.extra).length; const extra = findings.filter((f) => f.severity === 'defect' && f.extra).length;
  const took = walks?.report();
  return {
    seed: doc.seed, persona: signedInAs,
    // A defect that was seen is still one when the run stopped later on.
    verdict: skipped ? 'skipped' : defects > 0 ? 'fail' : unfinished.length > 0 ? 'blocked' : 'pass',
    detail: say(skipped ?? `${blocked ? `${Date.now() > stop || redone > 0 || stillTooFast > 0 ? `${cause({ late: Date.now() > stop, redone, refused: stillTooFast })} ` : ''}The inspection stopped: ${blocked.replace(/\.$/, '')}. ` : unfinished.length > 0 ? `${cause({ late: Date.now() > stop, redone, refused: stillTooFast })} After ${Math.round((Date.now() - began) / 1_000)} seconds these were not done: ${unfinished.slice(0, 5).join(', ')}${unfinished.length > 5 ? ` and ${unfinished.length - 5} more` : ''}. ` : ''}${defects} ${defects === 1 ? 'defect' : 'defects'} and ${findings.length - defects - extra} smaller things${extra > 0 ? `, and ${extra} more ${extra === 1 ? 'defect' : 'defects'} found in the time left over,` : ''} in ${map.states.length} states, ${map.transitions.length} transitions and ${took?.walks ?? 0} longer walks.${reachLine(map)}`),
    findings, pages: [...new Set(map.states.map((s) => s.place))].map(say), conditions, users: crowd?.users ?? 0,
    map: { states: map.states.length, transitions: map.transitions.length, flows: map.flows.map((f) => say(f.name)), unreached: map.unreached, refused: map.refused.map(say), linked: map.reach?.linked ?? 0, opened: map.reach?.opened ?? 0, notOpened: map.reach?.notOpened ?? [] },
    walks: { taken: took?.walks ?? 0, longest: took?.longest ?? 0, unseen: took?.unseen ?? 1, ended: took?.ended ?? 'not started' },
    unfinished: skipped ? [] : unfinished.map(say), leftOut: say(leftOut), coreOnly: [...new Set(core)].map(say),
    missing: [...new Set(missing.map(say))], decidedMs, durationMs: Date.now() - began,
  };
  }
}

/** hideCut takes out the beginning of a secret that was cut short. What a page
 *  says is clipped where it is read, and a clip that falls inside a password
 *  leaves a part of it that is no longer the password anybody looks for. */
export function hideCut(text: string, secrets: readonly string[]): string {
  let out = text;
  for (const s of secrets) for (let n = s.length - 1; n >= Math.max(4, Math.ceil(s.length / 3)); n--) out = out.replaceAll(s.slice(0, n), '[redacted]');
  return out;
}

const ELSEWHERE = '<!doctype html><title>Another site</title><p>This is somebody else, and was not opened.</p>';
/** sameHouse is whether an address belongs to the application: its own host on
 *  any port, a name under that host, or this machine when that is where the
 *  application is. A neighbour under the same domain is not, because beside a
 *  preview the neighbour is usually production. */
export function sameHouse(base: string): (u: URL) => boolean {
  const own = new URL(base).hostname; const here = (h: string) => /^(?:localhost|127(?:\.\d+){3}|\[::1\])$/.test(h) || h.endsWith('.localhost');
  return (u) => !/^(?:https?|wss?):$/.test(u.protocol) || u.hostname === own || u.hostname.endsWith(`.${own}`) || (here(own) && here(u.hostname));
}

async function using<T>(opening: Promise<Watched>, act: (p: Watched) => Promise<T>): Promise<T> {
  const p = await opening;
  try { return await act(p); } finally { await p.close(); }
}

/** FACT is what happened whatever the clock says: the server gave that answer. */
const FACT = /^(?:server_error|script_failed)$/;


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

/** byLuck is what a faster or slower machine might not have found. The crowd
 *  meets things under conditions of its own, as often as there is time for. */
const byLuck = (f: Found) => f.extra === true || f.users !== undefined;

/** merge folds one problem seen many times into one finding. */
export function merge(found: readonly Found[]): UIFinding[] {
  const by = new Map<string, Found[]>();
  for (const f of found) { const k = [f.o.kind, template(f.o.url), f.o.control ?? '', f.condition ?? ''].join('|'); by.set(k, [...(by.get(k) ?? []), f]); }
  const kinds = Object.keys(UI_KINDS);
  return gather(perPage([...by.values()].map((all): UIFinding => {
    // What is always done speaks for the finding. The time left over can add to
    // it who else met it, and never make it worse, or the verdict would be luck.
    const sure = all.filter((f) => !byLuck(f)); const by = sure.length > 0 ? sure : all;
    const worst = by.find((f) => f.o.severity === 'defect') ?? by[0]!;
    const told = [...by, ...all].find((f) => f.path.length > 0) ?? worst;
    const users = all.find((f) => f.users);
    return {
      ...worst.o, viewports: [...new Set(all.flatMap((f) => (f.viewport ? [f.viewport] : [])))],
      ...(worst.condition ? { condition: worst.condition } : {}), ...(users?.users ? { users: users.users } : {}),
      measured: { ...all.find((f) => f.o.measured['walk'])?.o.measured, ...worst.o.measured, ...(users?.devices ? { devices: users.devices } : {}) }, reproduction: told.path,
      ...(sure.length === 0 ? { extra: true } : {}),
    };
  })).sort((a, b) => (a.severity === b.severity ? kinds.indexOf(a.kind) - kinds.indexOf(b.kind) || (a.url < b.url ? -1 : 1) : a.severity === 'defect' ? -1 : 1)));
}

/** STRESSED are the kinds that every row of a table has when one has. */
const STRESSED: ReadonlySet<string> = new Set(['text_breaks_when_longer', 'text_breaks_when_larger']);
/** perPage says one such thing once for a page, with how many more places on the
 *  page have it. */
function perPage(all: readonly UIFinding[]): UIFinding[] {
  const like = (f: UIFinding) => `${f.kind}|${template(f.url)}`; const said = new Set<string>();
  return all.flatMap((f) => {
    if (!STRESSED.has(f.kind)) return [f];
    const group = all.filter((o) => like(o) === like(f));
    if (said.has(like(f)) || (f.extra && group.some((o) => !o.extra))) return [];
    said.add(like(f));
    return [group.length === 1 ? f : { ...f, detail: `${f.detail} ${group.length - 1} other ${group.length === 2 ? 'place' : 'places'} on this page ${group.length === 2 ? 'has' : 'have'} the same.`, measured: { ...f.measured, places: group.length } }];
  });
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
    // Said on a page that is always looked at when there is one.
    if (said.has(f.kind) || (f.extra && all.some((o) => o.kind === f.kind && !o.extra))) return [];
    said.add(f.kind);
    return [{ ...f, detail: `${f.detail} ${n - 1} other pages have the same.`, measured: { ...f.measured, pages: n } }];
  });
}

/** notLooked says why a check has not looked at its page, or nothing when it has.
 *  One that never got there says so in a note, and a note on its own would read
 *  as a clean page. One press that fails is a note too. More than one in ten is a
 *  check that did not happen. */
export function notLooked(r: Reading): string | undefined {
  const none = r.missing.find((m) => /could not be (?:reached again|compared between|opened while|tried: )/.test(m));
  if (none) return none;
  const failed = r.missing.filter(shut);
  return r.tried !== undefined && failed.length > 1 && failed.length > r.tried / 10 ? `${failed.length} of ${r.tried} attempts failed, such as: ${failed[0]}` : undefined;
}

/** undisturbed does something again when this machine dropped a request in the
 *  middle of it, whatever came out, because that was not about the application. */
export async function undisturbed<T>(act: () => Promise<T>, disturbed: () => boolean, pauseMs = 400): Promise<T> {
  for (let i = 1; i <= 3; i++) {
    const got = await act().then((r) => ({ r }), (e: unknown) => ({ e }));
    if (!disturbed()) { if ('e' in got) throw got.e; return got.r; }
    await new Promise((r) => setTimeout(r, pauseMs * i));
  }
  throw new Error('the network of this machine changed each time');
}

/** cause is why a run could not judge the application, which is only the
 *  application's doing when nothing else was in the way. */
export function cause(o: { readonly late: boolean; readonly redone: number; readonly refused: number }): string {
  const other = [
    ...(o.redone > 0 ? [`The network of this machine changed while pages were open, and ${o.redone} ${o.redone === 1 ? 'check' : 'checks'} had to start again.`] : []),
    ...(o.refused > 0 ? ['The application kept refusing requests for coming too fast (HTTP 429).'] : []),
  ];
  if (other.length > 0) return `The application could not be judged. ${other.join(' ')}`;
  return o.late ? 'The application was too slow to be judged.' : 'The application could not be judged.';
}

/** reachLine is how many places were linked and what became of them. */
export function reachLine(map: Pick<FlowMap, 'reach'>): string {
  const r = map.reach; if (!r || r.linked === 0) return '';
  const not = r.notOpened.reduce((n, x) => n + x.places, 0); const is = (n: number) => (n === 1 ? 'was' : 'were');
  return ` ${r.linked} ${r.linked === 1 ? 'place is' : 'places are'} linked: ${r.opened} ${is(r.opened)} opened and ${not} ${is(not)} not${not > 0 ? ` (${r.notOpened.map((x) => `${x.places} because ${x.why}`).join(', ')})` : ''}.`;
}

/** shut is one press or field of a check that could not be used. */
const shut = (m: string) => /^Could not (?:press|check) /.test(m);

/** NotLooked is a check too many of whose presses failed, with what it saw. */
class NotLooked extends Error {
  readonly failed: readonly string[]; readonly saw: readonly Found[];
  constructor(why: string, failed: readonly string[], saw: readonly Found[]) { super(why); this.failed = failed; this.saw = saw; }
}

/** answered is whether every press that failed was stopped by something the page
 *  it was on is reported for. */
export function answered(failed: readonly string[], found: readonly Pick<Found, 'o'>[], at: string): boolean {
  const said = new Set(found.filter((f) => template(f.o.url) === at).map((f) => f.o.kind));
  return failed.length > 0 && failed.every((m) => ANSWERED.some(([like, kinds]) => like.test(m) && kinds.some((k) => said.has(k))));
}
