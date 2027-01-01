// A model that stops answering is not a failure of the change.
//
// With the model gone the plain planner carries on, by the few words every
// application shares. It stopped where those ended, the quoted text was not on that
// page, and the workflow failed. The same happened to a recorded run with no recording.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CassetteMiss } from '../src/cassette.ts';
import type { AxSurface } from '../src/drivers/surface.ts';
import { runDesktop } from '../src/drivers/desktop.ts';
import { run } from '../src/execute.ts';
import type { Complete, ModelConfig } from '../src/model.ts';
import type { Workflow } from '../src/workflow.ts';
import { BASE, SiteSession } from './site_fake.ts';

const model: ModelConfig = { provider: 'anthropic', apiKey: 'k', model: 'm' };
const seats: Workflow = { name: 'seats', description: 'See how many seats there are', expect: ['"Seats 5"'] };
const down: Complete = async () => { throw new Error('connect ETIMEDOUT'); };
const stuck: Complete = async () => '{"action":"stuck","why":"nothing here"}';

async function web(complete: Complete, text = 'Home', status = 200) {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-outage-'));
  try {
    const [result] = await run({
      baseURL: BASE, artifacts, personas: [], workflows: [seats], model, complete, attempts: 1,
      open: async () => new SiteSession({ pages: { start: { url: BASE, text, status, controls: ['Team'] } } }).asSession(),
    });
    return result!.outcome;
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
}

async function desktop(complete: Complete) {
  const surface = {
    async snapshot() { return { url: 'app', title: 'App', fields: [], controls: ['Team'], submits: [], unnamed: 0, text: 'Home' }; },
    async fill() {}, async check() {}, async click() {}, async close() {},
  } as unknown as AxSurface;
  const [result] = await runDesktop({
    app: { kind: 'electron', executablePath: 'unused' }, open: async () => surface,
    workflows: [seats], model, complete, settle: { budgetMs: 0 },
  } as unknown as Parameters<typeof runDesktop>[0]);
  return result!.outcome;
}

test('a model that is down, answers no action or has no recording blocks the workflow', async () => {
  const outages: [Complete, RegExp][] = [
    [down, /The provider did not answer/],
    [async () => 'I am sorry', /did not answer with an action/],
    [async () => { throw new CassetteMiss('k', '/x', 1); }, /No recorded answer/],
  ];
  for (const [complete, why] of outages) {
    const outcome = await web(complete);
    assert.equal(outcome.verdict, 'blocked', outcome.detail);
    assert.match(outcome.detail, why);
  }
  assert.equal((await desktop(down)).verdict, 'blocked');
});

test('what is really wrong still fails', async () => {
  assert.equal((await web(stuck)).verdict, 'fail', 'the model answered to the end and the text is not there');
  assert.equal((await desktop(stuck)).verdict, 'fail');
  assert.equal((await web(down, 'Orders', 500)).verdict, 'fail', 'the server failed, whoever was driving');
  assert.equal((await web(down, 'Orders. 1002 Payment failed')).verdict, 'blocked', 'a word in a list is no failure');
});

test('a page that shows what is expected passes without the model', async () => {
  assert.equal((await web(down, 'Seats 5')).verdict, 'pass');
});
