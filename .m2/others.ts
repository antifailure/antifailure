import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { join } from 'node:path';
import { inspectReal } from '../runner/test/fixtures/native/run.ts';
const server = createServer((req, res) => { res.writeHead(200, { 'content-type': 'application/json' }); res.end(JSON.stringify([{ seq: 1, event: 'transfer.posted', account: 'A-1', amount: '12.00', recorded: '2026-01-02' }, { seq: 2, event: 'transfer.posted', account: 'A-2', amount: '9.00', recorded: '2026-01-03' }])); console.error('   asked', req.method, req.url); });
await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
for (const a of ['ledger', 'journal']) {
  const r = await inspectReal('electron', join(import.meta.dirname, '../runner/test/fixtures', a), { base: `http://127.0.0.1:${(server.address() as AddressInfo).port}` });
  console.log(`${a}: ${r.verdict} ${r.detail}`); for (const f of r.findings) console.log(`  ${f.severity} ${f.kind} ${f.control ?? ''} ${f.condition ?? ''}: ${f.detail}`);
  for (const m of [...r.missing, ...r.unfinished.map((u) => `UNFINISHED ${u}`), r.leftOut]) console.log(`  . ${m}`); console.log('  pages', r.pages.join(' | '), 'refused', r.map.refused.join(' | '));
}
process.exit(0);
