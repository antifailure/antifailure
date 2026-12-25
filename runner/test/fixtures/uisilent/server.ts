// A small shop that renders from its database, and what it does once that
// database has been stopped and started again.
import { createServer } from 'node:http';

/** sandboxed answers its first visits after the restart with an error page that
 *  may run nothing, and then recovers. loops sends a page whose script never
 *  ends. mute never answers the request to start the database again. frozen has
 *  one page, /unread, whose script never ends, and nothing else wrong. */
export type Temper = 'sandboxed' | 'loops' | 'mute' | 'frozen';

export interface Shop { readonly url: string; readonly asked: string[]; close(): void }

const PAGE = (path: string, more = '') => `<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"></head><body><main><h1>Page ${path}</h1><p>You have 3 orders on the way to you this week.</p><nav><a href="/unread">Unread</a> <a href="/starred">Starred</a> <a href="/history">History</a></nav></main>${more}</body></html>`;

export async function shop(temper: Temper): Promise<Shop> {
  let down = false; let restarted = false; const refused = new Set<string>(); const asked: string[] = [];
  const server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname;
    if (q.method === 'POST') {
      asked.push(path);
      if (path === '/break') { down = true; restarted = true; }
      if (path === '/mend') { down = false; if (temper === 'mute') return; }
      r.end('ok'); return;
    }
    const sorry = () => {
      r.writeHead(500, { 'content-type': 'text/html', 'content-security-policy': "default-src 'none'; form-action 'none'; sandbox;" });
      r.end('<h1>Sorry</h1><p>Something went wrong on our side. Try again in a minute.</p>');
    };
    if (down) { sorry(); return; }
    if (restarted && temper === 'sandboxed' && !refused.has(path)) { refused.add(path); sorry(); return; }
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end(PAGE(path, (restarted && temper === 'loops') || (temper === 'frozen' && path === '/unread') ? '<script>for (;;);</script>' : ''));
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, asked, close: () => { server.closeAllConnections(); server.close(); } };
}
