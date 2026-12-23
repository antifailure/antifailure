// Signing in is where most agent runs die, and the reason is that every
// application does it differently while claiming to do it the same way.
//
// The four strategies below are the ones that actually exist. What they share
// is that none of them guesses at a selector: the page is found by its
// accessible name, the way a person finds it, so a workflow keeps working when
// somebody changes a class name and stops working when somebody removes the
// label a screen reader depends on. That second case is a bug worth failing on.

import type { Message, InboxSource, Match, SessionBundle } from './inbox.ts';
import { waitFor, EngineOutputError, InboxTimeout } from './inbox.ts';
import { totpCode, secondsIntoWindow, PERIOD } from './totp.ts';
import { ownHosts } from './gate.ts';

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
  | Provider
  | 'none';

/** Who answers for a persona that signs in somewhere else. The environment answers in
 *  their place; see engine/internal/signin. */
export type Provider = 'google' | 'github' | 'oidc';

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
  /** click presses the control whose accessible name matches. */
  click(control: RegExp): Promise<void>;
  /** waitForAny resolves with the first pattern that appears, or null on a
   *  timeout. Returning null rather than throwing is what lets the caller say
   *  which of several possible outcomes happened. */
  waitForAny(patterns: readonly RegExp[], timeoutMs: number): Promise<RegExp | null>;
  /** text returns the page's visible text, for the assertions. */
  text(): Promise<string>;
  url(): string;
  /** Puts a signed in session into the browser's own storage, the way the
   *  application's auth library would have, without using the sign in page. */
  installSession?(bundle: SessionBundle, baseURL: string): Promise<void>;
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
 *  Path segments are left out on purpose, because a segment such as "confirm"
 *  is a route word and would match every address that contains it. */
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

/** The application's own button for each provider. A company's is named after the
 *  company, so for oidc it is any "Sign in with" that is not a known other way in. */
const WITH = '(?:sign in|log in|login|signin|continue) (?:with|using|via)';
export const PROVIDER_BUTTON: Readonly<Record<Provider, RegExp>> = {
  google: new RegExp(`^\\s*${WITH} google(?: account| workspace)?\\s*$`, 'im'),
  github: new RegExp(`^\\s*${WITH} github(?: account)?\\s*$`, 'im'),
  oidc: new RegExp(
    `^\\s*(?:${WITH} (?!(?:google|github|gitlab|apple|facebook|x|twitter|discord|slack|linkedin|e-?mail|phone|password|passkey|a|an|your|magic)\\b).{2,60}`
    + '|(?:use )?(?:sso|single sign.?on)|(?:company|work|sso) (?:login|log in|sign.?in))\\s*$', 'im'),
};
/** A button that says only the provider's name. It is the last thing tried, because
 *  many pages end in a link to GitHub that signs nobody in. */
const ONLY_THE_NAME: Readonly<Partial<Record<Provider, RegExp>>> = { google: /^\s*google\s*$/im, github: /^\s*github\s*$/im };
const PLAIN_SIGN_IN = /^\s*(?:sign in|log in|login)\s*$/im;

/** Where Auth.js draws its own page, after the usual places. */
const PROVIDER_PATHS = [...SIGN_IN_PATHS, '/auth/signin', '/api/auth/signin'] as const;

/** What every page of the stand in says, and no provider's does. The engine writes it:
 *  Marker in engine/internal/signin/page.go. */
const STAND_IN = /Antifailure test sign in/;
const STAND_IN_STOPPED = /It stopped here\. (.+)/;

/** How long each candidate path gets to show the field before the next is
 *  tried. Six candidates at this budget is under fifteen seconds in the worst
 *  case, which is the case where no sign-in form exists anywhere and the run
 *  is about to be reported blocked regardless. */
const PROBE_MS = 2_000;

/**
 * Navigate to wherever this application's sign-in form actually is, and say
 * whether one was found.
 *
 * The page is left on the candidate that answered, so the caller fills the
 * form it just found rather than navigating again.
 */
async function openSignIn(
  page: Page, baseURL: string, first: string | undefined, wanted: RegExp,
): Promise<{ readonly path: string | null; readonly tried: readonly string[] }> {
  const tried: string[] = [];
  const candidates = first ? [first, ...SIGN_IN_PATHS] : [...SIGN_IN_PATHS];
  for (const path of candidates) {
    if (tried.includes(path)) continue;
    tried.push(path);
    await page.goto(join(baseURL, path));
    if (await page.has(wanted, PROBE_MS)) return { path, tried };
  }
  return { path: null, tried };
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
      secrets: bundle.items.map((item) => item.value),
    };
  }

  if (persona.login === 'google' || persona.login === 'github' || persona.login === 'oidc') {
    return signInWithProvider(page, persona, persona.login, options.baseURL, persona.signInPath ?? options.signInPath, timeoutMs);
  }

  // An sms code is asked for by number and everything else by address, so the
  // field that says "this is the sign-in form" differs by strategy.
  const wanted = persona.login === 'sms_code' ? FIELD.phone : FIELD.email;
  // The persona's own path outranks the workflow's, because the persona knows
  // where its form is and the workflow only knows where it is going.
  const found = await openSignIn(
    page, options.baseURL, persona.signInPath ?? options.signInPath, wanted,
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

/** offers reports whether the page shows a control with this name, written out or
 *  only in its label. */
async function offers(page: Page, control: RegExp, timeoutMs: number): Promise<boolean> {
  return await page.waitForAny([control], timeoutMs) !== null || await page.has(control, 300);
}

/** signInWithProvider goes through the application's own redirect sign in, and the
 *  environment answers where Google, GitHub or the company would.
 *
 *  Nothing is typed anywhere on the way. Without a gate the browser could reach the
 *  real provider, so nothing is even opened, and a page that is not the stand in ends
 *  the sign in where it stands. */
async function signInWithProvider(
  page: Page, persona: Persona, provider: Provider, baseURL: string, first: string | undefined, timeoutMs: number,
): Promise<LoginResult> {
  const title = { google: 'Google', github: 'GitHub', oidc: 'the company login' }[provider];
  const blocked = (detail: string): LoginResult => ({ ok: false, blocked: true, detail });
  const failed = (detail: string): LoginResult => ({ ok: false, blocked: false, detail, secrets: returnSecrets(page.url()) });
  if (!ownHosts()) {
    return blocked(`${persona.name} signs in with ${title}, and this browser does not go through the environment, so it could reach the real one. Nothing was opened.`);
  }
  const button = PROVIDER_BUTTON[provider];
  const atStandIn = async () => STAND_IN.test(await page.text());

  const tried: string[] = [];
  const name = ONLY_THE_NAME[provider];
  let named: string | undefined;
  let found = false;
  for (const path of first ? [first, ...PROVIDER_PATHS] : PROVIDER_PATHS) {
    if (tried.includes(path)) continue;
    tried.push(path);
    await page.goto(join(baseURL, path));
    // An application with one door may send people through it by itself.
    if (await atStandIn()) { found = true; break; }
    if (!isApp(page.url(), baseURL)) return blocked(strayed(page.url(), persona, title));
    if (await offers(page, button, PROBE_MS)) { found = true; await page.click(button); break; }
    if (name && named === undefined && await offers(page, name, 0)) named = path;
    // A plain "Sign in" leads to the provider, or to the page with its button. Beside a
    // password it is the button of that form, and there is nothing to send.
    if (!await offers(page, PLAIN_SIGN_IN, 0) || await page.has(FIELD.password, 300)) continue;
    await page.click(PLAIN_SIGN_IN);
    if (await page.waitForAny([STAND_IN, button], PROBE_MS) === null) {
      if (!isApp(page.url(), baseURL)) return blocked(strayed(page.url(), persona, title));
      continue;
    }
    found = true;
    break;
  }
  if (!found && name && named !== undefined) {
    await page.goto(join(baseURL, named));
    if (await offers(page, name, PROBE_MS)) { found = true; await page.click(name); }
  }
  if (!found) {
    return blocked(
      `No button to sign in with ${title} was found for ${persona.name}. Tried ${tried.join(', ')} on ${baseURL}. `
      + `If it is on another page, set sign_in_path for this persona.`);
  }

  // A link with the provider's name may lead to a page of the application's with the
  // button on it, which is where Auth.js sends people. The second one is pressed too.
  let arrived = await page.waitForAny([STAND_IN, button], Math.min(timeoutMs, 15_000));
  if (arrived === button && isApp(page.url(), baseURL)) {
    await page.click(button);
    arrived = await page.waitForAny([STAND_IN], Math.min(timeoutMs, 15_000));
  }
  if (arrived !== STAND_IN) {
    return isApp(page.url(), baseURL)
      ? failed(`The button to sign in with ${title} did not lead there. The last address was ${page.url()}.`)
      : blocked(strayed(page.url(), persona, title));
  }
  const stopped = STAND_IN_STOPPED.exec(await page.text());
  if (stopped) return blocked(`The test sign in for ${title} could not go on: ${stopped[1]}`);
  await page.click(new RegExp(`^Sign in as ${persona.name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`));

  const deadline = Date.now() + timeoutMs;
  while (await atStandIn() && Date.now() < deadline) await new Promise((resolve) => setTimeout(resolve, 100));
  if (!isApp(page.url(), baseURL)) return blocked(strayed(page.url(), persona, title));
  const said = await page.waitForAny([...STILL_OUT, ...SIGNED_IN], 3_000);
  if (said !== null && STILL_OUT.some((p) => p.source === said.source)) {
    return failed(`The application refused ${persona.name}, who had signed in with ${title}. The last address was ${page.url()}.`);
  }
  // Words such as "account" are on many sign in pages too, so the button decides.
  if (await offers(page, button, 0)) {
    return failed(`${persona.name} signed in with ${title}, and the application showed its sign in page again. The last address was ${page.url()}.`);
  }
  if (said === null && returnSecrets(page.url()).length > 0) {
    const words = (await page.text()).trim().replace(/\s+/g, ' ').slice(0, 160);
    return failed(`${persona.name} signed in with ${title}, and the application stopped at the address people come back to. It said: ${words || 'nothing'}`);
  }
  return { ok: true, blocked: false, detail: `Signed in as ${persona.name}, with Antifailure answering for ${title}.`, secrets: returnSecrets(page.url()) };
}

/** isApp reports whether an address is still the environment's. On this machine its
 *  services share a host and differ by port, and on a cluster each has a name. */
function isApp(address: string, baseURL: string): boolean {
  const here = /^(?:localhost|127(?:\.\d+){3}|\[::1\]|.*\.localhost)$/;
  try {
    const at = new URL(address).hostname;
    return at === new URL(baseURL).hostname || ownHosts()?.includes(at) === true || (here.test(at) && here.test(new URL(baseURL).hostname));
  } catch {
    return false;
  }
}

function strayed(address: string, persona: Persona, title: string): string {
  let where = 'a page that did not load';
  try { where = new URL(address).hostname || where; } catch { /* The browser's own error page. */ }
  return `Signing ${persona.name} in with ${title} led to ${where}, which is not Antifailure's test sign in, so it stopped there. Nothing was typed.`;
}

/** returnSecrets are the one time values in the address a provider sends people back
 *  to. The reason an application gives for a refusal is in the same address and stays. */
function returnSecrets(address: string): string[] {
  try {
    const q = new URL(address).searchParams;
    return ['code', 'state'].map((name) => q.get(name) ?? '').filter((v) => v !== '');
  } catch {
    return [];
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
  await page.click(CONTROL.signIn);
  return settle(page, timeoutMs, persona);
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
  const done = await settle(page, timeoutMs, persona);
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
  await page.click(CONTROL.signIn);
  return { ...(await settle(page, timeoutMs, persona)), secrets: minted };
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

  // A second factor comes after the password, which is the flow every
  // application implements: credentials, then the challenge.
  await page.fill(FIELD.email, persona.email);
  await page.fill(FIELD.password, persona.password);
  await page.click(CONTROL.signIn);

  // The challenge field is what says the password was accepted. Waiting for
  // either it or a refusal distinguishes "wrong password" from "no second
  // factor was asked for", which are different bugs.
  const asked = await page.waitForAny([...CHALLENGED, ...STILL_OUT, ...SIGNED_IN], timeoutMs);
  if (asked === null) {
    return {
      ok: false, blocked: false,
      detail:
        `After entering the password for ${persona.name}, the page asked for no code and showed ` +
        `no error. The last address was ${page.url()}.`,
    };
  }
  if (STILL_OUT.some((p) => p.source === asked.source)) {
    return {
      ok: false, blocked: false,
      detail: `Signing in as ${persona.name} was refused by the application.`,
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

  const clock = now ?? Date.now;
  // A code produced at the very end of a window is one the application may
  // reject by the time it is typed. Waiting out the last two seconds is much
  // cheaper than a failed sign in that reads as a real bug.
  const remaining = PERIOD - secondsIntoWindow(clock());
  if (remaining <= 2) {
    await new Promise((resolve) => setTimeout(resolve, (remaining + 1) * 1000));
  }

  let code: string;
  try {
    code = totpCode(persona.totpSecret, clock());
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
  await page.click(CONTROL.signIn);
  return { ...(await settle(page, timeoutMs, persona)), secrets: [code] };
}

/** settle waits for the page to say whether it worked.
 *
 * It waits for either outcome rather than for a fixed time, so a fast sign in
 * is fast and a slow one is not cut off. A timeout with neither outcome is
 * reported as its own thing, because "the page never said" is a different
 * problem from "the password was wrong".
 */
async function settle(page: Page, timeoutMs: number, persona: Persona): Promise<LoginResult> {
  const found = await page.waitForAny([...SIGNED_IN, ...STILL_OUT], timeoutMs);
  if (found === null) {
    return {
      ok: false, blocked: false,
      detail:
        `After signing in as ${persona.name}, the page showed neither a signed in state nor an ` +
        `error. The last address was ${page.url()}.`,
    };
  }
  if (STILL_OUT.some((p) => p.source === found.source)) {
    return {
      ok: false, blocked: false,
      detail: `Signing in as ${persona.name} was refused by the application.`,
    };
  }
  return { ok: true, blocked: false, detail: `Signed in as ${persona.name}.` };
}

function join(base: string, path: string): string {
  if (/^https?:\/\//.test(path)) return path;
  return base.replace(/\/+$/, '') + '/' + path.replace(/^\/+/, '');
}
