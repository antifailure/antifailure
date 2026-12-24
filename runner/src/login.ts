// Signing in is where most agent runs die, and the reason is that every
// application does it differently while claiming to do it the same way.
//
// The four strategies below are the ones that actually exist. What they share
// is that none of them guesses at a selector: the page is found by its
// accessible name, the way a person finds it, so a workflow keeps working when
// somebody changes a class name and stops working when somebody removes the
// label a screen reader depends on. That second case is a bug worth failing on.

import { sessionSecrets } from './sessionsecrets.ts';
import type { Message, InboxSource, Match, SessionBundle } from './inbox.ts';
import { waitFor, EngineOutputError, InboxTimeout } from './inbox.ts';
import { cut } from './fields.ts';
import { totpCode, secondsIntoWindow, PERIOD } from './totp.ts';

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
  fill(field: RegExp, value: string): Promise<void>;
  /** check chooses the checkbox or radio with that accessible name. A
   *  browser refuses to type into either, so this is not `fill` with a
   *  different value. */
  check(field: RegExp): Promise<void>;
  /** has answers whether that field is on the page right now, without
   *  throwing. It is what lets the sign-in path be searched rather than
   *  assumed: a fill against the wrong page costs ten seconds and reports a
   *  regex, and this costs the caller's own budget and reports a path. */
  has(field: RegExp, timeoutMs: number): Promise<boolean>;
  /** beside answers whether the form that field is in has a button with that
   *  name, right now. It is what tells a sign-in form that asks for an address
   *  from the newsletter box that asks for one too. Optional: a page that
   *  cannot say is taken at `has`'s word. */
  beside?(field: RegExp, control: RegExp): Promise<boolean>;
  /** click presses the control whose accessible name matches. */
  click(control: RegExp): Promise<void>;
  /** waitForAny resolves with the first pattern that appears, or null on a
   *  timeout. Returning null rather than throwing is what lets the caller say
   *  which of several possible outcomes happened. */
  waitForAny(patterns: readonly RegExp[], timeoutMs: number): Promise<RegExp | null>;
  /** text returns the page's visible text, for the assertions. */
  text(): Promise<string>;
  /** document is the last document the server sent for this page, and what it
   *  answered. The same object until another one is loaded, which is how a
   *  caller tells the answer to its own press from the answer before it.
   *  Optional, as `beside` is. */
  document?(): Landed | undefined;
  url(): string;
  /** Puts a signed in session into the browser's own storage, the way the
   *  application's auth library would have, without using the sign in page. */
  installSession?(bundle: SessionBundle, baseURL: string): Promise<void>;
}

/** A document the server sent, and the status it sent it with. */
export interface Landed {
  readonly url: string;
  readonly status: number;
}

/** What a sign in attempt produced. */
export interface LoginResult {
  readonly ok: boolean;
  /** blocked marks a failure the environment owes rather than the application:
   *  a code that never arrived, a persona with no password. Charging those to
   *  the application is how people learn to ignore the results. */
  readonly blocked: boolean;
  readonly detail: string;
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

/** What only a page with a session offers. A page that lets somebody sign out
 *  has them signed in, whatever else is on it. */
const SESSION = [/sign out/i, /log out/i];
const SIGNED_IN = [
  ...SESSION, /dashboard/i, /account/i, /settings/i, /welcome back/i,
];
const STILL_OUT = [
  /invalid|incorrect|wrong password/i, /try again/i, /couldn.t sign you in/i,
];

/** A refusal that says what it refused.
 *
 *  Kept apart from STILL_OUT because these outrank the weaker signed-in words
 *  and those do not. "We couldn't find an account with that email" and "This
 *  link has expired. Create an account" both say "account", and neither is a
 *  sign in. "Try again" on its own is on plenty of dashboards. */
const REFUSED = [
  /(log|sign)[ -]?(in|on)( has| was)? failed|authentication (has )?failed|access (is |was )?denied/i,
  /(do|does)(n.t| not) have (the )?(permission|access)/i,
  /you (have been|are|were|.re|.ve been) (temporarily )?locked out/i,
  /(invalid|incorrect|wrong) (e.?mail|user|password|passcode|credentials|log.?in|sign.?in|link|code|token)/i,
  /(couldn.t|could not|can.t|cannot|unable to) (sign|log) you in/i,
  /(couldn.t|could not|can.t|cannot|didn.t|did not) (find|recogni[sz]e) (an?|any|that|this|your) (account|user|e.?mail)/i,
  /no (account|user) (found|exists|matches|with)/i,
  /too many ([\w-]+ ){0,3}(attempts|tries|requests)/i,
  /(your|this|that|the|user) account (is|was|has been) (\w+ )?(locked|disabled|suspended|deactivated|blocked)/i,
];

/** Refusals that are as often about something else.
 *
 *  A link that has expired is the answer to a sign in on a page that says
 *  little more, and a row in a table on a page somebody works on: "Deploy key:
 *  token expired", "3 invoices do not match their orders". */
const REFUSED_OR_DATA = [
  /(link|code|token|password|session)( is| has| was)?( been| already)* (no longer valid|not valid|invalid|incorrect|expired|used)/i,
  /(do|does)(n.t| not) match/i,
];
const ANY_REFUSAL = [...REFUSED, ...REFUSED_OR_DATA];

/** What the pages behind a sign in have around them. Not "account", which an
 *  expired link offers to create. */
const WORKED_ON = /dashboard|settings/i;

/** What a page that wants somebody to sign in says. Not "Last login today" and
 *  not "Login history", which are on the pages behind it. */
const OFFERS_SIGN_IN = /(?<![a-z])(?<!(last|latest|previous|recent|first|failed|new|your)[ -])(sign|log)[ -]?in(?![a-z])(?![ -](history|activity|attempts?|settings|methods?|events?|alerts?|page|screen|form|button|name|id|failed|failures?|from|at|today|yesterday|on)(?![a-z]))(?! ?:)/i;

/** A refusal nobody could mean about anything else, wherever it stands. */
const SHUT_OUT = [
  /you (have been|are|were|.re|.ve been) (temporarily )?locked out/i,
  /your account (is|was|has been) (\w+ )?(locked|disabled|suspended|deactivated|blocked)/i,
  /(sign|log) you in/i,
];

/** apart is what a page says beside a refusal and beside being busy. "We
 *  couldn't find an account" and "Checking your account" both say "account",
 *  and neither is what a page behind the sign in says of itself. */
function apart(text: string): string {
  return text.split('\n').filter((line) => {
    if (ANY_REFUSAL.some((word) => word.test(line)) || OFFERS_ACCOUNT.test(line)) return false;
    // "Checking your account" is busy. "Checking Savings Account" is a menu.
    const left = line.replace(STARTS_BUSY, '');
    return left === line || (!/^\W*(your|the) /i.test(left) && SIGNED_IN.some((word) => word.test(left)));
  }).join('\n');
}

/** An account that is still to be made. */
const OFFERS_ACCOUNT = /(create|open|have|need|get|request|register)( ?n.t| not)?( yet)?( for)?( an?| your)?( new| free)? account|sign ?up/i;

/** A refusal that is about whoever is signing in, and not about something on
 *  the page: their account, their password, what they typed. */
const ADDRESSED = [
  /^\W*((log|sign)[ -]?(in|on)|authentication|access)( has| was| is)? (failed|denied)/i,
  /you (do|did)(n.t| not) have/i,
  /(find|recogni[sz]e) (an?|any|that|this|your) (account|user|e.?mail)|no (account|user) (found|exists|matches|with)/i,
  /you (have been|are|were|.re|.ve been) (temporarily )?locked out/i,
  /your ([\w-]+ )?(account|password|passcode|credentials|e.?mail|log.?in|session)/i,
  /(sign|log) you in/i,
  /(e.?mail|user.?name|user|login)( address)? ?(or|and|\/|&) ?(password|passcode)/i,
  /(invalid|incorrect|wrong) (password|passcode|credentials|log.?in|sign.?in)/i,
  /(details|credentials|password)( you entered)? (do|does|did)(n.t| not) match|match (our|any) records/i,
];

/** What refuses the link or the code somebody was sent. */
const LINK_REFUSED = /(link|code)( is| has| was)?( been| already)* (no longer valid|not valid|invalid|incorrect|expired|used)/i;

function byLink(attempt: Attempt): boolean {
  return attempt.field === FIELD.email || attempt.field === FIELD.phone;
}

/** isTheirs is whether one of these refusals is about whoever is signing in. */
function isTheirs(text: string, refusals: readonly RegExp[]): boolean {
  return text.split('\n').some((line) =>
    refusals.some((word) => word.test(line)) && ADDRESSED.some((word) => word.test(line)));
}

/** An address that is about signing in, whatever is on it. */
const ABOUT_SIGN_IN = /(log|sign)[-_]?(in|on)|auth|sso|error|verify|callback|expired|denied|forbidden|unauthori[sz]ed/i;

/** What a page says while it is still finding out. */
const BUSY = /(checking|verifying|loading|processing|redirecting|authenticating|connecting|signing (you )?in|logging (you )?in|just a (moment|second)|one moment|please wait|hang on)|(bitte warten|einen moment|wird geladen|wird geprüft|weiterleitung|veuillez patienter|chargement|un momento|cargando|carregando|aguarde|caricamento|attendere|読み込み中|お待ちください|加载中|请稍候|로딩|загрузка|подождите)/iu;
const STARTS_BUSY = new RegExp(`^[^\\p{L}]*(${BUSY.source})`, 'iu');

/** A page somebody works on says more than that it is busy. */
const BUSY_CHARS = 240;

function isBusy(text: string): boolean {
  return text.trim().length <= BUSY_CHARS && BUSY.test(text);
}

/** newSince keeps the patterns that did not already match the page before
 *  the sign in was submitted.
 *
 *  Words like "account" and "settings" are on most sign in pages: "Create an
 *  account", "Don't have an account? Sign up". The outcome was read by polling
 *  the page text from the moment the button was pressed, signed in patterns
 *  first, so a page still showing its own sign in form, or showing "Invalid
 *  email or password" beside "Don't have an account?", read as signed in. The
 *  workflow then ran signed out and its failures were charged to the
 *  application. Only what the page says after the attempt and did not say
 *  before it is evidence of how the attempt went. */
function newSince(patterns: readonly RegExp[], before: string): RegExp[] {
  return patterns.filter((p) => !p.test(before));
}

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
  /enter (the |your |a )?code/i, /\d.digit code/i, /security code/i,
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

/** How long the rest of a form gets once its first field is on the page. The
 *  two are rendered together, so this is slack and not a wait. */
const REST_MS = 300;

/** isSignIn says whether the form around the field that was found is one a
 *  persona signs in with.
 *
 * A field for an address is not enough to go by. The newsletter box in a
 * footer asks for one as well, a workflow that starts on the home page meets it
 * before any sign-in page is tried, and an address typed there goes to a
 * mailing list. The password beside it settles it, and so does a button that
 * carries a sign in on, which is all there is to see on a page that asks for
 * the address first or that sends a link. */
async function isSignIn(page: Page, persona: Persona, wanted: RegExp): Promise<boolean> {
  const byPassword = persona.login === 'password' || persona.login === 'totp';
  if (byPassword && await page.has(FIELD.password, REST_MS)) return true;
  if (!page.beside) return true;
  return page.beside(wanted, byPassword ? CONTROL.signIn : CONTROL.sendLink);
}

/**
 * Navigate to wherever this application's sign-in form actually is, and say
 * whether one was found.
 *
 * The page is left on the candidate that answered, so the caller fills the
 * form it just found rather than navigating again.
 *
 * A page with the field and nothing else that says "sign in" is kept for last
 * rather than refused: a form nobody here has thought of is still worth trying
 * once every likelier page has been looked at.
 */
async function openSignIn(
  page: Page, baseURL: string, first: string | undefined, wanted: RegExp, persona: Persona,
): Promise<{ readonly path: string | null; readonly tried: readonly string[] }> {
  const tried: string[] = [];
  let unlikely: string | null = null;
  const candidates = first ? [first, ...SIGN_IN_PATHS] : [...SIGN_IN_PATHS];
  for (const path of candidates) {
    if (tried.includes(path)) continue;
    tried.push(path);
    await page.goto(join(baseURL, path));
    if (!(await page.has(wanted, PROBE_MS))) continue;
    if (await isSignIn(page, persona, wanted)) return { path, tried };
    unlikely ??= path;
  }
  if (unlikely !== null) {
    await page.goto(join(baseURL, unlikely));
    await page.has(wanted, PROBE_MS);
  }
  return { path: unlikely, tried };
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
      ok: false, blocked: true,
      detail:
        `No sign-in form was found for ${persona.name}. Tried ${found.tried.join(', ')} ` +
        `on ${options.baseURL}, and none of them showed a field labelled for an ` +
        `${persona.login === 'sms_code' ? 'phone number' : 'email address'}.`,
    };
  }

  switch (persona.login) {
    case 'password':
      return signInWithPassword(page, persona, timeoutMs);
    case 'magic_link':
      return signInWithLink(page, persona, options.inbox, timeoutMs, options.after ?? 0);
    case 'email_code':
      return signInWithCode(page, persona, options.inbox, timeoutMs, options.after ?? 0);
    case 'sms_code':
      return signInWithCode(page, persona, options.inbox, timeoutMs, options.after ?? 0);
    case 'totp':
      return signInWithTOTP(page, persona, timeoutMs, options.now);
    default:
      return {
        ok: false, blocked: true,
        detail: `This persona uses ${persona.login}, which the runner does not know how to drive.`,
      };
  }
}

async function signInWithPassword(
  page: Page, persona: Persona, timeoutMs: number,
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
  const attempt = await about(page, persona, FIELD.password, CONTROL.signIn, [FIELD.email]);
  await page.click(CONTROL.signIn);
  return settle(page, timeoutMs, persona, attempt);
}

async function signInWithLink(
  page: Page, persona: Persona, inbox: InboxSource | undefined,
  timeoutMs: number, after: number,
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
  const attempt = await about(page, persona, FIELD.email, CONTROL.sendLink);
  attempt.known.push(...linkSecrets(message.link));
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
    return {
      ok: false, blocked: true,
      detail:
        `The sign in link sent to ${persona.email} could not be opened (${browserReason(err)}). ` +
        `The application writes that link, so check that the address it builds links from is ` +
        `this environment's.`,
      secrets: linkSecrets(message.link),
    };
  }
  const done = await settle(page, timeoutMs, persona, attempt);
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
  timeoutMs: number, after: number,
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
  const attempt = await about(page, persona, FIELD.code, CONTROL.signIn);
  attempt.known.push(message.code);
  await page.click(CONTROL.signIn);
  return { ...(await settle(page, timeoutMs, persona, attempt)), secrets: minted };
}

async function signInWithTOTP(
  page: Page, persona: Persona, timeoutMs: number, now?: () => number,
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
  const clock = now ?? Date.now;
  if (page.beside && asksForAll(await page.text()) && await page.has(FIELD.code, 0)) {
    const typed = await typeCode(page, persona, clock);
    if (typeof typed !== 'string') return typed;
    const attempt = await about(page, persona, FIELD.code, CONTROL.signIn);
    attempt.known.push(typed);
    await page.click(CONTROL.signIn);
    return { ...(await settle(page, timeoutMs, persona, attempt)), secrets: [typed] };
  }
  const attempt = await about(page, persona, FIELD.password, CONTROL.signIn, [FIELD.email]);
  await page.click(CONTROL.signIn);

  // The challenge is what says the password was accepted. Waiting for either it
  // or a refusal distinguishes "wrong password" from "no second factor was
  // asked for", which are different bugs.
  const answer = await watch(page, timeoutMs, attempt, true);
  switch (answer.kind) {
    case 'asked':
      break;
    case 'refused':
    case 'failed':
      return concluded(answer, page, persona);
    case 'in':
      if (answer.said) {
        // Signed in without being challenged. The application did not enforce
        // the second factor, and that is worth reporting as a finding rather
        // than quietly passing, because "mfa: true" in the manifest says it
        // should have been asked for.
        return {
          ok: false, blocked: false,
          detail:
            `${persona.name} has a second factor enrolled and the application signed them in ` +
            `without asking for it.`,
        };
      }
      // falls through
    case 'silent':
      return {
        ok: false, blocked: false,
        detail:
          `After entering the password for ${persona.name}, the page asked for no code and showed ` +
          `no error. The last address was ${page.url()}.`,
      };
  }

  const typed = await typeCode(page, persona, clock);
  if (typeof typed !== 'string') return typed;
  const second = await about(page, persona, FIELD.code, CONTROL.signIn);
  second.known.push(typed);
  await page.click(CONTROL.signIn);
  return { ...(await settle(page, timeoutMs, persona, second)), secrets: [typed] };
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

/** wantsCode is whether a page says that it wants a one time code. */
function wantsCode(text: string): boolean {
  return CHALLENGED.some((word) => word.test(text)) || asksForAll(text);
}

/** typeCode makes the persona's code and types it, and returns the code, or the
 *  result to report when either could not be done. */
async function typeCode(
  page: Page, persona: Persona, clock: () => number,
): Promise<string | LoginResult> {
  // A code produced at the very end of a window is one the application may
  // reject by the time it is typed. Waiting out the last two seconds is much
  // cheaper than a failed sign in that reads as a real bug.
  const remaining = PERIOD - secondsIntoWindow(clock());
  if (remaining <= 2) await pause((remaining + 1) * 1000);

  let code: string;
  try {
    code = totpCode(persona.totpSecret!, clock());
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
  return code;
}

/** An attempt: the form it was made from, and the page as it stood just before
 *  the press. */
interface Attempt {
  /** The field typed into last and the button pressed. A form with both is the
   *  form the attempt was made from, on whatever page it is met again. */
  readonly field: RegExp;
  /** Every field that was typed into. */
  readonly typed: readonly RegExp[];
  readonly control: RegExp;
  readonly before: string;
  /** What was typed and must never be repeated, not even in half. */
  readonly known: string[];
  readonly url: string;
  readonly document: Landed | undefined;
}

/** about describes the attempt that is about to be made. Read before the press,
 *  since everything after it is told apart by what was there already. */
async function about(
  page: Page, persona: Persona, field: RegExp, control: RegExp, alsoTyped: readonly RegExp[] = [],
): Promise<Attempt> {
  return {
    field, control, typed: [...alsoTyped, field],
    before: await page.text(), known: credentialsOf(persona), url: page.url(), document: page.document?.(),
  };
}

/** isStillThere is whether the page still has the form the attempt was made
 *  from.
 *
 * On the page the press was made on, the field is enough: the button can say
 * "Signing in..." for as long as the answer takes. On any other page the button
 * has to be there as well, because the first page of an application can have an
 * address or a password field of its own, to invite somebody or to change
 * one. A page at the address the form was at, with the address and the password
 * both asked for again, is that form whatever its button says by now: "Try
 * again" instead of "Sign in" was taken for a form that had gone. */
async function isStillThere(page: Page, attempt: Attempt): Promise<boolean> {
  if (page.document?.() === attempt.document && page.url() === attempt.url) {
    if (!await page.has(attempt.field, 0)) return false;
    // A promotion and a country have codes too, so a page that has stopped
    // asking for the one time code is not still asking for it.
    return attempt.field !== FIELD.code || !wantsCode(attempt.before)
      || wantsCode(await page.text()) || await page.beside!(attempt.field, attempt.control);
  }
  if (await page.beside!(attempt.field, attempt.control)) return true;
  if (attempt.typed.length < 2 || pathOf(page.url()) !== pathOf(attempt.url)) return false;
  for (const field of attempt.typed) if (!await page.has(field, 0)) return false;
  return true;
}

function pathOf(url: string): string {
  return url.replace(/[?#].*$/, '').replace(/\/+$/, '');
}

/** What a page says about an attempt. */
type Answer =
  /** Signed in. `said` is false when the form is gone and nothing on the page
   *  says so in words this file knows. */
  | { readonly kind: 'in'; readonly said: boolean }
  | { readonly kind: 'refused'; readonly quote: string | undefined }
  /** Asked for a one time code. */
  | { readonly kind: 'asked' }
  /** The page that followed is one the server could not make. */
  | { readonly kind: 'failed'; readonly landed: Landed }
  /** Neither, for as long as there was. `blank` when the page had nothing on it
   *  at all, and otherwise the form was still there. */
  | { readonly kind: 'silent'; readonly blank: boolean; readonly busy?: boolean };

/** How often the page is looked at while it makes up its mind. */
const LOOK_MS = 250;

/** How long a page without a word this file knows is given to say something
 *  before the form is taken as the answer: signed in when it is gone, refused
 *  when the server has sent it again.
 *
 * Long enough for the step between two pages, which says "Loading" or "One
 * moment", and short beside the thirty seconds this used to wait before
 * reporting a working sign in as a failed one. */
const UNSAID_MS = 4_000;

/** The same on the address the form was at. A page that has not gone anywhere is
 *  more often still at it, and an application that lives on one address is
 *  known a few seconds later. */
const UNMOVED_MS = 10_000;

/** watch looks at the page after the press until it says how the attempt went.
 *
 * The form comes first and the words second. While the form the attempt was
 * made from is still on the page nobody has been signed in, so of the signed-in
 * words only an offer to sign out counts, and only what was not there before
 * the press counts at all: the words of the sign-in page itself are around it
 * still. Once the form is gone everything on the page is the application's
 * answer, and a word is not ruled out because the sign-in page used it too.
 *
 * A page that cannot say whether the form is there is judged by its new words
 * alone, which is what every page was judged by. */
async function watch(
  page: Page, timeoutMs: number, attempt: Attempt, codeExpected: boolean,
): Promise<Answer> {
  if (!page.beside) return byWords(page, timeoutMs, attempt, codeExpected);

  const deadline = Date.now() + timeoutMs;
  // How many looks in a row found the form gone, and since when it has been
  // where it is: gone, or back in a new document.
  let gone = 0;
  let since = Date.now();
  let was: boolean | undefined;
  for (;;) {
    const here = await isStillThere(page, attempt);
    if (here !== was) since = Date.now();
    was = here;
    const text = await page.text();
    const landed = page.document?.();
    // Only a document that came after the press is an answer to it. A page
    // that was served with a 401 and signs in by script keeps that 401 for as
    // long as it is open.
    const answered = landed !== undefined && landed !== attempt.document ? landed : undefined;
    if (answered !== undefined && answered.status >= 500) return { kind: 'failed', landed: answered };

    if (here) {
      gone = 0;
      const words = newSince([...SESSION, ...ANY_REFUSAL, ...STILL_OUT], attempt.before);
      const found = words.find((word) => word.test(text));
      if (found && SESSION.includes(found)) return { kind: 'in', said: true };
      if (found || (answered !== undefined && answered.status >= 400)) {
        return { kind: 'refused', quote: quoted(text, attempt, found) };
      }
      if (codeExpected && attempt.field !== FIELD.code && await asksForCode(page, text)) {
        return { kind: 'asked' };
      }
      if (answered !== undefined && Date.now() - since >= UNSAID_MS) {
        return { kind: 'refused', quote: quoted(text, attempt, undefined) };
      }
    } else if (text.trim() === '') {
      gone = 0;
      since = Date.now();
    } else {
      gone++;
      let found = [...SESSION, ...ANY_REFUSAL].find((word) => word.test(text));
      if (found && SESSION.includes(found)) return { kind: 'in', said: true };
      // Where the page is counts before what it says. Away from the sign in, any
      // word of a page behind it will do. At the same address, or behind a link,
      // the refusal has to be somebody else's as well.
      const rest = apart(text);
      const works = SIGNED_IN.some((word) => word.test(rest))
        && (isPastSignIn(page, attempt, text) || (!OFFERS_SIGN_IN.test(text) && !isTheirs(text, ANY_REFUSAL) && !(byLink(attempt) && LINK_REFUSED.test(text))));
      if (found && works && !SHUT_OUT.some((word) => word.test(text))) found = undefined;
      // A host that serves one page for every address may serve it with a 404.
      const missing = answered !== undefined && answered.status >= 400 && !(answered.status === 404 && works);
      if (found || missing) {
        return found
          ? { kind: 'refused', quote: quoted(text, attempt, found) }
          : { kind: 'failed', landed: answered! };
      }
      if (await asksForCode(page, text)) return { kind: 'asked' };
      // Twice, because the weaker words are on a sign-in page as well, and one
      // that is still being drawn shows its header before its form.
      // A page that is still checking has not answered, whatever it is checking.
      if (gone > 1 && (works || !isBusy(text) || SIGNED_IN.some((w) => w.test(rest)))) {
        const word = SIGNED_IN.find((w) => w.test(rest)) ?? (works ? undefined : STILL_OUT.find((w) => w.test(text)));
        if (word) {
          return STILL_OUT.includes(word)
            ? { kind: 'refused', quote: quoted(text, attempt, word) } : { kind: 'in', said: true };
        }
        // A second factor that is still to come is not one that was skipped, and
        // a page that says it is busy has not answered.
        const moved = page.url() !== attempt.url;
        // An address about signing in that says nothing known is not past it:
        // it asks to confirm an address, or says in other words that it failed.
        const about = isAboutSignIn(page, attempt);
        if (about && !isBusy(text) && Date.now() - since >= UNMOVED_MS) return { kind: 'refused', quote: quoted(text, attempt, undefined) };
        if (!about && !codeExpected && !isBusy(text) && Date.now() - since >= (moved ? UNSAID_MS : UNMOVED_MS)) {
          return { kind: 'in', said: false };
        }
      }
    }

    if (Date.now() >= deadline) {
      if (!here && isBusy(text)) return { kind: 'silent', blank: false, busy: true };
      if (!here && text.trim() !== '' && isAboutSignIn(page, attempt)) return { kind: 'refused', quote: quoted(text, attempt, undefined) };
      if (!here) return text.trim() === '' ? { kind: 'silent', blank: true } : { kind: 'in', said: false };
      // Still the form, after all the time there was. When the page has
      // something new to say beside it, that is the refusal, in words nobody
      // here has listed.
      const quote = quoted(text, attempt, undefined);
      return quote === undefined ? { kind: 'silent', blank: false } : { kind: 'refused', quote };
    }
    await pause(LOOK_MS);
  }
}

/** isAboutSignIn is whether the attempt led to another address that is about
 *  signing in as well. */
function isAboutSignIn(page: Page, attempt: Attempt): boolean {
  return pathOf(page.url()) !== pathOf(attempt.url) && ABOUT_SIGN_IN.test(pathOf(page.url()).replace(/^https?:\/\/[^/]*/, ''));
}

/** isPastSignIn is whether credentials led to a page that is no longer about
 *  signing in, by its address and by what it offers. */
function isPastSignIn(page: Page, attempt: Attempt, text: string): boolean {
  const path = pathOf(page.url()).replace(/^https?:\/\/[^/]*/, '');
  return attempt.field !== FIELD.email && attempt.field !== FIELD.phone
    && pathOf(page.url()) !== pathOf(attempt.url) && !ABOUT_SIGN_IN.test(path) && !OFFERS_SIGN_IN.test(text);
}

/** asksForCode is whether the page wants a one time code: a field for one, on a
 *  page that says so. The field alone is not enough, since a promotion and a
 *  country have codes too. */
async function asksForCode(page: Page, text: string): Promise<boolean> {
  return CHALLENGED.some((word) => word.test(text)) && await page.has(FIELD.code, 0);
}

/** byWords is the answer of a page that cannot say whether the form is there. */
async function byWords(
  page: Page, timeoutMs: number, attempt: Attempt, codeExpected: boolean,
): Promise<Answer> {
  if (codeExpected && await page.has(FIELD.code, 0)) return { kind: 'asked' };
  const order = codeExpected
    ? [...CHALLENGED, ...ANY_REFUSAL, ...STILL_OUT, ...SIGNED_IN] : [...SESSION, ...ANY_REFUSAL, ...SIGNED_IN, ...STILL_OUT];
  const found = await page.waitForAny(newSince(order, attempt.before), timeoutMs);
  if (found === null) return { kind: 'silent', blank: false };
  if ([...ANY_REFUSAL, ...STILL_OUT].some((word) => word.source === found.source)) return { kind: 'refused', quote: undefined };
  if (CHALLENGED.some((word) => word.source === found.source)) return { kind: 'asked' };
  return { kind: 'in', said: true };
}

/** How much of a page's own words a result repeats. */
const QUOTE_CHARS = 160;

/** quoted is what the page says about the refusal, in its own words: the line
 *  that holds the word it was known by, or the first one that is new. */
function quoted(text: string, attempt: Attempt, word: RegExp | undefined): string | undefined {
  const { before, known } = attempt;
  const lines = (t: string) => t.split('\n').map((line) => line.trim()).filter((line) => line !== '');
  const had = new Set(lines(before));
  const line = lines(text).find((l) => (word ? word.test(l) : !had.has(l)));
  if (line === undefined) return undefined;
  return cut(line, QUOTE_CHARS, known);
}

function pause(ms: number): Promise<void> {
  return new Promise((resolve) => { setTimeout(resolve, ms); });
}

/** settle waits for the page to say whether it worked.
 *
 * It waits for either outcome rather than for a fixed time, so a fast sign in
 * is fast and a slow one is not cut off. A timeout with neither outcome is
 * reported as its own thing, because "the page never said" is a different
 * problem from "the password was wrong".
 */
async function settle(
  page: Page, timeoutMs: number, persona: Persona, attempt: Attempt,
): Promise<LoginResult> {
  return concluded(await watch(page, timeoutMs, attempt, false), page, persona);
}

/** concluded puts an answer into a result, in words. */
function concluded(answer: Answer, page: Page, persona: Persona): LoginResult {
  switch (answer.kind) {
    case 'in':
      return {
        ok: true, blocked: false,
        detail: answer.said
          ? `Signed in as ${persona.name}.`
          : `Signed in as ${persona.name}: the sign-in form is gone and ${page.url()} is open, ` +
            `though nothing on that page says who is signed in.`,
      };
    case 'refused':
      return {
        ok: false, blocked: false,
        detail: `Signing in as ${persona.name} was refused by the application.` +
          (answer.quote === undefined ? '' : ` The page says: "${answer.quote}"`),
      };
    case 'asked':
      // The manifest's to put right. The application is doing what it should.
      return {
        ok: false, blocked: true,
        detail:
          `The application asked ${persona.name} for a one time code after the first step, and ` +
          `this persona has no second factor. Give it one with mfa: true.`,
      };
    case 'failed':
      return {
        ok: false, blocked: false,
        detail:
          `After signing in as ${persona.name}, the application answered ${answer.landed.status} ` +
          `at ${answer.landed.url}.`,
      };
    case 'silent':
      return {
        ok: false, blocked: false,
        detail: answer.blank
          ? `After signing in as ${persona.name}, the page was blank. The last address was ${page.url()}.`
          : `After signing in as ${persona.name}, the page showed neither a signed in state nor an ` +
            `error${answer.busy ? ': it still says that it is working on it' : page.beside ? ': the sign-in form is still there and nothing new is beside it' : ''}. ` +
            `The last address was ${page.url()}.`,
      };
  }
}

function join(base: string, path: string): string {
  if (/^https?:\/\//.test(path)) return path;
  return base.replace(/\/+$/, '') + '/' + path.replace(/^\/+/, '');
}
