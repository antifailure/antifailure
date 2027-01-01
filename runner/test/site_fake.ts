// A fake browser session for the tests that prove what a run reports. It is not
// a test file (its name does not end in .test.ts), so the suite does not run it
// on its own. It records every navigation and every request a page load makes
// the way the real session records them: through the same ReachedLog, so the
// dedup and the clear after a sign in are the real rules, not a copy.
import { ReachedLog } from '../src/observe.ts';
import type { Evidence, Session } from '../src/browser.ts';
import type { Page, Persona } from '../src/login.ts';
import type { Snapshot } from '../src/workflow.ts';
import type { InboxSource, Message } from '../src/inbox.ts';

export const BASE = 'http://127.0.0.1:1';

/** A request a page load makes, after the load itself. */
export interface Reach { method: string; url: string }

/** One page of the fake site. Clicking a control moves to the page its
 *  transition names. */
export interface PageDef {
  readonly url: string;
  readonly controls?: readonly string[];
  readonly text?: string;
  readonly status?: number;
  readonly transitions?: Readonly<Record<string, string>>;
}

export interface SiteOptions {
  /** The pages by key. The key 'start' is where a navigation lands unless
   *  route says otherwise. */
  readonly pages: Readonly<Record<string, PageDef>>;
  /** Which page key a navigation to url lands on. */
  readonly route?: (url: string) => string;
  /** Requests every navigation makes, after the navigation's own request. */
  readonly alsoReach?: readonly Reach[];
  /** The requests the page could not make, as the evidence lists them. */
  readonly failed?: readonly string[];
  /** The browser's console text, which a page can print an address into. */
  readonly console?: readonly string[];
  /** Whether a sign in's page shows its signed in state. False means the page
   *  shows neither outcome, which is the sign in that did not settle. */
  readonly settles?: boolean;
  /** What a navigation to an address throws, if anything: the message the
   *  browser gives when it cannot load one. Undefined means the navigation works. */
  readonly refuses?: (url: string) => string | undefined;
  /** What typing a value throws, if anything: the message the browser gives
   *  when a field is on the page and cannot be typed into. */
  readonly fillFails?: (value: string) => string | undefined;
  /** What a read of an address answers, for the access probe. */
  readonly answers?: (url: string) => { status: number; body: string };
}

/** SiteSession is the browser an attempt drives. */
export class SiteSession {
  readonly #options: SiteOptions;
  readonly #log = new ReachedLog(1_000);
  #current = 'start';

  constructor(options: SiteOptions) {
    this.#options = options;
  }

  #page(): PageDef {
    const page = this.#options.pages[this.#current];
    if (!page) throw new Error(`the fake site has no page ${this.#current}`);
    return page;
  }

  #navigate(url: string): void {
    const u = new URL(url);
    this.#log.add('GET', u.pathname + u.search);
    this.#current = this.#options.route?.(url) ?? 'start';
    for (const r of this.#options.alsoReach ?? []) {
      const ru = new URL(r.url);
      this.#log.add(r.method, ru.pathname + ru.search);
    }
  }

  page(): Page {
    const session = this;
    return {
      async goto(url: string) {
        const refused = session.#options.refuses?.(url);
        if (refused !== undefined) throw new Error(refused);
        session.#navigate(url);
      },
      async fill(_field: RegExp, value: string) {
        const failed = session.#options.fillFails?.(value);
        if (failed !== undefined) throw new Error(failed);
      },
      async check() {},
      async has() { return true; },
      async click(control: RegExp) {
        const page = session.#page();
        const name = (page.controls ?? []).find((c) => control.test(c));
        const next = name === undefined ? undefined : page.transitions?.[name];
        if (next !== undefined) session.#current = next;
      },
      async waitForAny(patterns: readonly RegExp[]) {
        if (session.#options.settles === false) return null;
        // The first pattern is a signed in one: the settle order puts the signed in
        // patterns before the refusals, so this reads as signed in.
        return patterns[0] ?? null;
      },
      async text() { return session.#page().text ?? 'Welcome.'; },
      url() { return session.#page().url; },
    };
  }

  async snapshot(): Promise<Snapshot> {
    const page = this.#page();
    return {
      url: page.url, title: 'The page', fields: [], controls: [...(page.controls ?? [])],
      submits: [], unnamed: 0, text: page.text ?? 'Welcome.', ...(page.status ? { status: page.status } : {}),
    };
  }

  reached(): { method: string; path: string }[] {
    return this.#log.list();
  }

  markSignedIn(): void {
    this.#log.clear();
  }

  async reach(url: string): Promise<{ status: number; body: string }> {
    return this.#options.answers?.(url) ?? { status: 200, body: '' };
  }

  async close(): Promise<Evidence> {
    return { console: [...(this.#options.console ?? [])], failed: [...(this.#options.failed ?? [])], dom: [], responses: [] };
  }

  /** As the Session type the runner's functions accept. */
  asSession(): Session {
    return this as unknown as Session;
  }
}

/** inboxFor is an inbox that issues one message, carrying the link. */
export function inboxFor(link: string): InboxSource {
  const message: Message = { seq: 1, at: '2026-12-12T00:00:00Z', provider: 'test', kind: 'mail', link };
  return {
    async list() { return [message]; },
    async issue() { return message; },
  };
}

/** A persona that signs in through a magic link the inbox holds. */
export function magicPersona(): Persona {
  return { name: 'member', email: 'member@example.test', login: 'magic_link' };
}

/** everyString lists every string value inside a parsed document, at any depth. */
export function everyString(value: unknown): string[] {
  if (typeof value === 'string') return [value];
  if (Array.isArray(value)) return value.flatMap(everyString);
  if (value !== null && typeof value === 'object') return Object.values(value).flatMap(everyString);
  return [];
}
