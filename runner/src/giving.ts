// The one way a workflow gives anything to a page.
//
// Text, an option, a tick, a file, a key and the answer to a dialog all go out through
// Giver, and each is asked about right before it goes, because a page can move or put
// another frame in the way after it was read. An advertisement can have a field called
// Password, so whose a page is comes from its real origin and never from its words.

import type { Dialog, ElementHandle, FileChooser, Frame, Page } from 'playwright';
import type { Question, Reply } from './asked.ts';
import type { Sample } from './samples.ts';
import { CannotUse, type Barriers, type Held } from './barriers.ts';

export type Handle = ElementHandle<HTMLElement>;

/** Site says whose a document is, and in a sentence why it is not the application's. */
export interface Site { readonly whose: 'own' | 'allowed' | 'foreign'; readonly why: string }

const OWN: Site = { whose: 'own', why: '' };
const ALLOWED: Site = { whose: 'allowed', why: "which is from another site, and a login or a person's own data goes only to the application" };
const FOREIGN: Site = { whose: 'foreign', why: 'which is from another site that the egress rules do not allow' };
const CLOSED: Site = { whose: 'foreign', why: 'which is closed off from the application, so nobody can say where an answer goes' };

/** What signs a person in, or is about them. The code and the name on a card are the
 *  card's, and a card form is most often on another site. */
const PERSONAL = /\be-?mail\b|\buser ?(?:name|id)\b|\blog ?in\b|\bpass(?:word|code|phrase)?\b|\b(?:one.?time|verification|sign.?in|authenticat\w*|2fa|otp)\b.*\bcode\b|\botp\b|\bphone\b|\bmobile\b|\b(?:your|first|last|full) name\b|^name$/i;
const CARD = /\bname on (?:the )?card\b|\bcard ?holder\b|\bcard\b.*\bcode\b|\b(?:cvc|cvv)\b/i;

/** personal says whether a field of this name and type asks for a login or a person's data. */
export function personal(name: string, type = ''): boolean {
  if (/^(?:password|email|tel)$/.test(type)) return true;
  // Ticking a box says yes to something and gives nobody an address.
  if (/^(?:checkbox|radio)$/.test(type)) return false;
  return PERSONAL.test(name) && !CARD.test(name);
}

/** mayGive is the rule. Allowed in the egress rules means that a page may load, which is
 *  no consent to a login there. */
export function mayGive(site: Site, isPersonal: boolean): boolean {
  return site.whose === 'own' || (site.whose === 'allowed' && !isPersonal);
}

const ASK_MS = 5_000;

export class Giver {
  readonly #barriers: Barriers;
  readonly #own: (url: string) => boolean;
  readonly #allowed: (url: string) => boolean;
  readonly #person: () => readonly string[];
  /** What each frame was found to be, for a dialog, which stops its page from saying. */
  readonly #known = new WeakMap<Frame, { readonly url: string; readonly site: Site }>();
  readonly #watched = new WeakMap<Page, Promise<void>>();
  readonly #opened = new WeakMap<Page, { readonly url: string; readonly message: string }>();

  constructor(barriers: Barriers, options: {
    readonly own: (url: string) => boolean; readonly allowed: (url: string) => boolean; readonly person: () => readonly string[];
  }) {
    this.#barriers = barriers;
    this.#own = options.own;
    this.#allowed = options.allowed;
    this.#person = options.person;
  }

  /** at is whose an address is. Only an address on the web can be anybody's. */
  #at(url: string): Site {
    if (!/^https?:/i.test(url)) return CLOSED;
    return this.#own(url) ? OWN : this.#allowed(url) ? ALLOWED : FOREIGN;
  }

  /** site is whose the document in a frame is now. */
  async site(frame: Frame): Promise<Site> {
    const url = frame.url();
    const site = await soon(this.#site(frame)).catch(() => CLOSED);
    this.#known.set(frame, { url, site });
    return site;
  }

  /** watch learns which frame of a page opens a dialog. Playwright only says which page. */
  watch(page: Page): void {
    this.#watched.set(page, (async () => {
      const cdp = await page.context().newCDPSession(page);
      cdp.on('Page.javascriptDialogOpening', ({ url, message }) => { this.#opened.set(page, { url, message }); });
      await cdp.send('Page.enable');
    })().catch(() => undefined));
  }

  /** ready waits until a page is watched. */
  async ready(page: Page): Promise<void> {
    await this.#watched.get(page);
  }

  /** opener is whose the document is that opened a dialog. When nobody can say which one
   *  it was, or it was not looked at before, it is a stranger's. */
  async #opener(dialog: Dialog): Promise<Site> {
    const page = dialog.page();
    if (!page) return CLOSED;
    const [main, ...frames] = page.frames();
    if (frames.length === 0) return this.#at(main!.url());
    let from = this.#opened.get(page);
    for (const until = Date.now() + 2_000; from?.message !== dialog.message() && Date.now() < until; from = this.#opened.get(page)) {
      await new Promise((later) => { setTimeout(later, 20); });
    }
    this.#opened.delete(page);
    if (from?.message !== dialog.message()) return CLOSED;
    const plain = (url: string) => url.replace(/#.*$/, '');
    const at = plain(from.url);
    const sites = frames.filter((f) => plain(f.url()) === at).map((f) => {
      const known = this.#known.get(f);
      return known?.url === f.url() ? known.site : CLOSED;
    });
    if (plain(main!.url()) === at) sites.push(this.#at(from.url));
    return sites.find((s) => s.whose === 'foreign') ?? sites.find((s) => s.whose === 'allowed') ?? sites[0] ?? CLOSED;
  }

  async #site(frame: Frame): Promise<Site> {
    const url = frame.url();
    const parent = frame.parentFrame();
    let site: Site;
    if (/^https?:/i.test(url)) site = this.#at(url);
    else if (/^blob:/i.test(url)) site = this.#at(new URL(url).origin);
    else if (/^about:/i.test(url) && parent) {
      // It has the origin of whoever wrote it, which its own script could lie about. The
      // page around it can only look inside when that is its own origin.
      const around = await this.#site(parent);
      if (around.whose === 'foreign') return around;
      const holder = await frame.frameElement();
      return await holder.evaluate((e) => (e as HTMLIFrameElement).contentDocument !== null) ? around : CLOSED;
    } else return CLOSED;
    if (site.whose === 'foreign') return site;
    // A sandbox takes a page's origin away while its address stays. A lie here can only
    // come from a page that is already known by its address.
    return await frame.evaluate(() => self.origin) === 'null' ? CLOSED : site;
  }

  /** withheld is what of a frame's form this workflow may not use, or undefined. */
  async withheld(frame: Frame, held: Held): Promise<{ readonly held: Held; readonly why: string } | undefined> {
    const site = await this.site(frame);
    if (site.whose === 'own') return undefined;
    if (site.whose === 'foreign') return { held, why: site.why };
    const kept = held.fields.map((name, i) => ({ name, empty: held.empty?.[i] ?? false })).filter((f, i) => personal(f.name, held.types?.[i]));
    if (kept.length === 0) return undefined;
    // A form that cannot be sent without one is of no use at all. Without that only a
    // workflow that needs the field itself is stopped.
    return { why: site.why, held: kept.some((f) => f.empty) ? held : { ...held, fields: kept.map((f) => f.name), controls: [] } };
  }

  /** has says whether a text holds something of the person this run signs in as. */
  #has(text: string): boolean {
    const said = text.toLowerCase();
    return this.#person().some((v) => v.length > 3 && said.includes(v.toLowerCase()));
  }

  /** ask stops a value on its way to a document that may not have it. */
  async #ask(frame: Frame | null, what: string, isPersonal: boolean): Promise<void> {
    const site = frame ? await this.site(frame) : CLOSED;
    if (!mayGive(site, isPersonal)) throw new CannotUse(`${this.#barriers.out(what)} on a page ${site.why}`);
  }

  async #askField(at: Handle, name: string, value: string): Promise<void> {
    const type = await at.evaluate((e) => (e as HTMLInputElement).type ?? '');
    // The person's name is a value like any other word, so only its field tells it apart.
    await this.#ask(await at.ownerFrame(), `the field "${name}"`, personal(name, type) || this.#has(value));
  }

  async fill(at: Handle, name: string, value: string): Promise<void> {
    await this.#askField(at, name, value);
    await at.fill(value, { timeout: 10_000 });
  }

  async choose(at: Handle, name: string, option: string): Promise<void> {
    await this.#askField(at, name, option);
    await at.selectOption({ label: option }, { timeout: 10_000 });
  }

  /** tick asks for a box, which act then presses. */
  async tick(at: Handle, name: string, act: () => Promise<void>): Promise<void> {
    await this.#ask(await at.ownerFrame(), `the field "${name}"`, false);
    await act();
  }

  async attach(at: Handle, name: string, sample: Sample, chooser?: FileChooser): Promise<void> {
    await this.#askField(at, name, sample.buffer.toString('utf8'));
    const file = { name: sample.name, mimeType: sample.mimeType, buffer: sample.buffer };
    await (chooser ? chooser.setFiles(file) : at.setInputFiles(file, { timeout: 10_000 }));
  }

  /** key goes to whatever has the keyboard, which can be a frame that took it. */
  async key(page: Page, key: string): Promise<void> {
    let frame: Frame | null = page.mainFrame();
    for (let inner: Frame | null = frame; inner;) {
      frame = inner;
      const focused = (await soon(inner.evaluateHandle(() => {
        let e = document.activeElement;
        while (e?.shadowRoot?.activeElement) e = e.shadowRoot.activeElement;
        return e;
      }))).asElement();
      inner = await focused?.contentFrame() ?? null;
    }
    await this.#ask(frame, `the key ${key}`, false);
    await page.keyboard.press(key);
  }

  /** answer replies to a dialog, and says what the reply became. A frame of another site can
   *  open one as well, and it looks like the application's. */
  async answer(dialog: Dialog, question: Question, reply: () => Promise<Reply>): Promise<Reply & { readonly why?: string }> {
    // An alert has one button, and leaving a page is no answer to it.
    const gives = question.type === 'confirm' || question.type === 'prompt';
    const site = gives ? await this.#opener(dialog) : OWN;
    const no = () => ({ accept: false, unexpected: true, why: `It came from a page ${site.why}` });
    let said: Reply & { readonly why?: string } = site.whose === 'foreign' ? no() : await reply();
    if (gives && said.accept) {
      const isPersonal = question.type === 'prompt' && (personal(question.message) || this.#has(said.text ?? ''));
      if (!mayGive(site, isPersonal)) said = no();
    }
    await (said.accept ? dialog.accept(said.text) : dialog.dismiss()).catch(() => undefined);
    return said;
  }
}

async function soon<T>(work: Promise<T>): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<never>((_, no) => { timer = setTimeout(() => no(new Error('the page did not answer')), ASK_MS); });
  return Promise.race([work, late]).finally(() => clearTimeout(timer));
}
