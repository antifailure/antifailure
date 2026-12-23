// Requests the browser threw away because of the machine it runs on.
//
// Chromium drops every connection it is just opening when an address of the
// machine changes, and starting a container changes one. No switch turns that
// off. Such a request is made again from here and the page gets its answer.
//
// A server that cuts connections looks the same at the moment a request is
// lost, and that is a defect a customer has to hear of. So nothing is made
// again unless the browser itself says that the network changed about then.

import { createServer, type AddressInfo, type Socket } from 'node:net';
import type { Browser, CDPSession, Page as PWPage } from 'playwright';

/** Paused is what the browser says of a request it holds. */
export interface Paused {
  /** responseErrorReason is why there is no answer, in the browser's few words. */
  readonly responseErrorReason?: string;
  readonly requestId: string; readonly responseStatusCode?: number; readonly resourceType?: string;
  readonly responseHeaders?: readonly { readonly name: string; readonly value: string }[];
  readonly request: { readonly url: string; readonly method: string; readonly headers: Readonly<Record<string, string>> };
}

export interface Changes {
  /** near waits a moment for word of a change and answers whether one was seen
   *  about the time given. */
  readonly near: (at: number) => Promise<boolean>;
  readonly seen: () => number;
  readonly close: () => Promise<void>;
}

const ABOUT_MS = 1_500; const WORD_MS = 700;

/** changesOf asks the browser when the network changes. It keeps one connection
 *  that never finishes opening, to a door on this machine that never answers,
 *  and the browser gives the reason when it throws that one away. A change that
 *  lasts a tenth of a second is seen as well, which looking at the addresses
 *  every so often would miss. */
export async function changesOf(browser: Browser): Promise<Changes> {
  const sockets = new Set<Socket>(); const at: number[] = []; let closed = false; let count = 0;
  const door = createServer((s) => { sockets.add(s); s.on('error', () => undefined); s.on('close', () => sockets.delete(s)); });
  await new Promise<void>((ok) => door.listen(0, '127.0.0.1', ok));
  const context = await browser.newContext(); const page = await context.newPage();
  const url = `https://127.0.0.1:${(door.address() as AddressInfo).port}/`;
  const hold = (async () => {
    while (!closed) {
      const why = await page.goto(url, { timeout: 0 }).then(() => '', (e: unknown) => String(e));
      if (/ERR_NETWORK_CHANGED/.test(why)) { count++; at.push(Date.now()); if (at.length > 50) at.shift(); } else if (!closed) await new Promise((r) => setTimeout(r, 200));
    }
  })();
  const close = async () => { closed = true; await context.close().catch(() => undefined); await hold; for (const s of sockets) s.destroy(); if (door.listening) await new Promise<void>((ok) => door.close(() => ok())); };
  browser.once('disconnected', () => { void close(); });
  const seenNear = (t: number) => at.some((c) => Math.abs(c - t) <= ABOUT_MS);
  return {
    seen: () => count,
    near: async (t) => { const until = Date.now() + WORD_MS; while (!seenNear(t) && !closed && Date.now() < until) await new Promise((r) => setTimeout(r, 25)); return seenNear(t); },
    close,
  };
}

/** askAgain makes a lost request from outside the browser, with the cookies and
 *  by the way out the browser has, and hands the page the answer. Only what asks
 *  to read: anything else may have arrived, and would then be done twice. A
 *  redirect goes back to the browser, which asks at each step where it may go.
 *
 *  Two limits. A page that asks for its own file with credentials: "omit" has
 *  its cookies sent here, because the browser does not say that it asked so. And
 *  an answer still open after ten seconds, such as a live stream, is not handed
 *  over: that request stays lost, and the check it was in is done again. */
export async function askAgain(pw: PWPage, cdp: CDPSession, e: Paused, changes: Pick<Changes, 'near'>): Promise<boolean> {
  if (e.responseErrorReason !== 'Failed' || !/^(?:GET|HEAD)$/.test(e.request.method)) return false;
  if (!await changes.near(Date.now())) return false;
  const { host: _, cookie: __, ...headers } = Object.fromEntries(Object.entries(e.request.headers).map(([k, v]) => [k.toLowerCase(), v]));
  const got = await pw.context().request.fetch(e.request.url, { method: e.request.method, headers: { ...fetchSite(e), ...headers }, maxRedirects: 0, timeout: 10_000 }).catch(() => undefined);
  if (!got) return false;
  await cdp.send('Fetch.fulfillRequest', { requestId: e.requestId, responseCode: got.status(), responseHeaders: unpacked(got.headersArray()), body: (await got.body()).toString('base64') });
  return true;
}

/** fetchSite is what the browser tells a server about who asks. It adds that after
 *  the point where the request is held, and some servers refuse one without. */
function fetchSite(e: Paused): Record<string, string> {
  const [mode, dest] = ({ Document: ['navigate', 'document'], Script: ['no-cors', 'script'], Stylesheet: ['no-cors', 'style'], Image: ['no-cors', 'image'], Font: ['cors', 'font'] } as Record<string, [string, string]>)[e.resourceType ?? ''] ?? ['cors', 'empty'];
  const from = Object.entries(e.request.headers).find(([k]) => k.toLowerCase() === 'referer')?.[1];
  return { 'sec-fetch-site': from || dest !== 'document' ? 'same-origin' : 'none', 'sec-fetch-mode': mode, 'sec-fetch-dest': dest };
}

/** unpacked leaves out what described the body packed, because it arrives here
 *  already unpacked. */
export function unpacked(headers: { name: string; value: string }[]): { name: string; value: string }[] {
  return headers.filter((h) => !/^(?:content-encoding|content-length|transfer-encoding)$/i.test(h.name));
}
