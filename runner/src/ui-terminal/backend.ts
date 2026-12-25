// The application's address, with somebody in between who can make it fail.
//
// The real backend stays up for whoever else is using it. The program is given
// this address in place of the real one.

import { createServer, request as plain, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import { request as secure } from 'node:https';
import type { AddressInfo, Socket } from 'node:net';

export type Mode = 'pass' | 'error' | 'html' | 'hang' | 'refused' | 'empty';
export interface Seen { readonly method: string; readonly path: string }
export interface Between { readonly url: string; readonly seen: readonly Seen[]; close(): Promise<void> }

export async function between(target: string, mode: Mode): Promise<Between> {
  const seen: Seen[] = []; const open = new Set<Socket>(); const to = new URL(target);
  const answer = (req: IncomingMessage, res: ServerResponse) => {
    seen.push({ method: req.method ?? 'GET', path: req.url ?? '/' });
    if (mode === 'hang') return;
    if (mode === 'error') { res.writeHead(500, { 'content-type': 'application/json' }); res.end('{"error":"internal server error"}'); return; }
    if (mode === 'html') { res.writeHead(200, { 'content-type': 'text/html' }); res.end('<!doctype html><html><head><title>Down for maintenance</title></head><body><h1>Down for maintenance</h1></body></html>'); return; }
    if (mode === 'empty') { res.writeHead(200, { 'content-type': 'application/json' }); res.end(); return; }
    const send = to.protocol === 'https:' ? secure : plain;
    const up = send({ protocol: to.protocol, hostname: to.hostname.replace(/^\[|\]$/g, ''), port: to.port, method: req.method, path: to.pathname.replace(/\/$/, '') + (req.url ?? '/'), headers: { ...req.headers, host: to.host } }, (r) => {
      res.writeHead(r.statusCode ?? 502, r.headers); r.pipe(res);
    });
    up.on('error', () => { if (!res.headersSent) res.writeHead(502); res.end(); });
    req.pipe(up);
  };
  const server: Server = createServer(answer);
  server.on('connection', (s) => { open.add(s); s.on('close', () => open.delete(s)); });
  await new Promise<void>((ok, no) => { server.once('error', no); server.listen(0, '127.0.0.1', ok); });
  const url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  let shut = false;
  const close = async () => { if (shut) return; shut = true; for (const s of open) s.destroy(); await new Promise<void>((r) => server.close(() => r())); };
  // Nothing listens on a port that was just given back.
  if (mode === 'refused') await close();
  return { url, seen, close };
}
