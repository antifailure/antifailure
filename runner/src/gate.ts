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

import type { BrowserContext } from 'playwright';

/** What the engine sends. */
export interface GateDoc {
  readonly proxy: string;
  /** own are the hosts the application answers on. They are reached directly. */
  readonly own: readonly string[];
}

/** The gate of this process. One process does one job, and every browser it opens
 *  asks here, so that there is no caller to forget. */
let current: GateDoc | undefined;

/** useGate sets the gate for every browser opened from now on. */
export function useGate(doc: GateDoc | null | undefined): void {
  current = doc ?? undefined;
}

/** ownHosts are the hosts the application answers on, or nothing when the browsers of
 *  this process go through no gate and could reach anything. */
export function ownHosts(): readonly string[] | undefined {
  return current?.own;
}

const HERE = /^(?:localhost|127(?:\.\d+){3}|\[::1\]|.*\.localhost)$/;

/** throughGate is the part of a context's options that puts it behind the gate. */
export function throughGate(): { proxy?: { server: string; bypass: string } } {
  if (!current) return {};
  // An own address is there by itself as well as in its range, because Playwright's
  // own requests read this list too and do not know ranges.
  // The first entry takes away what Chromium lets past any proxy: this machine, and
  // the link local range where a cloud hands out its credentials.
  const bypass = ['<-loopback>'];
  for (const host of current.own) {
    if (HERE.test(host)) bypass.push('localhost', '*.localhost', '127.0.0.0/8', '[::1]', host);
    else bypass.push(host, `*.${host}`);
  }
  return { proxy: { server: current.proxy, bypass: [...new Set(bypass)].join(',') } };
}

/** gateArgs are the launch arguments the gate needs. A call between two browsers
 *  goes over UDP, which no proxy carries, so it may only use one that does. */
export function gateArgs(): string[] {
  return current ? ['--force-webrtc-ip-handling-policy=disable_non_proxied_udp'] : [];
}

/** Refusals is what the rules kept a session from, for the workflow that needed it. */
export interface Refusals { hosts(): string[] }

/** watchRefusals notes each outside host the gate refused to a context.
 *
 *  A tunnel is refused before it opens, and only the gate refuses one: a host that is
 *  allowed and does not answer fails after its tunnel was opened. A plain request
 *  is refused with a page that says so in a header. */
export function watchRefusals(context: BrowserContext): Refusals {
  const refused = new Set<string>();
  if (!current) return { hosts: () => [] };
  const note = (address: string) => {
    try { refused.add(new URL(address).hostname); } catch { /* Not an address, so not a host. */ }
  };
  context.on('requestfailed', (r) => { if (/ERR_TUNNEL_CONNECTION_FAILED/.test(r.failure()?.errorText ?? '')) note(r.url()); });
  context.on('response', (r) => { if (r.headers()['x-antifailure-decision'] === 'block') note(r.url()); });
  const sockets = (page: import('playwright').Page) => page.on('websocket', (ws) => {
    ws.on('socketerror', (why) => { if (/ERR_TUNNEL_CONNECTION_FAILED/.test(why)) note(ws.url()); });
  });
  context.pages().forEach(sockets);
  context.on('page', sockets);
  return { hosts: () => [...refused].sort() };
}

/** refusedSentence is what a workflow that did not pass says about them: the host,
 *  and the rule that would let the browser through. */
export function refusedSentence(hosts: readonly string[]): string {
  if (hosts.length === 0) return '';
  const rules = hosts.map((h) => `{ host: ${h}, mode: allow }`).join(' and ');
  return ` The egress rules kept the test browser from ${hosts.join(', ')}. If this workflow needs ${hosts.length === 1 ? 'it' : 'them'}, `
    + `add ${rules} under egress.rules in antifailure.yaml.`;
}
