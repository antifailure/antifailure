// A stand in for the environment's address, given to the application instead of
// it. Everything passes through, so what the application asks can be counted, and
// the backend can be made to fail or be slow in the same way on every surface,
// without touching the environment that others may be using.

import { createHash } from 'node:crypto';
import { createServer, request, type IncomingHttpHeaders, type Server } from 'node:http';
import { connect, type AddressInfo, type Socket } from 'node:net';

export type Mode = 'pass' | 'error' | 'cut' | 'slow';

export interface Call {
  readonly method: string;
  readonly path: string;
  /** body tells two requests apart without keeping what somebody typed. */
  readonly body: string;
  /** once is the key an application sends so that a repeat is not done twice. */
  readonly once: string;
  /** status is what the application was answered, and 0 for a cut connection. */
  status?: number;
}

export interface Backend {
  readonly url: string;
  mode(as: Mode): void;
  calls(): readonly Call[];
  waiting(): number;
  close(): Promise<void>;
}

export const SLOW_MS = 3_000;

/** openBackend stands in front of an address. Undefined for one that is not
 *  plain http, because an application would refuse a stand in's certificate. */
export async function openBackend(target: string, slowMs = SLOW_MS): Promise<Backend | undefined> {
  const to = new URL(target);
  if (to.protocol !== 'http:') return undefined;
  let mode: Mode = 'pass'; const calls: Call[] = []; let open = 0; const sockets = new Set<Socket>();
  const port = Number(to.port || 80);
  const base = to.pathname.replace(/\/+$/, '');
  const theirs = (h: IncomingHttpHeaders) => ({ ...h, host: to.host });
  const server: Server = createServer((req, res) => {
    const now = mode; const chunks: Buffer[] = []; open++;
    let over = false; const done = () => { if (!over) { over = true; open--; } };
    res.on('close', done);
    req.on('data', (c: Buffer) => chunks.push(c));
    req.on('end', () => {
      const body = Buffer.concat(chunks); const path = req.url ?? '/';
      const key = req.headers['idempotency-key'] ?? req.headers['x-idempotency-key'] ?? '';
      const call: Call = { method: req.method ?? 'GET', path, body: createHash('sha256').update(body).digest('hex').slice(0, 16), once: String(key) };
      calls.push(call);
      if (now === 'cut') { call.status = 0; res.destroy(); return; }
      if (now === 'error') { call.status = 500; res.writeHead(500, { 'content-type': 'application/json' }).end('{"error":"unavailable"}'); return; }
      const began = Date.now();
      const up = request({ host: to.hostname, port, method: req.method, path, headers: theirs(req.headers) }, (answer) => {
        const send = () => {
          call.status = answer.statusCode ?? 502;
          const headers = { ...answer.headers };
          // An answer that points back at the environment points back at here.
          if (headers.location?.startsWith(to.origin)) headers.location = url + headers.location.slice(to.origin.length);
          // A stream stays open for as long as the screen does. Nobody waits for it.
          if (/event-stream/.test(String(headers['content-type']))) done();
          res.writeHead(call.status, headers); answer.pipe(res);
        };
        if (now === 'slow') setTimeout(send, Math.max(0, slowMs - (Date.now() - began))); else send();
      });
      up.on('error', () => { call.status ??= 502; if (!res.headersSent) res.writeHead(502); res.end(); });
      up.end(body);
    });
  });
  server.on('upgrade', (req, socket: Socket, head) => {
    if (mode === 'error' || mode === 'cut') { socket.destroy(); return; }
    const up = connect(port, to.hostname, () => {
      up.write(`${req.method} ${req.url} HTTP/1.1\r\n${Object.entries(theirs(req.headers)).flatMap(([k, v]) => (Array.isArray(v) ? v : [v]).map((x) => `${k}: ${x}\r\n`)).join('')}\r\n`);
      up.write(head); up.pipe(socket); socket.pipe(up);
    });
    const end = () => { up.destroy(); socket.destroy(); };
    up.on('error', end); socket.on('error', end); up.on('close', end); socket.on('close', end);
  });
  server.on('connection', (s) => { sockets.add(s); s.on('close', () => sockets.delete(s)); });
  await new Promise<void>((ok, no) => { server.once('error', no); server.listen(0, '127.0.0.1', ok); });
  const url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  return {
    url: url + base,
    mode(as) { mode = as; },
    calls: () => calls,
    waiting: () => open,
    async close() { for (const s of sockets) s.destroy(); await new Promise<void>((r) => server.close(() => r())); },
  };
}
