// Filling in the form that signinlook.ts found, sending it, and reading what came of it.
//
// The rule that outranks all the others: a name, a password or a code is typed only
// where typing.ts says it may be, and a password only into a field the browser itself
// hides the text of. Both are asked again right before typing, because a page can move
// or change its form after it was chosen.

import type { ElementHandle, Page as PWPage, Response } from 'playwright';
import { plain, opensForm, CODE, ANY_CODE, OTHER_CODE, SECOND_STEP } from './signinwords.ts';
import {
  asksFor, calledIn, choose, isChoice, nameOf, readFrames, submitOf,
  type Choice, type Reading, type SeenControl, type SeenField, type Wanted, type Who,
} from './signinlook.ts';
import { scrubReported } from './observe.ts';
import { refusesTyping } from './typing.ts';

export type { Wanted, Who } from './signinlook.ts';

/** Sign in pages of the large providers, only so that the message can say what a page
 *  is. Whether something may be typed is decided in typing.ts. */
const PROVIDERS = /(?:^|\.)(?:accounts\.google\.com|github\.com|gitlab\.com|login\.microsoftonline\.com|login\.live\.com|appleid\.apple\.com|facebook\.com|x\.com|twitter\.com|linkedin\.com|slack\.com|discord\.com)$/;

const LOOK_AGAIN_MS = 100;
const STEP_MS = 10_000;

export type Outcome =
  | { readonly kind: 'in' }
  | { readonly kind: 'refused'; readonly said: string }
  | { readonly kind: 'code' }
  | { readonly kind: 'unclear'; readonly said: string };

const REFUSED = /[^.!\n]*(?:invalid|incorrect|wrong (?:password|username|email|user)|not (?:valid|correct|recogni[sz]ed)|couldn.t sign you in|could not sign you in|(?:login|sign.?in|authentication) failed|do(?:es)? not match|didn.t match|bad credentials|please try again|no longer valid|expired|no such (?:account|user)|no (?:account|user) (?:found|exists|with|matches))[^.!\n]*/gi;
const LEAVE = /(?:^|\s)(?:sign|log)\s?(?:out|off)(?:\s|$)|abmelden|ausloggen|deconnexion|cerrar sesion|(?:^|\s)sair(?:\s|$)|esci|uitloggen|afmelden|wyloguj|выити|выход|cikis|logga ut|log ud|logg ut|ログアウト|退出|登出|로그아웃|تسجيل الخروج|התנתק/;

/** NotHere is a place where nothing may be typed, found out at the last moment. */
class NotHere extends Error {}

/** The sign in form of one page, found, filled in and sent. */
export class SignInForm {
  readonly #pw: PWPage;
  readonly #inFlight: () => number;
  #note = '';
  /** The status of the last document the main frame loaded since the form was sent. */
  #status = 0;
  #loadedAt = 0;
  /** What the page already said before the form was sent, which is no answer to it. */
  #before = new Set<string>();
  /** A code was sent, so a field for one is the form still waiting, not a question. */
  #codeSent = false;
  readonly #base: string;
  /** What must not be in a message: what the persona holds, and codes as they come. */
  readonly #secrets: string[];
  constructor(pw: PWPage, inFlight: () => number, baseURL: string, secrets: readonly string[]) {
    this.#pw = pw;
    this.#inFlight = inFlight;
    this.#base = baseURL;
    this.#secrets = [...secrets];
  }

  #read(): Promise<Reading[]> {
    return readFrames(this.#pw, this.#base);
  }

  /** short is text of the page for a message. The secrets go before it is cut, and it
   *  is cut between two words, so half of one that is not known here cannot stay. */
  #short(text: string, most: number): string {
    const clean = scrubReported(text.replace(/\s+/g, ' ').trim(), this.#secrets);
    if (clean.length <= most) return clean;
    const at = clean.lastIndexOf(' ', most);
    return at > 0 ? `${clean.slice(0, at)} ...` : '...';
  }

  async #element(r: Reading, at: number): Promise<ElementHandle<HTMLInputElement>> {
    const i = r.positions.indexOf(at);
    const h = await r.handle.evaluateHandle((l, n) => l.els[n]!, i);
    return h.asElement() as ElementHandle<HTMLInputElement>;
  }

  async #choose(wanted: Wanted, who: Who, second = false): Promise<{ r: Reading; c: Choice } | { seen: string[] }> {
    const seen: string[] = [];
    let weaker: { r: Reading; c: Choice } | undefined;
    for (const r of await this.#read()) {
      const c = choose(r.page, wanted, who, second, (to) => refusesTyping(to, this.#base));
      if (!isChoice(c)) { seen.push(...c.seen.map((s) => this.#short(s, 400))); continue; }
      if (c.password || wanted !== 'password') return { r, c };
      weaker ??= { r, c };
    }
    return weaker ?? { seen };
  }

  /** elsewhere says why nothing may be typed on the page that is open, or nothing. */
  elsewhere(): string | undefined {
    const url = this.#pw.url();
    // The browser's own pages, an empty one or an error, are not a place somebody led to.
    if (!/^https?:/.test(url)) return undefined;
    const why = refusesTyping(url, this.#base);
    if (!why) return undefined;
    return PROVIDERS.test(hostOf(url)) ? `This is the provider's own sign in page, and a test user has no account there. ${why}` : why;
  }

  /** The rule asked of the page itself, right before something is typed or sent: where
   *  the field is now, and where its form would go now. */
  async #allowed(r: Reading, at: number, submit: SeenControl | undefined): Promise<void> {
    const field = await this.#element(r, at);
    const button = submit ? await this.#element(r, submit.at) : null;
    const { origin, to } = await field.evaluate((e, b) => {
      const named = b?.getAttribute('formaction') || e.form?.getAttribute('action') || e.closest('form')?.getAttribute('action') || location.href;
      let whole = named;
      try { whole = new URL(named, document.baseURI).href; } catch { /* Not an address, and refused as one. */ }
      return { origin: self.origin, to: whole };
    }, button as ElementHandle<Element> | null);
    for (const address of [origin, /^(?:about|blob|javascript):/i.test(to) ? origin : to]) {
      const why = refusesTyping(address, this.#base);
      if (why) throw new NotHere(why);
    }
  }

  /** find waits for a form that signs in. When the page only has the way to it, a
   *  "Log in" that opens a dialog or leads to another page of this application, it
   *  is pressed. It answers with undefined, or with the fields that were there. */
  async find(wanted: Wanted, who: Who, ms: number): Promise<readonly string[] | undefined> {
    const pressed = new Set<string>();
    let deadline = Date.now() + ms;
    let seen: string[] = [];
    for (;;) {
      if (this.elsewhere()) return [];
      const found = await this.#choose(wanted, who);
      if (!('seen' in found)) return undefined;
      seen = found.seen;
      if (Date.now() >= deadline) {
        if (pressed.size >= 2 || !(await this.#open(pressed))) return seen;
        deadline = Date.now() + ms;
      }
      await pause(LOOK_AGAIN_MS);
    }
  }

  async #open(pressed: Set<string>): Promise<boolean> {
    for (const r of await this.#read()) {
      const ways = r.loose.filter((l) => opensForm(l.text) && !pressed.has(plain(l.text))
        && (l.href === '' || /^javascript:/i.test(l.href) || !refusesTyping(l.href, this.#base)));
      const way = ways[0];
      if (!way) continue;
      pressed.add(plain(way.text));
      try {
        await (await this.#element(r, way.at)).click({ timeout: 3_000, noWaitAfter: true });
        await this.#pw.waitForLoadState('domcontentloaded', { timeout: STEP_MS }).catch(() => {});
        return true;
      } catch {
        return false;
      }
    }
    return false;
  }

  /** enter fills in who is signing in and, when a password is wanted, the password,
   *  on the same page or the next one, and sends it. It answers with why it stopped
   *  when it did. */
  async enter(wanted: Wanted, who: Who, password: string | undefined): Promise<string | undefined> {
    try {
      return await this.#enter(wanted, who, password);
    } catch (err) {
      if (err instanceof NotHere) return `Nothing more was typed. ${err.message}`;
      throw err;
    }
  }

  async #enter(wanted: Wanted, who: Who, password: string | undefined): Promise<string | undefined> {
    let found = await this.#choose(wanted, who);
    if ('seen' in found) return `The form to sign in with went away before it was filled in. ${sawText(found.seen)}`;
    this.#note = found.c.note && this.#short(found.c.note, 200);
    if (found.c.who) {
      const value = who[found.c.value];
      if (!value) return `The page asks for "${this.#short(nameOf(found.c.who), 60)}", and this persona has none.`;
      await this.#type(found.r, found.c.who.at, found.c.submit, value);
      // Typing can draw the form again, and a page that wakes up late can empty it.
      const again = await this.#choose(wanted, who);
      if (!('seen' in again)) {
        found = again;
        if (found.c.who && !found.c.who.filled) await this.#type(found.r, found.c.who.at, found.c.submit, value);
      }
    }
    if (wanted === 'password' && !found.c.password) {
      this.#before = new Set(refusalsIn(await this.#text()));
      await this.#send(found.r, found.c);
      const deadline = Date.now() + STEP_MS;
      for (;;) {
        const away = this.elsewhere();
        if (away) return `After the name, the page went on to another place, and the password was not typed. ${away}`;
        const next = await this.#choose('password', who, true);
        if (!('seen' in next) && next.c.password) { found = next; break; }
        if (Date.now() >= deadline) {
          const refused = 'seen' in next ? sawText(next.seen) : 'It still asks only who is signing in.';
          const said = refusalIn(await this.#text(), this.#before);
          return `The page took the name and never asked for a password. ${said ? `It says "${this.#short(said, 160)}". ` : ''}${refused}`;
        }
        await pause(LOOK_AGAIN_MS);
      }
    }
    if (wanted === 'password') {
      const field = await this.#element(found.r, found.c.password!.at);
      // Asked of the browser again at the last moment: the page may have changed it.
      if (await field.evaluate((e) => e.type) !== 'password') return 'The password field stopped hiding its text, so the password was not typed.';
      await this.#type(found.r, found.c.password!.at, found.c.submit, password ?? '');
    }
    this.#status = 0;
    this.#loadedAt = 0;
    const watch = (r: Response) => {
      if (r.frame() === this.#pw.mainFrame() && r.request().isNavigationRequest()) { this.#status = r.status(); this.#loadedAt = Date.now(); }
    };
    this.#pw.on('response', watch);
    this.#unwatch = () => { this.#pw.off('response', watch); };
    this.#before = new Set(refusalsIn(await this.#text()));
    await this.#send(found.r, found.c);
    return undefined;
  }
  #unwatch: () => void = () => {};

  async #type(r: Reading, at: number, submit: SeenControl | undefined, value: string): Promise<void> {
    const field = await this.#element(r, at);
    await this.#allowed(r, at, submit);
    // Some pages keep a field read only until somebody clicks into it.
    if (await field.evaluate((e) => e.readOnly)) await field.click({ timeout: 3_000 });
    await field.fill(value, { timeout: STEP_MS });
  }

  async #send(r: Reading, c: Choice): Promise<void> {
    await this.#allowed(r, (c.password ?? c.who!).at, c.submit);
    if (c.submit) {
      try {
        await (await this.#element(r, c.submit.at)).click({ timeout: STEP_MS / 2, noWaitAfter: true });
        return;
      } catch {
        // Something lies over the button. The Enter key sends the form as well.
      }
    }
    const last = c.password ?? c.who!;
    await (await this.#element(r, last.at)).press('Enter', { timeout: STEP_MS, noWaitAfter: true });
  }

  /** note says which form was used when more than one would do. */
  note(): string {
    return this.#note;
  }

  async #text(): Promise<string> {
    return this.#pw.locator('body').innerText().catch(() => '');
  }

  /** #code finds the field for a one time code. `sent` is after a code was asked for,
   *  when a field that says only "code" is the one. Before that it has to be clear that
   *  this is about signing in, because a page may ask for a discount code as well. */
  async #code(sent: boolean): Promise<{ r: Reading; f: SeenField; boxes: readonly SeenField[]; submit: SeenControl | undefined } | undefined> {
    for (const r of await this.#read()) {
      for (const g of r.page.groups) {
        const about = plain(`${g.heading} ${r.page.title}`);
        // Many pages take a code in boxes of one character each.
        const boxes = g.fields.filter((x) => x.single);
        const f = g.fields.find((x) => {
          const says = plain(`${asksFor(x)} ${calledIn(x)}`);
          if (OTHER_CODE.test(says)) return false;
          if (x.autocomplete.includes('one-time-code') || CODE.test(says)) return true;
          return x.type !== 'password' && (ANY_CODE.test(says) || (x.single && boxes.length >= 4)) && !OTHER_CODE.test(about) && (sent || CODE.test(about) || SECOND_STEP.test(about));
        });
        if (f) return { r, f, boxes: f.single ? boxes : [], submit: submitOf(g, boxes.at(-1) ?? f, 'password') };
      }
    }
    return undefined;
  }

  /** outcome waits for the page to say what came of it. The form being gone is what
   *  says somebody is in, because words such as "account" and "dashboard" are on many
   *  sign in pages too. */
  async outcome(wanted: Wanted, who: Who, ms: number): Promise<Outcome> {
    const deadline = Date.now() + ms;
    let goneSince: number | undefined;
    let said = '';
    let awaySince: number | undefined;
    try {
      for (;;) {
        // Somebody else's page is not this application with a person signed in, however
        // it looks. A sign in may pass through one, so it is given a moment.
        const away = this.elsewhere();
        if (away) {
          awaySince ??= Date.now();
          if (Date.now() - awaySince >= 3_000 || Date.now() >= deadline) return { kind: 'unclear', said: `It went on to another place. ${away}` };
          goneSince = undefined;
          await pause(LOOK_AGAIN_MS);
          continue;
        }
        awaySince = undefined;
        const text = await this.#text();
        // Between two pages there is nothing to read, and that is not a form gone.
        if ((await this.#read()).length === 0) {
          goneSince = undefined;
          if (Date.now() >= deadline) return { kind: 'unclear', said: 'It never finished loading.' };
          await pause(LOOK_AGAIN_MS);
          continue;
        }
        // Both steps count: a refused password can lead back to the name.
        const there = !('seen' in await this.#choose(wanted, who))
          || (wanted === 'password' && !('seen' in await this.#choose(wanted, who, true)))
          || (this.#codeSent && await this.#code(true) !== undefined);
        const refusal = refusalIn(text, this.#before);
        const leave = LEAVE.test(plain(text));
        const busy = this.#inFlight() > 0;
        if (there && !leave) {
          goneSince = undefined;
          said = refusal;
          if (refusal !== '' && !busy) return { kind: 'refused', said: this.#short(refusal, 160) };
          // A new page with the form on it is an answer too, in whatever language.
          if (this.#loadedAt > 0 && !busy && Date.now() - this.#loadedAt >= 3_000) return { kind: 'refused', said: '' };
        } else if (text.trim() !== '') {
          const code = await this.#code(false);
          // The page can move on while it is read, so nothing is said about the next one.
          if (this.elsewhere()) continue;
          if (code) return { kind: 'code' };
          goneSince ??= Date.now();
          const gone = Date.now() - goneSince;
          if ((!busy && gone >= 500) || gone >= 5_000) {
            if (this.#status >= 400) return { kind: 'unclear', said: `The page answered with status ${this.#status}.` };
            if (refusal !== '' && !leave) return { kind: 'refused', said: this.#short(refusal, 160) };
            await this.#pw.waitForLoadState('networkidle', { timeout: STEP_MS }).catch(() => {});
            if (this.elsewhere()) continue;
            return { kind: 'in' };
          }
        }
        if (Date.now() >= deadline) return { kind: 'unclear', said: this.#short(said, 160) || (there ? 'It still shows the form to sign in with.' : 'It shows nothing.') };
        await pause(LOOK_AGAIN_MS);
      }
    } finally {
      this.#unwatch();
    }
  }

  /** enterCode types a one time code and sends it. It answers false when the page has
   *  no field for one, and with the reason when it may not be typed there. */
  async enterCode(code: string, ms: number): Promise<boolean | string> {
    this.#secrets.push(code);
    const deadline = Date.now() + ms;
    for (;;) {
      const away = this.elsewhere();
      if (away) return `The code was not typed. ${away}`;
      const at = await this.#code(true);
      if (at) {
        this.#before = new Set(refusalsIn(await this.#text()));
        try {
          if (at.boxes.length === code.length) {
            for (const [i, box] of at.boxes.entries()) await this.#type(at.r, box.at, at.submit, code[i]!);
          } else {
            await this.#type(at.r, at.f.at, at.submit, code);
          }
          this.#codeSent = true;
          await this.#send(at.r, { who: at.f, value: 'email', password: undefined, submit: at.submit, note: '', to: '' });
        } catch (err) {
          if (err instanceof NotHere) return this.#codeSent ? `The code was not sent. ${err.message}` : `The code was not typed. ${err.message}`;
          // Some pages send it by themselves after the last digit, and are gone by now.
          if (!this.#codeSent) throw err;
        }
        return true;
      }
      if (Date.now() >= deadline) return false;
      await pause(LOOK_AGAIN_MS);
    }
  }
}

/** sawText names the fields that were there, for the message when none fits. */
export function sawText(seen: readonly string[]): string {
  const different = [...new Set(seen)];
  if (different.length === 0) return 'No field was on the page.';
  return `The fields that were seen: ${different.slice(0, 6).join('; ')}${different.length > 6 ? `; and ${different.length - 6} more` : ''}.`;
}

function refusalsIn(text: string): string[] {
  return [...text.matchAll(REFUSED)].map((m) => m[0].trim());
}

function refusalIn(text: string, before: ReadonlySet<string>): string {
  return refusalsIn(text).find((r) => !before.has(r)) ?? '';
}

function hostOf(address: string): string {
  try { return new URL(address).hostname; } catch { return ''; }
}

const pause = (ms: number) => new Promise<void>((resolve) => { setTimeout(resolve, ms); });
