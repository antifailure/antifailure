// Signing in is where most agent runs die, and the reason is that every
// application does it differently while claiming to do it the same way.
//
// The four strategies below are the ones that actually exist. What they share
// is that none of them guesses at a selector: the page is found by its
// accessible name, the way a person finds it, so a workflow keeps working when
// somebody changes a class name and stops working when somebody removes the
// label a screen reader depends on. That second case is a bug worth failing on.

import { isNetworkChanged, pageLost } from './navigate.ts';
import { sessionSecrets } from './sessionsecrets.ts';
import type { Message, InboxSource, Match, SessionBundle } from './inbox.ts';
import { waitFor, EngineOutputError, InboxTimeout } from './inbox.ts';
import { totpCode, secondsIntoWindow, PERIOD } from './totp.ts';
import { saysLoading } from './ui/words.ts';

/** How a persona signs in.
 *
 * These are the values engine/pkg/schema's LoginStrategy emits, and that is
 * the point of the list rather than a detail of it. It used to carry a value
 * the engine could never send ('none') and to be missing two the engine does
 * send ('totp' and 'session'), so a manifest declaring either fell through to
 * the default branch and the run was blocked with "the runner does not know
 * how to drive it". 'none' is still accepted, because an older job document
 * may carry it and refusing to sign somebody in is a poor way to handle a
 * spelling change.
 */
export type LoginStrategy =
  | 'password'
  | 'magic_link'
  | 'email_code'
  | 'sms_code'
  | 'totp'
  | 'session'
  | 'none';

/** Who is signing in. */
export interface Persona {
  readonly name: string;
  readonly email: string;
  /** The number an sms code is sent to. Present only for sms_code, and the
   *  reason it exists at all: the inbox routes a captured text by recipient,
   *  and the recipient of a text is a number rather than an address. Waiting
   *  on the email address for an sms code is waiting for a message that will
   *  never match. */
  readonly phone?: string;
  readonly password?: string;
  readonly role?: string;
  /** The account boundary this persona belongs to, an identity label only. The
   *  sign-in flow ignores it; the access-probe pass stamps it as the acting
   *  tenant on an observation so a cross-tenant reach can be decided. Absent
   *  when the application has no tenant boundary. */
  readonly tenant?: string;
  readonly login: LoginStrategy;
  /** Where this persona's sign-in form lives, when it is not where the
   *  workflow starts. The search for a form begins at the workflow's start
   *  path, which is right for the persona the workflow acts as and wrong for
   *  one whose form is on another path of the same origin: an operator portal
   *  at /admin beside a console whose every route shows the console's own
   *  sign-in screen. Without this the operator persona found the console's
   *  email field at the start path, typed into it, and then timed out looking
   *  for a password field the console does not have. */
  readonly signInPath?: string;
  /** The base32 TOTP secret the engine enrolled for this persona, present
   *  when the persona has a second factor. The runner holds it so that it can
   *  complete a challenge, which is what the manifest schema's `mfa` field
   *  says happens. */
  readonly totpSecret?: string;
}

/** The part of a browser page this needs.
 *
 * An interface rather than Playwright's Page, so the logic is testable without
 * a browser and so the browser is one implementation rather than the only one.
 */
export interface Page {
  goto(url: string): Promise<void>;
  /** fill types into the field with an accessible name matching the pattern. */
  fill(field: RegExp, value: string, formIndex?: number): Promise<void>;
  /** check chooses the checkbox or radio with that accessible name. A
   *  browser refuses to type into either, so this is not `fill` with a
   *  different value. */
  check(field: RegExp, formIndex?: number): Promise<void>;
  /** has answers whether that field is on the page right now, without
   *  throwing. It is what lets the sign-in path be searched rather than
   *  assumed: a fill against the wrong page costs ten seconds and reports a
   *  regex, and this costs the caller's own budget and reports a path. */
  has(field: RegExp, timeoutMs: number): Promise<boolean>;
  /** labelled is `has` for a field that the page names in so many words, and
   *  not only by a placeholder. Absent where there is no telling them apart. */
  labelled?(field: RegExp, timeoutMs: number): Promise<boolean>;
  /** beside answers whether the form that field is in has a button with that
   *  name, right now, and can be seen. */
  beside?(field: RegExp, control: RegExp): Promise<boolean>;
  /** hold remembers the field itself, and the answer says whether it can still be
   *  seen: a button that says "Signing in..." is still beside the same field. */
  hold?(field: RegExp): Promise<() => Promise<boolean>>;
  /** form describes the form that field is in: its fields and its buttons. Two forms
   *  with the same description are the same form, drawn once or drawn again. */
  form?(field: RegExp): Promise<string | undefined>;
  /** answerTo watches for the request that carries all of these values, and says how
   *  the server answered it: with nothing yet, or with a status. */
  answerTo?(values: readonly string[]): Answered;
  /** click presses the control whose accessible name matches. */
  uniqueButton?(control: RegExp): Promise<boolean>;
  click(control: RegExp, linkOnly?: boolean, approvedPath?: string, buttonOnly?: boolean): Promise<void>;
  /** waitForAny resolves with the first pattern that appears, or null on a
   *  timeout. Returning null rather than throwing is what lets the caller say
   *  which of several possible outcomes happened. */
  waitForAny(patterns: readonly RegExp[], timeoutMs: number): Promise<RegExp | null>;
  /** text returns the page's visible text, for the assertions. */
  text(): Promise<string>;
  /** document is the answer the page on the screen came with. A new object for
   *  each one, so a page that was sent again is told from the same page. */
  document?(): Landed | undefined;
  url(): string;
  /** lost is the browser's error when the network of its machine changed and the last
   *  page did not load. Undefined when the page did load, or failed for another reason. */
  lost?(): string | undefined;
  /** Puts a signed in session into the browser's own storage, the way the
   *  application's auth library would have, without using the sign in page. */
  installSession?(bundle: SessionBundle, baseURL: string): Promise<void>;
}

/** Landed is where a page came from and what the server said to it. */
export interface Landed {
  readonly url: string;
  readonly status: number;
}

/** Answered is what became of one request. */
export interface Answered {
  /** Undefined when nobody made the request. */
  look(): { readonly status?: number } | undefined;
  stop(): void;
}

/** What a sign in attempt produced. */
export interface LoginResult {
  readonly ok: boolean;
  /** blocked marks a failure the environment owes rather than the application:
   *  a code that never arrived, a persona with no password. Charging those to
   *  the application is how people learn to ignore the results. */
  readonly blocked: boolean;
  /** lost marks a sign in whose page this machine lost. What was sent may have arrived,
   *  so it is not sent again: the whole attempt begins again. */
  readonly lost?: boolean;
  readonly detail: string;
  /** formless is that no page showed a sign in form. The caller knows what those
   *  pages answered, and a server error there is the application's. */
  readonly formless?: boolean;
  /** The one-time values the sign in minted or was given: a code, a magic
   *  link and what it carries, a session's stored values. The caller keeps them
   *  out of every address it reports, because the page a link lands on carries
   *  them. Absent when the sign in minted nothing. */
  readonly secrets?: readonly string[];
}

/** credentialsOf lists the values a persona holds that must never appear in a
 *  report: its address, its number, its password and its second factor seed.
 *  Name, role, tenant and the sign in path are labels and paths, not
 *  credentials, so they are not here. */
export function credentialsOf(persona: Persona): string[] {
  return [persona.email, persona.phone, persona.password, persona.totpSecret]
    .filter((value): value is string => typeof value === 'string' && value !== '');
}

/** linkSecrets lists what a magic link carries that a page it lands on could
 *  echo into an address: the whole link, and each query and fragment value.
 *  Of the path only the parts with a digit are taken, because a part such as
 *  "confirm" is a route word and would match every address that contains it. */
export function linkSecrets(link: string): string[] {
  const out = [link];
  let u: URL;
  try {
    u = new URL(link);
  } catch {
    return out;
  }
  for (const value of u.searchParams.values()) out.push(value);
  for (const value of new URLSearchParams(u.hash.replace(/^#/, '')).values()) out.push(value);
  // A token can be a part of the path as well. A route word has no digit in it.
  for (const part of u.pathname.split('/')) if (/\d/.test(part)) out.push(part);
  return out.filter((value) => value !== '');
}

const SIGNED_IN = [
  /sign out/i, /log out/i, /dashboard/i, /account/i, /settings/i, /welcome back/i,
];
const STILL_OUT = [
  /invalid|incorrect|wrong password/i, /try again/i, /couldn.t sign you in/i,
];

/** What a page asking for a second factor says.
 *
 * Unanchored, unlike FIELD.code, and that difference is the whole point of it
 * being a separate constant. FIELD.code is matched against one element's
 * accessible name by getByLabel, so it is anchored with ^ and $. These are
 * matched against the whole page's text by waitForAny, where an anchored
 * pattern can only match a page whose entire body is the word "Code", which is
 * to say never.
 */
const CHALLENGED = [
  /verification code/i, /one.time code/i, /two.factor/i, /authentication code/i,
  /enter the code/i, /6.digit code/i, /security code/i,
];

/** Fields and controls, matched by accessible name.
 *
 * Ordered from most specific to least, because "email" matches a newsletter
 * box on a marketing page and "email address" almost never does.
 */
export const FIELD = {
  email: /^(email|email address|e-mail|username or email)$/i,
  phone: /^(phone|phone number|mobile|mobile number|telephone)$/i,
  password: /^(password|your password)$/i,
  code: /^(code|verification code|one time code|otp|confirmation code)$/i,
} as const;

export const CONTROL = {
  signIn: /^(sign in|log in|login|continue|submit|next)$/i,
  /** The button that asks for a link or a code.
   *
   * The list used to be four literal strings and it did not include "Send a
   * sign-in link", which is what this repository's own console says and what
   * a great many applications say. The article and the qualifier are the part
   * that gets written differently every time, so they are optional here
   * rather than enumerated: send / email / get / request, optionally "me",
   * optionally an article, optionally what kind of link it is, then link or
   * code.
   */
  sendLink:
    /^((send|email|get|request)( me)?( a| the)?( magic| sign.?in| log.?in| one.?time)? (link|code)|continue with email)$/i,
} as const;

/** Where a sign-in form lives, in the order worth trying.
 *
 * This used to be the single string '/login', with a signInPath option that
 * nothing passed, so the path was hardcoded while looking configurable. It
 * held for as long as every application under test had a /login, and this
 * repository's own control plane stopped being one: its console is a static
 * export with a file per route, /login is not a route, and the request lands
 * on the 404 page. Every Dogfood run since the console was folded into the
 * API reported all six workflows blocked with a ten second timeout waiting
 * for an email field, on a page whose entire text was "That page is not
 * here".
 *
 * The workflow's own start path goes first, ahead of this list, because an
 * application that answers every protected route with its sign-in screen is
 * the common shape and is the one this repository has. '/' comes last, for
 * the application whose front door is its home page.
 */
export const SIGN_IN_PATHS = [
  '/login', '/signin', '/sign-in', '/auth/login', '/users/sign_in', '/',
] as const;

/** How long each candidate path gets to show the field before the next is
 *  tried. Six candidates at this budget is under fifteen seconds in the worst
 *  case, which is the case where no sign-in form exists anywhere and the run
 *  is about to be reported blocked regardless. */
const PROBE_MS = 2_000;

/** The page a workflow begins on, and the form it asks for the sign in with. */
interface Start {
  readonly address: string;
  /** seen is that we were there before the sign in, and it asked for one. */
  readonly seen: boolean;
  /** tells is that this page asking for the sign in again says that nobody is signed in.
   *  A page that is the sign in itself shows its form to anybody. */
  readonly tells: boolean;
  /** Where the form was, and what it looked like. */
  readonly door: string;
  readonly form: string | undefined;
  readonly text: string;
}

/** isSignIn is whether the form that field is in signs somebody in. A page can ask
 *  for an address for its news. */
async function isSignIn(page: Page, persona: Persona, wanted: RegExp): Promise<boolean> {
  const byPassword = persona.login === 'password' || persona.login === 'totp';
  if (byPassword && await page.has(FIELD.password, 0)) return true;
  return !page.beside || page.beside(wanted, byPassword ? CONTROL.signIn : CONTROL.sendLink);
}

/**
 * Navigate to wherever this application's sign-in form actually is, and say
 * whether one was found.
 *
 * The page is left on the candidate that answered, so the caller fills the
 * form it just found rather than navigating again.
 *
 * A form whose field has a label comes before one that has only a placeholder,
 * and one that signs somebody in before one that only asks for an address. The
 * others are kept until every page was looked at.
 */
async function openSignIn(
  page: Page, baseURL: string, first: string | undefined, wanted: RegExp, persona: Persona,
): Promise<{ readonly path: string | null; readonly tried: readonly string[]; readonly from?: string }> {
  const tried: string[] = [];
  const later: { readonly path: string; readonly rank: number; readonly from?: string }[] = [];
  const candidates = first ? [first, ...SIGN_IN_PATHS] : [...SIGN_IN_PATHS];
  for (const path of candidates) {
    if (tried.includes(path)) continue;
    tried.push(path);
    const address = join(baseURL, path);
    await page.goto(address);
    const labelled = page.labelled ? await page.labelled(wanted, PROBE_MS) : await page.has(wanted, PROBE_MS);
    if (!labelled && !(page.labelled && await page.has(wanted, 0))) continue;
    const signs = await isSignIn(page, persona, wanted);
    const from = path === first && signs && page.beside ? { from: address } : {};
    if (labelled && signs) return { path, tried, ...from };
    later.push({ path, rank: labelled ? 0 : signs ? 1 : 2, ...from });
  }
  const best = later.sort((a, b) => a.rank - b.rank)[0];
  if (!best) return { path: null, tried };
  await page.goto(join(baseURL, best.path));
  await page.has(wanted, PROBE_MS);
  return { path: best.path, tried, ...(best.from ? { from: best.from } : {}) };
}

function pathOf(url: string): string {
  return url.replace(/[?#].*$/, '').replace(/\/+$/, '');
}

/** watermark is the highest sequence the inbox holds right now.
 *
 * Read before the button is pressed, and it is the whole correctness of a
 * retry. `waitFor` deliberately looks at what already arrived before it waits,
 * because the message is usually captured before anybody starts waiting for
 * it. That is right for a message that need only exist, and wrong for one that
 * has to be NEW: a magic link is single use, so a second attempt that matches
 * the first attempt's message follows a token the first attempt already spent
 * and the application answers "This sign-in link is no longer valid."
 *
 * It was a race rather than a certainty, which is why it survived: whether the
 * fresh message had landed by the first poll decided it. Driving this
 * repository's own six workflows produced two that signed in and four that did
 * not, from one code path, in one run.
 *
 * A floor rather than a filter on time, because the sequence is the only thing
 * that orders two messages captured in the same millisecond.
 */
async function watermark(inbox: InboxSource, floor: number): Promise<number> {
  try {
    const messages = await inbox.list(200);
    return messages.reduce((highest, m) => (m.seq > highest ? m.seq : highest), floor);
  } catch {
    // An inbox that cannot be read here cannot be read a moment later either,
    // and waitFor says so far better than this could. Carrying on with the
    // caller's floor keeps the diagnosis in the one place that has it.
    return floor;
  }
}

/** signIn drives one persona through its strategy. */
export async function signIn(
  page: Page,
  persona: Persona,
  options: {
    readonly baseURL: string;
    readonly signInPath?: string;
    readonly onForm?: (address: string) => void;
    readonly inbox?: InboxSource;
    readonly timeoutMs?: number;
    readonly after?: number;
    /** now overrides the clock, so a test can pin down a TOTP window instead
     *  of being flaky once every thirty seconds. */
    readonly now?: () => number;
  },
): Promise<LoginResult> {
  const timeoutMs = options.timeoutMs ?? 30_000;
  if (persona.login === 'none') {
    // The environment provides the session rather than the agent typing
    // credentials, so there is no form to drive and the workflow starts where
    // it starts.
    return { ok: true, blocked: false, detail: 'This persona does not sign in through a form.' };
  }
  if (persona.login === 'session') {
    if (!options.inbox) {
      return {
        ok: false,
        blocked: true,
        detail: `The persona ${persona.name} signs in with a session the environment makes, and nothing is available to make it.`,
      };
    }
    if (!options.inbox.session) {
      return {
        ok: false,
        blocked: true,
        detail: `The persona ${persona.name} signs in with a session the environment makes, and nothing is available to make it.`,
      };
    }
    if (!page.installSession) {
      return {
        ok: false,
        blocked: true,
        detail: 'This browser cannot install a session.',
      };
    }
    let bundle: SessionBundle;
    try {
      bundle = await options.inbox.session(persona.name);
    } catch (err) {
      const detail = err instanceof EngineOutputError || err instanceof InboxTimeout
        ? err.message
        : `The environment could not make the sign in for ${persona.name}.`;
      return {
        ok: false,
        blocked: true,
        detail,
      };
    }
    try {
      await page.installSession(bundle, options.baseURL);
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      return {
        ok: false,
        blocked: true,
        detail: `Installing the session for ${persona.name} failed: ${message}`,
      };
    }
    return {
      ok: true,
      blocked: false,
      detail: `A session was installed for ${persona.name} (${bundle.storage}), made from a code the environment minted. The application's own sign in page was not used.`,
      secrets: sessionSecrets(bundle.items),
    };
  }

  // An sms code is asked for by number and everything else by address, so the
  // field that says "this is the sign-in form" differs by strategy.
  const wanted = persona.login === 'sms_code' ? FIELD.phone : FIELD.email;
  // The persona's own path outranks the workflow's, because the persona knows
  // where its form is and the workflow only knows where it is going.
  const found = await openSignIn(
    page, options.baseURL, persona.signInPath ?? options.signInPath, wanted, persona,
  );
  if (found.path === null) {
    // The environment's problem rather than the change's, and named by path
    // rather than by regex. A run that says which addresses were tried is one
    // somebody can fix; a run that says `locator.fill: Timeout 10000ms` is one
    // somebody reruns.
    return {
      ok: false, blocked: true, formless: true,
      detail:
        `No sign-in form was found for ${persona.name}. Tried ${found.tried.join(', ')} ` +
        `on ${options.baseURL}, and none of them showed a field labelled for an ` +
        `${persona.login === 'sms_code' ? 'phone number' : 'email address'}.`,
    };
  }

  options.onForm?.(join(options.baseURL, found.path));
  options.onForm?.(page.url());
  const door = pathOf(page.url());
  // The persona's own path was opened first where it has one, so the page the workflow
  // begins on was not looked at. It can still send us back to the form afterwards.
  const own = persona.signInPath !== undefined;
  const first = own ? options.signInPath && page.form && join(options.baseURL, options.signInPath) : found.from;
  // A workflow that begins on the sign-in page itself may be there to see a sign in
  // refused, so what a refusal looks like there is left to the words.
  // A usual address of a sign in that only leads on to it is that page as well.
  const itself = !!first && (pathOf(first) === door
    || SIGN_IN_PATHS.some((path) => path !== '/' && pathOf(join(options.baseURL, path)) === pathOf(first)));
  const start: Start | undefined = !first ? undefined : {
    address: first, seen: !own, tells: !itself,
    door, form: await page.form?.(wanted), text: page.form ? await page.text() : '',
  };
  switch (persona.login) {
    case 'password':
      return signInWithPassword(page, persona, timeoutMs, start, itself);
    case 'magic_link':
      return signInWithLink(page, persona, options.inbox, timeoutMs, options.after ?? 0, start, itself);
    case 'email_code':
      return signInWithCode(page, persona, options.inbox, timeoutMs, options.after ?? 0, start, itself);
    case 'sms_code':
      return signInWithCode(page, persona, options.inbox, timeoutMs, options.after ?? 0, start, itself);
    case 'totp':
      return signInWithTOTP(page, persona, timeoutMs, options.now, start, itself);
    default:
      return {
        ok: false, blocked: true,
        detail: `This persona uses ${persona.login}, which the runner does not know how to drive.`,
      };
  }
}

async function signInWithPassword(
  page: Page, persona: Persona, timeoutMs: number, start?: Start, itself = false,
): Promise<LoginResult> {
  if (!persona.password) {
    // The environment's problem, not the application's. A persona with no
    // password is a manifest that has not finished, and reporting it as a
    // failing test would point at the wrong file.
    return {
      ok: false, blocked: true,
      detail: `The persona ${persona.name} signs in with a password and has none set.`,
    };
  }
  await page.fill(FIELD.email, persona.email);
  await page.fill(FIELD.password, persona.password);
  const attempt = await about(page, FIELD.password, itself ? [] : [persona.email, persona.password]);
  await page.click(CONTROL.signIn);
  return settle(page, timeoutMs, persona, attempt, start);
}

async function signInWithLink(
  page: Page, persona: Persona, inbox: InboxSource | undefined,
  timeoutMs: number, after: number, start?: Start, itself = false,
): Promise<LoginResult> {
  if (!inbox) {
    return {
      ok: false, blocked: true,
      detail: `The persona ${persona.name} signs in by magic link, and no inbox is available to read it from.`,
    };
  }
  // Before the button, never after. A message already in the inbox is not the
  // answer to a request that has not been made yet.
  const floor = await watermark(inbox, after);
  await page.fill(FIELD.email, persona.email);
  await page.click(CONTROL.sendLink);
  const lost = lostAt(page, persona);
  if (lost) return lost;

  const want: Match = { to: persona.email, hasLink: true };
  let message: Message;
  try {
    if (inbox.issue) {
      message = await inbox.issue(persona.email, floor, timeoutMs);
    } else {
      message = await waitFor(inbox, want, { timeoutMs, after: floor });
    }
  } catch (err) {
    const detail = err instanceof EngineOutputError || err instanceof InboxTimeout
      ? err.message
      : `The environment could not make the sign in for ${persona.name}.`;
    return { ok: false, blocked: true, detail };
  }
  if (!message.link) {
    return {
      ok: false, blocked: true,
      detail: `The message to ${persona.email} carried no link to follow.`,
    };
  }
  const attempt = await about(page, undefined, []);
  try {
    await page.goto(message.link);
  } catch (err) {
    // Returned, not thrown. The browser's error names the whole address it
    // could not load, and an error that escaped here took the link out with it
    // and left its values behind: the caller scrubs a report with the secrets a
    // sign in hands back, and a sign in that threw handed back none. A link
    // whose token sits in its path then reached the report whenever the token
    // was not shaped like one.
    //
    // Blocked, as the same failure was when it was thrown. A link the browser
    // cannot load says where the application was told to send people, which is
    // usually its real hostname rather than this environment's, and that is
    // not evidence about the change.
    if (isNetworkChanged(err)) {
      return {
        ok: false, blocked: true, lost: true,
        detail: `Signing in as ${persona.name} was not finished. ${pageLost(String(err))}`,
        secrets: linkSecrets(message.link),
      };
    }
    return {
      ok: false, blocked: true,
      detail:
        `The sign in link sent to ${persona.email} could not be opened (${browserReason(err)}). ` +
        `The application writes that link, so check that the address it builds links from is ` +
        `this environment's.`,
      secrets: linkSecrets(message.link),
    };
  }
  const done = await settle(page, timeoutMs, persona, attempt, start);
  return { ...done, secrets: linkSecrets(message.link) };
}

/** browserReason says why the browser gave up, in the browser's own short
 *  words and nothing else from its error.
 *
 *  A browser error quotes what it was given: a failed navigation names the
 *  address, and a failed fill names the value. Only the two shapes that hold
 *  neither are taken from it, the network error code and the timeout, so the
 *  reason can be reported whatever the rest of the message carried. */
function browserReason(err: unknown): string {
  const message = err instanceof Error ? err.message : String(err);
  return /net::ERR_[A-Z0-9_]+/.exec(message)?.[0]
    ?? /Timeout \d+ms exceeded/.exec(message)?.[0]
    ?? 'the browser gave no reason';
}

async function signInWithCode(
  page: Page, persona: Persona, inbox: InboxSource | undefined,
  timeoutMs: number, after: number, start?: Start, itself = false,
): Promise<LoginResult> {
  if (!inbox) {
    return {
      ok: false, blocked: true,
      detail: `The persona ${persona.name} signs in with a code, and no inbox is available to read it from.`,
    };
  }

  // A text is addressed to a number and mail is addressed to an address, and
  // the inbox routes both by recipient. Waiting on the email address for an
  // sms code waits for a message that can never match, which reads as "the
  // code never arrived" and is really "we asked the wrong question".
  const recipient = persona.login === 'sms_code' ? persona.phone : persona.email;
  if (!recipient) {
    return {
      ok: false, blocked: true,
      detail: `The persona ${persona.name} signs in with an SMS code and has no phone number set.`,
    };
  }

  // Before the button, for the reason on watermark. A one time code is spent
  // the same way a link is.
  const floor = await watermark(inbox, after);
  await page.fill(persona.login === 'sms_code' ? FIELD.phone : FIELD.email, recipient);
  await page.click(CONTROL.sendLink);
  const lost = lostAt(page, persona);
  if (lost) return lost;

  let message: Message;
  try {
    if (inbox.issue) {
      message = await inbox.issue(recipient, floor, timeoutMs);
    } else {
      message = await waitFor(inbox, { to: recipient, hasCode: true }, { timeoutMs, after: floor });
    }
  } catch (err) {
    const detail = err instanceof EngineOutputError || err instanceof InboxTimeout
      ? err.message
      : `The environment could not make the sign in for ${persona.name}.`;
    return { ok: false, blocked: true, detail };
  }
  if (!message.code) {
    return {
      ok: false, blocked: true,
      detail: `The message to ${recipient} carried no code to enter.`,
    };
  }
  const minted = [message.code];
  try {
    await page.fill(FIELD.code, message.code);
  } catch {
    return {
      ok: false,
      blocked: true,
      detail: `The page never showed a field for the code after the request to send one. The application's own request to send the code probably failed (on a Supabase branch the auth mailer cannot send mail). Use login: session for this persona, which signs in without the page's code step, or give the branch a working mailer.`,
      secrets: minted,
    };
  }
  const attempt = await about(page, FIELD.code, itself ? [] : [message.code]);
  await page.click(CONTROL.signIn);
  return { ...(await settle(page, timeoutMs, persona, attempt, start)), secrets: minted };
}

/** lostCodes is, by secret, the window of the last code whose answer was lost. */
const lostCodes = new Map<string, number>();

async function signInWithTOTP(
  page: Page, persona: Persona, timeoutMs: number, now?: () => number, start?: Start, itself = false,
): Promise<LoginResult> {
  if (!persona.totpSecret) {
    // The environment's problem, not the application's. A persona that signs
    // in with a second factor and has no secret enrolled is an environment
    // that has not finished.
    return {
      ok: false, blocked: true,
      detail: `The persona ${persona.name} signs in with a one time code and has no secret enrolled.`,
    };
  }
  if (!persona.password) {
    return {
      ok: false, blocked: true,
      detail: `The persona ${persona.name} signs in with a password and a one time code, and has no password set.`,
    };
  }

  // A second factor usually comes after the password: credentials, then the
  // challenge. Some applications ask for all three on one page, and there the
  // code goes in with the rest, because the form cannot be sent without it.
  await page.fill(FIELD.email, persona.email);
  await page.fill(FIELD.password, persona.password);
  if (page.beside && asksForAll(await page.text()) && await page.has(FIELD.code, 0)) {
    return finishWithCode(page, persona, timeoutMs, now ?? Date.now, start, itself);
  }
  const attempt = await about(page, FIELD.password, itself ? [] : [persona.email, persona.password]);
  await page.click(CONTROL.signIn);

  // The challenge field is what says the password was accepted. Waiting for
  // either it or a refusal distinguishes "wrong password" from "no second
  // factor was asked for", which are different bugs.
  const answer = await watch(page, timeoutMs, attempt, [...CHALLENGED, ...STILL_OUT, ...SIGNED_IN]);
  const lost = lostAt(page, persona);
  if (lost) return lost;
  if (answer.status !== undefined) return refusedWith(persona, answer.status);
  const asked = answer.word;
  // Before the form is looked at, because most applications refuse on the form itself.
  if (asked && STILL_OUT.some((p) => p.source === asked.source)) {
    return {
      ok: false, blocked: false,
      detail: `Signing in as ${persona.name} was refused by the application.`,
    };
  }
  // A form that is still there has asked for nothing yet, unless it asks for a code.
  if (asked === undefined || (answer.stayed && !CHALLENGED.includes(asked))) {
    return {
      ok: false, blocked: false,
      detail:
        `After entering the password for ${persona.name}, the page asked for no code and showed ` +
        `no error. The last address was ${page.url()}.`,
    };
  }
  if (SIGNED_IN.some((p) => p.source === asked.source)) {
    // Signed in without being challenged. The application did not enforce the
    // second factor, and that is worth reporting as a finding rather than
    // quietly passing, because "mfa: true" in the manifest says it should
    // have been asked for.
    return {
      ok: false, blocked: false,
      detail:
        `${persona.name} has a second factor enrolled and the application signed them in ` +
        `without asking for it.`,
    };
  }

  return finishWithCode(page, persona, timeoutMs, now ?? Date.now, start, itself);
}

/** finishWithCode types the persona's code, sends it, and says how that went. */
async function finishWithCode(
  page: Page, persona: Persona, timeoutMs: number, clock: () => number, start: Start | undefined, itself: boolean,
): Promise<LoginResult> {
  // The code of a sign in that was lost may have arrived, and an application takes each
  // code once. The next window has a new one.
  const spent = lostCodes.get(persona.totpSecret!);
  if (spent !== undefined && Math.floor(clock() / 1000 / PERIOD) === spent) {
    await new Promise((resolve) => setTimeout(resolve, (PERIOD - secondsIntoWindow(clock())) * 1000));
  }
  // A code produced at the very end of a window is one the application may
  // reject by the time it is typed. Waiting out the last two seconds is much
  // cheaper than a failed sign in that reads as a real bug.
  const remaining = PERIOD - secondsIntoWindow(clock());
  if (remaining <= 2) {
    await new Promise((resolve) => setTimeout(resolve, (remaining + 1) * 1000));
  }

  const at = clock();
  let code: string;
  try {
    code = totpCode(persona.totpSecret!, at);
  } catch (err) {
    return {
      ok: false, blocked: true,
      detail: `The secret enrolled for ${persona.name} is not usable: ` +
        (err instanceof Error ? err.message : String(err)),
    };
  }

  try {
    await page.fill(FIELD.code, code);
  } catch (err) {
    // Returned with the code, for the reason the magic link's failure is: the
    // browser's error for a field it found and could not type into quotes the
    // value, and a throw left the caller without the code to scrub it by.
    return {
      ok: false, blocked: true,
      detail:
        `The page asked ${persona.name} for a one time code and showed no field the code could ` +
        `be typed into (${browserReason(err)}). Label the field as a code, or check that it is ` +
        `not disabled when the challenge appears.`,
      secrets: [code],
    };
  }
  const attempt = await about(page, FIELD.code, itself ? [] : [code]);
  await page.click(CONTROL.signIn);
  const done = await settle(page, timeoutMs, persona, attempt, start);
  if (done.lost) lostCodes.set(persona.totpSecret!, Math.floor(at / 1000 / PERIOD));
  return { ...done, secrets: [code] };
}

/** asksForAll is whether a sign-in page wants the one time code as well. The
 *  field alone does not say so: a company and a promotion have codes too. */
function asksForAll(text: string): boolean {
  return text.split('\n').map((line) => line.replace(/[\s*:]+$/, '').trim())
    .some((line) => FIELD.code.test(line)
      // A label in a page's own words: short, and naming a code of this kind.
      || (line.length <= LABEL_CHARS && /(?<![a-z])(code|otp)(?![a-z])/i.test(line) && CHALLENGED.some((word) => word.test(line))));
}

/** How long a line can be and still be the label of a field. */
const LABEL_CHARS = 48;

/** lostAt is the answer of a sign in whose last page this machine lost, and undefined
 *  for every other page, a failed one included. */
function lostAt(page: Page, persona: Persona): LoginResult | undefined {
  const error = page.lost?.();
  if (error === undefined) return undefined;
  return { ok: false, blocked: true, lost: true, detail: `Signing in as ${persona.name} was not finished. ${pageLost(error)}` };
}

/** An attempt: the form it was made from, and the page just before the press. */
interface Attempt {
  readonly field: RegExp | undefined;
  readonly form: string | undefined;
  readonly held: () => Promise<boolean>;
  readonly before: string;
  /** coded is whether the page had a field for a code already. */
  readonly coded: boolean;
  readonly answer: Answered | undefined;
}

/** about describes the attempt that is about to be made with that field. `values` is
 *  what its request carries, and empty when its status is not to be judged. */
async function about(page: Page, field: RegExp | undefined, values: readonly string[]): Promise<Attempt> {
  return {
    field, form: field && await page.form?.(field), before: await page.text(),
    coded: page.form !== undefined && await page.has(FIELD.code, 0),
    held: (field && await page.hold?.(field)) ?? (async () => false),
    answer: values.length > 0 ? page.answerTo?.(values) : undefined,
  };
}

function linesOf(text: string): string[] {
  return text.split('\n').map((line) => line.trim()).filter((line) => line !== '');
}

/** isStillThere is whether the form the attempt was made from can be seen: the same
 *  field, or the same form drawn again. A form behind the sign in can ask for an
 *  address and a password too, and is another one. */
async function isStillThere(page: Page, attempt: Attempt): Promise<boolean> {
  if (attempt.field === undefined) return false;
  if (await attempt.held()) return true;
  return attempt.form !== undefined && await page.form!(attempt.field) === attempt.form;
}

/** cameIn is whether the page after the press shows somebody who is signed in, so that no
 *  form can say otherwise: it has a word of a page behind the sign in that was not there
 *  before. "Account" is too weak for that, a locked one is an account too. */
function cameIn(text: string, before: string, start: Start): boolean {
  return SIGNED_IN.some((word) => !word.test('account') && word.test(text) && !word.test(before) && !word.test(start.text));
}

/** standsAnyway is whether a page has the form in its header or in a drawer, where it says
 *  nothing about who is there: the page is at another address than the one it was on, or
 *  has a new word. */
function standsAnyway(page: Page, text: string, before: string, start: Start): boolean {
  return pathOf(page.url()) !== start.door
    || SIGNED_IN.some((word) => word.test(text) && !word.test(before) && !word.test(start.text));
}

/** What the page said after the press. */
interface Answer {
  /** status is what the server refused the sign in with, while its form stayed. */
  readonly status?: number;
  /** word is the first of the known words that the page has. */
  readonly word?: RegExp;
  /** stayed is that the form was still there at the end. */
  readonly stayed?: boolean;
}

/** How often the page is looked at while it makes up its mind. */
const LOOK_MS = 250;
/** How long a form has to stay before it is one that did not go away. An application
 *  that draws itself can show it for some seconds until it knows who is there. */
const STAYS_MS = 10_000;
/** How long the press is given to send its request. */
const SENT_MS = 750;
/** How long a page without the form and without a known word is left alone. The step
 *  between two pages can take some seconds and says nothing that is known. */
const QUIET_MS = 8_000;

/** watch looks at the page after the press until it says how the attempt went.
 *
 * The words decide. A message beside the form is not a refusal by itself: it can be
 * about an offer, a trial or anything else. What refuses is the server's own no to the
 * request that carried the sign in, with the form still there after a real wait. */
async function watch(
  page: Page, timeoutMs: number, attempt: Attempt, words: readonly RegExp[], start?: Start,
): Promise<Answer> {
  if (!page.form) {
    const word = await page.waitForAny(words, timeoutMs);
    return word ? { word } : {};
  }
  const began = Date.now();
  const deadline = began + timeoutMs;
  let since = began;
  let was = '';
  try {
    for (;;) {
      const here = await isStillThere(page, attempt);
      const text = await page.text();
      if (page.lost?.() !== undefined) return {};
      const late = Date.now() >= deadline;
      const sent = attempt.answer?.look();
      const no = sent?.status !== undefined && sent.status >= 400 && sent.status < 500 ? sent.status : undefined;
      // For a form its staying counts, from the answer on. For any other page, that
      // nothing changes on it.
      const now = here ? `form ${sent?.status}` : `${page.url()} ${text}`;
      if (now !== was) since = Date.now();
      was = now;
      const waited = Date.now() - since;
      let word = words.find((pattern) => pattern.test(text));
      if (!here) {
        if (word) return { word };
        if (late || (start?.seen && text.trim() !== '' && waited >= QUIET_MS)) return {};
      } else {
        // A code that is asked for under the password, on the same form.
        const asked = words.find((pattern) => CHALLENGED.includes(pattern) && pattern.test(text));
        if (asked && !attempt.coded && attempt.field !== FIELD.code && await page.has(FIELD.code, 0)) return { word: asked, stayed: true };
        if (asked && !late) word = undefined;
        if (no !== undefined) {
          if (waited >= STAYS_MS || late) return { status: no };
        } else if (late || (start?.tells && sent?.status !== undefined && waited >= STAYS_MS) || (word && (sent === undefined || sent.status !== undefined) && Date.now() - began >= SENT_MS
          // Leaving the page would end a sign in that is still at work.
          && (!start?.tells || waited >= STAYS_MS || standsAnyway(page, text, attempt.before, start)))) {
          return { ...(word ? { word } : {}), stayed: true };
        }
      }
      await new Promise((resolve) => setTimeout(resolve, LOOK_MS));
    }
  } finally {
    attempt.answer?.stop();
  }
}

/** opensNow goes back to the page the workflow begins on, and answers whether it leads to
 *  the form of the sign in again, or opens without one. */
async function opensNow(page: Page, persona: Persona, start: Start): Promise<'back' | 'open' | undefined> {
  await page.goto(start.address);
  const wanted = persona.login === 'sms_code' ? FIELD.phone : FIELD.email;
  const deadline = Date.now() + STAYS_MS;
  let free = 0;
  for (;;) {
    if (page.lost?.() !== undefined) return undefined;
    // Another form, or the same at another address, is not the one we came from.
    const back = start.form !== undefined && pathOf(page.url()) === start.door && await page.form!(wanted) === start.form;
    // Twice, because a page that is still being drawn shows its header before its form.
    // One that says it is loading may still be finding out who is there.
    const text = await page.text();
    const loads = saysLoading(text);
    free = back || loads || text.trim() === '' ? 0 : free + 1;
    const late = Date.now() >= deadline;
    // A page that has more on it than that is open, also when one part never comes.
    if (free >= 3 || (late && !back && loads && !linesOf(text).every((line) => saysLoading(line)))) {
      return await page.beside!(wanted, CONTROL.signIn) || await page.beside!(wanted, CONTROL.sendLink)
        || (page.document?.()?.status ?? 200) >= 400 ? undefined : 'open';
    }
    if (late) return back ? 'back' : undefined;
    await new Promise((resolve) => setTimeout(resolve, LOOK_MS));
  }
}

/** settle waits for the page to say whether it worked.
 *
 * It waits for either outcome rather than for a fixed time, so a fast sign in
 * is fast and a slow one is not cut off. A timeout with neither outcome is
 * reported as its own thing, because "the page never said" is a different
 * problem from "the password was wrong".
 *
 * Where the page the workflow begins on asked for the sign in, that page has the
 * last word: one that asks again has not let anybody in, and one that does not has.
 */
async function settle(
  page: Page, timeoutMs: number, persona: Persona, attempt: Attempt, start: Start | undefined,
): Promise<LoginResult> {
  const answer = await watch(page, timeoutMs, attempt, [...SIGNED_IN, ...STILL_OUT], start);
  const lost = lostAt(page, persona);
  if (lost) return lost;
  if (answer.status !== undefined) return refusedWith(persona, answer.status);
  if (answer.word && STILL_OUT.includes(answer.word)) {
    return {
      ok: false, blocked: false,
      detail: `Signing in as ${persona.name} was refused by the application.`,
    };
  }
  const address = page.url();
  const text = linesOf(await page.text()).join('\n');
  // Signed in on the very page the workflow begins on, there is nothing to ask it.
  const there = start !== undefined && pathOf(address) === pathOf(start.address);
  const wanted = persona.login === 'sms_code' ? FIELD.phone : FIELD.email;
  const anyway = start !== undefined && answer.word !== undefined && (cameIn(text, attempt.before, start)
    || (start.form !== undefined && await page.form!(wanted) === start.form && standsAnyway(page, text, attempt.before, start)));
  if (start && !anyway && (answer.word ? start.tells && (!there || answer.stayed) : start.seen)) {
    const now = await opensNow(page, persona, start);
    const gone = lostAt(page, persona);
    if (gone) return gone;
    if (now === 'back' && start.tells) {
      return {
        ok: false, blocked: false,
        detail: `Signing in as ${persona.name} did not let anybody in: ${pathname(start.address)} still asks for the sign in.`,
      };
    }
    // Some applications answer every address with the same page, as while an account
    // waits for somebody to let it in.
    const same = !there && linesOf(await page.text()).join('\n') === text;
    if (!answer.word && now === 'open' && !same && pathOf(page.url()) === pathOf(start.address)) {
      return {
        ok: true, blocked: false,
        detail: `Signed in as ${persona.name}. No page said so, and ${pathname(start.address)} no longer asks for the sign in.`,
      };
    }
  }
  if (!answer.word) {
    return {
      ok: false, blocked: false,
      detail:
        `After signing in as ${persona.name}, the page showed neither a signed in state nor an ` +
        `error. The last address was ${address}.`,
    };
  }
  return {
    ok: true, blocked: false,
    detail: `Signed in as ${persona.name}.${answer.stayed ? ' The sign-in form was still there afterwards, so look at whether this is right.' : ''}`,
  };
}

function refusedWith(persona: Persona, status: number): LoginResult {
  return {
    ok: false, blocked: false,
    detail: `Signing in as ${persona.name} was refused by the application. The server answered ${status}, and the sign-in form is still there.`,
  };
}

function pathname(address: string): string {
  try { return new URL(address).pathname; } catch { return address; }
}

function join(base: string, path: string): string {
  if (/^https?:\/\//.test(path)) return path;
  return base.replace(/\/+$/, '') + '/' + path.replace(/^\/+/, '');
}
