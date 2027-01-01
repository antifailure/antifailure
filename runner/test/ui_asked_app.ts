// What the tests of the questions to the target branch share: the application, its change
// and the asking. The tests stand in several files, because one file runs one test after
// the other and took a quarter of an hour.
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { inspectUI } from '../src/ui/inspect.ts';
import type { Answer, Met, Origin } from '../src/ui/asked.ts';
import type { FlowState } from '../src/ui/map.ts';
import type { UIFinding, UIJobDoc, UIKind, UIObservation } from '../src/ui/types.ts';
import { BUILDS } from './ui_minified.ts';

export const state: FlowState = { id: 'a', place: '/board', url: 'http://127.0.0.1:1/board', title: 'Board', path: [], start: 'http://127.0.0.1:1/board' };
export const check = (name: string): Origin => ({ by: 'check', check: name, state });
export const o = (kind: UIKind, control: string | undefined, detail: string, more: Partial<UIObservation> = {}): UIObservation => ({ kind, severity: 'defect', url: 'http://127.0.0.1:1/board', ...(control === undefined ? {} : { control }), confidence: 'high', detail, fix: '', measured: {}, ...more });
export const met = (x: UIObservation, more: Partial<Met> = {}): Met => ({ o: x, viewport: 'laptop', origin: check('on laptop'), ...more });

// An application with old defects of every kind that stopped a harmless change, in
// a build of its own for each side.
export interface Build { readonly planted?: 'low_contrast' | 'server_error' | 'false_empty' | 'double_submit' | 'uncaught_error' | 'page_overflow'; readonly page?: boolean; readonly down?: boolean; readonly clean?: boolean; /** button keeps the old button on a clean page, and mends it. */ readonly button?: boolean; readonly rows?: readonly string[]; /** odd breaks this way every second time the page is opened. */ readonly odd?: boolean; /** slow answers nobody for four seconds, soon after each page is opened. */ readonly slow?: boolean; /** bundle is a script that a bundler made small. */ readonly bundle?: keyof typeof BUILDS }
export async function app(b: Build): Promise<{ readonly url: string; readonly close: () => void }> {
  const has = (k: NonNullable<Build['planted']>) => b.planted === k;
  const page = (body: string) => `<!doctype html><html lang="en"><head><title>Board</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif;background:#fff;color:#111;margin:8px">${body}</body></html>`;
  const board = () => page(`<h1>Board</h1><p><a href="/board">Board</a>${b.page ? ' <a href="/reports">Reports</a>' : ''}</p>
    ${b.clean ? '' : `<p style="color:#dcdcdc">Words that are hard to read</p>`}${has('low_contrast') ? '<p style="color:#dcdcdc">Other faint words</p>' : ''}
    ${b.rows ? `<table>${b.rows.map((r) => `<tr><td style="color:#dcdcdc">${r}</td></tr>`).join('')}</table>` : ''}
    <ul id="items"></ul><ul id="people"></ul><p id="totals"></p><p id="more"></p>${bundle ? `<p id="teams"></p><script src="${bundle}"></script>` : ''}
    ${b.clean && !b.button ? '' : '<button id="star">Star it</button>'}${has('double_submit') ? '<button id="flag">Flag it</button>' : ''}<p id="done"></p>
    ${has('page_overflow') ? '<div style="width:900px">A line that is far too wide for a phone</div>' : ''}
    <script>${b.slow ? 'setTimeout(() => { for (const t = Date.now(); Date.now() - t < 4000;); }, 500);' : ''}
      const $ = (i) => document.getElementById(i);
      const list = (at, url, none) => fetch(url).then((r) => r.ok ? r.json() : []).catch(() => []).then((all) => { $(at).innerHTML = all.length ? all.map((x) => '<li>' + x + '</li>').join('') : '<li>' + none + '</li>'; });
      ${b.clean ? '' : "list('items', '/api/items', 'No items yet');"}${has('false_empty') ? "list('people', '/api/people', 'No people found');" : ''}
      ${b.clean ? '' : "fetch('/api/totals').then((r) => { $('totals').textContent = r.ok ? 'Nine in all' : 'About nine in all'; });"}
      ${has('server_error') ? "fetch('/api/extra').then((r) => { $('more').textContent = r.ok ? 'Four more' : 'A few more'; });" : ''}
      for (const id of ['star', 'flag']) $(id)?.addEventListener('click', (e) => { ${b.button ? 'e.target.disabled = true;' : ''} fetch('/api/' + id, { method: 'POST', body: '{}' }).then((r) => { $('done').textContent = r.ok ? 'Done with ' + id : 'That failed. Try again later.'; }, () => { $('done').textContent = 'That failed. Try again later.'; }); });
      ${b.clean ? '' : "setTimeout(() => { throw new Error('the old one broke'); }, 10);"}${has('uncaught_error') ? "setTimeout(() => { throw new Error('the new one broke'); }, 10);" : ''}
    </script>`);
  let opened = 0; const bundle = b.bundle && `/assets/index-${{ old: 'BxYqWzKp', both: 'QrStUvWx', moved: 'LmNoPq7r', twice: 'AbCdEf9h' }[b.bundle]}.js`;
  const server: Server = createServer((q, r) => {
    const p = new URL(q.url!, 'http://x').pathname;
    const send = (code: number, type: string, body: string) => { r.writeHead(code, { 'content-type': type }); r.end(body); };
    if (b.down) return send(503, 'text/html', page('<h1>Down</h1>'));
    if (p === '/api/items' || p === '/api/people') return send(200, 'application/json', '["one","two"]');
    if (p === '/api/totals' || p === '/api/extra') return send(500, 'application/json', '{}');
    if (bundle && p === bundle) return send(200, 'text/javascript', BUILDS[b.bundle!]);
    if (p.startsWith('/api/')) return setTimeout(() => send(200, 'application/json', '{}'), 150);
    if (p === '/' || p === '/board') return send(200, 'text/html', board().replace('</script>', b.odd && ++opened % 2 === 0 ? "setTimeout(() => { throw new Error('the odd one broke'); }, 10);</script>" : '</script>'));
    if (p === '/reports' && b.page) return send(200, 'text/html', page('<h1>Reports</h1><p style="color:#dcdcdc">Words that are hard to read</p><p><a href="/board">Board</a></p>'));
    return send(404, 'text/html', page('<h1>Page not found</h1><p><a href="/board">Board</a></p>'));
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, close: () => { server.closeAllConnections(); server.close(); } };
}
export const inspect = (url: string, doc: Partial<UIJobDoc>) => inspectUI({ baseURL: url, artifacts: '/tmp', personas: [], doc: { seed: 'ui', startPaths: ['/board'], users: 0, maxWalks: 0, maxMs: 120_000, conditions: ['api_error'], ...doc } });
export const WANTED: readonly UIKind[] = ['low_contrast', 'server_error', 'false_empty', 'double_submit', 'uncaught_error', 'page_overflow'];
export const name = (f: UIFinding) => `${f.kind} ${f.control ?? ''}`.trim();
export const blocking = async (b: Build, startPaths: readonly string[] = ['/board']): Promise<UIFinding[]> => { const a = await app(b); try { return (await inspect(a.url, { startPaths })).findings.filter((f) => f.severity === 'defect' && WANTED.includes(f.kind)); } finally { a.close(); } };
/** changeAt is what the engine does: it has the change looked at again, in a run of its own. */
export async function changeAt(url: string): Promise<{ readonly at: NonNullable<UIJobDoc['again']>; readonly close: () => void }> {
  const server = createServer((q, r) => { let body = ''; q.on('data', (d) => { body += d; }).on('end', () => {
    if (q.headers.authorization !== 'Bearer t') { r.writeHead(401).end(); return; }
    void inspect(url, { ...JSON.parse(body) as Partial<UIJobDoc>, twice: true }).then((got) => r.end(JSON.stringify(got.looks)));
  }); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { at: { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, token: 't' }, close: () => { server.closeAllConnections(); server.close(); } };
}
/** ask puts each question by itself, because one new defect ends the others. */
export const answers = async (b: Build, change: Build, found: readonly UIFinding[]): Promise<Record<string, Answer>> => {
  const [a, c] = [await app(b), await app(change)]; const again = await changeAt(c.url);
  try {
    const out: Record<string, Answer> = {};
    for (const f of found) { assert.ok(f.ask, `${name(f)} carries its question`); const r = await inspect(a.url, { asks: [{ key: 'k', ask: f.ask }], again: again.at, maxMs: 90_000 }); assert.ok(r.answers?.[0], r.detail); out[name(f)] = r.answers[0]; assert.deepEqual(r.findings, []); }
    return out;
  } finally { a.close(); c.close(); again.close(); }
};
export const ask = async (b: Build, change: Build, found: readonly UIFinding[]): Promise<Record<string, string>> => Object.fromEntries(Object.entries(await answers(b, change, found)).map(([k, a]) => [k, a.answer]));

/** between asks the target branch, which shows was, about what now has. Both are pages of
 *  one address, where whatever is sent is answered. */
export async function between(was: string, now: string, kinds: readonly UIKind[], maxMs = 90_000, /** alone puts each question by itself. */ alone = false, /** sized is whether the pages ask for the width of a phone. */ sized = true): Promise<Record<string, Answer>> {
  const serve = async (body: string) => {
    const s = createServer((q, r) => { if (q.method === 'POST') { setTimeout(() => r.end('{}'), 150); return; } r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><title>Board</title>${sized ? '<meta name="viewport" content="width=device-width">' : ''}<link rel="icon" href="data:,"><h1>Board</h1>${body}<p id="o"></p>`); });
    await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok));
    return { url: `http://127.0.0.1:${(s.address() as { port: number }).port}`, close: () => { s.closeAllConnections(); s.close(); } };
  };
  const [target, change] = [await serve(was), await serve(now)]; const again = await changeAt(change.url);
  try {
    const found = (await inspect(change.url, {})).findings.filter((f) => f.severity === 'defect' && f.url === '/board' && kinds.includes(f.kind)); assert.ok(found.length > 0, 'the change has none'); assert.ok(found.every((f) => !('many' in f)), 'how many there are is in the question and not in the report');
    const said: Answer[] = [];
    for (const some of alone ? found.map((f) => [f]) : [found]) said.push(...(await inspect(target.url, { asks: some.map((f) => ({ key: name(f), ask: f.ask! })), again: again.at, maxMs })).answers ?? []);
    return Object.fromEntries(said.map((a) => [a.key, a]));
  } finally { target.close(); change.close(); again.close(); }
}
export const only = (all: Record<string, Answer>) => Object.fromEntries(Object.entries(all).map(([k, a]) => [k, a.answer]));
export const sends = (label: string) => `<button onclick="fetch('/save',{method:'POST',body:'${label}'}).then(()=>{o.textContent='${label} was done'})">${label}</button>`;
