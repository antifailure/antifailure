// An application whose defects are known, and its healthy twin.
//
// Every page exists twice: once with one defect planted in it and once without.
// An instrument is only worth trusting when it says yes to the first and no to
// the second, so both halves are served by the same code and differ by one
// flag. The words on the two halves are the same wherever the defect allows it,
// because a defect that changes the words is one the old checks could already
// see, and the ones here are the ones they could not.

import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';

/** Every defect the application can carry, by the page it is on. */
export const DEFECTS = [
  'overflow', 'clipped', 'overlap', 'covered', 'contrast', 'placeholder',
  'crash', 'stuck', 'false-success', 'lost-input', 'double-submit',
  'raw-error', 'unhydrated', 'race', 'broken-image',
] as const;
export type Defect = (typeof DEFECTS)[number];

/** What the server saw, so a test can check a claim against the server's own
 *  record rather than against the browser's account of it. */
export interface Ledger { orders: number; saves: number }

export interface DefectApp {
  readonly url: string;
  readonly ledger: Ledger;
  /** break makes every /api call fail the way a lost database does. */
  break(on: boolean): void;
  close(): Promise<void>;
}

const page = (title: string, body: string, script = '') => `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>${title}</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="icon" href="data:,">
<style>
  body { font: 16px/1.5 system-ui, sans-serif; margin: 0; padding: 24px; color: #1c1c1c; background: #fff; }
  a, button { display: inline-block; min-height: 44px; min-width: 44px; line-height: 44px; }
  input { display: block; font: inherit; height: 44px; width: 240px; }
  button { font: inherit; padding: 0 16px; }
</style></head><body><main><h1>${title}</h1>${body}</main>
<nav><a href="/">Home</a></nav>${script ? `<script>${script}</script>` : ''}</body></html>`;

/** A request with no time limit loads forever when nobody answers, which is a
 *  defect of its own, so the healthy half gives up and says so. */
const LIMIT = `,{signal:AbortSignal.timeout(8000)}`;

function render(path: string, bad: (d: Defect) => boolean): string | undefined {
  switch (path) {
    case '/':
      return page('Workshop', DEFECTS.map((d) => `<p><a href="/${d}">Open ${d}</a></p>`).join(''));
    case '/overflow':
      return page('Invoices', `<div style="${bad('overflow') ? 'width:900px' : 'max-width:100%'};background:#eee">
        <p>Invoice 1042 is paid.</p></div>`);
    case '/clipped':
      return page('Members', `<div style="width:120px;${bad('clipped') ? 'white-space:nowrap;overflow:hidden' : 'overflow-wrap:anywhere'}">
        Alexandria Featherstonehaugh-Montgomery</div>`);
    case '/overlap':
      return page('Balance', `<div style="position:relative;height:80px"><span style="position:absolute;top:0;left:0">Balance due today</span>
        <span style="position:absolute;top:${bad('overlap') ? '4px' : '40px'};left:0">Refund pending review</span></div>`);
    case '/covered':
      return page('Export', `<div style="position:relative;width:200px;height:60px"><button id="b">Export data</button>
        <div style="position:absolute;inset:0;${bad('covered') ? '' : 'pointer-events:none'}"></div></div><p id="o">Ready.</p>`,
      `document.getElementById('b').onclick=()=>{document.getElementById('o').textContent='Exported.'}`);
    case '/contrast':
      return page('Terms', `<p style="color:${bad('contrast') ? '#c4c4c4' : '#444'}">Your trial ends on Friday and the card is charged.</p>`);
    case '/placeholder':
      return page('Welcome', `<p>Hello ${bad('placeholder') ? 'undefined' : 'Ada'}, you have ${bad('placeholder') ? 'NaN' : '3'} projects.</p>`);
    case '/broken-image':
      return page('Gallery', `<img alt="Floor plan" width="200" height="100" src="${bad('broken-image') ? '/missing.png'
        : 'data:image/svg+xml,%3Csvg xmlns=%22http://www.w3.org/2000/svg%22 width=%22200%22 height=%22100%22/%3E'}">`);
    case '/crash':
      return page('Settings', `<button id="b">Save settings</button><p id="o"></p>`,
        `document.getElementById('b').onclick=()=>{document.getElementById('o').textContent='Settings saved.';
         ${bad('crash') ? 'null.id' : ''}}`);
    case '/stuck':
      return page('Orders', `<p id="o">Loading orders...</p>`,
        `fetch('/api/orders'${bad('stuck') ? '' : LIMIT}).then(r=>{if(!r.ok)throw new Error('http '+r.status);return r.json()})
         .then(d=>{document.getElementById('o').textContent=d.length+' orders'})
         .catch(()=>{${bad('stuck') ? '' : `document.getElementById('o').textContent='We could not load your orders. Try again.'`}})`);
    case '/false-success':
      return page('Profile', `<form id="f"><label>Full name <input name="n"></label><button>Save profile</button></form><p id="o" role="status"></p>`,
        `let busy=false;f.onsubmit=async e=>{e.preventDefault();if(busy)return;busy=true;const r=await fetch('/api/save',{method:'POST',body:f.n.value}).catch(()=>({ok:false}));busy=false;
         o.textContent=${bad('false-success') ? `'Profile saved.'` : `r.ok?'Profile saved.':'We could not save your profile. Try again.'`}}`);
    case '/lost-input':
      return page('Feedback', `<form id="f"><label>Full name <input name="n"></label><button>Send feedback</button></form><p id="o" role="status"></p>`,
        `let busy=false;f.onsubmit=async e=>{e.preventDefault();if(busy)return;busy=true;const r=await fetch('/api/save',{method:'POST',body:f.n.value}).catch(()=>({ok:false}));busy=false;
         o.textContent=r.ok?'Thank you.':'We could not send that. Try again.';if(!r.ok&&${bad('lost-input')})f.reset()}`);
    case '/double-submit':
      return page('Checkout', `<button id="b">Place order</button><p id="o" role="status"></p>`,
        `b.onclick=async()=>{${bad('double-submit') ? '' : 'if(b.disabled)return;b.disabled=true;'}
         const r=await fetch('/api/order',{method:'POST'}).catch(()=>({ok:false}));o.textContent=r.ok?'Order placed.':'We could not place the order. Try again.';b.disabled=false}`);
    case '/raw-error':
      return page('Reports', `<p id="o">Loading reports...</p>`,
        `fetch('/api/reports'${LIMIT}).then(async r=>{const t=await r.text();
         o.textContent=r.ok?'2 reports':${bad('raw-error') ? 't' : `'We could not load your reports. Try again.'`}})
         .catch(()=>{o.textContent='We could not load your reports. Try again.'})`);
    case '/unhydrated':
      // Server rendered in full. Everything a words check reads is present, and
      // on the broken half the script that makes the button work never arrives.
      return page('Team', `<button id="b">Invite teammate</button><p id="o">4 people on this team.</p>`)
        .replace('</body>', `<script src="${bad('unhydrated') ? '/missing.js' : '/team.js'}"></script></body>`);
    case '/race':
      return page('Search', `<label>Search <input id="q" type="search"></label><p id="o">Type to search.</p>`,
        `let n=0;q.oninput=async()=>{const me=++n,v=q.value;const r=await fetch('/api/search?q='+encodeURIComponent(v));
         const t=await r.text();if(${bad('race') ? 'true' : 'me===n'})o.textContent=r.ok?'Results for '+t:'Search is unavailable. Try again.'}`);
    default:
      return undefined;
  }
}

/** startDefectApp serves the application with the given defects planted. */
export async function startDefectApp(planted: readonly Defect[] = DEFECTS): Promise<DefectApp> {
  const bad = (d: Defect) => planted.includes(d);
  const ledger: Ledger = { orders: 0, saves: 0 };
  let broken = false;

  const handle = (req: IncomingMessage, res: ServerResponse) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    const send = (status: number, type: string, body: string, after = 0) => {
      setTimeout(() => { res.writeHead(status, { 'content-type': type }); res.end(body); }, after);
    };
    if (url.pathname.startsWith('/api/')) {
      req.resume();
      if (broken) {
        send(500, 'text/plain', 'error: relation "orders" does not exist at /srv/app/db.js:41:11');
        return;
      }
      switch (url.pathname) {
        case '/api/orders': send(200, 'application/json', '[1,2,3]'); return;
        case '/api/reports': send(200, 'application/json', '[1,2]'); return;
        case '/api/save': ledger.saves++; send(200, 'application/json', '{}', 30); return;
        case '/api/order': ledger.orders++; send(200, 'application/json', '{}', 250); return;
        case '/api/search': {
          // The shorter the query the slower the answer, which is what a real
          // index does and what puts the answers back out of order.
          const q = url.searchParams.get('q') ?? '';
          send(200, 'text/plain', q, Math.max(0, 600 - q.length * 100));
          return;
        }
        default: send(404, 'text/plain', 'not found'); return;
      }
    }
    if (url.pathname === '/team.js') {
      send(200, 'text/javascript', `b.onclick=()=>{o.textContent='Invitation ready to send.'}`);
      return;
    }
    const html = render(url.pathname, bad);
    if (html === undefined) send(404, 'text/plain', 'not found');
    else send(200, 'text/html', html);
  };

  const server: Server = createServer(handle);
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  if (address === null || typeof address === 'string') throw new Error('no port');
  return {
    url: `http://127.0.0.1:${address.port}`,
    ledger,
    break: (on) => { broken = on; },
    close: () => new Promise((resolve) => { server.closeAllConnections(); server.close(() => resolve()); }),
  };
}
