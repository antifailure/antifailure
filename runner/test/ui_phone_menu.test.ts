// The way to a page is learned on a laptop and walked again on a phone, where the
// links are in a menu that has to be opened first.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { goTo } from '../src/ui/map.ts';

const LINKS = '<a href="/">Home</a> <a href="/runs">Runs</a>';
const LOOK = '<style>nav.side{display:block} .burger{display:none} @media (max-width:600px){nav.side{display:none} .burger{display:inline-block}}</style>';
const toggle = `const m=document.getElementById('m');m.hidden=!m.hidden;this.setAttribute('aria-expanded',String(!m.hidden))`;
const menus: Record<string, string> = {
  named: `<button class=burger onclick="document.getElementById('m').hidden=false">Open the menu</button><div id=m hidden>${LINKS}</div>`,
  // Three lines and no word, after one that opens something else.
  drawn: `<header><button class=burger aria-expanded=false aria-label="Notifications" onclick="void 0">!</button>
    <button class=burger aria-expanded=false aria-controls=m aria-label="Toggle" onclick="${toggle}">=</button></header><nav id=m hidden>${LINKS}</nav>`,
  none: '<button class=burger>Help</button>',
  // Each is about a menu, and pressing one changes it.
  harmful: ['Delete menu', 'Publish menu', 'Remove from menu'].map((n) => `<header><button type=button class=burger onclick="fetch('/pressed',{method:'POST'})">${n}</button></header>`).join(''),
  // Opening the first takes the second away.
  swap: `<header><button class=burger aria-expanded=false onclick="this.nextElementSibling.remove()">Menu</button><button class=burger aria-expanded=false>User menu</button></header>`,
};
let pressed = 0;
let server: Server; let base = ''; let browser: Browser;
before(async () => {
  server = createServer((req, res) => {
    if (req.url === '/pressed') pressed++;
    const [, asked = '', page = ''] = /^\/(\w+)\/?(\w*)/.exec(req.url ?? '') ?? [];
    const kind = Object.keys(menus).find((name) => name === asked) ?? 'none';
    const body = (menus[kind] ?? '').replaceAll('href="/', `href="/${kind}/`);
    res.setHeader('content-type', 'text/html');
    res.end(`<!doctype html><meta name=viewport content="width=device-width"><title>t</title>${LOOK}${body}<nav class=side>${LINKS.replaceAll('href="/', `href="/${kind}/`)}</nav><h1>${page === 'runs' ? 'runs' : 'home'}</h1>`);
  });
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  browser = await chromium.launch();
});
after(async () => { await browser.close(); server.closeAllConnections(); server.close(); });

async function walk(kind: string, width: number): Promise<boolean> {
  const page = await browser.newPage({ viewport: { width, height: 800 } });
  try {
    return await goTo(page, { start: `${base}/${kind}/`, place: `/${kind}/runs`, path: [{ kind: 'follow', name: 'Runs', role: 'link', nth: 0 }] }, 'seed');
  } finally { await page.close(); }
}

test('a page is reached on a phone through the menu its link is in', async () => {
  assert.equal(await walk('named', 390), true);
});
test('a menu that has no word on it is opened too', async () => {
  assert.equal(await walk('drawn', 390), true);
});
test('on a laptop nothing is opened, since the link is there', async () => {
  assert.equal(await walk('named', 1280), true);
});
test('a link that is nowhere is still said to be missing', async () => {
  await assert.rejects(walk('none', 390), /"Runs" is not on the page/);
});
test('a button that does something to a menu is not pressed', async () => {
  await assert.rejects(walk('harmful', 390), /"Runs" is not on the page/);
  assert.equal(pressed, 0);
});
test('what is missing is named, not the button that went away', async () => {
  await assert.rejects(walk('swap', 390), /"Runs" is not on the page/);
});
