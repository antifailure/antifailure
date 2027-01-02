import { readFileSync } from 'node:fs';
import { createServer, type RequestListener } from 'node:http';
import type { TestContext } from 'node:test';

export async function localSite(t: TestContext, serve: RequestListener) {
  const site = createServer(serve);
  await new Promise<void>((resolve, reject) => {
    site.once('error', reject).listen(0, '127.0.0.1', resolve);
  });
  t.after(() => {
    site.close();
    site.closeAllConnections();
  });
  const address = site.address();
  if (!address || typeof address === 'string') throw Error('No local port');
  return 'http://127.0.0.1:' + address.port;
}

export async function notes(t: TestContext, fault?: 'load' | 'save' | 'slow') {
  const page = readFileSync(new URL('./fixtures/notes/index.html', import.meta.url));
  const saved = [{ id: 1, title: 'Water the ferns' }, { id: 2, title: 'Call the plumber' },
    { id: 3, title: 'Return the library books' }];
  const writes: unknown[] = [];
  let reads = 0;
  let released = false;
  const pending: (() => void)[] = [];
  const release = () => {
    released = true;
    pending.splice(0).forEach(save => save());
  };
  t.after(release);
  const baseURL = await localSite(t, async (req, res) => {
    if (req.url?.startsWith('/?broken=')) return res.writeHead(200, { 'Content-Type': 'text/html' }).end(page);
    if (req.url !== '/notes') return res.writeHead(404).end();
    res.setHeader('Content-Type', 'application/json');
    if (req.method === 'GET') {
      reads++;
      return fault === 'load' ? res.writeHead(503).end('{}') : res.end(JSON.stringify(saved));
    }
    if (req.method !== 'POST') return res.writeHead(405).end();
    let body = '';
    for await (const part of req) body += part;
    let note;
    try { note = JSON.parse(body); } catch { return res.writeHead(400).end('{}'); }
    if (!note?.title || typeof note.title !== 'string') return res.writeHead(422).end('{}');
    writes.push(note);
    const save = () => {
      if (fault === 'save') return res.writeHead(503).end('{}');
      const entry = { id: saved.length + 1, title: note.title };
      saved.push(entry);
      res.writeHead(201).end(JSON.stringify(entry));
    };
    if (!released && (fault === 'slow' || fault === 'save')) pending.push(save);
    else save();
  });
  return { baseURL, writes, saved, reads: () => reads, release };
}
