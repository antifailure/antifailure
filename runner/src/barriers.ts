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
  /** holds is what a frame has in it. A frame that is only there is in nobody's way, so
   *  it counts when the workflow needs something it holds. See needs. */
  readonly holds?: Held;
}

/** Held is the names of what a frame has to fill in and to press. */
export interface Held { readonly name: string; readonly fields: readonly string[]; readonly controls: readonly string[] }

/** How many questions are kept, and how much of each. A page can ask without end. */
const MOST_ASKED = 3;
/** How many tabs, and how many frames, are named. */
const MOST_NAMED = 3;
const MOST_SAID = 2_000;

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
  /** Each frame with a form in it, by its name and address, and the page it was first seen
   *  on. One that was on an earlier page too is part of the site and in nobody's way. */
  readonly #firstSeen = new Map<string, string>();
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

  /** began says that a step starts, so what an earlier one met excuses nothing more. */
  began(step: 'open' | 'press' | 'type'): void {
    this.#step++;
    this.#pressed = step === 'press';
    this.#clear();
  }

  /** clear forgets what was met, because the page moved on. */
  #clear(): void {
    this.#asks = new Set();
    this.#tabs.clear();
  }

  /** asked answers a dialog as Playwright does when nobody listens: a question gets
   *  a no, and a page that asks before it is left is left. */
  #asked(dialog: Dialog): void {
    const kind = dialog.type();
    if (this.#pressed && (kind === 'confirm' || kind === 'prompt')) this.#keep(dialog.message());
    void (kind === 'beforeunload' ? dialog.accept() : dialog.dismiss()).catch(() => undefined);
  }

  #keep(said: string): void {
    if (this.#asks.size < MOST_ASKED) this.#asks.add(flat(said).slice(0, MOST_SAID));
  }

  /** out is the only way a text of the page leaves here. A secret is taken out before the
   *  text is cut, because half of one is no longer recognised, and after its spaces are
   *  made one, because that can change one as well. */
  #out(text: string): string {
    return cut(this.#scrub(flat(text)));
  }

  /** standing is everything the last step met and that is still in the way. */
  async standing(): Promise<Barrier[]> {
    const tabs = [...this.#tabs, ...this.#opening].filter(([, step]) => step === this.#step).map(([tab]) => tab).slice(0, MOST_NAMED);
    const forms = await this.#forms();
    return [
      ...[...this.#asks].map((said) => ({ what: `the browser dialog "${this.#out(said)}", which it answered with no`, asked: true })),
      ...tabs.map((t) => ({ what: `the new tab at ${this.#out(withoutQuery(t.url()))}, which it did not follow`, asked: false })),
      ...forms.map((f) => ({ what: `the form in the frame "${this.#out(f.name)}"`, asked: false, holds: f })),
    ];
  }

  async #forms(): Promise<Held[]> {
    const frames = this.#page.frames().filter((f) => f !== this.#page.mainFrame());
    const page = withoutQuery(this.#page.url());
    const held = await Promise.all(frames.map(async (f) => ({ url: withoutQuery(f.url()), form: await within(formIn(f), undefined) })));
    return held.flatMap(({ url, form }) => {
      if (form === undefined) return [];
      const key = `${form.name} ${url}`;
      if (!this.#firstSeen.has(key)) this.#firstSeen.set(key, page);
      return this.#firstSeen.get(key) === page ? [form] : [];
    }).slice(0, MOST_NAMED);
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

/** formIn is what a frame holds that a person could fill in, or undefined. A video or an
 *  advertisement is a frame too, and one with no form keeps nobody from anything. */
async function formIn(frame: Frame): Promise<Held | undefined> {
  const holder = await frame.frameElement();
  if (!await holder.isVisible()) return undefined;
  const { fields, controls } = await frame.evaluate(() => {
    const seen = <T extends HTMLElement>(of: string) => [...document.querySelectorAll<T>(of)].filter((e) => !(e as unknown as HTMLInputElement).disabled && e.checkVisibility({ visibilityProperty: true }));
    const name = (e: HTMLElement) => (e.getAttribute('aria-label') || (e as HTMLInputElement).labels?.[0]?.textContent || e.getAttribute('placeholder')
      || (e.matches('button') ? e.textContent : e.matches('[type=submit]') ? (e as HTMLInputElement).value : '') || e.getAttribute('name') || '').replace(/\s+/g, ' ').trim();
    return {
      fields: seen('input:not([type=hidden]):not([type=submit]):not([type=button]), textarea, select').map(name),
      controls: seen('button[type=submit], form button:not([type]), input[type=submit]').map(name),
    };
  });
  if (fields.length + controls.length === 0) return undefined;
  const named = await holder.getAttribute('title') || await holder.getAttribute('aria-label') || await holder.getAttribute('name');
  return { name: named || withoutQuery(frame.url()), fields, controls };
}

async function within<T>(work: Promise<T>, otherwise: T): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<T>((done) => { timer = setTimeout(() => done(otherwise), FRAME_MS); });
  // A frame that went away while it was asked is not in the way any more.
  return Promise.race([work.catch(() => otherwise), late]).finally(() => clearTimeout(timer));
}

function flat(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}

function cut(text: string): string {
  return text.length > 80 ? `${text.slice(0, 77)}...` : text;
}

/** Words of a name that a task can hold without meaning the thing. */
const PLAIN = new Set(['your', 'this', 'that', 'with', 'from', 'here', 'type', 'enter', 'write', 'please', 'name', 'text', 'first', 'last', 'more', 'have']);

/** words are the ones in a name that say what it is. */
function words(name: string): string[] {
  return (name.toLowerCase().match(/[\p{L}\p{N}]+/gu) ?? []).filter((w) => w.length > 3 && !PLAIN.has(w));
}

/** needs says whether a workflow needs what a frame holds: its own words name a field that
 *  the page itself does not have and the frame does, or name a button in the frame. "Press
 *  Send invoice" does not name the Send of a chat box, so a button counts only when its
 *  whole name stands there and is not the start of a longer one. */
export function needs(said: string, page: { readonly fields: readonly string[]; readonly controls: readonly string[] }, holds: Held): boolean {
  const task = new Set(words(said));
  const here = new Set(page.fields.flatMap(words));
  if (holds.fields.flatMap(words).some((w) => task.has(w) && !here.has(w))) return true;
  return holds.controls.some((name) => name !== '' && !page.controls.includes(name)
    && new RegExp(`(?<![\\p{L}\\p{N}])${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?=\\s*(?:$|[.,;:!?"']|(?:and|then|to|with|by|in|on|for|at|the)\\b))`, 'iu').test(said));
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
