// What the tests of refused answers share: an application with a form, in each version it
// can have, and the two looks at it.
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { inspectUI, VIEWPORTS } from '../src/ui/inspect.ts';
import type { UIJobDoc, UIReport } from '../src/ui/types.ts';

/** Version is what a build does with a wrong answer in the field Email. The other fields
 *  are checked unless their name is among the dropped ones. */
export type Version = 'refuses' | 'takes' | 'error' | 'hangs' | 'limit' | 'signed out' | 'only broken' | 'refuses all' | 'says so with 200' | 'no field' | 'no form' | 'page is gone' | 'page refuses' | 'cleans it' | 'accepted, and says error' | 'accepted, and answers a failure' | 'leads elsewhere' | 'refuses once';
export interface App { readonly url: string; readonly posts: string[]; readonly close: () => void }
export interface Shape { readonly script?: boolean; readonly fields?: string; readonly dropped?: readonly string[]; readonly button?: string; /** send is the whole button. */ readonly send?: string; /** native leaves the browser's own checks on. */ readonly native?: boolean; readonly message?: string; /** refills has the page put a company where none is. */ readonly refills?: boolean; /** minus is what the server does with -1 seats. */ readonly minus?: 'takes once' | 'hangs' | 'freezes the page' | 'limits the next page' }

const CHECKS: Readonly<Record<string, (v: string) => string>> = {
  email: (v) => (/^[^@\s]+@[^@\s]+$/.test(v) ? '' : 'Enter a valid email address'),
  city: (v) => (v.length >= 2 ? '' : 'City is too short'),
  town: (v) => (v.length >= 2 ? '' : 'Town is too short'),
  seats: (v) => (Number(v) >= 0 && v !== '' ? '' : 'Seats must be at least 0'),
  company: (v) => (v.trim() !== '' ? '' : 'Company is required'),
};
export const FIELDS = '<label>Email <input name="email"></label><label>City <input name="city"></label>';

export async function app(version: Version, s: Shape = {}): Promise<App> {
  const posts: string[] = [];
  let refused = 0; let minus = 0; let early = false;
  const page = (body: string) => `<!doctype html><html lang="en"><head><title>People</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif">${body}</body></html>`;
  const fields = version === 'no field' ? '<label>Phone <input name="phone"></label><label>City <input name="city"></label>' : s.fields ?? FIELDS;
  const own = version === 'page refuses' ? "if (!new FormData(f).get('email').includes('@')) { e.preventDefault(); e.stopImmediatePropagation(); say('Enter a valid email address'); }" : version === 'cleans it' ? "f.email.value = f.email.value.replace('!', '');" : '';
  const form = (said = '') => page(`<h1>New person</h1>${version === 'no form' ? '<p>Nobody can be added here.</p>' : `<form id="f" method="post" action="/people" ${s.native ? '' : 'novalidate'}>${fields}${s.send ?? `<button>${s.button ?? 'Save'}</button>`}</form>`}<p id="said">${said}</p><script>
    const f = document.getElementById('f'); const say = (t) => { document.getElementById('said').textContent = t; };
    if (f) { f.addEventListener('submit', (e) => { ${own} }); ${s.minus === 'freezes the page' ? "f.addEventListener('submit', (e) => { if (Object.values(Object.fromEntries(new FormData(f))).includes('-1')) { e.preventDefault(); setTimeout(() => { for (;;); }, 50); } }, true);" : ''}${s.refills ? "f.company.addEventListener('blur', () => { f.company.value ||= 'Acme'; });" : ''}
    ${s.script ? `f.addEventListener('submit', (e) => { e.preventDefault(); say(''); fetch('/api/people', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(Object.fromEntries(new FormData(f))) }).then(async (r) => { const b = await r.json(); say(b.error || (r.ok ? 'Saved' : b.message)); }, () => say('Something went wrong')); });` : ''} }</script>`);
  const server = createServer((q, r) => {
    const { pathname } = new URL(q.url!, 'http://x');
    const send = (code: number, body: string, type = 'text/html', more = {}) => { r.writeHead(code, { 'content-type': type, ...more }); r.end(body); };
    if (q.method !== 'POST') {
      if (early && pathname === '/new') { early = false; posts.push('too fast'); return send(429, '', 'text/html', { 'retry-after': '1' }); }
      if (pathname === '/help') return send(200, page('<h1>Help</h1><p>Write to us about your address</p>'));
      if (pathname === '/done') return send(200, page('<h1>People</h1><p>Saved</p>'));
      return version === 'page is gone' ? send(404, page('<h1>Page not found</h1>')) : send(200, form());
    }
    let raw = ''; q.on('data', (d) => { raw += d; }).on('end', () => {
      posts.push(raw);
      const data = pathname === '/api/people' ? JSON.parse(raw) as Record<string, string> : Object.fromEntries(new URLSearchParams(raw));
      if (data['seats'] === '-1' && s.minus === 'limits the next page') early = true;
      if (data['seats'] === '-1' && s.minus === 'hangs') return undefined;
      const answer = (code: number, said: string) => (s.script ? send(code, JSON.stringify(code < 400 ? {} : { message: said }), 'application/json') : code < 300 ? send(303, '', 'text/html', { location: '/done' }) : send(code, form(said)));
      const wrong = Object.keys(data).map((k) => [k, CHECKS[k]?.(data[k]!) ?? ''] as const).filter(([, m]) => m !== '');
      const kept = wrong.filter(([k]) => !(k === 'seats' && s.minus === 'takes once' && data['seats'] === '-1' && minus++ === 0) && !(s.dropped ?? []).includes(k) && k !== 'email');
      if (kept.length > 0) return answer(422, kept[0]![1]);
      const bad = wrong.some(([k]) => k === 'email') && !(s.dropped ?? []).includes('email');
      if (version === 'refuses all') return answer(422, 'This is not valid');
      if (!bad) return answer(200, '');
      switch (version) {
        case 'refuses': return answer(422, s.message ?? 'Enter a valid email address');
        case 'says so with 200': return s.script ? send(200, '{"error":"Enter a valid email address"}', 'application/json') : send(200, form('Enter a valid email address'));
        case 'accepted, and says error': return s.script ? send(200, '{"error":"E17"}', 'application/json') : send(200, form('E17'));
        case 'error': return s.script ? send(500, '{"message":"Email is not valid"}', 'application/json') : send(500, page('<h1>Internal Server Error</h1><p>Email is not valid</p>'));
        case 'accepted, and answers a failure': return s.script ? send(200, '{"success":false,"code":17}', 'application/json') : answer(200, '');
        case 'leads elsewhere': return s.script ? send(200, '{"error":"Write to us"}', 'application/json') : send(303, '', 'text/html', { location: '/help' });
        case 'refuses once': return refused++ === 0 ? answer(422, 'Enter a valid email address') : answer(200, '');
        case 'only broken': return s.script ? send(409, '{"message":"Something went wrong. Try again later."}', 'application/json') : send(409, form('Something went wrong. Try again later.'));
        case 'limit': return answer(429, 'Email is not valid');
        case 'signed out': return answer(401, 'Email is not valid');
        case 'hangs': return undefined;
        default: return answer(200, '');
      }
    });
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, posts, close: () => { server.closeAllConnections(); server.close(); } };
}
export const inspect = (url: string, doc: Partial<UIJobDoc> = {}) => inspectUI({ baseURL: url, artifacts: '/tmp', personas: [], doc: { seed: 'ui', startPaths: ['/new'], users: 0, maxWalks: 0, maxMs: 120_000, conditions: ['api_error'], viewports: [VIEWPORTS[1]!], wrongAnswers: true, ...doc } });
/** look is what the engine gets from a change, and asked what it gets from the version before it. */
export const look = async (v: Version, s: Shape = {}, doc: Partial<UIJobDoc> = {}): Promise<{ readonly r: UIReport; readonly posts: string[] }> => { const a = await app(v, s); try { return { r: await inspect(a.url, doc), posts: a.posts }; } finally { a.close(); } };
export type Taken = NonNullable<UIReport['taken']>[number];
export const asked = async (v: Version, s: Shape, taken: readonly Taken[]) => { const a = await app(v, s); try { const r = await inspect(a.url, { refusals: taken.map((t) => ({ key: t.control ?? '', ask: t.ask })), wrongAnswers: false, maxMs: 40_000 }); assert.deepEqual(r.findings, []); return r.answers ?? []; } finally { a.close(); } };
/** FOUR has a field of each sort. */
export const FOUR = '<label>Email <input name="email" type="email" required></label><label>Seats <input name="seats" type="number" min="0"></label><label>Company * <input name="company" required></label><label>City <input name="city"></label><label>Notes <textarea name="notes"></textarea></label>';
/** wrong are the wrong answers that were sent. The check of what a refused form loses sends some too. */
export const wrong = (posts: readonly string[]) => posts.filter((b) => /=(?:%21|-1)(?:&|$)/.test(b)).sort();
