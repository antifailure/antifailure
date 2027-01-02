// A page may speak about failures without having one.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/execute.ts';

test('a line of help on the page a task ends on does not fail it, and a real error still does', async () => {
  for (const [line, verdict] of [
    ['<h2>What to do if something went wrong with a parcel</h2>', 'pass'],
    ['<p>Something went wrong.</p>', 'fail'],
  ] as const) {
    const app = createServer((q, r) => {
      r.writeHead(200, { 'content-type': 'text/html' });
      r.end(q.url === '/' ? '<h1>Parcels</h1><a href="/12">Show parcel</a>' : `<h1>Parcel 12</h1><p>On its way</p>${line}`);
    });
    app.listen(0, '127.0.0.1');
    await once(app, 'listening');
    const artifacts = mkdtempSync(join(tmpdir(), 'af-help-line-'));
    try {
      const [result] = await run({
        baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, personas: [], headless: true, attempts: 1,
        workflows: [{ name: 'parcel', description: 'Click Show parcel.', expect: ['"On its way"'], startPath: '/' }],
      });
      assert.equal(result!.outcome.verdict, verdict, `${line}: ${result!.outcome.detail}`);
    } finally {
      app.closeAllConnections();
      app.close();
      rmSync(artifacts, { recursive: true, force: true });
    }
  }
});
