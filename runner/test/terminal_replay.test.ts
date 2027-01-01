import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DecisionPath } from '../src/decisions.ts';
import { run } from '../src/execute.ts';
import { BASE, SiteSession } from './site_fake.ts';

for (const status of [200, 504]) {
  test(`judge the terminal HTTP ${status} screen after divergence without another attempt`, async () => {
    const artifacts = mkdtempSync(join(tmpdir(), 'af-terminal-'));
    const task = { name: 'order', description: 'Read the receipt.', expect: ['"Order received"'] };
    const saved = new DecisionPath();
    saved.begin(task, 1);
    saved.reply('GET', BASE, status === 200 ? 504 : 200);
    const path = new DecisionPath(saved.events);
    let opened = 0;
    try {
      const [result] = await run({
        baseURL: BASE, artifacts, personas: [], workflows: [task], attempts: 2, path,
        open: async (options) => {
          opened++;
          options.reply!('GET', BASE, status);
          const text = status === 200 ? 'Order received' : 'Timeout';
          return new SiteSession({ pages: { start: { url: BASE, status, text } } }).asSession();
        },
      });
      assert.equal(opened, 1);
      assert.equal(result!.outcome.attempts.length, 1);
      assert.equal(result!.outcome.verdict, status === 200 ? 'pass' : 'fail');
      assert.ok(path.different);
      assert.equal(path.events.length, 3);
      assert.ok(path.events[2]!.startsWith(`reply GET ${status} `));
    } finally {
      rmSync(artifacts, { recursive: true, force: true });
    }
  });
}
