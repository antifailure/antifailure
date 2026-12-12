// The job document the engine writes, read by the runner's own parser. The
// fixture is the same file the engine's Go test marshals its document against
// (engine/internal/env/testdata/runner_job_parallel.golden.json), so renaming
// `independent` or `concurrency` on either side fails a test on that side.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseJobDocument } from '../src/jobdoc.ts';

const __dirname = dirname(fileURLToPath(import.meta.url));
const golden = join(
  __dirname, '..', '..', 'engine', 'internal', 'env', 'testdata', 'runner_job_parallel.golden.json',
);

test('the runner keeps each workflow\'s independent flag and the job\'s concurrency from the engine\'s document', () => {
  const doc = parseJobDocument(readFileSync(golden, 'utf8'));
  assert.equal(doc.concurrency, 2, 'the concurrency the engine asked for reaches the runner');
  const workflows = doc.workflows ?? [];
  assert.deepEqual(workflows.map((w) => w.name), ['sign up', 'browse catalog', 'checkout']);
  assert.deepEqual(
    workflows.map((w) => w.independent),
    [true, true, undefined],
    'two independent workflows and one that stays in order; the dependent one omits the key',
  );
});

test('a document from an engine that predates the fields reads as before: dependent, and the default concurrency', () => {
  const doc = parseJobDocument(JSON.stringify({
    base_url: 'http://127.0.0.1:1',
    artifacts: '/tmp/x',
    workflows: [{ name: 'old', description: 'An older run.', expect: ['Hi'] }],
    personas: [],
  }));
  assert.equal(doc.concurrency, undefined);
  assert.equal(doc.workflows?.[0]?.independent, undefined);
});
