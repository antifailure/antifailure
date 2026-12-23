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

import type { BrowserContext, Page, Request } from 'playwright';
import type { TypingRule } from './typing.ts';

/** What the engine sends. */
export interface GateDoc {
  readonly proxy: string;
  /** own are the addresses the application answers on, each a host and a port. They
   *  are reached directly. */
  readonly own: readonly string[];
  /** typing says at which other hosts a test user may sign in. See typing.ts. */
  readonly typing?: readonly TypingRule[];
}

/** The gate of this process. One process does one job, and every browser it opens
 *  asks here, so that there is no caller to forget. */
let current: GateDoc | undefined;

/** useGate sets the gate for every browser opened from now on. */
export function useGate(doc: GateDoc | null | undefined): void {
  current = doc ?? undefined;
}

/** throughGate is the part of a context's options that puts it behind the gate. */
export function throughGate(): { proxy?: { server: string; bypass: string } } {
  if (!current) return {};
  // The first entry takes away what Chromium lets past any proxy: this machine, and
  // the link local range where a cloud hands out its credentials. The rest is the
  // application, each address with its port. Another port of the same machine, and a
  // name under the application's own, are asked about like any other place.
  return { proxy: { server: current.proxy, bypass: ['<-loopback>', ...current.own].join(',') } };
}

/** gateArgs are the launch arguments the gate needs. A call between two browsers
 *  goes over UDP, which no proxy carries, so it may only use one that does. */
export function gateArgs(): string[] {
  return current ? ['--force-webrtc-ip-handling-policy=disable_non_proxied_udp'] : [];
}

/** Refusals is what the rules kept a session from. */
export interface Refused {
  /** needed are the hosts a page may not work without. A picture, a font or a
   *  measurement is not among them. */
  readonly needed: readonly string[];
  /** local are places on this machine that are not the application. */
  readonly local: readonly string[];
}
export interface Refusals { list(): Refused }

export const SPARE: ReadonlySet<string> = new Set(['image', 'media', 'font', 'ping', 'manifest', 'texttrack', 'cspviolationreport']);
const LOCAL = /^(?:localhost|127(?:\.\d+){3}|0\.0\.0\.0|\[::1?\]|.*\.localhost)$/;

/** watchRefusals notes each outside host the gate refused to a context.
 *
 *  A tunnel is refused before it opens, and only the gate refuses one: a host that is
 *  allowed and does not answer fails after its tunnel was opened. A plain request
 *  is refused with a page that says so in a header. */
export function watchRefusals(context: BrowserContext, seen?: (host: string, request: Request) => void): Refusals {
  const needed = new Set<string>();
  const local = new Set<string>();
  if (current) {
    const note = (address: string, kind: string, request?: Request) => {
      let u: URL;
      try { u = new URL(address); } catch { return; /* Not an address, so not a host. */ }
      if (request) seen?.(u.hostname, request);
      if (LOCAL.test(u.hostname)) local.add(u.host);
      else if (!SPARE.has(kind)) needed.add(u.hostname);
    };
    context.on('requestfailed', (r) => { if (/ERR_TUNNEL_CONNECTION_FAILED/.test(r.failure()?.errorText ?? '')) note(r.url(), r.resourceType(), r); });
    context.on('response', (r) => { if (r.headers()['x-antifailure-decision'] === 'block') note(r.url(), r.request().resourceType(), r.request()); });
    const sockets = (page: Page) => page.on('websocket', (ws) => {
      ws.on('socketerror', (why) => { if (/ERR_TUNNEL_CONNECTION_FAILED|tunnel via proxy server failed/.test(why)) note(ws.url(), 'websocket'); });
    });
    context.pages().forEach(sockets);
    context.on('page', sockets);
  }
  return { list: () => ({ needed: [...needed].sort(), local: [...local].sort() }) };
}

/** refusedSentence opens the result of a workflow that did not pass: what it was kept
 *  from, and the rule to paste. It is first because what follows, a text that is not
 *  on the page, is only what came of it. */
export function refusedSentence({ needed, local }: Refused): string {
  const said: string[] = [];
  if (needed.length > 0) {
    said.push(`The egress rules kept the test browser from ${needed.join(', ')}. If this workflow needs ${needed.length === 1 ? 'it' : 'them'}, `
      + `add ${needed.map((h) => `- { host: ${h}, mode: allow }`).join(' and ')} under egress.rules in antifailure.yaml.`);
  }
  if (local.length > 0) said.push(`A page asked for ${local.join(', ')} on this machine, which is not the application and which no rule opens.`);
  return said.length > 0 ? `${said.join(' ')} ` : '';
}
