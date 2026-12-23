// A small team's tool, with two defects that are always there and a way to be
// slow. What an inspection says about it has to follow from the defects and
// never from the machine, so everything here is decided by the address asked
// for: how long an answer takes, and what it is.
//
// /orders jumps: two answers land above what is being read, each at its own
// time. /invite is a form the server answers with a 500, and the page says so.
// /team loads the same way as /orders and holds still, because the room is kept.
// The rest are fine, and are there because a run has to choose what to do first.

import { createServer, type Server } from 'node:http';

export interface SteadyApp { readonly url: string; readonly close: () => Promise<void> }
export interface SteadyOptions {
  /** planted is false for the twin with nothing wrong in it. */
  readonly planted?: boolean;
  /** slowMs is added to every page, for an application nobody can wait for. */
  readonly slowMs?: number;
}

const REST = ['reports', 'billing', 'notes', 'files', 'rooms', 'rota', 'stock', 'tasks'] as const;
const name = (p: string) => p[0]!.toUpperCase() + p.slice(1);
const page = (title: string, body: string, script = '', css = '') => `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>${title}</title><meta name="description" content="${title}"><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><style>
body{font:16px/1.5 sans-serif;color:#1a1a1a;background:#fff;margin:0;padding:16px}nav{display:flex;flex-wrap:wrap;gap:8px}nav a{padding:12px;color:#123f8c}button{min-height:48px;padding:0 16px;font:inherit}:focus-visible{outline:3px solid #123f8c}
input{display:block;height:44px;width:260px;max-width:100%;box-sizing:border-box;font:inherit}label{display:block;margin:0 0 12px}${css}</style></head><body><nav>${['', 'orders', 'invite', 'team', ...REST].map((p) => `<a href="/${p}">${p ? name(p) : 'Home'}</a>`).join('')}</nav><main><h1>${title}</h1>${body}</main>${script ? `<script>${script}</script>` : ''}</body></html>`;
const LOADS = `for(const k of ['notice','rows'])fetch('/api/'+k).then(r=>r.json()).then(d=>{document.getElementById(k).innerHTML=d.map(t=>'<p>'+t+'</p>').join('')}).catch(()=>{document.getElementById(k).textContent='Could not load this. Reload the page to try again.'})`;

export async function startSteadyApp(o: SteadyOptions = {}): Promise<SteadyApp> {
  const planted = o.planted ?? true;
  const body = (path: string): string | undefined => {
    const rest = REST.find((p) => `/${p}` === path);
    if (rest) return page(name(rest), `<p>Everything about ${rest} is up to date.</p><p id="o" role="status"></p><button id="a">Check ${rest}</button> <button id="b">Mark ${rest} as read</button>`, `a.onclick=()=>{o.textContent='Checked ${rest} at '+(a.n=(a.n||0)+1)+'.'};b.onclick=()=>{o.textContent='Marked as read, '+(b.n=(b.n||0)+1)+' in all.'}`);
    switch (path) {
      case '/': return page('Home', '<p>Good morning. Choose where to go.</p>');
      case '/orders': case '/team': {
        const kept = path === '/team' || !planted;
        return page(name(path.slice(1)), `<div id="notice"></div><div id="rows"></div><p style="height:360px;background:#eee">What everybody comes here to read.</p>`, LOADS, kept ? '#notice{height:120px;overflow:auto}#rows{height:200px;overflow:auto}' : '');
      }
      case '/invite': return page('Invite', '<form id="f"><label>Email <input type="email" name="e" required></label><button>Send invite</button></form><p id="o" role="status"></p>', `let n=0;f.onsubmit=async(e)=>{e.preventDefault();const b=f.querySelector('button');b.disabled=true;o.textContent='Sending.';try{const r=await fetch('/api/invite',{method:'POST',body:f.e.value});o.textContent=r.ok?'Invite '+(++n)+' is on its way.':'The invite could not be sent. Try again.'}catch{o.textContent='The invite could not be sent. Try again.'}b.disabled=false}`);
      default: return undefined;
    }
  };
  const server: Server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname;
    const answer = (status: number, type: string, text: string, ms: number) => { setTimeout(() => { r.writeHead(status, { 'content-type': type }); r.end(text); }, ms); };
    const json = (status: number, v: unknown, ms: number) => answer(status, 'application/json', JSON.stringify(v), ms + (o.slowMs ?? 0));
    if (path === '/api/notice') return json(200, ['The office is closed on Friday.', 'Deliveries before noon arrive the same day.', 'The lift is out of order until Tuesday.', 'Bring your own cup.', 'Parking is free this week.', 'The side door is locked after six.'], 35);
    if (path === '/api/rows') return json(200, ['Four chairs, sent on Monday', 'One desk, waiting for a driver', 'Two lamps, at the door', 'A rug, packed', 'A shelf, on its way', 'Three boxes of paper'], 20);
    if (path === '/api/invite') return json(planted ? 500 : 200, planted ? { error: 'failed' } : {}, 25);
    const html = body(path);
    return answer(html ? 200 : 404, 'text/html', html ?? page('Not found', '<p>There is nothing at this address.</p>'), o.slowMs ?? 0);
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return {
    url: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
    close: () => new Promise<void>((ok) => { server.closeAllConnections(); server.close(() => ok()); }),
  };
}
