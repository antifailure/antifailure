// The files an application says never change, kept for the whole inspection.
//
// Every check looks at the application in a window of its own, and a window starts
// with nothing. A page of this project's console has fifteen scripts, styles and fonts, so one
// inspection fetched 18,800 of them from a server that gives one address forty a
// second. The checks spent their time waiting for files they had already had, and
// two thirds of them were never reached.
//
// A browser asks once for a file that is marked this way. So does this. The first
// answer is always the application's own.

import type { BrowserContext, Request, Route } from 'playwright';

export interface Header { readonly name: string; readonly value: string }
export interface File { readonly headers: readonly Header[]; readonly body: Buffer; readonly data: boolean }

/** FILES are what a page is made of, and what can be the same for everybody. */
export const FILES = ['Script', 'Stylesheet', 'Font', 'Image'] as const;
const isFile = (r: Request) => FILES.some((f) => f.toLowerCase() === r.resourceType());
/** isData is what a script of the page asked for. Next.js loads the data of every page a
 *  menu leads to, which for this project's console was ten requests for each page
 *  opened. One that asks as somebody gets the application's own answer. Data is told
 *  apart by its address. An application that answers one address in two ways and does
 *  not say so with Vary gets its first answer again, as it does from any cache. */
const isData = (r: Request) => /^(?:fetch|xhr)$/.test(r.resourceType()) && r.headers()['authorization'] === undefined;
const mayKeep = (r: Request) => r.method() === 'GET' && (isFile(r) || isData(r));

/** offline are the windows that have no network. What such a window did not have
 *  before is not there, and handing it over would hide what a person sees. */
export const offline = new WeakSet<BrowserContext>();

/** keepsFor is how many milliseconds an answer may be given again, to anybody. It is
 *  nothing unless the application says so itself: a file for everybody, with a time. */
export function keepsFor(status: number, headers: readonly Header[]): number {
  const all = (name: string) => headers.filter((h) => h.name.toLowerCase() === name).map((h) => h.value.toLowerCase()).join(',');
  const said = all('cache-control').split(',').map((s) => s.trim());
  if (status !== 200 || all('set-cookie') !== '') return 0;
  if (said.some((s) => /^(?:no-store|no-cache|private)\b/.test(s)) || !(said.includes('public') || said.includes('immutable'))) return 0;
  if (all('vary').split(',').some((v) => !['', 'accept-encoding'].includes(v.trim()))) return 0;
  const seconds = Number(/^max-age="?(\d+)"?$/.exec(said.find((s) => s.startsWith('max-age=')) ?? '')?.[1] ?? 0) - (Number(all('age')) || 0);
  return Math.max(0, seconds * 1_000);
}

/** unpacked leaves out the headers that describe a body as it travelled. The body is
 *  held as the page reads it. */
export const unpacked = (headers: readonly Header[]): Header[] => headers.filter((h) => !/^(?:content-encoding|content-length|transfer-encoding)$/i.test(h.name));

/** asked are the headers a page sent, for the same request once more. */
const asked = (r: Request) => Object.fromEntries(Object.entries(r.headers()).filter(([k]) => !/^(?:host|cookie|accept-encoding|if-|range)/.test(k)));

const MOST = 64 * 1024 * 1024;

export class Kept {
  readonly #files = new Map<string, File & { readonly until: number }>();
  #changes = 0;
  #dataEnded = false;
  readonly #given = new WeakMap<BrowserContext, Set<string>>();
  readonly #asking = new Set<string>();
  #size = 0;
  /** get is the file at an address, while it may be given again. */
  get(url: string): File | undefined {
    const had = this.#files.get(url);
    return had && Date.now() < had.until ? had : undefined;
  }
  /** take keeps the file of a request that has arrived in full. It asks for the file once
   *  more, because what the browser tells of a script or a style is its text and not
   *  its bytes: another encoding is lost, and so is a mark at its start. It can also be
   *  empty without an error. When that fails nothing is kept, and the next window tries. */
  async take(r: Request): Promise<void> {
    const url = r.url(); if (!mayKeep(r) || this.get(url)) return;
    const changes = this.#changes;
    const seen = await r.response(); if (!seen || keepsFor(seen.status(), await seen.headersArray()) <= 0) return;
    if (this.#asking.has(url) || this.get(url)) return;
    this.#asking.add(url);
    try {
      const got = await r.frame().page().context().request.get(url, { maxRedirects: 0, timeout: 10_000, headers: asked(r) });
      const body = await got.body();
      if (isFile(r) || changes === this.#changes) this.add(url, got.headersArray(), body, keepsFor(got.status(), got.headersArray()), isData(r));
    } finally { this.#asking.delete(url); }
  }
  /** give answers a request with the kept file, and says whether it did. It belongs in a
   *  route of the window. Those of a page are asked first, so a file that a check
   *  makes fail on purpose fails. */
  async give(route: Route): Promise<boolean> {
    const r = route.request(); const had = mayKeep(r) ? this.get(r.url()) : undefined; if (!had) return false;
    // A request can come before its frame is known. Then nobody can say whether its window has a network.
    try {
      const window = r.frame().page().context(); if (offline.has(window)) return false;
      // A page that asks for the same data once more wants to know what is new. Whether
      // it asked for a fresh answer cannot be seen here, so the application is asked.
      if (had.data) { const given = this.#given.get(window) ?? new Set(); if (given.has(r.url())) return false; this.#given.set(window, given.add(r.url())); }
    } catch { return false; }
    // Of two headers with one name the last is given. A script, style, font or picture has no use for both.
    await route.fulfill({ status: 200, headers: Object.fromEntries(had.headers.map((h) => [h.name, h.value])), body: had.body });
    return true;
  }
  /** dataEnds is the last word about data: none is given and none is kept from here on.
   *  With the database stopped, a page that is given what it had before has no failed
   *  request, and what it shows a visitor who comes for the first time is never seen. */
  dataEnds(): void { this.#dataEnded = true; this.changed(); }
  /** changed forgets the data, and not the files. Somebody pressed a button that sends
   *  something, and a person who opens the page now sees what became of it. */
  changed(): void {
    this.#changes++;
    for (const [url, f] of this.#files) if (f.data) { this.#files.delete(url); this.#size -= f.body.length; }
  }
  /** add keeps a file for as long as the application allows. */
  add(url: string, headers: readonly Header[], body: Buffer, ms: number, data = false): void {
    if (ms <= 0 || (data && this.#dataEnded)) return;
    const size = this.#size - (this.#files.get(url)?.body.length ?? 0) + body.length;
    if (size > MOST) return;
    this.#size = size; this.#files.set(url, { headers: unpacked(headers), body, until: Date.now() + ms, data });
  }
}
