import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, statSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { run } from '../src/execute.ts';
import { cases, checkSetup, rounds } from './platform-cases.ts';
import { shopRoundCheck } from './shop-rounds.ts';

const workflows = cases.map(({ name, action, expected }) => ({
  name, description: action, expect: [`"${expected}"`], startPath: '/' + name, independent: true,
}));

test('web: five working and five broken flows, three times', async t => {
  const submitted = new Set<string>();
  const app = createServer((req, res) => {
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
  const artifacts = mkdtempSync(join(tmpdir(), 'af-web-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));

  assert.equal(cases.length, 10);
  const checkRound = shopRoundCheck('web');
  for (const round of rounds) {
    submitted.clear();
    const results = await run({
      baseURL, workflows, personas: [], attempts: 1, concurrency: 2, artifacts: join(artifacts, String(round)),
    });
    assert.equal(results.length, cases.length);
    for (const item of cases) {
      // In Node 24 t.test returns nothing to wait for, and the next round empties the list.
      const name = `round ${round}: ${item.name} should ${item.verdict}`;
      await new Promise<void>((done) => void t.test(name, () => {
        try {
          const result = results.find(r => r.workflow === item.name);
          assert.ok(result);
          const { outcome, steps, evidence } = result;
          checkRound(round, item, outcome);
          assert.ok(submitted.has(item.name), 'The shop never received the action');
          assert.ok(steps.some(s => s.includes(item.action)), steps.join('\n'));
          assert.ok(statSync(evidence.trace!).size > 0);
          assert.ok(statSync(evidence.screenshot!).size > 0);
          if (item.verdict === 'fail') {
            const replay = outcome.reproduction.join('\n');
            assert.ok(replay.includes(item.action) && replay.includes(item.expected), replay);
          }
        } finally { done(); }
      }));
    }
  }
});

test('web: missing Chromium blocks the check without blaming the app', t => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-no-browser-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  const job = { base_url: 'http://127.0.0.1:1', artifacts, workflows: [workflows[0]], personas: [] };
  const child = spawnSync(process.execPath, [fileURLToPath(new URL('../src/main.ts', import.meta.url))], {
    env: { PATH: process.env.PATH, PLAYWRIGHT_BROWSERS_PATH: artifacts },
    input: JSON.stringify(job), encoding: 'utf8',
  });
  assert.equal(child.status, 0, child.stderr);
  const report = JSON.parse(child.stdout);
  assert.equal(report.blocked, 1);
  assert.equal(report.failed, 0);
  checkSetup(report.results[0].outcome, /playwright install/i);
});
