import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { TestContext } from 'node:test';
import { cases } from './platform-cases.ts';

export async function startShop(t: TestContext) {
  const submitted = new Set<string>();
  const app = createServer((req, res) => {
    if (req.url === '/menu-working' || req.url === '/menu-broken' || req.url === '/menu-changed' || req.url === '/menu-loading') {
      const choices = cases.filter(c => c.injectBug === (req.url === '/menu-broken')).reverse();
      res.writeHead(200, { 'content-type': 'text/html' });
      const heading = req.url === '/menu-changed' ? 'Different shop' : 'Shop';
      const delay = req.url === '/menu-loading' ? `<script>
        const last = document.forms[document.forms.length - 1];
        last.hidden = true;
        setTimeout(() => { last.hidden = false; }, 350);
      </script>` : '';
      res.end(`<h1>${heading}</h1>` + choices.map(c =>
        `<form method="post" action="/${c.name}"><button>${c.action}</button></form>`).join('') + delay);
      return;
    }
    const item = cases.find(c => req.url === '/' + c.name);
    if (!item) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'content-type': 'text/html' });
    if (req.method === 'POST') {
      submitted.add(item.name);
      res.end(`<h1>${item.injectBug ? item.broken : item.expected}</h1>`);
    } else {
      res.end(`<h1>Shop</h1><form method="post"><button>${item.action}</button></form>`);
    }
  });
  await new Promise<void>(resolve => app.listen(0, '127.0.0.1', resolve));
  t.after(() => app.close());
  const address = app.address();
  assert.ok(address && typeof address !== 'string');
  const baseURL = 'http://127.0.0.1:' + address.port;
  return { baseURL, submitted };
}
