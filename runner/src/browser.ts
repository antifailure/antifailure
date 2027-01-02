// The browser is driven through the accessibility tree, not through selectors.
//
// A workflow that says "press Continue" should keep working when somebody
// renames a CSS class and should stop working when somebody removes the label
// that a screen reader depends on. That is the right way round, and it is the
// only way to write a workflow as a sentence rather than as a script.

import { limitCalls, unlessSilent } from './ui/limit.ts';
import {
  chromium, devices, type Browser, type BrowserContext, type Dialog, type Page as PWPage,
} from 'playwright';
import type { Request as PWRequest, Response as PWResponse } from 'playwright';
import * as nodePath from 'node:path';
import type { Landed, Page } from './login.ts';
import type { Snapshot } from './workflow.ts';
import { createHash } from 'node:crypto';
import { PRESSABLE, withNames } from './names.ts';
import type { SessionBundle } from './inbox.ts';
import { applySessionBundle } from './sessionstore.ts';
import { buttonsBeside, canBeSeen, FIELDS, findField, formOf, nameOf, onField, readFields } from './fields.ts';
import { FramePump, type LiveSink } from './live.ts';
import { MACHINE, PageLost, isNetworkChanged, retryNetworkChange } from './navigate.ts';
import { looksMinted, ReachedLog, reduceURL } from './observe.ts';
import { sameHouse } from './house.ts';
import { isGraphQLRead } from './graphql.ts';
import { cleanTrace } from './tracezip.ts';
import {
  MEASURES, SPARE, file, gateArgs, gateSecrets, insideApp, introduce, refusedByGate, savePages, throughGate, watchRefusals,
  type Refusals, type RefusedRequest,
} from './gate.ts';

// artifactPath names a workflow's evidence file inside the artifacts directory.
// It joins with the platform's own separator, because the engine hands this
// runner a native directory and prints the path it gets back: a forward slash
// glued onto C:\work\app\.antifailure\artifacts\env read on Windows as a
// path in two styles at once. The path module is a parameter so a test on any
// platform can hold it to Windows' rules.
export function artifactPath(dir: string, file: string, path: typeof nodePath = nodePath): string {
  return path.join(dir, file);
}

/** How long a page gets to finish rendering before anything reads it.
 *
 * An application that renders on the client has nothing on it when the
 * document finishes parsing. This repository's own console is the case that
 * found it: after the sign-in callback lands, the whole body text is the
 * single word "Loading" for about a second and a half. A snapshot taken there
 * reports a page that offers no fields and no controls at all, so two
 * workflows signed in successfully and were then reported as having proved
 * nothing, on a page that was a second away from showing everything they were
 * asked to look for.
 *
 * networkidle rather than a fixed sleep, because the cost is then paid only by
 * the pages that need it: a page that is already idle returns in about a
 * millisecond, and one that is still fetching waits exactly as long as it
 * fetches. Playwright's 500ms quiet period is the floor, which is what a
 * served JSON document pays.
 */
const RENDER_MS = 10_000;

/** Evidence captured from a run. */
export interface Evidence {
  /** Video is the recording, when one was made. */
  readonly video?: string;
  /** Trace is the Playwright trace, which is the thing somebody actually
   *  opens when they want to see what happened. */
  readonly trace?: string;
  /** Screenshot is the final state, which is what goes in a comment. */
  readonly screenshot?: string;
  /** Console is the browser's own output, which carries the stack trace a
   *  failing page printed and nothing else records. */
  readonly console: readonly string[];
  /** Failed lists network requests the page could not make, which is usually
   *  the egress policy and is worth saying so rather than leaving somebody to
   *  guess. */
  readonly failed: readonly string[];
  /** DOM is the rendered text of each page the run stood on, and Responses is
   *  the bounded body of each same-origin document, JSON or text response it
   *  received. They exist so a leak family can scan for a secret by SHAPE, a
   *  Stripe key or a private key that reached a response, without a second pass
   *  over the environment. Both stay inside the engine as evidence: a finding
   *  reports a location and a kind, never a captured byte. Bounded in count and
   *  in bytes so a chatty page cannot fill memory, and a cross-origin third
   *  party's body is never captured, because it is neither this run's secret to
   *  find nor a body this run is responsible for. */
  readonly dom: readonly string[];
  readonly responses: readonly string[];
  /** domFrom and responsesFrom say where each of those came from, at the same
   *  places in the same order. Present when the session was told which
   *  application it is about. */
  readonly domFrom?: readonly Source[];
  readonly responsesFrom?: readonly Source[];
}

/** Source is where a captured text came from: a path and parameter names,
 *  never a value. */
export interface Source { readonly method?: string; readonly url: string }

/** How much captured evidence one session keeps, so a run against a chatty or
 *  large application cannot grow without bound. A body over the per-body cap is
 *  truncated rather than dropped, since a secret shape near the front is still
 *  worth catching; a body whose declared length is already over it is skipped
 *  before it is read at all. The total cap is the backstop across every stream. */
const MAX_RESPONSES = 200;
const MAX_RESPONSE_BYTES = 64 * 1024;
const MAX_DOM = 100;
const MAX_EVIDENCE_BYTES = 4 * 1024 * 1024;
/** How many console lines and how many failed requests one session keeps, and
 *  how long one of them may be.
 *
 *  Both lists were the two streams with no cap at all, while everything beside
 *  them was bounded. A page that logs in a loop, a component that rerenders
 *  forever or a poll that fails every hundred milliseconds, wrote a line each
 *  time for as long as the workflow ran, and every line was held in memory,
 *  scrubbed, written into the result document and read back by the engine. The
 *  first lines are the ones kept, because the first error on a page is usually
 *  the cause and the thousandth is usually a repeat of it, and the count of
 *  what was left out is reported in a line of its own so the list never reads
 *  as complete when it is not. */
export const MAX_LINES = 500;
export const MAX_LINE_CHARS = 4_000;
/** SECRET_SLACK is the extra room keepLine leaves above the visible cap, so a
 *  secret that straddles the cap stays whole until the scrub runs at
 *  finalisation. The scrub needs the whole secret to remove it: once keepLine
 *  has cut a line in two, the prefix that survived the cut no longer matches
 *  the known secret and survives into the report. One thousand and twenty four
 *  characters covers the sign in codes and links this protects; a longer
 *  secret that straddles the raw bound can still leave a prefix, because
 *  nothing can remove what was already cut in half. */
export const SECRET_SLACK = 1024;
export const RAW_LINE_CHARS = MAX_LINE_CHARS + SECRET_SLACK;

/** How many distinct reached requests one session records. The injection family
 *  fuzzes a de-duplicated set of routes, so this bounds the raw reach before the
 *  dedup, and a page that fetches thousands of times cannot grow it unboundedly. */
const MAX_REACHED = 1_000;
/** CALLS are the kinds of request that a page makes to get data. */
export const CALLS: ReadonlySet<string> = new Set(['xhr', 'fetch']);

/** keepLine adds one line to a bounded list and says whether it was kept. A
 *  line over the raw cap is cut at RAW_LINE_CHARS with no note, because the
 *  visible clip happens later, after the scrub: a secret that straddles the
 *  visible bound must stay whole here so scrubReported can remove it whole.
 *  The count cap and the dropped count are unchanged. */
export function keepLine(list: string[], line: string): boolean {
  if (list.length >= MAX_LINES) return false;
  list.push(line.length > RAW_LINE_CHARS ? line.slice(0, RAW_LINE_CHARS) : line);
  return true;
}

/** clipReported applies the visible clip that keepLine deliberately postponed.
 *  Text at or under the cap is returned unchanged. Longer text is cut at
 *  MAX_LINE_CHARS and the number of characters cut is named, so a report line
 *  never reads as complete when it was cut. */
export function clipReported(text: string): string {
  if (text.length <= MAX_LINE_CHARS) return text;
  return `${text.slice(0, MAX_LINE_CHARS)} ... (${text.length - MAX_LINE_CHARS} more characters)`;
}

/** withDropped is a bounded list as the evidence reports it: the lines that
 *  were kept, and after them one line saying how many were not, when any were
 *  not. The list is copied, so the note is never added to it twice. */
export function withDropped(list: readonly string[], dropped: number, what: string): string[] {
  if (dropped === 0) return [...list];
  return [...list, `${what} past the first ${MAX_LINES} were not kept: ${dropped}.`];
}

/** originOf is the scheme://host:port of a URL, or undefined when it has none to
 *  speak of, so an about:blank or a data URL is never treated as same-origin. */
function originOf(raw: string): string | undefined {
  try {
    const u = new URL(raw);
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return undefined;
    return u.origin;
  } catch {
    return undefined;
  }
}

/** pathWithQuery is a URL's path and query, without its origin, so a reached
 *  request carries a location and the query parameter names a fuzzer varies. The
 *  values are reduced to names only by the engine before a route can leave it,
 *  and the runner strips anything it typed on the way out. */
function pathWithQuery(raw: string): string | undefined {
  try {
    const u = new URL(raw);
    return u.pathname + u.search;
  } catch {
    return undefined;
  }
}

/** isTextResponse reports whether a content type is one a leak family can scan
 *  as text: a document, JSON, or another text or XML body. An image, a font or
 *  an opaque binary is not, and capturing it would spend the byte budget on
 *  something no detector reads. */
function isTextResponse(contentType: string): boolean {
  return (
    contentType.includes('text/')
    || contentType.includes('application/json')
    || contentType.includes('+json')
    || contentType.includes('application/xml')
    || contentType.includes('+xml')
  );
}

/** Waits for the page to stop fetching, and gives up quietly.
 *
 * Swallowed rather than thrown: a page holding a socket open, or polling once
 * a second, never goes idle at all, and those are applications this has to be
 * able to look at. Reading a busy page is better than refusing to read it.
 */
async function settled(pw: PWPage): Promise<void> {
  await pw.waitForLoadState('networkidle', { timeout: RENDER_MS }).catch(() => {});
}

/** How long a press gets to finish what it started, and how long still counts
 *  as the page having stopped changing.
 *
 * THE FAILURE. A press on a form that submits through `fetch` returns the
 * instant the click lands, and the page's own handler then disables the
 * fieldset while the request is in flight. The snapshot taken immediately
 * afterwards reads a form with every field disabled and a submit button
 * relabelled "Recording it", which the snapshot reports as a page offering
 * nothing at all. Driving this repository's own careers form, the agent filled
 * it in, pressed "Send application", looked at the page a millisecond later,
 * decided nothing there moved it forward, and followed the "Sign in" link in
 * the site header instead. It had filled in a form and then walked away from
 * it, and the run reported a careers page with no controls on it.
 *
 * `settled` CANNOT FIX THIS AND IT IS WORTH KNOWING WHY, because it looks like
 * it should. `waitForLoadState('networkidle')` asks whether the CURRENT
 * DOCUMENT has already reached that state, not whether the page is quiet right
 * now. A client rendered page reaches it seconds after it loads and stays
 * there, so every later call returns immediately, and a press that starts a
 * request is followed by a "wait" that waits for nothing. It is still right
 * after a navigation, which is a new document, and that is what it is kept
 * for.
 *
 * What is actually being waited for is the page settling, so that is what is
 * measured: the rendered text is read until it stops changing.
 */
const PRESS_MS = 15_000;
const QUIET_MS = 300;

/** Waits until the page's rendered text stops changing, or the budget runs out.
 *
 * Bounded on both sides on purpose. A page that never stops changing, because
 * something on it animates or polls, must not hold a run forever; and a page
 * that changed once must not be read in the middle of changing again.
 */
async function quiet(
  pw: PWPage, budgetMs: number, inFlight: () => number,
): Promise<void> {
  const deadline = Date.now() + budgetMs;
  let last: string | undefined;
  let since = Date.now();
  for (;;) {
    const now = await pw.locator('body').innerText().catch(() => '');
    // A request still in the air is the case this is really about. The form
    // disables its own fieldset for exactly as long as the request takes, so
    // the text is perfectly stable while the page is at its least readable:
    // no fields, no submit control, and a button labelled "Recording it".
    // Text alone said "settled" there, and a slow answer from the control
    // plane was enough to make the agent walk off to the site header.
    const busy = inFlight() > 0;
    if (busy || now !== last) {
      last = now;
      since = Date.now();
    } else if (Date.now() - since >= QUIET_MS) {
      return;
    }
    if (Date.now() >= deadline) return;
    await pw.waitForTimeout(100);
  }
}

/** Fault is a page the application did not serve: it answered with an error of its
 *  own, or the connection was refused, or taken and closed with no answer. */
export interface Fault {
  readonly url: string;
  /** why is the browser's own short name for it. */
  readonly why: string;
  /** status is the error it answered with, 500 or above. */
  readonly status?: number;
  /** taken is that the connection was accepted first, so something was there. */
  readonly taken: boolean;
  /** asked is where the browser was going before the application sent it on to url. */
  readonly asked: string;
  readonly method: string;
}

/** Asked is what came of opening an address once more. Empty when nothing can be said,
 *  as after a slow answer. */
export interface Asked {
  readonly url?: string;
  readonly status?: number;
  /** later is that the answer says when to come back. */
  readonly later?: boolean;
  /** hungUp is that the connection was refused, or closed without an answer. */
  readonly hungUp?: boolean;
}

function faultOf(r: PWRequest, rest: Pick<Fault, 'why' | 'taken'> & Partial<Fault>): Fault {
  let first = r;
  for (let from = r.redirectedFrom(); from; from = from.redirectedFrom()) first = from;
  return { url: r.url(), asked: first.url(), method: r.method(), ...rest };
}

/** The ways a connection to a program that has ended goes wrong. A timeout is not
 *  one: a busy machine does that too. */
const HUNG_UP = /net::(ERR_(?:EMPTY_RESPONSE|CONNECTION_REFUSED|CONNECTION_RESET|CONNECTION_CLOSED|SOCKET_NOT_CONNECTED))/;

/** placeOf is the host and port of a web address, as the gate names a place. */
function placeOf(url: string): string {
  const u = new URL(url);
  return `${u.hostname}:${u.port || (/^(?:https|wss):$/.test(u.protocol) ? 443 : 80)}`;
}

/** Elsewhere is what a session watching over one application saw it ask for
 *  outside itself. */
export interface Elsewhere {
  /** left is each address the page, or a window it opened, tried to go to. */
  readonly left: readonly string[];
  /** lacking is the addresses the current page asked for, did not get, and may
   *  not work without: its scripts, its styles, its data. The egress rules
   *  refusing one is the usual reason. */
  readonly lacking: readonly string[];
  /** windows is how many windows the page has opened. */
  readonly windows: number;
}

/** How long the start of a video may be uncertain and still be named. A named second
 *  is early by at most this much, and whoever opens a video there begins before it. */
export const FILM_START_MS = 1_000;

/** How long an interrupted session waits for its last screenshot. */
const INTERRUPTED_SCREENSHOT_MS = 1_000;

/** The window a session opens when nobody asked for one. */
export const DEFAULT_VIEWPORT = { width: 1280, height: 800 } as const;

/** The user agent a phone session presents. Playwright's own description of
 *  the phone whose screen the phone viewport copies, rather than a string
 *  typed here, so it stays one a real phone sends. */
const PHONE_USER_AGENT = devices['iPhone 13']!.userAgent;

/** How a browser process is started. The default is Playwright's own launch,
 *  read at call time so a test that swaps `chromium.launch` still sees the swap;
 *  a test that needs to count launches passes its own. */
export type BrowserLauncher = (options: { headless: boolean; timeout?: number }) => Promise<Browser>;

/** BrowserHost is one Chromium process shared by every session a run opens.
 *
 * A launch per attempt is most of what a suite pays before its first click: a
 * run of N workflows with two attempts each started up to 2N browser processes.
 * The host starts one, on first use, and hands the same browser to each session,
 * which takes its own context on it. The context is the isolation boundary, not
 * the process: cookies, storage, the HTTP cache and permissions are per context,
 * so two sessions on one browser see nothing of each other. That is what the
 * tests for this class prove, because the process is shared and the state is not.
 *
 * A browser that dies (a crash, or a close from outside) is not handed out
 * again: the next get starts a fresh one, so one crash costs the sessions open
 * on it and nothing after.
 */
export class BrowserHost {
  /** headless is the mode the one browser runs in. Fixed for the host because a
   *  session cannot share a process whose mode differs from its own. */
  readonly headless: boolean;
  /** launchWithinMs bounds the one launch the host makes, when it is set. The
   *  host is shared by every workflow of a run, so the limit belongs to the run
   *  and not to whichever workflow happened to start the browser: see run. */
  readonly #launchWithinMs: number | undefined;
  readonly #launch: BrowserLauncher;
  #browser: Browser | undefined;
  /** The launch in flight, shared by every get that arrives while it runs, so
   *  sessions that start together launch once. */
  #launching: Promise<Browser> | undefined;
  #closed = false;

  constructor(options: { headless?: boolean; launch?: BrowserLauncher; launchWithinMs?: number } = {}) {
    this.headless = options.headless ?? true;
    this.#launchWithinMs = options.launchWithinMs;
    this.#launch = options.launch ?? ((o) => chromium.launch({ ...o, args: gateArgs() }));
  }

  /** get returns the shared browser, starting it on first use. */
  async get(): Promise<Browser> {
    if (this.#closed) throw new Error('the browser host is closed');
    if (this.#launching) return this.#launching;
    if (this.#browser?.isConnected()) return this.#browser;
    const launching = this.#launch({
      headless: this.headless,
      // The same floor as Session.open: a timeout of 0 means no limit at all.
      ...(this.#launchWithinMs === undefined
        ? {}
        : { timeout: Math.max(1, Math.ceil(this.#launchWithinMs)) }),
    }).then((browser) => {
      this.#browser = browser;
      return browser;
    });
    this.#launching = launching;
    try {
      return await launching;
    } finally {
      // Cleared whether the launch worked or not, so a failed launch is retried
      // by the next get rather than cached as a failure forever.
      if (this.#launching === launching) this.#launching = undefined;
    }
  }

  /** close stops the shared browser and anything still open on it. Idempotent,
   *  and never throws: it runs in the run's finally, after the fact, where a
   *  throw would hide the verdict. A launch still in flight is waited for, so
   *  the browser it produces is closed too rather than left running. */
  async close(): Promise<void> {
    this.#closed = true;
    const launching = this.#launching;
    if (launching) await launching.catch(() => undefined);
    const browser = this.#browser;
    this.#browser = undefined;
    if (browser) await browser.close().catch(() => undefined);
  }
}

/** Session is one browser, one context, one page, and its evidence. */
export class Session {
  /** The browser this session runs in. When the session owns it (no host), close
   *  closes it. When a host owns it, close leaves it running for the others. */
  readonly #browser: Browser;
  readonly #ownsBrowser: boolean;
  readonly #context: BrowserContext;
  readonly #page: PWPage;
  readonly #console: string[] = [];
  readonly #failed: string[] = [];
  /** How many console lines and failed requests arrived after their list was
   *  full. Counted so close can say how much was left out. */
  #consoleDropped = 0;
  #failedDropped = 0;
  /** The rendered text of each page the run stood on and the bounded body of
   *  each same-origin text response it received, for a leak family to scan by
   *  shape. Bounded by the caps above; #evidenceBytes is the running total. */
  readonly #dom: string[] = [];
  readonly #responses: string[] = [];
  #evidenceBytes = 0;
  /** Every same-origin request that reached the server, deduped by method and
   *  path, so the injection family can fuzz a POST or fetch route and not only
   *  a GET navigation. markSignedIn clears it, so what a sign in reached is never
   *  in the list a workflow reports. */
  readonly #reached = new ReachedLog(MAX_REACHED);
  /** The addresses a POST went to, by what it was: a change, or a GraphQL query. */
  readonly #written = new Set<string>();
  readonly #asked = new Set<string>();
  /** Every address of the application that answered a GET well, and whether it was a
   *  call of a page and not a page. */
  readonly #opened = new Map<string, boolean>();
  /** The origin of the first document this page navigated to, so a third party
   *  the page pulls in (analytics, a font CDN) is never captured as evidence or
   *  fuzzed as a route. Undefined until the first navigation. */
  #baseOrigin: string | undefined;
  /** How many requests this page has in the air right now. See quiet. */
  #inFlight = 0;
  /** The main frame's navigation that has not answered yet, if any. See click. */
  #navigating: PWRequest | undefined;
  /** The error of a page this machine lost when its network changed, until the next
   *  page is asked for. */
  #lost: string | undefined;
  /** The document the main frame is showing. A new object for each one, so a
   *  caller can tell a page that was answered again from the same page. */
  #document: Landed | undefined;
  /** lastStatus is the HTTP status of the last document navigated to,
   *  undefined until the first goto. See snapshot's own field for why this
   *  exists at all. */
  #lastStatus: number | undefined;
  readonly #documents = new Set<string>();
  /** The first page the application hung up on, since the sign in. */
  #fault: Fault | undefined;
  /** Whether it is a phone, which has another name for itself. */
  #phone = false;
  /** The pages it answered with an error of its own, since the sign in. */
  #errors: Fault[] = [];
  /** answered is the document that lastStatus is of. A page can put another address
   *  in the bar without asking the server for it. */
  #answered: { readonly url: string; readonly method: string } | undefined;
  /** When this session's video began, on the clock performance.now reads.
   *  Undefined when that is not known closely enough. */
  #filmFrom: number | undefined;
  #option: ((value: string, label: string, unique: boolean) => boolean) | undefined;
  #unrecorded = false;
  /** What the egress rules kept this session from. */
  #refusals: Refusals | undefined;
  /** What was asked for outside the application, when this session was told
   *  which one it is. See Elsewhere. */
  #ours: (url: string) => boolean = () => true;
  readonly #left: string[] = [];
  readonly #lacking = new Set<string>();
  #windows = 0;
  #exploring = false;
  /** tried is the host and port of each page a window asked for while exploring. */
  readonly #tried = new Set<string>();
  /** Where each text in #dom and #responses came from, in the same order. */
  #sources = false;
  readonly #domFrom: Source[] = [];
  readonly #responsesFrom: Source[] = [];
  readonly #artifacts: string;
  /** The width and height of the window, so a live frame can name its own
   *  dimensions without asking the page on every shot. */
  readonly #viewport: { readonly width: number; readonly height: number };
  /** The live frame pump, running only when somebody is watching. Undefined
   *  when no live sink was given, which is the ordinary case and costs nothing. */
  #pump: FramePump | undefined;

  private constructor(
    browser: Browser, ownsBrowser: boolean, context: BrowserContext, page: PWPage, artifacts: string,
    viewport: { readonly width: number; readonly height: number },
  ) {
    this.#browser = browser;
    this.#ownsBrowser = ownsBrowser;
    this.#context = context;
    this.#page = page;
    this.#artifacts = artifacts;
    this.#viewport = viewport;
  }

  /** Watch only the action on this document. A question on a page we
   *  subsequently left did not prevent that action from taking us there. */
  watchDialogs(): () => string | undefined {
    const page = this.#page;
    const document = this.#document;
    let question: string | undefined;
    const dismiss = (dialog: Dialog) => {
      const kind = dialog.type();
      if (kind === 'confirm' || kind === 'prompt') question = kind;
      // Match Playwright's default and never retain the page's message. The default
      // leaves a page that warns about unsaved changes, and refuses everything else.
      void (kind === 'beforeunload' ? dialog.accept() : dialog.dismiss()).catch(() => {});
    };
    page.on('dialog', dismiss);
    return () => {
      page.off('dialog', dismiss);
      return document === this.#document ? question : undefined;
    };
  }

  /** open starts a browser with recording on.
   *
   * Recording is always on rather than on failure, because a failure that was
   * not recorded is a failure somebody has to reproduce by hand, and the run
   * that failed is the run that is hardest to reproduce.
   */
  static async open(options: {
    readonly artifacts: string;
    readonly headless?: boolean;
    readonly viewport?: { readonly width: number; readonly height: number };
    /** mobile opens the window as a phone rather than as a narrow desktop:
     *  a touch screen, a phone's user agent and its pixel density. A layout
     *  that switches on a media query reflows for a small window alone, and
     *  one that switches on the user agent or on touch does not, so a window
     *  size with nothing else changed finds only half of what a phone does. */
    readonly mobile?: boolean;
    /** live, when given, streams frames from this session to a watcher while
     *  the run is still going. Absent means nobody is watching and no frame is
     *  ever taken for this purpose: the ordinary run pays nothing. The sink is
     *  best effort and never changes the run, exactly like the durable video. */
    readonly live?: { readonly sink: LiveSink; readonly agent: string };
    /** launchWithinMs bounds the browser's start. A workflow with a time budget
     *  passes what is left of it, because the start is part of what the budget
     *  pays for: unbounded, a launch slower than the budget held the workflow
     *  until Chromium was up, so a two second budget came back after twelve on
     *  a Windows machine starting its first browser. When it runs out
     *  Playwright stops the half started browser, so nothing is left running.
     *  Absent means Playwright's own limit, as before. */
    readonly launchWithinMs?: number;
    /** stop, when it aborts while the session is still opening, closes the
     *  browser at once, so the context, the trace and the first page that were
     *  still being created fail instead of finishing. The launch is only the
     *  first of the processes an open starts: the first page starts a renderer,
     *  and measured on macOS the launch was the smaller part of an open, so
     *  bounding it alone left most of the open unbounded.
     *  Once open has returned, the session belongs to whoever closes it and
     *  stop is no longer watched. */
    readonly stop?: AbortSignal;
    /** host, when given, is the browser this session runs in, shared with the
     *  other sessions of that host. The session takes its own context on it, so
     *  nothing a session stores or caches reaches another, and close ends only
     *  the context: the browser stays up for the next session. Absent, the
     *  session launches a browser of its own and closes it, as it always has.
     *  The host decides the mode, so a headless setting that disagrees with it
     *  is refused rather than quietly ignored. */
    readonly host?: BrowserHost;
    /** application, when given, is the address of the application this session is
     *  about. What the page asks for outside it is noted, see Elsewhere, and
     *  the text of somebody else's page is not kept as evidence. What may be
     *  reached at all is for the egress rules, and not decided here. */
    readonly application?: string;
    /** unrecorded makes no video, no trace and no picture, for a session that opens
     *  what belongs to somebody and would leave it in a file. */
    readonly unrecorded?: boolean;
    readonly option?: (value: string, label: string, unique: boolean) => boolean;
    readonly onWrite?: () => void;
    readonly reply?: (method: string, url: string, status: number, from?: string, batch?: number, filled?: readonly boolean[]) => void;
    /** answered is called each time the application answers anything. */
    readonly answered?: () => void;
  }): Promise<Session> {
    const host = options.host;
    if (host && options.headless !== undefined && options.headless !== host.headless) {
      throw new Error('a session cannot be headless differently from the browser host it shares');
    }
    const browser = host
      // The launch is the host's, shared by every workflow waiting on it, so one
      // workflow's spent budget must not be the limit it is started under: a 50
      // ms budget would fail the launch for all of them. The budget still ends
      // this workflow, by the race in run() and by stop, and the host closes
      // whatever the late launch produced.
      ? await host.get()
      : await chromium.launch({
        headless: options.headless ?? true,
        args: gateArgs(),
        // Playwright reads a timeout of 0 as no limit at all, so a budget already
        // spent is a one millisecond limit rather than the opposite of one.
        ...(options.launchWithinMs === undefined
          ? {}
          : { timeout: Math.max(1, Math.ceil(options.launchWithinMs)) }),
      });
    if (options.stop?.aborted) {
      // A shared browser is the host's to close. Nothing of this open exists yet
      // to clean up, so only an owned browser is closed here.
      if (!host) await browser.close().catch(() => undefined);
      throw new Error('the browser was stopped while it was still starting');
    }
    // A stop closes the browser AND ends the open, without waiting for
    // Playwright to fail the call that was in flight. Closing alone was meant
    // to make that call fail, and on Windows it does not always: a stop that
    // landed while the first page was being made, as its video recorder
    // started, closed the browser and the recorder, both exited, and
    // `newPage` neither resolved nor rejected. Measured on Windows Server 2022
    // by stopping opens at every 2 ms from 108 to 132 ms in: 4 of 13 never
    // settled in 60 s, with no browser left running. The open hung, so the
    // workflow's budget never came back, and the required Windows check timed
    // out a test after 120 s and then sat until the job's own 30 minutes,
    // because the hung test never reached the line that closed its server.
    let refuse: (err: Error) => void = () => undefined;
    const refused = new Promise<never>((_, reject) => { refuse = reject; });
    refused.catch(() => undefined);
    // Refused once the close has finished rather than as it starts, so an open
    // that ended has also left nothing running: the close is bounded by
    // Playwright itself, which kills the browser if it will not close in time,
    // and it is the call that hung that was not.
    const refuseStopped = () => new Error('the browser was stopped while it was still starting');
    // With a host, the context this open is making, once it has been asked for.
    // A stop closes this context and nothing else, because the browser is shared.
    let contextOf: Promise<BrowserContext | undefined> | undefined;
    let contextReady = false;
    let stopFired = false;
    // Closes this open's context once it exists, and never waits for one that
    // does not: a call Playwright has not answered may never answer while the
    // shared browser stays up, and the open must not wait on it.
    const closeOwnContext = (): Promise<void> => (contextOf
      ? contextOf.then((c) => c?.close()).then(() => undefined, () => undefined)
      : Promise.resolve());
    const stopped = () => {
      stopFired = true;
      if (!host) {
        void browser.close().catch(() => undefined)
          .finally(() => refuse(refuseStopped()));
        return;
      }
      // A stop that lands before the context has been asked for has nothing to
      // close yet. The post-make check below closes it once it exists.
      if (!contextOf) return;
      if (contextReady) {
        // A context that exists is closed before the open is refused, so an
        // open that rejected has left nothing running.
        void closeOwnContext().finally(() => refuse(refuseStopped()));
        return;
      }
      // A context still being made is closed as soon as it arrives. The open is
      // refused now, because the call may be one that never answers.
      void closeOwnContext();
      refuse(refuseStopped());
    };
    const step = <T>(work: Promise<T>): Promise<T> => {
      if (!options.stop) return work;
      // What loses the race may still settle later, against a closed browser.
      work.catch(() => undefined);
      return Promise.race([work, refused]);
    };
    options.stop?.addEventListener('abort', stopped, { once: true });
    const viewport = options.viewport ?? DEFAULT_VIEWPORT;
    const contextMaking = browser.newContext({
      ...(options.unrecorded ? {} : { recordVideo: { dir: options.artifacts } }),
      viewport,
      ...(options.mobile
        ? { isMobile: true, hasTouch: true, deviceScaleFactor: 3, userAgent: PHONE_USER_AGENT }
        : {}),
      // A preview environment serves its own certificate for any host the
      // policy inspects, and the browser is inside that environment.
      ignoreHTTPSErrors: true,
      ...throughGate(),
    });
    if (host) {
      contextOf = contextMaking.then((c) => { contextReady = true; return c; }, () => undefined);
      // A stop can land synchronously inside the call above, before contextOf
      // existed, so it is replayed here now that there is a context to close.
      if (stopFired) stopped();
    }
    let context: BrowserContext;
    let page: PWPage;
    let filmFrom: number | undefined;
    try {
      context = await step(contextMaking);
      if (!options.unrecorded) await step(context.tracing.start({ screenshots: true, snapshots: true, sources: false }));

      // The video's clock starts at some moment inside this call. A call that
      // took long leaves that moment unknown, and no second is better than a
      // wrong one.
      const asked = performance.now();
      page = await step(context.newPage());
      if (performance.now() - asked < FILM_START_MS) filmFrom = performance.now();
      limitCalls(page);
      await step(introduce(page));
      // The page can win against a stop whose close is still under way. That
      // open was stopped all the same, and its context is about to be gone, so
      // it waits for the close and is refused with the others.
      if (stopFired) await refused;
    } catch (err) {
      // An owned browser goes down with the open, and takes its context with
      // it. A shared one does not, so the context this open made is closed here.
      if (host) {
        if (contextReady) await closeOwnContext();
        else void closeOwnContext();
      }
      throw err;
    }
    const session = new Session(browser, !host, context, page, options.artifacts, viewport);
    session.#filmFrom = options.unrecorded ? undefined : filmFrom;
    session.#option = options.option;
    session.#unrecorded = options.unrecorded === true;
    session.#refusals = watchRefusals(context);
    if (options.application !== undefined) {
      const ours = sameHouse(options.application);
      session.#ours = (url) => { try { return ours(new URL(url)); } catch { return true; } };
      session.#sources = true;
    }
    context.on('page', () => { session.#windows++; });
    let batch = 0;
    const started = new WeakMap<PWRequest, number>();
    const applicationRequest = (r: PWRequest) => r.isNavigationRequest() || CALLS.has(r.resourceType());
    const writes = (r: PWRequest) => /^(POST|PUT|PATCH|DELETE)$/.test(r.method()) &&
      !isGraphQLRead(r.method(), r.url(), r.headers()['content-type'], r.postData());
    context.on('request', (r) => {
      const wrote = writes(r);
      if (applicationRequest(r) && wrote) options.onWrite?.();
      const path = r.method() === 'POST' ? pathWithQuery(r.url()) : undefined;
      if (path !== undefined) (wrote ? session.#written : session.#asked).add(path);
      if (options.reply) started.set(r, batch);
      session.#noteElsewhere(r);
    });
    // An aborted request is a page that moved on, not a part that is missing.
    context.on('requestfailed', (r) => {
      const why = r.failure()?.errorText ?? '';
      if (!/ERR_ABORTED/.test(why)) session.#noteLacking(r, /ERR_TUNNEL_CONNECTION_FAILED/.test(why));
    });
    context.on('response', (r) => {
      // A cross-origin beacon may itself save data. A refused beacon
      // never reached its destination and cannot have committed a write.
      if (!applicationRequest(r.request()) && writes(r.request()) && !refusedByGate(r)) options.onWrite?.();
      if (options.reply && ['document', 'xhr', 'fetch'].includes(r.request().resourceType())) {
        // A write flushes earlier replies but does not separate two
        // outstanding reads whose replies both arrive after it.
        if (r.request().method() === 'GET') batch++;
        const request = r.request();
        const type = request.headers()['content-type']?.split(';')[0]?.trim().toLowerCase();
        // Observe what left the page after submit handlers ran. Neither
        // field names nor their contents cross the decision boundary.
        let filled: boolean[] | undefined;
        if (type === 'application/x-www-form-urlencoded' && request.method() === 'POST') {
          const body = request.postData();
          if (body !== null && body.length <= 65536) {
            filled = Array.from(new URLSearchParams(body).values(), value => value.length > 0);
          }
        }
        options.reply(request.method(), r.url(), r.status(), request.redirectedFrom()?.url(), started.get(request) ?? batch, filled);
      }
      if (r.status() >= 400) session.#noteLacking(r.request(), refusedByGate(r));
    });
    page.on('websocket', (ws) => ws.on('socketerror', () => { if (!session.#ours(ws.url())) session.#lacking.add(ws.url()); }));

    page.on('request', (r) => {
      session.#inFlight++;
      if (r.isNavigationRequest() && r.frame() === page.mainFrame()) {
        session.#navigating = r;
        session.#lost = undefined;
        // The first document the page navigated to fixes the origin every later
        // capture is measured against, so a third party the page pulls in is
        // never mistaken for the application's own surface.
        if (session.#baseOrigin === undefined) session.#baseOrigin = originOf(r.url());
      }
    });
    page.on('response', (r) => {
      session.#noteNavigation(r);
      if (originOf(r.url()) === session.#baseOrigin) options.answered?.();
      void session.#record(r);
    });
    page.on('requestfinished', (r) => {
      session.#inFlight--;
      if (r === session.#navigating) session.#navigating = undefined;
    });
    page.on('console', (m) => {
      if (m.type() === 'error' || m.type() === 'warning') {
        if (!keepLine(session.#console, `${m.type()}: ${m.text()}`)) session.#consoleDropped++;
      }
    });
    page.on('requestfailed', (r) => {
      session.#inFlight--;
      if (r === session.#navigating) {
        session.#navigating = undefined;
        const why = r.failure()?.errorText ?? '';
        if (MACHINE.test(why)) session.#lost = why;
      }
      session.#noteFault(r);
      // The egress policy is the usual cause, and naming the request is the
      // difference between a mystery and a one line fix.
      if (!keepLine(session.#failed, `${r.method()} ${r.url()}: ${r.failure()?.errorText ?? 'failed'}`)) {
        session.#failedDropped++;
      }
    });

    // The live frame pump samples the page while the run is going, for a
    // watcher only. It reuses the same screenshot the tracing path already
    // knows how to take, at a lower fidelity and on an interval, and feeds it
    // to the sink. A run with no watcher never constructs one.
    if (options.live) {
      session.#pump = new FramePump(
        () => session.liveFrame(),
        options.live.sink,
        options.live.agent,
      );
      session.#pump.start();
    }
    session.#phone = options.mobile === true;
    options.stop?.removeEventListener('abort', stopped);
    return session;
  }

  /** refused is what the egress rules kept the open page from. Asked before close,
   *  because the page itself says what it could not do without. */
  async refused(): Promise<RefusedRequest[]> {
    const all = await this.#refusals?.list() ?? [];
    // A window an exploration opened by pressing a link is a way out it tried. The
    // application works without it, so nobody should be told to add a rule for it.
    // The same place stays when the open page itself did not get a part from it.
    return all.filter((r) => {
      const place = `${r.host}:${r.port}`;
      return r.kind !== 'document' || !this.#tried.has(place) || [...this.#lacking].some((u) => placeOf(u) === place);
    });
  }

  /** startExploring says that from here on links are pressed to see where they lead,
   *  and no longer to sign in. */
  startExploring(): void {
    this.#exploring = true;
  }

  /** liveFrame takes one low-fidelity JPEG of the current viewport for a
   *  watcher. Viewport rather than full page, and a short timeout, because a
   *  live frame is worth having only if it is cheap and current: a slow full
   *  page shot mid navigation is neither. Returns undefined when a frame could
   *  not be taken, which the pump treats as a frame to skip, not an error. */
  async liveFrame(): Promise<{ w: number; h: number; b64: string } | undefined> {
    try {
      const buffer = await this.#page.screenshot({
        type: 'jpeg', quality: 45, timeout: 2_500, fullPage: false,
      });
      return { w: this.#viewport.width, h: this.#viewport.height, b64: buffer.toString('base64') };
    } catch {
      return undefined;
    }
  }

  /** noteElsewhere notes a page, or a window it opened, going to somebody else.
   *  A new document of our own starts with nothing missing. */
  #noteElsewhere(r: PWRequest): void {
    if (!r.isNavigationRequest()) return;
    let main = false;
    try {
      if (r.frame().parentFrame() !== null) return;
      main = r.frame() === this.#page.mainFrame();
    } catch {
      // A window so new that it has no frame yet, and so is a window.
    }
    if (!main && this.#exploring) this.#tried.add(placeOf(r.url()));
    if (!this.#ours(r.url())) this.#left.push(r.url());
    else if (main) this.#lacking.clear();
  }

  /** noteLacking notes a part of the page that somebody else did not give, or
   *  that the egress rules refused. They refuse another port of this machine as
   *  well, which is as good as leaving when a page goes there. */
  #noteLacking(r: PWRequest, refused: boolean): void {
    const ours = this.#ours(r.url());
    if ((ours && !refused) || SPARE.has(r.resourceType())) return;
    // A script that only measures is no reason to stop judging a page: nearly every
    // page has one, and the rules nearly always refuse it.
    if (!r.isNavigationRequest() && MEASURES.test(new URL(r.url()).hostname)) return;
    try {
      if (r.isNavigationRequest() && r.frame().parentFrame() === null) {
        if (ours) this.#left.push(r.url());
        return;
      }
      if (r.frame().page() !== this.#page) return;
    } catch {
      return;
    }
    this.#lacking.add(r.url());
  }

  /** elsewhere is what the page asked for outside the application. */
  elsewhere(): Elsewhere {
    return { left: [...this.#left], lacking: [...this.#lacking], windows: this.#windows };
  }

  /** noteNavigation keeps Snapshot.status current after a click or form post
   *  lands on a new document. Only a main frame navigation response changes
   *  it; a client side route change produces no such response and keeps the
   *  last status. */
  #noteNavigation(resp: PWResponse): void {
    try {
      const req = resp.request();
      if (!req.isNavigationRequest()) return;
      if (req.frame() !== this.#page.mainFrame()) return;
      this.#document = { url: resp.url(), status: resp.status() };
      this.#lastStatus = resp.status();
      this.#answered = { url: req.url(), method: req.method() };
      // A 4xx can be the right answer: a page behind a sign in says 401 first.
      if (resp.status() >= 500 && this.#baseOrigin !== undefined && insideApp(this.#baseOrigin, req.url())) {
        if (this.#errors.length < 20) this.#errors.push(faultOf(req, { why: `HTTP ${resp.status()}`, status: resp.status(), taken: true }));
      }
      if (req.method() === 'GET' && this.#documents.size < MAX_REACHED) this.#documents.add(req.url());
    } catch {
      // A response that raced teardown says nothing about the document.
    }
  }

  /** noteFault keeps the first page the application hung up on. A page of somebody
   *  else's says nothing about this application. */
  #noteFault(r: PWRequest): void {
    const why = HUNG_UP.exec(r.failure()?.errorText ?? '')?.[1];
    if (!why || this.#fault || this.#baseOrigin === undefined) return;
    try {
      if (!r.isNavigationRequest() || r.frame() !== this.#page.mainFrame()) return;
    } catch {
      return;
    }
    if (insideApp(this.#baseOrigin, r.url())) this.#fault = faultOf(r, { why, taken: why === 'ERR_EMPTY_RESPONSE' });
  }

  /** fault is the first page the application hung up on, or undefined. */
  fault(): Fault | undefined { return this.#fault; }

  /** ask opens an address once more, in a window of its own without the sign in, and
   *  nothing of it is recorded. A program can hang up on what is no browser, so a
   *  browser asks. Undefined when this one cannot open a window. */
  async ask(url: string): Promise<Asked | undefined> {
    const browser = this.#context.browser();
    if (!browser) return undefined;
    const window = await browser.newContext({
      ignoreHTTPSErrors: true, ...(this.#phone ? { userAgent: PHONE_USER_AGENT } : {}), ...throughGate(),
    }).catch(() => undefined);
    if (!window) return undefined;
    try {
      const page = await window.newPage();
      const r = await page.goto(url, { waitUntil: 'commit', timeout: 5_000 });
      return r ? { url: r.url(), status: r.status(), later: r.headers()['retry-after'] !== undefined } : {};
    } catch (err) {
      return HUNG_UP.test(String(err)) ? { hungUp: true } : {};
    } finally {
      await window.close().catch(() => undefined);
    }
  }

  /** errors are the pages it answered with 500 or above. */
  errors(): readonly Fault[] { return this.#errors; }

  /** record folds one response into the run's evidence: the request that
   *  reached the server, so a POST or fetch route can be fuzzed and not only a
   *  GET navigation, and the response body, so a leak family can scan it for a
   *  secret by shape. Same-origin only, text-like only, and bounded in count and
   *  in bytes, so a third party's body, a large download or an image never
   *  enters the evidence. Best effort: a body that cannot be read is skipped,
   *  never thrown, exactly like the live frame and the durable video, because a
   *  response that raced teardown must never fail a run.
   */
  async #record(resp: PWResponse): Promise<void> {
    try {
      const origin = originOf(resp.url());
      // A third party the page pulled in is neither a route this run reached in
      // the sense the fuzzer means nor a body this run is responsible for.
      if (origin === undefined || origin !== this.#baseOrigin) return;

      // The request reached the server: record its method and location, deduped.
      // The path carries its query for the engine to reduce to parameter names;
      // no value leaves in a route.
      const path = pathWithQuery(resp.url());
      if (path !== undefined) {
        const method = resp.request().method();
        this.#reached.add(method, path);
        if (method === 'GET' && resp.ok() && this.#opened.size < MAX_REACHED) this.#opened.set(path, CALLS.has(resp.request().resourceType()));
      }

      // The body, for a leak family to scan. Text-like only, bounded per body
      // and in total, so a large or binary response never sits in memory.
      if (this.#responses.length >= MAX_RESPONSES) return;
      if (this.#evidenceBytes >= MAX_EVIDENCE_BYTES) return;
      const type = (resp.headers()['content-type'] ?? '').toLowerCase();
      if (!isTextResponse(type)) return;
      const declared = Number(resp.headers()['content-length'] ?? '');
      if (Number.isFinite(declared) && declared > MAX_RESPONSE_BYTES) return;
      const body = await resp.text().catch(() => '');
      this.#keep(this.#responses, MAX_RESPONSES, body, this.#responsesFrom, {
        method: resp.request().method(), url: reduceURL(resp.url(), []),
      });
    } catch {
      // Best effort: capturing evidence never changes the run.
    }
  }

  /** keep adds one bounded, de-duplicated text to a stream, respecting the
   *  stream's count cap and the total byte budget. A body longer than the
   *  per-body cap is truncated rather than dropped, since a secret shape near
   *  its front is still worth catching. */
  #keep(stream: string[], limit: number, text: string, sources: Source[], source: Source): void {
    if (!text) return;
    if (stream.length >= limit) return;
    if (this.#evidenceBytes >= MAX_EVIDENCE_BYTES) return;
    const bounded = text.length > MAX_RESPONSE_BYTES ? text.slice(0, MAX_RESPONSE_BYTES) : text;
    if (stream.includes(bounded)) return;
    if (this.#evidenceBytes + bounded.length > MAX_EVIDENCE_BYTES) return;
    this.#evidenceBytes += bounded.length;
    stream.push(bounded);
    sources.push(source);
  }

  /** filmed is how many seconds into this session's video now is, or undefined
   *  when nobody can say. */
  filmed(): number | undefined {
    if (this.#filmFrom === undefined) return undefined;
    return Math.max(0, Math.round((performance.now() - this.#filmFrom) / 100) / 10);
  }

  /** reached is every same-origin request the run made, deduped by method and
   *  path, so the injection family can fuzz a POST or fetch route and not only a
   *  GET navigation. The path carries its query for the engine to reduce to
   *  parameter names; no value leaves in a route. */
  reached(): readonly { method: string; path: string }[] {
    return this.#reached.list();
  }

  /** onlyAsked says that every POST to this address was a GraphQL query. */
  onlyAsked(path: string): boolean { return this.#asked.has(path) && !this.#written.has(path); }

  /** markSignedIn forgets every request the session reached so far, so what
   *  comes after is reported and the sign in leg is not. Called once a sign in
   *  has ended, whether it worked or not.
   *
   *  It clears rather than remembering a position in the list. A request the
   *  sign in made and the page after it made again is deduplicated to its first
   *  hit, which sits inside the sign in leg, so a position into the list would
   *  slice away a request the workflow really made after signing in. */
  markSignedIn(): void {
    this.#reached.clear();
    this.#written.clear();
    this.#asked.clear();
    this.#opened.clear();
    this.#documents.clear();
    this.#fault = undefined;
    this.#errors = [];
  }

  /** opened are the addresses that answered well since the sign in. */
  opened(): ReadonlyMap<string, boolean> { return this.#opened; }

  savePages(workflow: string, forms: readonly string[]): Promise<(() => void) | undefined> {
    return savePages(this.#context, workflow, this.#documents, forms);
  }

  /** reach performs a GET of url within this session's own context, carrying
   *  exactly the cookies the browser holds, and returns the response status and
   *  a bounded body. It is what the access-probe pass reads an ownership-scoped
   *  object with: after a persona signs in through the browser, the context
   *  holds that persona's session, so this reads the object as that persona and
   *  a signed-out session reads it as nobody. Redirects are not followed, for
   *  the same reason the engine's anonymous probe does not follow them: a 302 to
   *  a sign-in page is a refusal this must read as a refusal rather than chase
   *  into a 200 login screen and misread as a read. The body is bounded and
   *  stays inside the runner; only whether a canary is in it ever leaves, as a
   *  flag. A transport error is a zero status and an empty body, which the pass
   *  reads as a reach that answered nothing rather than as a read. */
  async reach(url: string, headers: Record<string, string> = {}, most = MAX_RESPONSE_BYTES): Promise<{ status: number; body: string; to?: string }> {
    try {
      const resp = await this.#context.request.get(url, {
        maxRedirects: 0,
        failOnStatusCode: false,
        timeout: 15_000,
        headers,
      });
      const status = resp.status();
      const raw = await resp.text().catch(() => '');
      const body = raw.slice(0, most);
      const to = resp.headers().location;
      return { status, body, ...(to ? { to } : {}) };
    } catch {
      // A request that never completed says nothing about authorization: a zero
      // status and no body, which the pass classifies as an error reach, never
      // as content the persona was allowed to see.
      return { status: 0, body: '' };
    }
  }

  /** look opens one page and says what it links to and what it read on the way: each
   *  GET inside the application that was answered with a 2xx, with the headers it
   *  was sent with. Nothing is pressed. */
  async look(url: string, within: (url: string) => boolean): Promise<{ links: string[]; reads: { url: string; headers: Record<string, string> }[] }> {
    const answers: PWResponse[] = [];
    const keep = (r: PWResponse) => { if (r.ok() && r.request().method() === 'GET' && within(r.url())) answers.push(r); };
    this.#page.on('response', keep);
    try {
      await this.#page.goto(url, { waitUntil: 'load', timeout: 15_000 }).catch(() => undefined);
      await settled(this.#page);
    } finally {
      this.#page.off('response', keep);
    }
    const links = await this.#page.locator('a[href]').evaluateAll((all) => all.map((a) => (a as unknown as { href: unknown }).href))
      .catch(() => [] as unknown[]);
    const reads = await Promise.all(answers.slice(0, MAX_REACHED).map(async (r) => ({ url: r.url(), headers: await r.request().allHeaders().catch(() => ({})) })));
    return { links: links.filter((l) => typeof l === 'string'), reads };
  }

  /** signedInState is the cookies and storage this session holds, for opening
   *  other pages as the same person. It stays in memory. */
  signedInState(): ReturnType<BrowserContext['storageState']> {
    return this.#context.storageState();
  }

  /** page returns the adapter the login and workflow code drives. */
  page(): Page {
    const pw = this.#page;
    // Read through a closure rather than passed as a number, because it has to
    // be the count AT THE MOMENT IT IS ASKED, not the count when the press
    // started, which is always zero.
    const inFlight = () => this.#inFlight;
    // A private field is reachable from any function defined textually
    // inside the class, but only through a reference to the instance, and
    // the object literal below is not one. `self` is that reference.
    const self = this;
    return {
      async goto(url: string) {
        const response = await retryNetworkChange(() => pw.goto(url, { waitUntil: 'domcontentloaded', timeout: 30_000 }))
          .catch((err: unknown) => { throw isNetworkChanged(err) ? new PageLost(String(err)) : err; });
        // The status of the document itself, not of every request the page
        // goes on to make. This is what tells a health check answering
        // SELECT 1 apart from the page it fronts answering with a stack
        // trace: the response is discarded here on purpose in every version
        // of this file before this one, so nothing downstream could ever
        // tell a crashed page from an unreadable one.
        self.#lastStatus = response ? response.status() : undefined;
        await settled(pw);
      },
      async fill(field: RegExp, value: string, formIndex?: number) {
        await onField(pw, field, 'type', async (found, timeout) => {
          // A dropdown cannot be typed into. Its answer is the option to choose,
          // matched by value or by label.
          if (await found.evaluate((el) => el.tagName) === 'SELECT') await found.selectOption(value, { timeout });
          else await found.fill(value, { timeout });
        }, formIndex);
      },
      async check(field: RegExp, formIndex?: number) {
        // A checkbox and a radio are not filled, they are chosen, and `fill`
        // on either throws. Separated here rather than branched inside `fill`
        // because the caller already knows which it wants: a planner that
        // decided to tick an acknowledgment has not decided to type into it.
        await onField(pw, field, 'choose', async (found, timeout) => {
          // A dropdown is chosen too, by its first real option: the first one
          // with a value, since an empty one is the "Choose..." placeholder the
          // browser counts as no answer, and not disabled, by itself or by its
          // <optgroup>, since nobody could choose it.
          const values = await found.evaluate((el) => (el.tagName !== 'SELECT' ? undefined
            : [...(el as HTMLSelectElement).options]
              .filter((o) => !o.matches(':disabled') && o.value !== '').map((o) => ({ value: o.value, label: o.label }))));
          if (values === undefined) {
            await found.check({ timeout });
            return;
          }
          if (values.length === 0) throw new Error(`The dropdown ${field.source} offers no option to choose.`);
          const { value, label } = values[0]!;
          if (self.#option && !self.#option(value, label, values.every((o, i) => i === 0 || o.label !== label))) throw new Error('Saved option differs.');
          await found.selectOption({ value }, { timeout });
        }, formIndex);
      },
      async has(field: RegExp, timeoutMs: number) {
        // Whether it is there, not whether it can be typed into yet: a form
        // that is disabled until its script has loaded is still the form.
        return typeof (await findField(pw, field, 'type', timeoutMs, { enabled: false })) !== 'string';
      },
      async labelled(field: RegExp, timeoutMs: number) {
        return typeof (await findField(pw, field, 'type', timeoutMs, { enabled: false, labelled: true })) !== 'string';
      },
      async hold(field: RegExp) {
        const found = await findField(pw, field, 'type', 0, { enabled: false });
        return async () => typeof found !== 'string' && await found.evaluate(canBeSeen).catch(() => false);
      },
      async form(field: RegExp) {
        const found = await findField(pw, field, 'type', 0, { enabled: false });
        if (typeof found === 'string' || !await found.evaluate(canBeSeen).catch(() => false)) return undefined;
        return found.evaluate(formOf).catch(() => undefined);
      },
      answerTo(values: readonly string[]) {
        // The ways a page sends a value: as it is, in an address or a form, and in JSON.
        const ways = values.map((v) => [v, encodeURIComponent(v), new URLSearchParams({ v }).toString().slice(2), JSON.stringify(v).slice(1, -1)].map((way) => way.toLowerCase()));
        let last: { of: PWRequest; status?: number } | undefined;
        const asked = (of: PWRequest) => {
          try {
            const all = `${of.url()}\n${of.postData() ?? ''}`.toLowerCase();
            if (ways.every((one) => one.some((way) => all.includes(way)))) last = { of };
          } catch { /* A body that cannot be read says nothing. */ }
        };
        const answered = (resp: PWResponse) => { if (last && resp.request() === last.of) last.status = resp.status(); };
        // One that failed was answered by nobody, and is not waited for.
        const failed = (of: PWRequest) => { if (last?.of === of) last.status ??= 0; };
        pw.on('request', asked); pw.on('response', answered); pw.on('requestfailed', failed);
        return {
          look: () => last && (last.status === undefined ? {} : { status: last.status }),
          stop: () => { pw.off('request', asked); pw.off('response', answered); pw.off('requestfailed', failed); },
        };
      },
      async beside(field: RegExp, control: RegExp) {
        const found = await findField(pw, field, 'type', 0, { enabled: false });
        if (typeof found === 'string' || !await found.evaluate(canBeSeen).catch(() => false)) return false;
        const names = await found.evaluate(buttonsBeside).catch(() => []);
        return names.some((name) => control.test(name));
      },
      async uniqueButton(control: RegExp) {
        const button = pw.getByRole('button', { name: control, disabled: false });
        return await button.count() === 1 && await button.isVisible();
      },
      async click(control: RegExp, linkOnly = false, approvedPath?: string, buttonOnly = false) {
        // noWaitAfter, because the wait after a press is settled and quiet
        // below, and Playwright's own wait for "scheduled navigations to
        // finish" is one that can never end. A link to a host the environment
        // will not let answer, Continue with GitHub inside a preview, starts a
        // navigation that never commits: the click had landed, the wait timed
        // out after ten seconds, and the throw ended a whole exploration as
        // blocked with nothing explored. The ten second timeout still bounds
        // finding and pressing the control, which is what it is for.
        const press = async () => {
          if (linkOnly) {
            if (self.#baseOrigin === undefined || !insideApp(self.#baseOrigin, pw.url())) {
              if (approvedPath) throw new Error('The approved link is outside the copy.');
              return;
            }
            const target = (await pw.evaluateHandle<Element>(withNames(({ name, enabled }, source: string, flags: string, path: string) => {
              const pattern = new RegExp(source, flags);
              const links = [...document.querySelectorAll<HTMLAnchorElement>('a[href]')]
                .filter((el) => enabled(el) && el.checkVisibility({ visibilityProperty: true }) && pattern.test(name(el)));
              const link = links[0];
              if (path && (!link || link.href !== location.origin + path || link.getAttribute('href') !== path ||
                  link.hasAttribute('onclick') || link.hasAttribute('target'))) return null;
              return links.length === 1 && link && link.origin === location.origin &&
                !link.hasAttribute('download') ? link : null;
            }, control.source, control.flags, approvedPath ?? ''))).asElement();
            if (approvedPath && !target) throw new Error('The approved link is no longer available.');
            if (target) await target.click({ timeout: 10_000, noWaitAfter: true });
            return;
          }
          const button = pw.getByRole('button', { name: control, disabled: false });
          if (buttonOnly) {
            if (await button.count() !== 1) throw new Error('Expected one enabled button.');
            await button.click({ timeout: 10_000, noWaitAfter: true });
            return;
          }
          if (await button.count() > 0) {
            await button.first().click({ timeout: 10_000, noWaitAfter: true });
            return;
          }
          const link = pw.getByRole('link', { name: control, disabled: false });
          if (await link.count() > 0) {
            await link.first().click({ timeout: 10_000, noWaitAfter: true });
            return;
          }
          // An icon drawn by a font is a letter in the name the browser gives, so
          // neither of them finds "Users" there. The snapshot called it that, so what
          // the snapshot meant is pressed.
          const meant = (await pw.evaluateHandle<Element>(withNames(({ name, enabled }, all: string, source: string, flags: string) =>
            [...document.querySelectorAll(all)].find((e) => enabled(e) && e.checkVisibility() && new RegExp(source, flags).test(name(e))) ?? null,
          PRESSABLE, control.source, control.flags))).asElement();
          if (meant) {
            await meant.click({ timeout: 10_000, noWaitAfter: true });
            return;
          }
          // A submitter can still be awaiting validation. Wait for that
          // button instead of falling through to a heading with its name.
          const pending = pw.getByRole('button', { name: control });
          if (await pending.count() > 0) {
            await button.click({ timeout: 10_000, noWaitAfter: true });
            return;
          }
          // Falls back to anything with that accessible name, which covers the
          // div somebody made into a button. Failing here rather than guessing
          // at a selector keeps the failure honest.
          await pw.getByText(control).first().click({ timeout: 10_000, noWaitAfter: true });
        };
        const from = pw.url();
        await press();
        // A navigation first, which is a new document and the one thing
        // `settled` still answers honestly, then the page's own rerender.
        await settled(pw);
        await quiet(pw, PRESS_MS, inFlight);
        // A navigation the press started and nobody ever answered. Left
        // pending, it held every later read of the page, and the snapshot
        // after the press waited on it forever. Going back to where the
        // press started supersedes it, and the request is named with the
        // others the page could not make, so the evidence says which host
        // never answered rather than the run going quiet.
        const stuck = self.#navigating;
        if (stuck) {
          self.#navigating = undefined;
          if (!keepLine(self.#failed, `${stuck.method()} ${stuck.url()}: never answered, so the press was abandoned and ${from} opened again`)) {
            self.#failedDropped++;
          }
          await pw.goto(from, { waitUntil: 'domcontentloaded', timeout: 30_000 }).catch(() => {});
          await settled(pw);
        }
      },
      async waitForAny(patterns: readonly RegExp[], timeoutMs: number) {
        const deadline = Date.now() + timeoutMs;
        for (;;) {
          // The error page in its place never shows what is waited for.
          if (self.#lost !== undefined) return null;
          const text = await pw.locator('body').innerText().catch(() => '');
          const found = patterns.find((p) => p.test(text));
          if (found) return found;
          if (Date.now() >= deadline) return null;
          await pw.waitForTimeout(200);
        }
      },
      async text() {
        return pw.locator('body').innerText().catch(() => '');
      },
      document() {
        return self.#document;
      },
      url() {
        return pw.url();
      },
      lost() {
        return self.#lost;
      },
      async installSession(bundle: SessionBundle, baseURL: string) {
        await applySessionBundle(self.#context, bundle, baseURL);
      },
    };
  }

  /** sameAddressLink reports whether a link with this accessible name points
   *  at the page's current address. A click on it changes nothing, so the
   *  exploration should not call it a dead control. */
  async sameAddressLink(control: RegExp): Promise<boolean> {
    const pw = this.#page;
    try {
      const link = pw.getByRole('link', { name: control, disabled: false }).first();
      if (await link.count() === 0) return false;
      const href = await link.getAttribute('href');
      if (href === null || href === undefined) return false;
      return new URL(href, pw.url()).href === pw.url();
    } catch {
      return false;
    }
  }

  /** snapshot describes the page in the terms a decision is made in. */
  async snapshot(approved?: { name: string; path: string }[], openingButtons = false): Promise<Snapshot> {
    const pw = this.#page;
    // Again here and not only after a navigation, because a press that starts
    // a client side transition changes the page without one.
    await settled(pw);
    // Nothing on the browser's own error page may be judged as the application.
    if (this.#lost !== undefined) throw new PageLost(this.#lost);
    // In one read rather than through many round trips, because a form with
    // thirty fields would otherwise cost thirty messages.
    const fields = (await pw.locator(FIELDS).evaluateAll(readFields).catch(unlessSilent([])))
      .filter((field) => field.visible && field.enabled && nameOf(field) !== '')
      .map((field) => ({
        name: nameOf(field), type: field.type, filled: field.filled, required: field.required,
        ...(field.formIndex === undefined ? {} : { formIndex: field.formIndex }),
      }));

    type Interactive = Required<Pick<Snapshot, 'controls' | 'formOwners' | 'submitForms' | 'submissions' | 'ambiguous' | 'apart' | 'unnamed' | 'submits' | 'also' | 'navigation' | 'recoveryLinks'>>;
    const interactive = await pw.evaluate<Interactive>(withNames(({ name: called, names, leads, enabled }, pressable: string, approvedLinks: { name: string; path: string }[] | undefined) => {
      const out: string[] = [];
      const ambiguous = new Set<string>();
      // Two controls that share a name are one when they do the same thing: two links to
      // one page, or the button at the top and at the bottom of one form. What a script
      // attached with addEventListener does cannot be seen from here, so two such links or
      // buttons still count as one when everything in the markup is the same.
      const apart = new Set<string>();
      const does = new Map<string, { name: string; effect: unknown }>();
      const effect = (el: Element): unknown => {
        if (el.hasAttribute('onclick')) return el;
        if (el instanceof HTMLAnchorElement) {
          const [page, fragment] = el.href.split('#');
          const here = fragment !== undefined && page === location.href.split('#')[0];
          return /^https?:$/.test(el.protocol) && !here ? el.href : el;
        }
        if (!(el instanceof HTMLButtonElement || el instanceof HTMLInputElement) ||
            (el.type !== 'submit' && el.type !== 'image') || !el.form) return el;
        // The value of an input is its label, and it is sent only with a name.
        const value = el instanceof HTMLInputElement && !el.name ? null : el.getAttribute('value');
        return JSON.stringify([forms.indexOf(el.form), el.name, value, ...['formaction', 'formmethod', 'formenctype',
          'formtarget', 'formnovalidate'].map(name => el.getAttribute(name))]);
      };
      // What a press by name reaches: the first button, and the first link only when
      // there is no button. Upper and lower case are one name to a press.
      const reached = new Map<string, { el: Element; rank: number }>();
      const rankOf = (el: Element): number => {
        const role = el.getAttribute('role');
        if (role ? role === 'button' : el instanceof HTMLButtonElement || el instanceof HTMLInputElement) return 0;
        return (role ? role === 'link' : el instanceof HTMLAnchorElement) ? 1 : 2;
      };
      const submissions = new Map<string, string>();
      const forms = Array.from(document.forms);
      // Named fields can shadow both form.id and form.getAttribute.
      const ids = forms.map(form => Element.prototype.getAttribute.call(form, 'id') ?? '');
      const counts = new Map<string, number>();
      for (const id of ids) counts.set(id, (counts.get(id) ?? 0) + 1);
      const formOwners = ids.map(id => id && counts.get(id) === 1 ? id : '');
      const submitForms = new Map<string, { index: number; skipsValidation: boolean }>();
      const navigation: { name: string; path: string }[] = [];
      const links = new Map<string, string>();
      const also = new Map<string, string[]>();
      let unnamed = 0;
      const add = (el: Element) => {
        const name = called(el);
        if (!name) {
          // An icon button with no label, a link whose only child is an image
          // with no alt text. A screen reader announces nothing here and
          // neither planner can press it, so it is counted rather than
          // dropped: the count is the evidence for the finding.
          unnamed++;
          return;
        }
        if (name.length >= 60) return;
        const key = name.toLowerCase();
        const link = el instanceof HTMLAnchorElement && el.origin === location.origin &&
          !el.hasAttribute('download') && !links.has(key);
        links.set(key, link ? name : '');
        if (!out.includes(name)) out.push(name);
        const before = does.get(key);
        if (!before) {
          does.set(key, { name, effect: effect(el) });
        } else {
          const several = before.effect === effect(el) ? [ambiguous] : [ambiguous, apart];
          for (const set of several) set.add(before.name).add(name);
        }
        const rank = rankOf(el);
        if (rank < (reached.get(key)?.rank ?? 3)) reached.set(key, { el, rank });
        if (navigation.length < 32 && el instanceof HTMLAnchorElement && (approvedLinks
              ? approvedLinks.some(link => link.name === name && link.path === el.pathname)
              : el.closest('nav')) &&
            !el.hasAttribute('download') && !el.hasAttribute('onclick') && !el.hasAttribute('target') &&
            el.origin === location.origin && el.href === location.origin + el.pathname &&
            el.getAttribute('href') === el.pathname && /^\/[a-z/-]{1,80}$/.test(el.pathname)) {
          navigation.push({ name, path: el.pathname });
        }
        // Two controls with one name are one to whoever presses by name, so what
        // either of them says counts.
        const more = [...names(el), leads(el)].filter((n) => n && n !== name);
        if (more.length > 0) also.set(name, [...new Set([...(also.get(name) ?? []), ...more])]);
      };
      for (const el of document.querySelectorAll(pressable)) {
        // Only what a person could press. A control that is not rendered, the
        // mobile menu button a desktop layout hides with display: none, was
        // offered here anyway, and pressing it could never work: the role
        // locators skip hidden elements, the text fallback cannot match a
        // name that lives in aria-label, and the click waited ten seconds and
        // ended the whole exploration as blocked. The console's own "Open the
        // menu" did exactly that to two of this repository's goals. The
        // submits list below already asked this question; the list the
        // planner chooses from did not.
        if (typeof (el as HTMLElement).checkVisibility === 'function'
          && !(el as HTMLElement).checkVisibility({ visibilityProperty: true })) continue;
        if (enabled(el)) add(el);
      }
      for (const input of document.querySelectorAll('input[type=button], input[type=reset], input[type=image]')) {
        if (enabled(input) && input.checkVisibility()) links.delete(called(input).toLowerCase());
      }
      // The control that a press reaches is the one described.
      for (const name of out) {
        const el = reached.get(name.toLowerCase())?.el;
        if (!(el instanceof HTMLButtonElement || el instanceof HTMLInputElement) ||
            (el.type !== 'submit' && el.type !== 'image') || !el.form) continue;
        submitForms.set(name, {
          index: forms.indexOf(el.form),
          skipsValidation: el.formNoValidate || el.form.noValidate,
        });
        const method = el.hasAttribute('formmethod') ? el.formMethod : el.form.method;
        const destination = el.hasAttribute('formaction') ? el.formAction : el.form.action;
        const url = URL.parse(destination, location.href);
        // The local copy receives a fresh address on replay.
        if (url) {
          const origin = url.origin === location.origin ? 'local' : url.origin;
          submissions.set(name, JSON.stringify([method, origin, url.pathname, url.search]));
        } else {
          submissions.set(name, JSON.stringify([method, 'invalid', destination]));
        }
      }
      // Which of those controls submits a form, by name.
      //
      // A deterministic planner knows the words that move a sign up or a
      // checkout forward, and it cannot know the words on every form anybody
      // writes. "Send application" is the button on this repository's own
      // careers form and it matches none of them, so the agent filled the
      // whole form in and then had nothing it was willing to press. The
      // document already knows which control submits; asking it is better
      // than adding another word to a list that can never be finished.
      const submits: string[] = [];
      // Only forms with editable fields can be unlocked by typing. Count
      // even optional fields so we never probe two plausible owners.
      const editable = new Set(Array.from(document.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(
        'input, textarea, select',
      )).filter(field => enabled(field) && !field.hasAttribute('readonly') &&
        !['hidden', 'submit', 'image', 'reset', 'button'].includes(field.type) &&
        field.checkVisibility({ visibilityProperty: true })).map(field => field.form));
      const disabled = new Set<string>();
      for (const el of document.querySelectorAll(
        'button[type="submit"], input[type="submit"], form button:not([type]), button[form]:not([type])')) {
        const input = el as HTMLInputElement;
        if (!input.form) continue;
        if (typeof input.checkVisibility === 'function' && !input.checkVisibility({ visibilityProperty: true })) continue;
        const name = called(el);
        if (!name || name.length >= 60) continue;
        if (enabled(input)) {
          if (!submits.includes(name)) submits.push(name);
          continue;
        }
        // A unique disabled submitter can identify fields that unlock it.
        // It never enters the list of controls available to press.
        if (out.includes(name) || !editable.has(input.form)) continue;
        if (disabled.has(name)) {
          submitForms.delete(name);
          continue;
        }
        disabled.add(name);
        submitForms.set(name, {
          index: forms.indexOf(input.form),
          skipsValidation: input.formNoValidate || input.form.noValidate,
        });
      }
      // From entries, because a control may be called "__proto__".
      return { controls: out, formOwners, submitForms: Object.fromEntries(submitForms), recoveryLinks: [...links.values()].filter(Boolean), submissions: Object.fromEntries(submissions), ambiguous: [...ambiguous], apart: [...apart], unnamed, submits, navigation, also: Object.fromEntries(also) };
    }, openingButtons ? PRESSABLE + ', input[type="button"]' : PRESSABLE, approved)).catch(unlessSilent<Interactive>({ controls: [], formOwners: [], submitForms: {}, recoveryLinks: [], submissions: {}, ambiguous: [], apart: [], unnamed: 0, submits: [], navigation: [], also: {} }));

    const text = await pw.locator('body').innerText().catch(unlessSilent(''));
    // Read after the text, so a page that left while it was being read is known
    // by where it went.
    const url = pw.url();
    // The rendered text of a page the run observed, kept for a leak family to
    // scan by shape, deduped and bounded like the response bodies. Text from
    // somebody else's page is not this application's to leak.
    if (this.#ours(url)) this.#keep(this.#dom, MAX_DOM, text, this.#domFrom, { url: reduceURL(url, []) });
    const formOwners = interactive.formOwners.map((id, index) => {
      const owner = id && !looksMinted(id) ? 'id:' + id : 'index:' + index;
      return createHash('sha256').update(owner).digest('hex');
    });
    return {
      url,
      title: await pw.title().catch(unlessSilent('')),
      fields,
      formOwners,
      controls: interactive.controls,
      submitForms: Object.fromEntries(Object.entries(interactive.submitForms).map(([name, form]) => {
        return [name, { ...form, owner: formOwners[form.index]! }];
      })),
      ...((this.#lastStatus ?? 0) >= 500 && this.#baseOrigin !== undefined && insideApp(this.#baseOrigin, url)
        ? { recoveryLinks: interactive.recoveryLinks } : {}),
      submissions: Object.fromEntries(Object.entries(interactive.submissions).map(([name, target]) =>
        [name, createHash('sha256').update(target).digest('hex')])),
      ...(interactive.ambiguous.length ? { ambiguous: interactive.ambiguous } : {}),
      ...(interactive.apart.length ? { apart: interactive.apart } : {}),
      ...(interactive.navigation.length ? { navigation: interactive.navigation } : {}),
      submits: interactive.submits,
      also: interactive.also,
      unnamed: interactive.unnamed,
      text,
      status: this.#lastStatus,
      ...(this.#answered ? { answered: this.#answered } : {}),
    };
  }

  #closed: Evidence | undefined;

  /** close stops the browser and returns what it recorded.
   *
   * Idempotent, because teardown paths overlap: a caller that closes on
   * success and a finally that closes on the way out are both right, and the
   * second call must return what the first found rather than an empty record
   * gathered from a page that is already gone.
   */
  async close(name: string, options: { readonly interrupted?: boolean } = {}): Promise<Evidence> {
    if (this.#closed) return this.#closed;
    // The pump stops before the final screenshot so a live sample cannot race
    // the full page shot the evidence needs. Stopping is idempotent and safe
    // even when no pump was ever started.
    this.#pump?.stop();
    file(name, await this.refused().catch(() => []));
    const evidence: { video?: string; trace?: string; screenshot?: string } = {};
    const safe = name.replace(/[^a-z0-9._-]/gi, '-');

    // An interrupted session is one a budget stopped mid navigation, and a
    // full page screenshot waits for that navigation to finish. Unbounded, it
    // held a workflow stopped at its two second budget open until the slow
    // page finally answered at eight, so the budget capped the verdict and not
    // the time. Bounded, the screenshot is skipped when it cannot be taken and
    // the trace, which is the thing to open, is still kept.
    const screenshot = artifactPath(this.#artifacts, `${safe}.png`);
    if (!this.#unrecorded) await this.#page.screenshot({
      path: screenshot, fullPage: true,
      ...(options.interrupted ? { timeout: INTERRUPTED_SCREENSHOT_MS } : {}),
    }).then(
      () => { evidence.screenshot = screenshot; },
      () => undefined,
    );

    const trace = artifactPath(this.#artifacts, `${safe}.trace.zip`);
    if (!this.#unrecorded) await this.#context.tracing.stop({ path: trace }).then(
      async () => { if (await cleanTrace(trace, gateSecrets())) evidence.trace = trace; },
      () => undefined,
    );

    const video = this.#page.video();
    await this.#context.close();
    if (video) {
      const path = await video.path().catch(() => undefined);
      if (path) evidence.video = path;
    }
    // A shared browser outlives its sessions: closing it here would end every
    // other session running on it, so only a browser this session launched is
    // closed.
    if (this.#ownsBrowser) await this.#browser.close();

    this.#closed = {
      ...evidence,
      console: withDropped(this.#console, this.#consoleDropped, 'Console lines'),
      failed: withDropped(this.#failed, this.#failedDropped, 'Failed requests'),
      // Copied, because a response still being read would otherwise be added to
      // one list after the other had been handed over.
      dom: [...this.#dom],
      responses: [...this.#responses],
      ...(this.#sources ? { domFrom: [...this.#domFrom], responsesFrom: [...this.#responsesFrom] } : {}),
    };
    return this.#closed;
  }
}
