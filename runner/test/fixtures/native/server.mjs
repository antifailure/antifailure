// The backend both applications talk to. It keeps notes, and nothing else.
import { createServer } from 'node:http';
const notes = [{ id: 1, title: 'Water the ferns' }, { id: 2, title: 'Call the plumber' }, { id: 3, title: 'Return the library books' }];
const server = createServer((req, res) => {
  const say = (code, body) => { res.writeHead(code, { 'content-type': 'application/json', 'access-control-allow-origin': '*', 'access-control-allow-headers': '*' }); res.end(JSON.stringify(body)); };
  if (req.method === 'OPTIONS') return say(204, '');
  if (req.method === 'GET' && req.url === '/notes') return say(200, notes);
  let body = ''; req.on('data', (c) => { body += c; }); req.on('end', () => {
    if (req.method === 'POST' && req.url === '/notes') return body.includes('"title":""') ? say(422, { error: 'Enter a title' }) : say(201, { id: 4 });
    return say(404, { error: 'not found' });
  });
});
server.listen(Number(process.env.PORT ?? 0), '127.0.0.1', () => console.log(`http://127.0.0.1:${server.address().port}`));
