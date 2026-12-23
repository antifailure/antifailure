// What stood between a workflow and the page, that the runner could not use.
//
// A person clicks OK in a browser's own dialog, types into a card form that lives
// in a frame, and reads the tab a link opened. The runner did none of the three. It
// then looked at a page on which nothing had happened, did not find what was
// expected, and failed an application that works. What is noted here turns that
// into blocked, with the control named, so the reader knows whose limit it is.

import type { BrowserContext, Dialog, Frame, Page, Request } from 'playwright';
import { scrubReported } from './observe.ts';

/** Barrier is one control the runner met and could not use. */
export interface Barrier {
  /** what names it in a sentence, in the page's own words. */
  readonly what: string;
  /** asked says it is a question answered no. A page can report that no as an error, so
   *  this is the only one that can stand beside an error the page shows. */
  readonly asked: boolean;
}

/** How long a frame gets to say what is in it. A frame that is still loading holds
 *  the question open, and the snapshot must not wait for somebody else's page. */
const FRAME_MS = 2_000;

/** Barriers notes what one session could not use.
 *
 * It excuses only the step that met it. A question answered no early on would
 * otherwise excuse every failure after it, and blocked does not fail a build, so a
 * wrong fail would have become a real one that nobody sees. */
export class Barriers {
  readonly #page: Page;
  /** The step that is under way or was the last one. */
  #step = 0;
  /** Whether that step pressed something. A page that asks as it opens is not asking
   *  about anything the workflow did. */
  #pressed = false;
  #asks = new Set<string>();
  readonly #tabs = new Map<Page, number>();
  /** The first request of a tab that is not there yet, with the step that made it. A tab
   *  is only reported once its page answers, so without this a slow one would be read as
   *  nothing having opened. */
  readonly #opening = new Map<Request, number>();
  /** The frames with a form in them that were there before the last press. A chat box
   *  that is on every page keeps nobody from anything. */
  #before = new Set<Frame>();
  /** scrub takes this attempt's secrets out of a text. */
  #scrub: (text: string) => string = (text) => scrubReported(text, []);

  constructor(context: BrowserContext, page: Page) {
    this.#page = page;
    context.on('dialog', (dialog) => this.#asked(dialog));
    context.on('page', (tab) => {
      const [first] = this.#opening;
      if (first) this.#opening.delete(first[0]);
      if (nowhere(tab)) return;
      this.#tabs.set(tab, first?.[1] ?? this.#step);
      // A tab that closed itself was never something to read.
      tab.on('close', () => this.#tabs.delete(tab));
    });
    context.on('request', (r) => { if (r.isNavigationRequest() && beforeItsTab(r)) this.#opening.set(r, this.#step); });
    context.on('requestfailed', (r) => this.#opening.delete(r));
    let at = '';
    page.on('framenavigated', (frame) => {
      if (frame !== page.mainFrame()) return;
      const now = frame.url().replace(/#.*$/, '');
      if (now !== at) this.#clear();
      at = now;
    });
  }

  scrubWith(scrub: (text: string) => string): void {
    this.#scrub = scrub;
  }

  /** began says that a step starts, so what an earlier one met excuses nothing more.
   *  Typing leaves the frames alone: filling in a name does not make the card form next
   *  to it any less in the way. */
  async began(step: 'open' | 'press' | 'type'): Promise<void> {
    if (step === 'press') this.#before = new Set((await this.#forms()).map((f) => f.frame));
    if (step === 'open') this.#before = new Set();
    this.#step++;
    this.#pressed = step === 'press';
    this.#clear();
  }

  #clear(): void {
    this.#asks = new Set();
    this.#tabs.clear();
  }

  /** asked answers a dialog as Playwright does when nobody listens: a question gets
   *  a no, and a page that asks before it is left is left. */
  #asked(dialog: Dialog): void {
    const kind = dialog.type();
    if (this.#pressed && (kind === 'confirm' || kind === 'prompt')) this.#asks.add(dialog.message());
    void (kind === 'beforeunload' ? dialog.accept() : dialog.dismiss()).catch(() => undefined);
  }

  /** out is the only way a text of the page leaves here. A secret is taken out before the
   *  text is cut, because half of one is no longer recognised. */
  #out(text: string): string {
    return short(this.#scrub(text));
  }

  /** standing is everything the last step met and that is still in the way. */
  async standing(): Promise<Barrier[]> {
    const tabs = [...this.#tabs, ...this.#opening].filter(([, step]) => step === this.#step).map(([tab]) => tab);
    const forms = (await this.#forms()).filter((f) => !this.#before.has(f.frame));
    return [
      ...[...this.#asks].map((said) => ({ what: `the browser dialog "${this.#out(said)}", which it answered with no`, asked: true })),
      ...tabs.map((t) => ({ what: `the new tab at ${this.#out(withoutQuery(t.url()))}, which it did not follow`, asked: false })),
      ...forms.map((f) => ({ what: `the form in the frame "${this.#out(f.name)}"`, asked: false })),
    ];
  }

  async #forms(): Promise<{ frame: Frame; name: string }[]> {
    const frames = this.#page.frames().filter((f) => f !== this.#page.mainFrame());
    const names = await Promise.all(frames.map((f) => within(formIn(f), undefined)));
    return frames.flatMap((frame, i) => (names[i] === undefined ? [] : [{ frame, name: names[i] }]));
  }
}

/** nowhere says that a tab was opened for a download, which leaves it without an address. */
export function nowhere(tab: Page): boolean {
  return tab.url() === '';
}

/** beforeItsTab says whether a request was made for a tab that does not exist yet,
 *  which Playwright says by refusing to name its frame. */
function beforeItsTab(request: Request): boolean {
  try {
    request.frame();
    return false;
  } catch {
    return true;
  }
}

/** formIn is the name of a frame a person could fill in, or undefined. A video or an
 *  advertisement is a frame too, and one with no form keeps nobody from anything. */
async function formIn(frame: Frame): Promise<string | undefined> {
  const holder = await frame.frameElement();
  if (!await holder.isVisible()) return undefined;
  const usable = await frame.evaluate(() => [...document.querySelectorAll<HTMLInputElement>(
    'input:not([type=hidden]), textarea, select, button[type=submit], form button:not([type])')]
    .some((e) => !e.disabled && e.checkVisibility({ visibilityProperty: true })));
  if (!usable) return undefined;
  const named = await holder.getAttribute('title') || await holder.getAttribute('aria-label') || await holder.getAttribute('name');
  return named || withoutQuery(frame.url());
}

async function within<T>(work: Promise<T>, otherwise: T): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<T>((done) => { timer = setTimeout(() => done(otherwise), FRAME_MS); });
  // A frame that went away while it was asked is not in the way any more.
  return Promise.race([work.catch(() => otherwise), late]).finally(() => clearTimeout(timer));
}

function short(text: string): string {
  const flat = text.replace(/\s+/g, ' ').trim();
  return flat.length > 80 ? `${flat.slice(0, 77)}...` : flat;
}

/** An address in a report never carries its query, which can hold a token. */
function withoutQuery(url: string): string {
  return url.replace(/[?#].*$/, '');
}

/** cannotUse is the sentence a blocked workflow ends with. The control goes first,
 *  because the report's table keeps only the start. */
export function cannotUse(what: readonly string[]): string {
  return `The runner cannot use ${what.join(' or ')}. So it did not finish this workflow, ` +
    'which says nothing about the application.';
}

/** excused is why an expectation that was not met does not count against the
 *  application, or undefined when it does. said is the error the page shows, and before
 *  is the one it showed when the last step began. */
export function excused(barriers: readonly Barrier[] | undefined, said: string | undefined, before?: string): string | undefined {
  const met = (barriers ?? []).filter((b) => said === undefined || b.asked);
  if (met.length === 0 || (said !== undefined && said === before)) return undefined;
  const why = cannotUse(met.map((b) => b.what));
  return said === undefined ? why : `${why} After that no, the page said: "${said}"`;
}

/** What a person calls each kind of field that text cannot be typed into. */
const CALLED: Readonly<Record<string, string>> = {
  'select-one': 'dropdown', 'select-multiple': 'dropdown', file: 'file upload', checkbox: 'checkbox', radio: 'radio button',
};

/** UnusableControl is thrown when a field is there and the runner has no way to use
 *  it, so the report names the field and not the browser library's call log. */
export class UnusableControl extends Error {
  constructor(type: string, name: string) {
    super(cannotUse([`the ${CALLED[type] ?? `${type} field`} "${name}"`]));
  }
}

/** untypable says whether a failed fill failed because the field takes no such text. */
export function untypable(err: unknown): boolean {
  return /is not an <input>|cannot be filled|Cannot type text into|Malformed value/.test(String(err));
}

/** spoken is the accessible name an anchored pattern was made from. */
export function spoken(pattern: RegExp): string {
  return pattern.source.replace(/^\^|\$$/g, '').replace(/\\(.)/g, '$1');
}
