// Nothing asked of a page is waited for without a limit.
//
// The browser's own client gives most of what it does a time limit and gives
// none to the plainest question of all: page.evaluate waits until the page has
// answered, and a page can be in a state where it never will. An application
// that answered with its error page under `Content-Security-Policy: sandbox` was
// one. A page like that runs no timers, so a promise that waits for one inside
// it is never kept. A script that loops is another. Three such questions held
// af test open until somebody stopped it.
//
// There are more than a hundred of these calls and there will be more, so the
// limit is not left to whoever writes the next one. It is put on the client's
// own methods, once, for every page this process ever has.

import type { BrowserContext, Page, Request, Route } from 'playwright';

/** PATIENCE is how long a page has to answer one question. Every question the
 *  runner asks is answered in well under a second by a page that can answer at
 *  all, and the longest, a scroll through a tall page, takes a few. */
export const PATIENCE = 30_000;
/** SILENT is how long it has once it has left one unanswered. It is given the
 *  whole patience again as soon as it answers. */
export const SILENT = 1_000;
/** GRACE is what a call that names its own limit gets on top of it, so that the
 *  client's own message, which says more, is the one that is seen. */
const GRACE = 5_000;

/** PageSilent is a page that did not answer. It is not a fault that was seen in
 *  the application: it says that something could not be looked at. */
export class PageSilent extends Error {
  constructor(what: string, ms: number) {
    super(`the page did not answer within ${ms >= 1_000 ? `${Math.round(ms / 1_000)} seconds` : `${ms} ms`} (${what})`);
    this.name = 'PageSilent';
  }
}

/** unlessSilent stands in for an answer that failed because the page had moved
 *  on, and passes on the one case that is not an answer at all. A page that said
 *  nothing is not an empty page, and reading it as one invents a defect. */
export function unlessSilent<T>(instead: T): (e: unknown) => T {
  return (e) => { if (e instanceof PageSilent) throw e; return instead; };
}

/** OWN are the calls whose waiting is the point, and which always end by a limit
 *  the client itself holds, or that is put on it where it is called: a navigation, a
 *  wait, and closing. */
const OWN = /^(?:goto|reload|goBack|goForward|setContent|waitFor\w*|pause|close|route\w*|unroute\w*|on|once|off|addListener|removeListener|removeAllListeners|expect\w*)$/;

/** ARRIVES are the calls that end on another document, which has not been asked
 *  anything yet and is given the whole patience. */
const ARRIVES = /^(?:goto|reload|goBack|goForward)$/;

let patience = PATIENCE; let silent = SILENT;
/** setPatience is for tests, which cannot wait half a minute. */
export function setPatience(ms?: number): void { patience = ms ?? PATIENCE; silent = Math.min(SILENT, patience); }

/** quiet are the pages that left a question open, with the address it was held against. */
const quiet = new WeakMap<object, string>();
/** SilentAt is told the address of a page that left a question unanswered, and
 *  again, with back, when the same document answers after all. */
export type SilentAt = (url: string, back?: boolean) => void;
/** Who is told, by context, so that a tab or a window a page opens is heard
 *  too. And whose keyboard and mouse these are, which they do not say. */
const told = new WeakMap<object, SilentAt>(); const owner = new WeakMap<object, Page>();
/** asked is the newest page that a context set out to open and whose document has not
 *  been read to its end. One that freezes as it opens never gets there, and it goes on
 *  holding the process when its tab is closed and in no list any more. */
const asked = new WeakMap<BrowserContext, { readonly url: string; page: Page | undefined }>();
function follow(context: BrowserContext): void {
  const pageOfRequest = (r: Request): Page | undefined => {
    // A request without a frame is the first one of a tab that is not there yet.
    try { return r.frame().page(); } catch { return undefined; }
  };
  const top = (r: Request): boolean => {
    if (!r.isNavigationRequest()) return false;
    try { return r.frame().parentFrame() === null; } catch { return true; }
  };
  context.on('request', (r) => { if (top(r)) asked.set(context, { url: r.url(), page: pageOfRequest(r) }); });
  // Nothing opens after one that failed, or that was answered with no page.
  const over = (r: Request) => { if (asked.get(context)?.url === r.url()) asked.delete(context); };
  context.on('requestfailed', over);
  const watch = (page: Page) => {
    const last = asked.get(context);
    if (last) last.page ??= page;
    page.on('domcontentloaded', () => { if (asked.get(context)?.page === page) asked.delete(context); });
  };
  context.pages().forEach(watch);
  context.on('page', watch);
}
/** heldAgainst is the address of the page that is to blame. A page and the tab it
 *  opened run in one process, so a tab that freezes as it opens takes the healthy page
 *  beside it along. A tab that was read to its end is well, and is not named. */
function heldAgainst(page: Page): string {
  const newest = asked.get(page.context())?.url ?? '';
  return /^https?:/.test(newest) ? newest : page.url();
}
/** goneBefore is what an answer to a question asked now will prove: that a tab which is
 *  closed already has let go of the process. */
function goneBefore(page: Page | undefined): () => void {
  const context = page?.context(); const last = context && asked.get(context);
  if (!context || !last?.page?.isClosed()) return () => undefined;
  return () => { if (asked.get(context) === last) asked.delete(context); };
}
/** fellSilent remembers it once, here, because the callers cannot be relied on:
 *  many take a question that failed for a page that has moved on. */
function fellSilent(page: Page): void {
  // Once for each document: what is asked after it is about the same silence.
  if (quiet.has(page)) return;
  const at = heldAgainst(page);
  quiet.set(page, at);
  try { told.get(page.context())?.(at); } catch { /* It has closed, and nobody is waiting for it. */ }
}
/** spokeAgain takes it back: a page that answers late is slow and not silent. */
function spokeAgain(page: Page): void {
  const at = quiet.get(page);
  if (at === undefined) return;
  quiet.delete(page);
  try { told.get(page.context())?.(at, true); } catch { /* It has closed. */ }
}
/** silences counts them, and names an address that was silent in two documents.
 *  One late answer on a busy machine is not a page that never answers: the next
 *  visit looks at it, and what the late one was asked for has a line of its own. */
export function silences(): { hear: SilentAt; named: () => string[] } {
  const times = new Map<string, number>();
  return {
    hear: (url, back) => { times.set(url, Math.max(0, (times.get(url) ?? 0) + (back ? -1 : 1))); },
    named: () => [...times].filter(([, n]) => n > 1).map(([url]) => url),
  };
}
/** wentSilent is whether the last question this page was asked went unanswered. */
export function wentSilent(pw: Page): boolean { return quiet.has(pw); }

/** answerWithin is one answer, or PageSilent at the limit. What was asked is not
 *  taken back, because it cannot be. Nobody listens to it any more. */
export async function answerWithin<T>(what: string, ms: number, asked: Promise<T>): Promise<T> {
  let timer: NodeJS.Timeout | undefined;
  const late = new Promise<never>((_, no) => { timer = setTimeout(() => no(new PageSilent(what, ms)), ms); });
  asked.catch(() => undefined);
  try { return await Promise.race([asked, late]); } finally { clearTimeout(timer); }
}

/** OPENING is how long one thing may take that has to happen before there is a page to
 *  ask: a window, a tab, or what is attached to them. A machine that has everything to
 *  do opens a tab within a few seconds. */
const OPENING = 15_000;
/** CLOSING is how long anybody waits for a window to be gone. Nothing is read from it. */
const CLOSING = 10_000;
let opening = OPENING; let closing = CLOSING;
/** setOpening is for tests, which cannot wait that long. */
export function setOpening(ms?: number): void { opening = ms ?? OPENING; closing = ms ?? CLOSING; }

/** NotOpened is a browser that did not do its part. No page was asked anything, so
 *  none is to blame, and this is no PageSilent. */
export class NotOpened extends Error {
  constructor(what: string, ms: number) {
    super(`the browser did not finish ${what} within ${ms >= 1_000 ? `${Math.round(ms / 1_000)} seconds` : `${ms} ms`}`);
    this.name = 'NotOpened';
  }
}

/** Step is one thing asked of the browser on the way to a page. Its name is in the
 *  message when it does not end. */
export type Step = <T>(what: string, asked: Promise<T>) => Promise<T>;
const step: Step = async (what, asked) => {
  const ms = opening;
  try { return await answerWithin(what, ms, asked); } catch (e) { throw e instanceof PageSilent ? new NotOpened(what, ms) : e; }
};
/** ofTheBrowser is one thing asked of the browser itself while a page is looked at: a
 *  direct line to it, or that requests are held. The client waits for these without end. */
export const ofTheBrowser: Step = step;
type Closes = { close(): Promise<unknown> };

/** shut closes a window and does not wait for it for ever. One that never closes has
 *  nothing more to say, and what was found in it is not held up. */
export async function shut(window: Closes): Promise<void> {
  try { await answerWithin('closing a window', closing, window.close()); } catch (e) { if (!(e instanceof PageSilent)) throw e; }
}

/** openWindow opens a window and gets it ready. The client has no limit for either, and
 *  a browser with too much to do has left a tab unopened for as long as anybody waited.
 *  One that does not come is tried once more, and then it is said. What comes after all,
 *  when nobody waits for it, is closed, or each try would leave a window behind. */
export async function openWindow<W extends Closes, T>(open: () => Promise<W>, ready: (window: W, step: Step) => Promise<T>): Promise<T> {
  const once = async (): Promise<T> => {
    const asked = open();
    const window = await step('opening a window', asked).catch((e: unknown) => { void asked.then(shut).catch(() => undefined); throw e; });
    try { return await ready(window, step); } catch (e) { void shut(window).catch(() => undefined); throw e; }
  };
  return once().catch((e: unknown) => { if (e instanceof NotOpened) return once(); throw e; });
}

const LIMITED = Symbol('limited');
type Methods = Record<PropertyKey, unknown>;

/** pageOf is the page a client object belongs to, where it can say so. */
function pageOf(of: { page?: unknown }, kind: string): Page | undefined {
  if (kind === 'page') return of as Page;
  try { return typeof of.page === 'function' ? (of.page() as Page | null) ?? undefined : owner.get(of); } catch { return undefined; }
}

function limitMethods(kind: string, one: object | null | undefined): void {
  const proto = one && (Object.getPrototypeOf(one) as Methods | null);
  if (!proto || Object.hasOwn(proto, LIMITED)) return;
  Object.defineProperty(proto, LIMITED, { value: true });
  for (const name of Object.getOwnPropertyNames(proto)) {
    const had = Object.getOwnPropertyDescriptor(proto, name);
    if (kind === 'page' && ARRIVES.test(name) && typeof had?.value === 'function') {
      const go = had.value as (...args: unknown[]) => Promise<unknown>;
      Object.defineProperty(proto, name, { ...had, async value(this: object, ...args: unknown[]) { const got = await go.apply(this, args); quiet.delete(this); return got; } });
      continue;
    }
    if (name === 'constructor' || name.startsWith('_') || OWN.test(name) || typeof had?.value !== 'function') continue;
    const act = had.value as (...args: unknown[]) => unknown;
    Object.defineProperty(proto, name, { ...had, value(this: { page?: unknown }, ...args: unknown[]) {
      const got = act.apply(this, args);
      // What answers at once, a locator or an address, is handed back as it is.
      if (!(got instanceof Promise)) return got;
      const page = pageOf(this, kind);
      const released = goneBefore(page);
      const named = args.map((a) => (a !== null && typeof a === 'object' ? (a as { timeout?: unknown }).timeout : undefined)).find((t): t is number => typeof t === 'number' && t > 0);
      const ms = named !== undefined ? named + GRACE : page && quiet.has(page) ? silent : patience;
      return answerWithin(`${kind}.${name}`, ms, got).then(
        (v) => { released(); if (page) spokeAgain(page); return v as unknown; },
        (e: unknown) => {
          if (page && e instanceof PageSilent) {
            fellSilent(page);
            // The question is still with the page. Its answer counts when it comes, also
            // when nobody asks this page anything more.
            got.then(() => spokeAgain(page), () => undefined);
          }
          throw e;
        },
      );
    } });
  }
}

/** limitCalls puts the limit on every call into a page. The methods belong to
 *  the client and not to one page, so the first page is enough and any later
 *  one costs nothing. When silentAt is given it hears of every page of this
 *  one's context that does not answer. */
export function limitCalls(pw: Page, silentAt?: SilentAt): void {
  if (silentAt) {
    if (!told.has(pw.context())) follow(pw.context());
    told.set(pw.context(), silentAt);
  }
  for (const hand of [pw.keyboard, pw.mouse, pw.touchscreen]) owner.set(hand, pw);
  limitMethods('page', pw);
  limitMethods('frame', pw.mainFrame());
  limitMethods('locator', pw.locator('html'));
  limitMethods('keyboard', pw.keyboard); limitMethods('mouse', pw.mouse); limitMethods('touchscreen', pw.touchscreen);
}

/** whileItLasts is an answer to a request, which can come when the page that asked is
 *  closed. Then nobody waits for it and nothing is sent, and the error of it, which no
 *  call of ours receives, would end the whole inspection. What was fetched for it is
 *  gone with the page as well. Any other error is passed on. */
export function whileItLasts(answer: (route: Route) => Promise<unknown>): (route: Route) => Promise<void> {
  return async (route) => {
    try { await answer(route); }
    catch (e) { if (!/has been closed|has been disposed|Target closed/.test(e instanceof Error ? e.message : String(e))) throw e; }
  };
}
