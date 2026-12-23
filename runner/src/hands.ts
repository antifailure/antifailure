// How a workflow gets past what a page puts between a person and the button.
//
// A person answers the browser's question, types into the card form in a frame,
// follows the tab a link opened, closes the cookie banner and scrolls to the row they
// want, and thinks about none of it. The planners decide what to press by name, so
// this is where a name is found in whichever frame or tab has it and is pressed there.
//
// Everything stays in the session's one browser context. The rules on what the
// browser may reach are set on that context, so a second one would be a way past them.

import type { BrowserContext, FileChooser, Frame, Page as PWPage } from 'playwright';
import type { Question, Reply } from './asked.ts';
import type { Sample } from './samples.ts';
import type { Page } from './login.ts';
import type { Snapshot } from './workflow.ts';
import { Giver, mayGive, personal, type Handle } from './giving.ts';
import { CannotUse, nowhere, withoutQuery, type Barriers } from './barriers.ts';
import { NOTHING, consequences, destructive } from './harm.ts';

/** WorkingPage is a page as a workflow uses it. */
export interface WorkingPage extends Page {
  /** choose picks the option with this label. */
  choose(field: RegExp, option: string): Promise<void>;
  untick(field: RegExp): Promise<void>;
  attach(field: RegExp, sample: Sample): Promise<void>;
  press(key: string): Promise<void>;
  hover(control: RegExp): Promise<void>;
}

export interface WorkOptions {
  /** ask answers a dialog of the browser's own. */
  readonly ask: (q: Question) => Promise<Reply>;
  /** note keeps something the session did by itself, as a step in the report. */
  readonly note: (step: string) => void;
  /** person is what this run knows of the person it signs in as. */
  readonly person: () => readonly string[];
  /** own says whether an address is the application's. */
  readonly own: (url: string) => boolean;
  /** allowed says whether the egress rules allow an address that is not. */
  readonly allowed: (url: string) => boolean;
}

/** WorkingField is a form field with what a planner needs to answer it. */
export interface WorkingField {
  readonly name: string;
  readonly type: string;
  readonly filled: boolean;
  readonly required: boolean;
  readonly options?: readonly string[];
  readonly chosen?: string;
  readonly accept?: string;
  readonly min?: string;
  readonly max?: string;
  readonly step?: string;
}

/** Reading is one look at the page and every frame a person can see in it. */
export interface Reading {
  readonly fields: readonly WorkingField[];
  readonly controls: readonly string[];
  readonly submits: readonly string[];
  /** opens are the controls that say something opens from them. */
  readonly opens: readonly string[];
  /** windows are the controls that stand in a window over the page, with what it says. */
  readonly windows: NonNullable<Snapshot['windows']>;
  readonly unnamed: number;
  readonly unnamedRequired: number;
  /** drawn names each canvas, on a page that offers nothing else to use. */
  readonly drawn: readonly string[];
  /** unread says that a list was still growing where the runner stopped scrolling. */
  readonly unread: boolean;
  /** text is what the application says: the page and the frames of its own. */
  readonly text: string;
  /** elsewhere is what frames of other sites say. It is never what the application says. */
  readonly elsewhere: readonly { readonly frame: string; readonly text: string }[];
  /** stranger names a page of another site and what it asked for that it does not get. */
  readonly stranger?: string;
  /** own is the text of the page itself, without its frames. */
  readonly own: string;
}

const FRAME_MS = 2_000;
const TAB_MS = 30_000;
/** How far a list that keeps growing is followed, and how long a page that shows nothing
 *  new is scrolled before its end is tried. */
const MOST_SCROLLS = 40;
/** How many dialogs of one attempt are answered. A page can ask in a loop, and a model is
 *  paid for each answer. */
const MOST_DIALOGS = 10;
const QUIET_SCROLLS = 3;

/** Hands is the state of one session while a workflow uses it. */
export class Hands {
  readonly #barriers: Barriers;
  readonly #note: (step: string) => void;
  readonly #giver: Giver;
  readonly #switched: (to: PWPage) => void;
  readonly #settle: () => Promise<void>;
  /** The tabs, with the one in use last. */
  readonly #tabs: PWPage[];
  /** What each offered name stands for, from the last look. */
  #offered = new Map<string, Handle>();
  #chooser: { readonly chooser: FileChooser; readonly name: string } | undefined;
  #lastPressed = '';
  #asked = 0;
  #scrolls = 0;
  /** How many scrolls in a row showed nothing new. */
  #still = 0;
  /** Set when a list was still growing where the runner stopped. */
  #unread = false;
  #lastText = '';
  #scrolledAt = '';
  readonly #hovered = new Set<string>();

  constructor(context: BrowserContext, page: PWPage, barriers: Barriers, options: WorkOptions, session: {
    readonly switched: (to: PWPage) => void; readonly settle: () => Promise<void>;
  }) {
    this.#tabs = [page];
    this.#barriers = barriers;
    this.#note = options.note;
    this.#giver = new Giver(barriers, options);
    this.#switched = session.switched;
    this.#settle = session.settle;
    barriers.answerWith(async (dialog, q) => {
      const many = q.type !== 'beforeunload' && ++this.#asked > MOST_DIALOGS;
      const reply = await this.#giver.answer(dialog, q, async () => (many ? { accept: false, unexpected: true } : options.ask(q)));
      const asked = `"${barriers.out(q.message)}"`;
      if (many) {
        if (this.#asked === MOST_DIALOGS + 1) this.#note(`The page kept asking, so every question after the first ${MOST_DIALOGS} was answered with Cancel`);
      } else if (q.type === 'alert') this.#note(`The browser said ${asked}`);
      else if (reply.why) this.#note(`The browser asked ${asked}. ${reply.why}, so the answer was Cancel`);
      else if (reply.unexpected) this.#note(`The browser asked ${asked}. This workflow says nothing about that, so the answer was Cancel`);
      else if (q.type !== 'beforeunload') this.#note(`Answered the browser dialog ${asked} with ${reply.accept ? 'OK' : 'Cancel'}${reply.accept && reply.text !== undefined ? ' and an answer' : ''}`);
      return reply;
    }, (frame, held) => this.#giver.withheld(frame, held));
    this.#giver.watch(page);
    context.on('page', (tab) => this.#came(tab));
    this.#chooses(page);
  }

  #page(): PWPage { return this.#tabs.at(-1)!; }

  #at(page: PWPage): string { return this.#barriers.out(withoutQuery(page.url())); }

  #chooses(page: PWPage): void {
    page.on('filechooser', (chooser) => { this.#chooser = { chooser, name: this.#lastPressed || 'File' }; });
  }

  #came(tab: PWPage): void {
    if (tab.isClosed() || nowhere(tab)) return;
    this.#tabs.push(tab);
    this.#giver.watch(tab);
    this.#chooses(tab);
    this.#switched(tab);
    this.#note(`Followed the new tab at ${this.#at(tab)}`);
    tab.on('close', () => {
      const at = this.#tabs.indexOf(tab);
      if (at < 0) return;
      const current = tab === this.#page();
      this.#tabs.splice(at, 1);
      if (!current) return;
      this.#switched(this.#page());
      this.#note(`The tab closed, back to ${this.#at(this.#page())}`);
    });
  }

  /** arrived waits for a tab that a press asked for and that has not answered yet. */
  async arrived(): Promise<void> {
    const until = Date.now() + TAB_MS;
    while (this.#barriers.opening() && Date.now() < until) await pause(100);
    await this.ready();
    await this.#page().waitForLoadState('domcontentloaded', { timeout: TAB_MS }).catch(() => undefined);
  }

  /** ready waits until the page in use can be opened and nothing of it is missed. */
  async ready(): Promise<void> {
    await this.#giver.ready(this.#page());
  }

  /** goBack returns to the tab before the one in use, and leaves that one open. */
  goBack(): boolean {
    if (this.#tabs.length < 2) return false;
    this.#tabs.pop();
    this.#switched(this.#page());
    this.#note(`Went back to the tab at ${this.#at(this.#page())}`);
    return true;
  }

  /** read looks at the page and at each frame on it that can be seen. */
  async read(): Promise<Reading> {
    const page = this.#page();
    for (const handle of this.#offered.values()) void handle.dispose().catch(() => undefined);
    const offered = new Map<string, Handle>();
    const fields: WorkingField[] = [];
    const controls: string[] = [];
    const submits: string[] = [];
    const opens: string[] = [];
    const windows: { control: string; says: string; form: boolean }[] = [];
    const drawn: string[] = [];
    const texts: string[] = [];
    const elsewhere: { frame: string; text: string }[] = [];
    let stranger: string | undefined;
    let unnamed = 0;
    let unnamedRequired = 0;
    for (const frame of page.frames()) {
      const main = frame === page.mainFrame();
      const seen = await within(look(frame, main, (t) => this.#barriers.out(t, 60)), main ? 30_000 : FRAME_MS);
      if (!seen) continue;
      const site = await this.#giver.site(frame);
      // What a frame of another site says is not what the application says. A whole page
      // of another site is where the workflow went, so that is read.
      if (main || site.whose === 'own') texts.push(seen.text);
      else elsewhere.push({ frame: seen.holder || withoutQuery(frame.url()), text: seen.text });
      if (site.whose === 'foreign') {
        // An advert can have a field called Email. What a workflow types goes only to the
        // application and to hosts the rules name.
        if (!main) continue;
        if (seen.fields.length > 0) stranger = `the fields of the page at ${withoutQuery(frame.url())}, ${site.why}`;
        seen.fields.length = 0;
      }
      const free = (name: string): string => {
        if (!offered.has(name)) return name;
        const beside = main ? name : `${name} (in the frame "${seen.holder}")`;
        for (let n = 2; ; n++) {
          const next = beside === name || offered.has(beside) ? `${beside} (${n})` : beside;
          if (!offered.has(next)) return next;
        }
      };
      for (const [i, f] of seen.fields.entries()) {
        if (!mayGive(site, personal(f.name, f.type))) {
          if (main) stranger = `the field "${f.name}" of the page at ${withoutQuery(frame.url())}, ${site.why}`;
          continue;
        }
        const name = free(f.name);
        offered.set(name, seen.fieldHandles[i]!);
        fields.push({ ...f, name });
      }
      for (const [i, c] of seen.controls.entries()) {
        // A button may carry the name of a field beside it, as a list and its box do.
        const name = controls.includes(c.name) || offered.has(c.name) ? free(c.name) : c.name;
        offered.set(name, seen.controlHandles[i]!);
        controls.push(name);
        if (c.submits) submits.push(name);
        if (c.opens) opens.push(name);
        if (c.window) windows.push({ control: name, ...c.window });
      }
      unnamed += seen.unnamed;
      unnamedRequired += seen.unnamedRequired;
      drawn.push(...seen.drawn);
    }
    const waiting = this.#chooser;
    const from = await waiting?.chooser.element().ownerFrame().catch(() => null);
    if (waiting && from && mayGive(await this.#giver.site(from), false)) {
      const { chooser, name } = waiting;
      const element = chooser.element() as Handle;
      const accept = await element.getAttribute('accept').catch(() => null);
      const field = `${name} (file)`;
      offered.set(field, element);
      fields.push({ name: field, type: 'file', filled: false, required: true, ...(accept ? { accept } : {}) });
    }
    this.#offered = offered;
    this.#lastText = texts.join('\n');
    return {
      fields, controls, submits, opens, windows, unnamed, unnamedRequired,
      drawn: fields.length + controls.length === 0 ? drawn : [],
      unread: this.#unread, text: this.#lastText, elsewhere, own: texts[0] ?? '',
      ...(stranger === undefined ? {} : { stranger }),
    };
  }

  /** find is the element an offered name stands for, looked up again when the page has
   *  drawn itself anew since. */
  async find(name: RegExp): Promise<Handle | undefined> {
    const known = this.#named(name);
    if (known && await known.evaluate((e) => e.isConnected).catch(() => false)) return known;
    await this.read();
    return this.#named(name);
  }

  #named(name: RegExp): Handle | undefined {
    for (const [offered, handle] of this.#offered) if (name.test(offered)) return handle;
    return undefined;
  }

  async fill(at: Handle, name: string, value: string): Promise<void> {
    await this.#giver.fill(at, name, value);
  }

  async choose(at: Handle, name: string, option: string): Promise<void> {
    await this.#giver.choose(at, name, option);
  }

  async key(key: string): Promise<void> {
    await this.#giver.key(this.#page(), key);
  }

  async attach(at: Handle, name: string, sample: Sample): Promise<void> {
    const waiting = this.#chooser?.chooser;
    this.#chooser = undefined;
    await this.#giver.attach(at, name, sample, waiting?.element() === at ? waiting : undefined);
  }

  /** tick sets a checkbox, a switch or a radio, drawn by the browser or by the page. */
  async tick(at: Handle, name: string, on: boolean): Promise<void> {
    if (await ticked(at) === on) return;
    // A page that draws its own box hides the real one below it, and pressing the
    // label is what a person does then.
    const label = (await at.evaluateHandle((e) => {
      const own = (e as HTMLInputElement).labels?.[0];
      return own && own.checkVisibility() ? own : e;
    })).asElement() as Handle;
    const box = await at.boundingBox();
    const drawn = box !== null && box.width > 4 && box.height > 4 && await at.evaluate((e) => getComputedStyle(e).opacity !== '0');
    // The middle of a label can be a link to the terms, so the box is pressed when there is one.
    await this.#giver.tick(at, name, () => this.press(drawn ? at : label, name));
    if (await ticked(at) !== on) throw new CannotUse(`the checkbox "${name}", which did not change when it was pressed`);
  }

  async press(at: Handle, name: string): Promise<void> {
    this.#lastPressed = name;
    this.#chooser = undefined;
    await this.#reach(at, name, (timeout) => at.click({ timeout, noWaitAfter: true }));
  }

  async hover(at: Handle, name: string): Promise<void> {
    await this.#reach(at, name, (timeout) => at.hover({ timeout }));
  }

  /** reach does something at an element, and closes what covers it first. */
  async #reach(at: Handle, name: string, act: (timeout: number) => Promise<void>): Promise<void> {
    const page = this.#page();
    const first = await act(3_000).then(() => undefined, (err: unknown) => err);
    if (first === undefined || page.isClosed()) return;
    if (/not enabled/.test(String(first)) && await at.isDisabled().catch(() => false)) {
      throw new CannotUse(`"${name}", which the page keeps switched off`);
    }
    const covered = /intercepts pointer events/.test(String(first)) ? await this.#uncoverFor(at, name) : undefined;
    // Tried again either way, because a page that is still loading lifts its own cover.
    await act(7_000).catch((err: unknown) => {
      if (!page.isClosed()) throw covered === undefined ? err : new CannotUse(`"${name}", which "${covered}" covers`);
    });
  }

  /** uncoverFor closes the banner or window that lies over an element, or says what it is
   *  when there is no way to close it that decides nothing. */
  async #uncoverFor(at: Handle, name: string): Promise<string | undefined> {
    const first = await this.#cover(at);
    if (!first) return undefined;
    const what = this.#barriers.out(first.text) || 'something with no text';
    const way = wayOut(first.says, first.offers);
    if (way) {
      const button = (await first.found.evaluateHandle((f, i) => f.buttons[i]!, way.at)).asElement() as Handle;
      await button.click({ timeout: 5_000, noWaitAfter: true });
    } else if (first.window) {
      await this.key('Escape').catch(() => undefined);
    } else return what;
    await this.#settle();
    if (!way && await this.#cover(at)) return what;
    this.#note(`Closed "${what}", which covered ${this.#barriers.out(name)}, by pressing ${way ? this.#barriers.out(way.name) : 'Escape'}`);
    return undefined;
  }

  /** cover is what lies over the middle of an element, in the page or in its own frame. */
  async #cover(at: Handle) {
    const box = await at.boundingBox();
    if (!box) return undefined;
    const main = this.#page().mainFrame();
    const own = await at.ownerFrame() ?? main;
    const look = async (frame: Frame, spot: { x: number; y: number }) => {
      const found = await frame.evaluateHandle(findCover, { ...spot, target: own === frame ? at : null });
      const { text, says = '', offers, window } = await found.evaluate((f) => ({ text: f.text, says: f.says, offers: f.offers, window: f.window }));
      return text === undefined ? undefined : { found, text, says, offers, window };
    };
    const over = await look(main, { x: box.x + box.width / 2, y: box.y + box.height / 2 });
    if (over || own === main) return over;
    return look(own, await at.evaluate((e) => { const r = e.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; }));
  }

  /** uncover looks for more of the page when nothing on it helps any further, the way a
   *  person points at a menu and then scrolls. It says what it did, or undefined when
   *  the page has no more to show. */
  async uncover(names: readonly string[]): Promise<string | undefined> {
    const page = this.#page();
    const before = new Set(this.#offered.keys());
    const grew = async () => { await this.#settle(); return (await this.read()).controls.some((c) => !before.has(c)); };
    const spots = await page.mainFrame().evaluateHandle(hoverSpots, names.map((n) => n.toLowerCase()));
    const count = await spots.evaluate((s) => s.length);
    for (let i = 0; i < Math.min(count, 8); i++) {
      const spot = (await spots.evaluateHandle((s, n) => s[n]!.at, i)).asElement() as Handle | null;
      const name = await spots.evaluate((s, n) => s[n]!.name, i);
      const key = `${withoutQuery(page.url())} ${name}`;
      if (!spot || this.#hovered.has(key)) continue;
      this.#hovered.add(key);
      if (!await spot.hover({ timeout: 2_000 }).then(() => true, () => false)) continue;
      await pause(250);
      if (await grew()) return `Pointed at ${name}`;
    }
    // The count of scrolls is the attempt's. A feed can change its address with every
    // scroll, and starting again each time would never end.
    if (this.#scrolledAt !== withoutQuery(page.url())) {
      this.#scrolledAt = withoutQuery(page.url());
      this.#still = 0;
    }
    // A long page that is all there already is not walked to its end. The end itself is
    // tried once, because that is where a list asks for its next part.
    while (this.#still <= QUIET_SCROLLS) {
      const place = await page.evaluate(scrollPlace).catch(() => undefined);
      if (!place) return undefined;
      if (this.#scrolls >= MOST_SCROLLS) return undefined;
      this.#scrolls++;
      const old = this.#lastText;
      await page.mouse.move(place.x, place.y);
      await page.mouse.wheel(0, this.#still === QUIET_SCROLLS ? place.left : place.by);
      await pause(150);
      await this.#settle();
      await this.read();
      if (this.#lastText !== old) {
        this.#still = 0;
        // Said now, because the look that follows is the one that is judged.
        this.#unread = this.#scrolls >= MOST_SCROLLS;
        return 'Scrolled down';
      }
      this.#still++;
    }
    return undefined;
  }
}

async function ticked(at: Handle): Promise<boolean> {
  return at.evaluate((e) => (e.matches('input') ? (e as HTMLInputElement).checked : e.getAttribute('aria-checked') === 'true'));
}

function pause(ms: number): Promise<void> {
  return new Promise((done) => { setTimeout(done, ms); });
}

async function within<T>(work: Promise<T>, ms: number): Promise<T | undefined> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<undefined>((done) => { timer = setTimeout(() => done(undefined), ms); });
  return Promise.race([work.catch(() => undefined), late]).finally(() => clearTimeout(timer));
}

/** look reads one frame, and keeps a handle on each thing it offers so that what is
 *  pressed later is what was read, and not another of the same name. */
async function look(frame: Frame, main: boolean, out: (text: string) => string) {
  let holder = '';
  if (!main) {
    // The error page of a refused address is the browser's text and not the page's.
    if (frame.url().startsWith('chrome-error:')) return undefined;
    for (let f: Frame | null = frame; f?.parentFrame(); f = f.parentFrame()) {
      if (!await (await f.frameElement()).isVisible()) return undefined;
    }
    const element = await frame.frameElement();
    holder = await element.getAttribute('title') || await element.getAttribute('aria-label')
      || await element.getAttribute('name') || withoutQuery(frame.url());
  }
  const read = await frame.evaluateHandle(readPage);
  const { fields, controls, unnamed, unnamedRequired, drawn, text } = await read.evaluate(
    ({ fieldElements: _f, controlElements: _c, ...rest }) => rest);
  const handles = async (of: 'fieldElements' | 'controlElements', count: number): Promise<Handle[]> => {
    const list = await read.evaluateHandle((r, key) => r[key], of);
    const all = await list.getProperties();
    return Array.from({ length: count }, (_, i) => all.get(String(i))!.asElement() as Handle);
  };
  const [fieldHandles, controlHandles] = await Promise.all([
    handles('fieldElements', fields.length), handles('controlElements', controls.length)]);
  await read.dispose();
  // What stands beside a control without a name is a piece of the page, so it is cut here,
  // where the secrets are known, and not in the page.
  for (const f of fields) {
    if (f.beside) f.name = out(f.beside);
    delete f.beside;
  }
  for (const c of controls) {
    if (c.beside) c.name = `${c.name} beside "${out(c.beside)}"`;
    delete c.beside;
  }
  return { holder, fields, controls, unnamed, unnamedRequired, drawn, text, fieldHandles, controlHandles };
}

/** readPage runs in the page. */
function readPage() {
  const all = (selector: string, root: Document | ShadowRoot = document): HTMLElement[] => {
    const out: HTMLElement[] = [];
    for (const e of root.querySelectorAll<HTMLElement>('*')) {
      if (e.matches(selector)) out.push(e);
      if (e.shadowRoot) out.push(...all(selector, e.shadowRoot));
    }
    return out;
  };
  const flat = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim();
  const visible = (e: Element) => e.checkVisibility({ visibilityProperty: true });
  const referred = (e: Element) => flat((e.getAttribute('aria-labelledby') ?? '').split(/\s+/).filter(Boolean)
    .map((id) => (e.getRootNode() as Document).getElementById(id)?.textContent ?? '').join(' '));
  const around = (e: Element): string => {
    for (let p = e.parentElement; p && p !== document.body; p = p.parentElement) {
      const t = flat(p.innerText);
      if (t) return t;
    }
    return '';
  };
  const fieldName = (e: HTMLElement): string => {
    const label = e.getAttribute('aria-label') || referred(e);
    if (label) return flat(label);
    const labels = (e as HTMLInputElement).labels;
    for (const l of labels ?? []) if (flat(l.textContent)) {
      // The options of a list inside its own label are not part of its name.
      const copy = l.cloneNode(true) as HTMLElement;
      copy.querySelectorAll('select, textarea').forEach((s) => s.remove());
      return flat(copy.textContent) || flat(l.textContent);
    }
    if (e.matches('[role=checkbox], [role=switch], [role=radio]') && flat(e.textContent)) return flat(e.textContent);
    return flat(e.getAttribute('placeholder') ?? e.getAttribute('name') ?? '');
  };
  const controlName = (e: HTMLElement): string => flat(e.getAttribute('aria-label')) || referred(e) || flat(e.getAttribute('title'))
    || flat(e.textContent) || flat(e.matches('input') ? (e as HTMLInputElement).value || e.getAttribute('alt') : '')
    || flat(e.querySelector('img[alt]')?.getAttribute('alt')) || flat(e.querySelector('svg title')?.textContent);

  const fields: {
    name: string; beside?: string; type: string; filled: boolean; required: boolean; options?: string[]; chosen?: string;
    accept?: string; min?: string; max?: string; step?: string;
  }[] = [];
  const fieldElements: HTMLElement[] = [];
  let unnamedRequired = 0;
  for (const e of all('input, textarea, select, [role=checkbox], [role=switch], [role=radio], [role=textbox], [contenteditable=""], [contenteditable=true]')) {
    const native = e.matches('input, textarea, select');
    const input = e as HTMLInputElement;
    if (native ? input.disabled || /^(?:hidden|submit|button|reset|image)$/.test(input.type) : e.getAttribute('aria-disabled') === 'true') continue;
    const file = native && input.type === 'file';
    // A page that draws its own upload button hides the real field behind it.
    if (!file && !visible(e)) {
      const label = native && /^(?:checkbox|radio)$/.test(input.type) ? input.labels?.[0] : undefined;
      if (!label || !visible(label)) continue;
    }
    const role = e.getAttribute('role');
    const type = native ? input.type || e.tagName.toLowerCase() : role === 'radio' ? 'radio' : role === 'checkbox' || role === 'switch' ? 'checkbox' : 'text';
    const chosenInGroup = () => {
      if (!native) return !!(e.closest('[role=radiogroup]') ?? e).querySelector('[aria-checked=true]') || e.getAttribute('aria-checked') === 'true';
      if (!input.name) return input.checked;
      return [...(input.form ?? document).querySelectorAll<HTMLInputElement>(`input[type="radio"][name="${CSS.escape(input.name)}"]`)].some((o) => o.checked);
    };
    const filled = type === 'radio' ? chosenInGroup() : type === 'checkbox' ? (native ? input.checked : e.getAttribute('aria-checked') === 'true')
      : native ? !!input.value : !!flat(e.textContent);
    const required = native ? input.required : e.getAttribute('aria-required') === 'true';
    const said = fieldName(e);
    const beside = said === '' && file ? around(e) : undefined;
    const name = said || (file ? 'File' : '');
    if (!name) {
      if (required && !filled) unnamedRequired++;
      continue;
    }
    const list = e.matches('select') ? e as unknown as HTMLSelectElement : undefined;
    const attr = (key: 'accept' | 'min' | 'max' | 'step') => (native && e.getAttribute(key) ? { [key]: e.getAttribute(key)! } : {});
    fields.push({
      name, type, filled, required,
      ...(beside === undefined ? {} : { beside }),
      ...(list ? {
        options: [...list.options].filter((o) => !o.disabled).map((o) => o.label.trim()),
        ...(list.selectedOptions[0] ? { chosen: list.selectedOptions[0].label.trim() } : {}),
      } : {}),
      ...(type === 'radio' && (native ? input.checked : e.getAttribute('aria-checked') === 'true') ? { chosen: name } : {}),
      ...attr('accept'), ...attr('min'), ...attr('max'), ...attr('step'),
    });
    fieldElements.push(e);
  }

  const modal = all('dialog:modal, [aria-modal=true]').filter(visible).at(-1);
  // The window a control stands in: a dialog, or something fixed that lies over other
  // controls. What it says decides whether a button in it may be pressed.
  const windowOf = (e: HTMLElement, all: readonly HTMLElement[]): HTMLElement | undefined => {
    for (let p = e.parentElement; p && p !== document.body; p = p.parentElement) {
      if (p.matches('dialog[open], [role=dialog], [role=alertdialog], [aria-modal=true]')) return p;
      const s = getComputedStyle(p);
      if (s.position !== 'fixed' && !(s.position === 'absolute' && s.zIndex !== 'auto')) continue;
      const over = p.getBoundingClientRect();
      const under = all.some((o) => { const r = o.getBoundingClientRect(); return !p!.contains(o) && r.width > 0 && r.left < over.right && r.right > over.left && r.top < over.bottom && r.bottom > over.top; });
      if (under) return p;
    }
    return undefined;
  };
  const says = (w: HTMLElement): string => {
    let text = flat(w.innerText);
    for (const b of [...w.querySelectorAll<HTMLElement>('button, a, [role=button]')].map((e) => flat(e.innerText)).reverse()) {
      const at = b === '' ? -1 : text.lastIndexOf(b);
      if (at >= 0) text = `${text.slice(0, at)} ${text.slice(at + b.length)}`;
    }
    return flat(`${w.getAttribute('aria-label') ?? ''} ${text}`);
  };
  const controls: { name: string; beside?: string; submits: boolean; opens: boolean; window?: { says: string; form: boolean } }[] = [];
  const controlElements: HTMLElement[] = [];
  let unnamed = 0;
  const pressable = all('button, a[href], [role=button], [role=link], input[type=submit], input[type=button], input[type=image], summary, ' +
    '[role=option], [role=menuitem], [role=menuitemcheckbox], [role=menuitemradio], [role=tab], [role=treeitem]').filter(visible);
  // What an open window offers comes first, because nothing behind it can be pressed.
  if (modal) pressable.sort((a, b) => Number(modal.contains(b)) - Number(modal.contains(a)));
  for (const e of pressable) {
    let name = controlName(e);
    let beside: string | undefined;
    const button = e.matches('button, [role=button], input');
    if (!name) {
      unnamed++;
      name = `unnamed ${button ? 'button' : 'link'}`;
      beside = around(e);
    } else if (name.length >= (button ? 160 : 60) || controls.some((c) => c.name === name)) continue;
    const w = windowOf(e, pressable);
    const form = !!w && [...w.querySelectorAll<HTMLInputElement>('input:not([type=hidden]), select, textarea')].some(visible);
    const submits = e.matches('button[type=submit], input[type=submit], input[type=image], form button:not([type])') && !(e as HTMLButtonElement).disabled;
    controls.push({ name, ...(beside === undefined ? {} : { beside }), submits, opens: e.hasAttribute('aria-haspopup') && e.getAttribute('aria-haspopup') !== 'false',
      // A window with a form in it can hold a page of text, so its title speaks for it.
      ...(w ? { window: { form, says: form ? flat(w.getAttribute('aria-label') ?? w.querySelector<HTMLElement>('h1, h2, h3, legend')?.innerText) : says(w) } } : {}) });
    controlElements.push(e);
  }
  const drawn = all('canvas').filter((c) => visible(c) && c.clientWidth >= 100 && c.clientHeight >= 100)
    .map((c) => flat(c.getAttribute('aria-label')) || flat(c.textContent));
  return { fields, fieldElements, controls, controlElements, unnamed, unnamedRequired, drawn, text: document.body?.innerText ?? '' };
}

/** findCover runs in the page: what lies over a point, all it says, and its buttons. */
function findCover({ x, y, target }: { x: number; y: number; target: Element | null }): {
  text?: string; says?: string; offers: string[]; buttons: HTMLElement[]; window: boolean;
} {
  const none = { offers: [], buttons: [], window: false };
  const top = document.elementFromPoint(x, y);
  if (!top || top.matches('iframe') || (target && (target.contains(top) || top.contains(target)))) return none;
  let cover: Element = top;
  let window = false;
  for (let e: Element | null = top; e && e !== document.body && e !== document.documentElement && !(target && e.contains(target)); e = e.parentElement) {
    const s = getComputedStyle(e);
    const dialog = e.matches('dialog, [role=dialog], [role=alertdialog], [popover]');
    if (dialog || /fixed|sticky/.test(s.position) || (s.position === 'absolute' && s.zIndex !== 'auto')) cover = e;
    window ||= dialog;
  }
  // The dark sheet behind a window is beside it and not around it.
  const shown = (e: Element) => e.checkVisibility({ visibilityProperty: true });
  if (!cover.querySelector('button, a, [role=button]')) {
    const beside = [...document.querySelectorAll('dialog[open], [role=dialog], [role=alertdialog]')].filter(shown).at(-1);
    if (beside && !(target && beside.contains(target))) { cover = beside; window = true; }
  }
  const inside = (root: Element | ShadowRoot): HTMLElement[] => [...root.querySelectorAll<HTMLElement>('*')]
    .flatMap((e) => [...(e.matches('button, a, [role=button], input[type=button], input[type=submit]') ? [e] : []), ...(e.shadowRoot ? inside(e.shadowRoot) : [])]);
  const flat = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim();
  const name = (e: HTMLElement) => flat(e.getAttribute('aria-label')) || flat(e.getAttribute('title')) || flat(e.textContent) || flat((e as HTMLInputElement).value);
  const buttons = [...inside(cover), ...(cover.shadowRoot ? inside(cover.shadowRoot) : [])].filter((e) => shown(e) && name(e) !== '');
  const text = [flat(cover.getAttribute('aria-label')), flat((cover as HTMLElement).innerText), flat(cover.shadowRoot?.textContent)].filter(Boolean).join(' ');
  // What it says apart from its buttons, because "Cancel" on one is not what it is about.
  let says = text;
  for (const b of buttons.map(name).reverse()) { const at = says.lastIndexOf(b); if (at >= 0) says = `${says.slice(0, at)} ${says.slice(at + b.length)}`; }
  return { text, says: flat(says), offers: buttons.map(name), buttons, window };
}

const COOKIES = /\bcookies?\b|\btracking technolog|\bconsent preferences\b/i;
/** The answers to a cookie banner, the one that shares least first. */
const LEAST: readonly RegExp[] = [
  /^(?:reject|decline|deny|refuse)\b|\b(?:necessary|essential|required)(?: cookies)? only\b|\bonly (?:the )?(?:necessary|essential|required)\b/i,
  /^(?:accept|agree|allow|i agree|i accept|got it|ok|okay|understood)\b/i,
];

/** wayOut is the button that takes a cover away and decides nothing, or none. Agreeing is
 *  for a cookie banner alone: "Delete this project?" has an OK as well. */
export function wayOut(text: string, offers: readonly string[]): { readonly at: number; readonly name: string } | undefined {
  const safe = (name: string) => !destructive(name) && consequences(name).every((c) => c === 'cancel');
  const pick = (way: RegExp) => {
    const at = offers.findIndex((name) => way.test(name.trim()) && safe(name));
    return at < 0 ? undefined : { at, name: offers[at]! };
  };
  const banner = COOKIES.test(text) && consequences(text).length === 0 && !destructive(text);
  if (banner) for (const way of [LEAST[0]!, ...NOTHING, LEAST[1]!]) { const found = pick(way); if (found) return found; }
  // In a window that asks whether to cancel something, Cancel can be the yes.
  for (const way of /\bcancel\w*\b[^?]*\?/i.test(text) ? NOTHING.slice(0, 2) : NOTHING) {
    const found = pick(way);
    if (found) return found;
  }
  return undefined;
}

/** hoverSpots runs in the page: where to point so that a menu opens. What hides one of
 *  the wanted names comes before what only says it opens something. */
function hoverSpots(wanted: readonly string[]): { at: Element; name: string }[] {
  const flat = (s: string | null | undefined) => (s ?? '').replace(/\s+/g, ' ').trim();
  const visible = (e: Element) => e.checkVisibility({ visibilityProperty: true });
  const spots: { at: Element; name: string }[] = [];
  const add = (at: Element | null | undefined) => {
    if (!at || at.matches('body, html, main') || !visible(at) || spots.some((s) => s.at === at)) return;
    spots.push({ at, name: flat(at.getAttribute('aria-label')) || flat((at as HTMLElement).innerText).slice(0, 60) || at.tagName.toLowerCase() });
  };
  for (const e of document.querySelectorAll('button, a[href], [role=button], [role=menuitem], [role=link]')) {
    if (visible(e) || !wanted.includes((flat(e.getAttribute('aria-label')) || flat(e.textContent)).toLowerCase())) continue;
    let shown = e.parentElement;
    let hidden: Element = e;
    while (shown && !visible(shown)) { hidden = shown; shown = shown.parentElement; }
    add(hidden.previousElementSibling);
    add(shown);
  }
  document.querySelectorAll('[aria-haspopup]:not([aria-haspopup=false])').forEach(add);
  return spots;
}

/** scrollPlace runs in the page: where to turn the wheel and how far, or undefined when
 *  everything has been scrolled to its end. */
function scrollPlace(): { x: number; y: number; by: number; left: number } | undefined {
  const root = document.scrollingElement;
  const left = (e: Element) => e.scrollHeight - e.clientHeight - e.scrollTop;
  if (root && left(root) > 40 && getComputedStyle(root).overflowY !== 'hidden') {
    return { x: innerWidth / 2, y: innerHeight / 2, by: innerHeight * 0.9, left: left(root) };
  }
  const boxes = [...document.querySelectorAll('*')].filter((e) => e !== root && left(e) > 40 && /auto|scroll/.test(getComputedStyle(e).overflowY) && e.checkVisibility())
    .map((e) => ({ e, r: e.getBoundingClientRect() })).filter(({ r }) => r.width > 40 && r.height > 40 && r.top < innerHeight && r.bottom > 0)
    .sort((a, b) => b.r.width * b.r.height - a.r.width * a.r.height);
  const box = boxes[0];
  return box && { x: box.r.x + box.r.width / 2, y: Math.max(1, box.r.top) + (Math.min(innerHeight, box.r.bottom) - Math.max(1, box.r.top)) / 2, by: box.r.height * 0.9, left: left(box.e) };
}
