import { test, after } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { BrowserHost, Session } from '../src/browser.ts';
import { explore, type Goal } from '../src/explore.ts';
import { DEFECTS, startDefectApp } from './fixtures/uidefects/server.ts';

// One browser shared by every case in this file. Each exploration still gets
// its own context, so the cases cannot see each other's state.
const host = new BrowserHost({ headless: true });
after(() => host.close());

const nobody = [{ name: 'visitor', email: 'visitor@example.test', login: 'none' as const }];
const goal: Goal = {
  name: 'baseline',
  goal: 'Walk every page in the workshop.',
  seed: 'ui-baseline',
  startPath: '/',
  maxSteps: 100,
  slowMs: 3_000,
};

async function run(appURL: string) {
  const [result] = await explore({
    baseURL: appURL,
    artifacts: mkdtempSync(join(tmpdir(), 'af-ui-baseline-')),
    goals: [goal],
    personas: nobody,
    open: (options) => Session.open({ ...options, host }),
  });
  assert.ok(result, 'one goal produces one exploration');
  return result;
}

test('the healthy fixture app yields no slow response, dead control or unpressable control',
  { timeout: 120_000, concurrency: true }, async () => {
    const app = await startDefectApp([]);
    try {
      const result = await run(app.url);
      const unwanted = result.findings.filter((f) =>
        f.kind === 'slow_response' || f.kind === 'no_effect' || f.kind === 'unpressable_control');
      assert.deepEqual(unwanted, [], JSON.stringify(unwanted, null, 2));
      assert.equal(result.outcome.verdict, 'pass');
      assert.ok(result.visited.length > 1, 'it visited more than the starting page');
    } finally {
      await app.close();
    }
  });

test('a covered control is reported as unpressable and the run still visits the other pages',
  { timeout: 120_000, concurrency: true }, async () => {
    const app = await startDefectApp(['covered']);
    try {
      const result = await run(app.url);
      const finding = result.findings.find((f) => f.kind === 'unpressable_control');
      assert.ok(finding, `expected unpressable_control, got ${result.findings.map((f) => f.kind).join(', ')}`);
      assert.equal(finding.control, 'Export data');
      assert.match(finding.detail, /intercepts pointer events/);
      assert.doesNotMatch(finding.detail, /Call log|\u001b/);
      // A report lists paths and never whole addresses.
      const paths = new Set(result.visited);
      assert.ok(result.visited.every((path) => path.startsWith('/')), result.visited.join(', '));
      for (const defect of DEFECTS) {
        if (defect === 'covered') continue;
        assert.ok(paths.has(`/${defect}`), `the run did not visit /${defect}: ${[...paths].join(', ')}`);
      }
    } finally {
      await app.close();
    }
  });
