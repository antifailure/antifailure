// Serves one small application and watches what is typed into it, from the page's
// side. The tool under test does not know it is there. A password is counted where
// it lands, not where the tool says it put it.
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import type { InboxSource } from '../src/inbox.ts';
import { useTypingRules } from '../src/typing.ts';
import { signIn, type LoginResult, type Persona } from '../src/login.ts';

export interface Req { method: string; path: string; query: Record<string, string>; body: string; form: Record<string, string>; cookies: Record<string, string>; other: string; app: string }
export interface Res { status?: number; headers?: Record<string, string>; body?: string }

export interface Typed { path: string; what: 'password' | 'email' | 'username'; type: string; field: string; right: { identifier: boolean; password: boolean } }

export interface Watched {
  readonly login: LoginResult;
  readonly typed: readonly Typed[];
  /** Requests that carried the password, and the cookies the application set. */
  readonly carried: readonly string[];
  readonly cookies: readonly string[];
  /** What the second server was sent of the persona's: the name, the password, a code. */
  readonly elsewhere: readonly string[];
}

function witness(who: { email: string; username?: string; password: string }, right: { identifier?: string; password?: string }): string {
  return `<script>(() => {
    const who = ${JSON.stringify(who)}, right = ${JSON.stringify(right)};
    const find = (root, sel) => { try { const e = root.querySelector(sel); if (e) return e; } catch { return null; }
      for (const e of root.querySelectorAll('*')) if (e.shadowRoot) { const f = find(e.shadowRoot, sel); if (f) return f; } return null; };
    const is = (e, sel) => { if (!sel) return false; try { if (e.matches(sel)) return true; } catch {} if (find(document, sel) === e) return true;
      // A selector whose parts are in different shadow roots, followed outwards.
      const parts = sel.split(' '); if (!e.matches(parts.pop())) return false;
      for (let a = e; a && parts.length; a = a.parentElement || (a.getRootNode() || {}).host) if (a.matches(parts[parts.length - 1])) parts.pop();
      return parts.length === 0; };
    const tell = (ev) => { const e = ev.composedPath()[0]; if (!e || e.value === undefined) return;
      const v = String(e.value); const what = v.includes(who.password) ? 'password' : v === who.email ? 'email' : who.username && v === who.username ? 'username' : null;
      if (!what) return;
      navigator.sendBeacon('/__witness', JSON.stringify({ path: location.pathname, what, type: e.type, field: e.outerHTML.slice(0, 200), right: { identifier: is(e, right.identifier), password: is(e, right.password) } })); };
    addEventListener('input', tell, true); addEventListener('change', tell, true);
  })();</script>`;
}

export async function watchSignIn(app: {
  respond(req: Req): Res;
  persona: Persona;
  start?: string;
  right?: { identifier?: string; password?: string };
  timeoutMs?: number;
  /** A second server on another port, which is not the application. */
  other?(req: Req): Res;
  /** A rule that lets a persona sign in there. */
  allowOther?: boolean;
  secrets?: readonly string[];
  inbox?: InboxSource;
}): Promise<Watched> {
  const typed: Typed[] = [];
  const carried: string[] = [];
  const cookies: string[] = [];
  const password = app.persona.password ?? 'no password was given';
  const script = witness({ email: app.persona.email, password, ...(app.persona.username ? { username: app.persona.username } : {}) }, app.right ?? {});
  const elsewhere: string[] = [];
  let other = '';
  let base = '';
  const serve = (respond: (req: Req) => Res, isApp: boolean) => createServer((q, a) => {
    const chunks: Buffer[] = [];
    q.on('data', (c: Buffer) => chunks.push(c));
    q.on('end', () => {
      const body = Buffer.concat(chunks).toString();
      const url = new URL(q.url ?? '/', 'http://app');
      if (url.pathname === '/__witness') {
        const t = JSON.parse(body) as Typed;
        if (!typed.some((x) => JSON.stringify(x) === JSON.stringify(t))) typed.push(t);
        a.writeHead(204).end();
        return;
      }
      let form: Record<string, string> = {};
      try {
        form = /json/.test(q.headers['content-type'] ?? '') ? JSON.parse(body) as Record<string, string> : Object.fromEntries(new URLSearchParams(body));
      } catch { /* Not a form. */ }
      if (!isApp) {
        for (const s of [app.persona.email, password, app.persona.username, ...(app.secrets ?? [])]) {
          if (s && (Object.values(form).includes(s) || (q.url ?? '').includes(encodeURIComponent(s)))) elsewhere.push(s);
        }
      }
      if (Object.values(form).includes(password) || (q.url ?? '').includes(encodeURIComponent(password))) carried.push(`${q.method} ${url.pathname}`);
      const res = respond({
        other, app: base,
        method: q.method ?? 'GET', path: url.pathname, query: Object.fromEntries(url.searchParams), body, form,
        cookies: Object.fromEntries((q.headers.cookie ?? '').split(/;\s*/).filter(Boolean).map((c) => { const i = c.indexOf('='); return [c.slice(0, i), decodeURIComponent(c.slice(i + 1))]; })),
      });
      const headers: Record<string, string> = {};
      for (const [k, v] of Object.entries(res.headers ?? {})) if (!/^content-(security-policy|length)/i.test(k)) headers[k.toLowerCase()] = v;
      const cookie = headers['set-cookie'];
      if (cookie && !/max-age=0|=;/i.test(cookie)) cookies.push(cookie.split('=')[0]!.trim());
      headers['content-type'] ??= 'text/html; charset=utf-8';
      let text = res.body ?? '';
      if (/text\/html/.test(headers['content-type'])) {
        text = /<head[^>]*>/i.test(text) ? text.replace(/<head[^>]*>/i, (h) => h + script)
          : /<!doctype[^>]*>/i.test(text) ? text.replace(/<!doctype[^>]*>/i, (h) => h + script) : script + text;
      }
      a.writeHead(res.status ?? 200, headers).end(text);
    });
  });
  const server = serve((q) => app.respond(q), true);
  const second = serve((q) => app.other?.(q) ?? { status: 404 }, false);
  for (const s of [server, second]) await new Promise<void>((resolve) => { s.listen(0, '127.0.0.1', resolve); });
  const port = (s: typeof server) => (s.address() as AddressInfo).port;
  other = `http://127.0.0.1:${port(second)}`;
  base = `http://127.0.0.1:${port(server)}`;
  useTypingRules({ own: [`127.0.0.1:${port(server)}`], typing: app.allowOther ? [{ host: `^127\\.0\\.0\\.1:${port(second)}$`, allow: true }] : [] });
  const artifacts = mkdtempSync(join(tmpdir(), 'signin-'));
  const session = await Session.open({ artifacts });
  try {
    let login: LoginResult;
    try {
      login = await signIn(session.page(), app.persona, {
        baseURL: base,
        ...(app.start ? { signInPath: app.start } : {}), timeoutMs: app.timeoutMs ?? 8_000,
        ...(app.inbox ? { inbox: app.inbox } : {}),
      });
    } catch (err) {
      login = { ok: false, blocked: true, detail: `threw: ${err instanceof Error ? err.message : String(err)}` };
    }
    await new Promise((resolve) => { setTimeout(resolve, 150); });
    return { login, typed, carried, cookies, elsewhere };
  } finally {
    await session.close('signin').catch(() => undefined);
    useTypingRules(undefined);
    for (const s of [server, second]) { s.closeAllConnections(); s.close(); }
    rmSync(artifacts, { recursive: true, force: true });
  }
}
