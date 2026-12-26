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
export interface File { readonly headers: readonly Header[]; readonly body: Buffer }

/** FILES are what a page is made of, and what can be the same for everybody. */
export const FILES = ['Script', 'Stylesheet', 'Font', 'Image'] as const;
const isFile = (r: Request) => r.method() === 'GET' && FILES.some((f) => f.toLowerCase() === r.resourceType());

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

const MOST = 64 * 1024 * 1024;

export class Kept {
  readonly #files = new Map<string, File & { readonly until: number }>();
  #size = 0;
  /** get is the file at an address, while it may be given again. */
  get(url: string): File | undefined {
    const had = this.#files.get(url);
    return had && Date.now() < had.until ? had : undefined;
  }
  /** take keeps what a request brought. It is asked when all of it has arrived, because
   *  a file that was cut off begins like a whole one. */
  async take(r: Request): Promise<void> {
    if (!isFile(r) || this.get(r.url())) return;
    const got = await r.response(); if (!got) return;
    const headers = await got.headersArray(); const ms = keepsFor(got.status(), headers);
    if (ms > 0) this.add(r.url(), headers, await got.body(), ms);
  }
  /** give answers a request with the kept file, and says whether it did. It belongs in a
   *  route of the window. Those of a page are asked first, so a file that a check
   *  makes fail on purpose fails. */
  async give(route: Route): Promise<boolean> {
    const r = route.request(); if (!isFile(r) || offline.has(r.frame().page().context())) return false;
    const had = this.get(r.url()); if (!had) return false;
    await route.fulfill({ status: 200, headers: Object.fromEntries(had.headers.map((h) => [h.name, h.value])), body: had.body });
    return true;
  }
  /** add keeps a file for as long as the application allows. */
  add(url: string, headers: readonly Header[], body: Buffer, ms: number): void {
    if (ms <= 0) return;
    const size = this.#size - (this.#files.get(url)?.body.length ?? 0) + body.length;
    if (size > MOST) return;
    this.#size = size; this.#files.set(url, { headers: unpacked(headers), body, until: Date.now() + ms });
  }
}
