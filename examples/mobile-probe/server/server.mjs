// The environment the Android probe app talks to. Plain node:http and no
// dependencies, so the example builds from a stock image with nothing fetched.
//
// /message is the only interesting route: its sentence comes back from the
// server and appears nowhere in the app, so the Check Connection workflow
// proves that the request really reached this process.

import { createServer } from 'node:http';

const port = Number(process.env.PORT ?? 3000);

const server = createServer((req, res) => {
  const url = (req.url ?? '/').split('?')[0];
  if (req.method === 'GET' && url === '/health') {
    res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' }).end('ok');
    return;
  }
  if (req.method === 'GET' && url === '/message') {
    res.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' })
      .end('The environment answered the phone');
    return;
  }
  res.writeHead(404, { 'content-type': 'text/plain; charset=utf-8' }).end('not found');
});

server.listen(port, '0.0.0.0', () => {
  process.stdout.write(`probe server listening on ${port}\n`);
});
