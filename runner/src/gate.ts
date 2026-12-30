// The proxy the test browser has to use.
//
// The application runs inside an environment whose sidecar decides what it may
// reach. The browser runs outside it, so it reached whatever a page named: an
// exploration once opened the live github.com and typed into its sign in form. The
// engine now hands the runner the address of a proxy, and what answers there is that
// same sidecar. Nothing here knows a rule or compares a host with one.
//
// It is a proxy and not a route handler because a handler is asked once for each
// request, and a redirect, a window, a web socket and a service worker each have a
// way past it. A proxy is asked every time, by the browser's network code.

import { writeSync } from 'node:fs';
import { connect } from 'node:net';
import type { BrowserContext, Page, Request, Response } from 'playwright';

/** What the engine sends. */
export interface GateDoc {
  readonly proxy: string;
  /** The engine opens a separate pipe for same-origin page visits. */
  readonly pages?: string;
  /** The same pipe also takes the addresses with an id that a person was shown. */
  readonly seen?: boolean;
  /** username and password are new for each run. Whoever cannot say them is not this
   *  browser, and is refused. */
  readonly username?: string;
  readonly password?: string;
  /** own are the addresses the application answers on, each a host and a port. They
   *  are reached directly. */
  readonly own: readonly string[];
}

/** The gate of this process. One process does one job, and every browser it opens
 *  asks here, so that there is no caller to forget. */
let current: GateDoc | undefined;

/** useGate sets the gate for every browser opened from now on. */
export function useGate(doc: GateDoc | null | undefined): void {
  current = doc ?? undefined;
  filed.clear();
}

/** GATE_ITSELF is an address the gate answers and never passes on. */
const GATE_ITSELF = 'http://gate.antifailure.invalid/';

/** throughGate is the part of a context's options that puts it behind the gate. */
export function throughGate(): { proxy?: { server: string; bypass: string; username?: string; password?: string } } {
  if (!current) return {};
  // The first entry takes away what Chromium lets past any proxy: this machine, and
  // the link local range where a cloud hands out its credentials. The rest is the
  // application, each address with its port. Another port of the same machine, and a
  // name under the application's own, are asked about like any other place.
  return {
    proxy: {
      server: current.proxy, bypass: ['<-loopback>', ...current.own].join(','),
      ...(current.username === undefined ? {} : { username: current.username, password: current.password ?? '' }),
    },
  };
}

/** gateSecrets are the texts that must not be in anything a run leaves behind. */
export function gateSecrets(): string[] {
  if (current?.username === undefined) return [];
  const { username, password = '' } = current;
  return [Buffer.from(`${username}:${password}`).toString('base64'), username, password].filter((t) => t !== '');
}

/** gateArgs are the launch arguments the gate needs. None of them is a secret. */
export function gateArgs(): string[] {
  if (!current) return [];
  const names = new Set(['127.0.0.1', 'localhost', ...current.own.map((o) => o.replace(/:\d+$/, '').replace(/^\[|\]$/g, ''))]);
  return [
    // A call between two browsers goes over UDP, which no proxy carries, so it may
    // only use one that does.
    '--force-webrtc-ip-handling-policy=disable_non_proxied_udp',
    // The gate looks names up. The browser has no reason to, except for the
    // application, so a request that found a way past the proxy finds no address.
    `--host-resolver-rules=MAP * ~NOTFOUND, ${[...names].map((n) => `EXCLUDE ${n}`).join(', ')}`,
  ];
}

/** introduce has a new page say the password to the gate once. A web socket cannot
 *  be asked for one, so one that is the first thing a page opens would be refused. */
export async function introduce(page: Page): Promise<void> {
  if (current?.username === undefined) return;
  await page.evaluate((at) => fetch(at, { mode: 'no-cors' }).then(() => undefined, () => undefined), GATE_ITSELF).catch(() => undefined);
}

/** askSidecar is what the sidecar answers to one request that names no host. Its server
 *  refuses that before any rule is asked, so nothing is written into the log of what the
 *  application tried to reach. */
function askSidecar(gate: GateDoc): Promise<string> {
  const { hostname, port } = new URL(gate.proxy);
  const said = Buffer.from(`${gate.username ?? ''}:${gate.password ?? ''}`).toString('base64');
  return new Promise((resolve) => {
    let answer = '';
    const socket = connect({ host: hostname, port: Number(port), timeout: 5_000 });
    socket.on('data', (d) => { answer += String(d); }).on('timeout', () => socket.destroy())
      .on('error', () => undefined).on('close', () => resolve(answer));
    socket.write(`GET http://sidecar.antifailure.invalid/ HTTP/1.1\r\nProxy-Authorization: Basic ${said}\r\nConnection: close\r\n\r\n`);
  });
}

/** environmentGone is whether the containers beside the application are gone as well:
 *  Docker stopped, or the environment was taken down. The engine's gate reaches the
 *  sidecar in its container, and says "unavailable" when it cannot. Asked twice,
 *  because a busy machine can lose one. Without a gate nobody can tell. */
export async function environmentGone(): Promise<boolean> {
  if (!current) return false;
  const gone = (answer: string) => /^HTTP\/1\.1 502 /.test(answer) && /^X-Antifailure-Decision: unavailable\r$/im.test(answer);
  return gone(await askSidecar(current)) && gone(await askSidecar(current));
}

/** ownAddress is whether an address is the application's own, host and port. With no
 *  gate there is nothing to tell it by, and every address is. */
export function ownAddress(url: string): boolean {
  if (!current) return true;
  let u: URL;
  try { u = new URL(url); } catch { return true; /* about:blank is nobody else's. */ }
  if (!/^(?:https?|wss?):$/.test(u.protocol)) return true;
  return current.own.includes(`${u.hostname.toLowerCase()}:${u.port || (/^(?:https|wss):$/.test(u.protocol) ? '443' : '80')}`);
}

/** insideApp is whether an address belongs to the application at origin: the same
 *  origin, or one the engine names as its own. Without a gate only the first counts. */
export function insideApp(origin: string, url: string): boolean {
  let u: URL;
  try { u = new URL(url); } catch { return false; }
  return /^https?:$/.test(u.protocol) && (u.origin === origin || (current !== undefined && ownAddress(url)));
}

/** refusedByGate is whether an answer is the gate's own refusal. An application can
 *  send the same header, so it is not believed from the application's address or from
 *  its service worker. The sidecar takes it off what others answer. */
export function refusedByGate(response: Response): boolean {
  return current !== undefined && !ownAddress(response.url()) && !response.fromServiceWorker()
    && response.headers()['x-antifailure-decision'] === 'block';
}

/** What a page can do without and still be judged. */
export const SPARE: ReadonlySet<string> = new Set(['image', 'media', 'font', 'ping', 'manifest', 'texttrack', 'cspviolationreport']);

/** RefusedRequest is one host the page asked for and did not get. The engine checks it
 *  against its own log, and says what it means. */
export interface RefusedRequest {
  readonly host: string;
  readonly port: number;
  /** kind is what was asked for: document for a page of its own, frame, script,
   *  stylesheet, fetch and so on. */
  readonly kind: string;
  /** needed is yes when something shows that the page could not do without it, and
   *  unknown otherwise. That a page asked is not enough: a wrong total beside a
   *  script that never came is still a wrong total. */
  readonly needed: 'yes' | 'unknown';
}

export interface Refusals { list(): Promise<RefusedRequest[]> }

/** Scripts that draw what a person uses, and that their makers have pages load in a
 *  way that looks like a measurement's. */
const DRAWS = /(?:^|\.)(?:clerk\.(?:accounts\.dev|com)|js\.stripe\.com|(?:cdn\.)?auth0\.com|accounts\.google\.com|appleid\.cdn-apple\.com|paypal\.com|braintreegateway\.com|adyen\.com|squarecdn\.com|js\.hcaptcha\.com|challenges\.cloudflare\.com)$/;

/** Scripts that only measure or carry tags. A page that does nothing without one was
 *  never wired. */
export const MEASURES = /(?:^|\.)(?:googletagmanager\.com|google-analytics\.com|googleadservices\.com|doubleclick\.net|connect\.facebook\.net|cdn\.segment\.com|hotjar\.com|clarity\.ms|plausible\.io|posthog\.com|mxpnl\.com|mixpanel\.com|fullstory\.com|cloudflareinsights\.com|snap\.licdn\.com|analytics\.tiktok\.com|js\.sentry-cdn\.com|nr-data\.net)$/;

/** names is whether an error names what a script would have provided: "Stripe is not
 *  defined" and js.stripe.com. */
export function names(error: string, script: string): boolean {
  const m = /([A-Za-z_$][\w$]*)(?:\.[\w$]+)* is not (?:defined|a function|a constructor)/.exec(error);
  if (!m) return false;
  const name = m[1] === '$' ? 'jquery' : m[1]!.toLowerCase();
  return name.length > 1 && script.toLowerCase().includes(name);
}

/** tellEngine writes to the private pipe, and not to stdout, which a caller may keep. */
export function tellEngine(lines: readonly object[]): void {
  if (!current?.seen) return;
  try { for (const line of lines) writeSync(3, JSON.stringify(line) + '\n'); } catch { /* The engine closed the pipe. */ }
}

// Only the workflow job receives a private pipe. Read cookies after
// the last step, including any rotation in the final response.
export async function savePages(context: BrowserContext, workflow: string, pages: Set<string>, forms: readonly string[]): Promise<(() => void) | undefined> {
  const lines: string[] = [];
  if (!current?.pages) return;
  const origin = new URL(current.pages).origin;
  const signIn = [...new Set(forms.map((address) => new URL(address))
    .filter((u) => u.origin === origin).map((u) => u.pathname))];
  for (const address of pages) {
    const url = new URL(address);
    if (url.origin !== origin || url.search || url.pathname.length > 512) continue;
    const cookie = (await context.cookies(address)).map((c) => c.name + '=' + c.value).join('; ');
    const line = JSON.stringify({ workflow, path: url.pathname, cookie, signIn });
    if (line.length < 16384) lines.push(line);
  }
  // Publish only the last attempt, even if a later attempt saw no pages.
  return () => {
    try { for (const line of lines) writeSync(3, line + '\n'); } catch { /* The engine closed the pipe. */ }
  };
}

interface Asked { readonly url: string; readonly kind: string; readonly frame: boolean }

/** watchRefusals notes what the gate refused to a context, for the document that is
 *  open. A new document starts with nothing missing.
 *
 *  A tunnel is refused before it opens, and only the gate refuses one: a host that is
 *  allowed and does not answer fails after its tunnel was opened. A plain request
 *  is refused with a page that says so in a header. */
export function watchRefusals(context: BrowserContext, seen?: (host: string, request: Request) => void): Refusals {
  const refused = new Map<Page | undefined, Map<string, Asked>>();
  const errors = new Map<Page | undefined, string[]>();
  let last: Page | undefined;
  if (!current) return { list: () => Promise.resolve([]) };

  const of = (r: Request): { page: Page | undefined; top: boolean } => {
    try { return { page: r.frame().page(), top: r.frame().parentFrame() === null }; } catch { return { page: undefined, top: true }; }
  };
  const note = (url: string, page: Page | undefined, asked: Omit<Asked, 'url'>) => {
    const here = refused.get(page) ?? new Map<string, Asked>();
    here.set(url, { url, ...asked });
    refused.set(page, here);
    if (asked.kind === 'document' && !asked.frame) last = page;
  };
  const ask = (r: Request) => {
    const { page, top } = of(r);
    note(r.url(), page, { kind: r.resourceType(), frame: r.isNavigationRequest() && !top });
    try { seen?.(new URL(r.url()).hostname, r); } catch { /* Not an address, so not a host. */ }
  };
  context.on('requestfailed', (r) => { if (/ERR_TUNNEL_CONNECTION_FAILED/.test(r.failure()?.errorText ?? '')) ask(r); });
  context.on('response', (r) => {
    // What the sidecar could not reach it answers with 502. The engine's log tells that
    // from a host whose own answer it was.
    const unreached = r.status() === 502 && !ownAddress(r.url()) && !r.fromServiceWorker();
    if (unreached || refusedByGate(r)) { ask(r.request()); return; }
    const { page, top } = of(r.request());
    if (r.request().isNavigationRequest() && top && (r.status() < 300 || r.status() >= 400)) { refused.delete(page); errors.delete(page); }
  });
  const follow = (page: Page) => {
    page.on('pageerror', (e) => errors.set(page, [...(errors.get(page) ?? []), e.message].slice(-20)));
    page.on('websocket', (ws) => {
      ws.on('socketerror', (why) => {
        if (/ERR_TUNNEL_CONNECTION_FAILED|tunnel via proxy server failed/.test(why)) note(ws.url(), page, { kind: 'websocket', frame: false });
      });
    });
  };
  context.pages().forEach(follow);
  context.on('page', follow);

  return {
    async list() {
      const out = new Map<string, RefusedRequest>();
      // A window that never got its document has no page to be filed under.
      for (const [page, asked] of [...refused].sort(([a], [b]) => Number(b === last) - Number(a === last))) {
        const how = page && !page.isClosed() ? await onThePage(page) : new Map<string, 'shown'>();
        for (const a of asked.values()) {
          if (SPARE.has(a.kind)) continue;
          let u: URL;
          try { u = new URL(a.url); } catch { continue; }
          const needed = a.kind === 'document' ? !a.frame || how.get(a.url) === 'shown'
            : MEASURES.test(u.hostname) ? false
            : a.kind === 'script' ? beside(u.hostname) || DRAWS.test(u.hostname) || (errors.get(page) ?? []).some((e) => names(e, a.url))
              : a.kind === 'stylesheet' ? beside(u.hostname)
                : /^(?:fetch|xhr|eventsource)$/.test(a.kind) && beside(u.hostname);
          const port = Number(u.port) || (/^(?:https|wss):$/.test(u.protocol) ? 443 : 80);
          const key = `${u.hostname}:${port}`;
          if (out.get(key)?.needed === 'yes') continue;
          out.set(key, { host: u.hostname, port, kind: a.frame ? 'frame' : a.kind, needed: needed ? 'yes' : 'unknown' });
        }
      }
      return [...out.values()];
    },
  };
}

/** beside is whether a host shares a name with the application: cdn.shop.example, or
 *  a customer's acme.shop.example. A machine's address has no such neighbours. */
function beside(host: string): boolean {
  return (current?.own ?? []).some((o) => {
    const own = o.replace(/:\d+$/, '');
    if (!own.includes('.') || /^[\d.]+$/.test(own)) return false;
    const above = own.slice(own.indexOf('.') + 1);
    // What is above shop.co.uk belongs to everybody.
    const shared = !above.includes('.') || /^(?:co|com|org|net|gov|ac|edu)\.\w\w$/.test(above);
    return host.endsWith(`.${own}`) || (!shared && host.endsWith(`.${above}`));
  });
}

/** onThePage are the frames of the open document that a person would see. */
async function onThePage(page: Page): Promise<Map<string, 'shown'>> {
  const read = page.evaluate(() => [
    ...[...document.querySelectorAll('iframe')].filter((f) => f.src && f.checkVisibility() && f.offsetWidth > 40 && f.offsetHeight > 20).map((f) => [f.src, 'shown'] as const),
  ]).catch(() => []);
  const late = new Promise<[]>((ok) => { setTimeout(() => ok([]), 2_000).unref(); });
  return new Map(await Promise.race([read, late]));
}

/** What each closed session was refused, by the name it was closed under. */
const filed = new Map<string, readonly RefusedRequest[]>();

/** file keeps what a session was refused for the answer to the engine. */
export function file(name: string, refused: readonly RefusedRequest[]): void {
  if (refused.length > 0) filed.set(name, refused);
}

/** gateAnswer tells the engine that the gate was used. A runner that does not know the
 *  gate says nothing, and then nobody may claim to know what its browser reached. */
export function gateAnswer(): { gate?: { used: true; refused: Record<string, readonly RefusedRequest[]> } } {
  return current ? { gate: { used: true, refused: Object.fromEntries(filed) } } : {};
}
