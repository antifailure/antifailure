import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { _electron } from 'playwright';
import { DecisionPath } from '../src/decisions.ts';
import { childEnvironment } from '../src/drivers/childenv.ts';
import { runDesktop } from '../src/drivers/desktop.ts';
import { launchContained } from '../src/drivers/electron.ts';
import { iosPlatform } from '../src/drivers/ios.ts';
import { runMobile } from '../src/drivers/mobile.ts';
import { probe } from '../src/ui/probe.ts';
import type { Action, Planner, Snapshot } from '../src/workflow.ts';
import { localSite, notes } from './notes.ts';

const executablePath = process.env.AF_ELECTRON_BINARY;
const args = [fileURLToPath(new URL('./fixtures/notes/main.cjs', import.meta.url))];
const udid = process.env.AF_NOTES_SIMULATOR;
if (process.env.AF_REQUIRE_DESKTOP) assert.ok(executablePath, 'Set AF_ELECTRON_BINARY for Notes.');
const electron = { skip: (!executablePath || process.env.AF_SKIP_DESKTOP === '1') && !process.env.AF_REQUIRE_DESKTOP };
const ios = { skip: !udid };
const click = (control: RegExp): Action => ({ kind: 'click', control, why: control.source });
const draft = [
  click(/^New note$/),
  { kind: 'fill', field: /^Title$/, value: 'Read later', why: 'Name the note' },
  { kind: 'fill', field: /^Label$/, value: 'Books', why: 'Label the note' },
  click(/^Save$/),
] satisfies Action[];

test('Notes keeps accepted writes separate from refused writes and fresh runs', async t => {
  const first = await notes(t);
  const rejected = await notes(t, 'save');
  rejected.release();
  const request = { method: 'POST', body: JSON.stringify({ title: 'Read later', label: 'Books' }) };
  assert.equal((await fetch(first.baseURL + '/notes', request)).status, 201);
  assert.equal((await fetch(rejected.baseURL + '/notes', request)).status, 503);
  for (const [service, count] of [[first, 1], [rejected, 0], [await notes(t), 0]] as const) {
    const response = await fetch(service.baseURL + '/notes');
    const rows = await response.json() as { title: string }[];
    assert.equal(rows.filter(row => row.title === 'Read later').length, count);
  }
});

const cases = [
  { name: 'load error is not an empty list', fault: 'load', actions: [], expect: 'Your notes could not be loaded.' },
  { name: 'failed save keeps both fields', fault: 'save', actions: draft, expect: 'Your note was not saved. Try again.' },
  { name: 'pending save cannot be submitted twice', fault: 'slow', actions: draft, expect: 'Saving...' },
  { name: 'export responds', actions: [click(/^Export$/)], expect: 'Export complete' },
  { name: 'history offers a way back', actions: [click(/^History$/)], expect: 'Back' },
  { name: 'statistics opens', actions: [click(/^Statistics$/)], expect: 'Statistics ready' },
] as const;

for (const surface of ['Electron', 'iOS'] as const) {
  for (const broken of [false, true]) {
    for (const check of cases) {
      const fault = 'fault' in check ? check.fault : undefined;
      test(surface + ' Notes ' + (broken ? 'broken: ' : 'healthy: ') + check.name,
        surface === 'Electron' ? electron : ios, async t => {
        const workflows = [{ name: check.name, description: check.name, expect: ['"' + check.expect + '"'] }];
        const artifacts = mkdtempSync(join(tmpdir(), 'af-notes-'));
        t.after(() => rmSync(artifacts, { recursive: true, force: true }));
        let recorded: string[] | undefined;
        for (let round = 0; round < 2; round++) {
          const service = await notes(t, fault);
          const environment = { AF_BASE_URL: service.baseURL, NOTES_BROKEN: broken ? '1' : '0' };
          const path = new DecisionPath(recorded);
          const screens: Snapshot[] = [];
          const planner: Planner = {
            async next(_, screen, history) {
              screens.push(screen);
              const action = check.actions[history.length];
              if (action) return action;
              // Record the pending screen before the refusal, even on a fast machine.
              if (fault === 'save') service.release();
              if (fault === 'slow' && history.length === draft.length && screen.controls.includes('Save')) {
                return click(/^Save$/);
              }
              return { kind: 'stuck', why: 'Check the result.' };
            },
          };
          const job = { workflows, path, planner, settle: { budgetMs: 1800, quietMs: 120 } };
          const [result] = surface === 'Electron'
            ? await runDesktop({ ...job, app: { kind: 'electron', executablePath: executablePath!, args, env: environment } })
            : await runMobile({ ...job, artifacts, serverURL: 'http://127.0.0.1:4723',
              platform: iosPlatform({ udid: udid!, bundleId: 'dev.antifailure.notes', environment }) });
          assert.ok(result);
          const { outcome } = result;
          assert.equal(outcome.verdict, broken ? 'fail' : 'pass', JSON.stringify(outcome));
          assert.equal(path.different, false);
          assert.ok(path.events.length > check.actions.length);
          if (recorded) assert.deepEqual(path.events, recorded);
          recorded = path.events;
          assert.ok(service.reads() > 0);
          const last = screens.at(-1)!;
          if (check.name === 'export responds') assert.equal(screens[0]!.unnamed > 0, broken);
          if (fault === 'load') {
            assert.equal(last.text.includes('You have no notes yet.'), broken);
            assert.equal(last.controls.includes('Try again'), !broken);
          } else if (fault === 'save' || fault === 'slow') {
            const count = fault === 'slow' && broken ? 2 : 1;
            assert.deepEqual(service.writes, Array(count).fill({ title: 'Read later', label: 'Books' }));
            assert.equal(service.saved.length, 3);
            service.release();
            if (fault === 'slow') {
              assert.equal(service.saved.filter(note => note.title === 'Read later').length, count);
            } else {
              assert.equal(last.text.includes('Saved.'), broken);
              assert.deepEqual(last.fields.map(f => f.filled), [!broken, !broken]);
            }
          } else if (!broken) {
            assert.ok(last.controls.some(label => /Back|Your notes/.test(label)));
          } else if (check.name === 'statistics opens') {
            assert.equal(outcome.cause, 'application-error');
          } else if (check.name === 'export responds') {
            assert.deepEqual(last, screens[0]);
          } else {
            assert.match(last.text, /Nothing was archived/);
            assert.deepEqual(last.controls, []);
          }
        }
      });
    }
  }
}

for (const broken of [false, true]) {
  test('Electron Notes dark mode: ' + (broken ? 'broken' : 'healthy'), electron, async t => {
    const { baseURL } = await notes(t);
    const env = childEnvironment(process.env, {
      AF_BASE_URL: baseURL, NOTES_BROKEN: broken ? '1' : '0',
    }, [], { gui: true });
    const app = await launchContained(() => _electron.launch({ executablePath: executablePath!, args, env }));
    t.after(() => app.close());
    const page = await app.firstWindow();
    await page.emulateMedia({ colorScheme: 'dark' });
    await page.getByText('Water the ferns').waitFor();
    const reading = await probe(page, { touch: false });
    const kinds = reading.observations.map(o => o.kind);
    for (const kind of ['unnamed_control', 'control_unreachable', 'text_truncated', 'low_contrast'] as const) {
      assert.equal(kinds.includes(kind), broken, kind + ': ' + JSON.stringify(reading));
    }
  });
}

test('Electron Notes leaves the other login window untouched', electron, async t => {
  const requests: string[] = [];
  const provider = await localSite(t, (req, res) => {
    if (req.url !== '/favicon.ico') requests.push(req.method + ' ' + req.url);
    res.writeHead(200, { 'content-type': 'text/html' }).end(`
      <title>Accounts</title><label>Title<input></label><button>New note</button>
      <script>
        for (const event of ['input','click','focusin']) {
          addEventListener(event, () => fetch('/' + event), true);
        }
      </script>`);
  });
  const { baseURL } = await notes(t);
  const [result] = await runDesktop({
    app: { kind: 'electron', executablePath: executablePath!, args, env: { NOTES_PROVIDER: provider } },
    baseURL, path: new DecisionPath(),
    workflows: [{ name: 'Keep editing Notes', description: 'Continue with your account then New note',
      expect: ['"Label"'] }],
    planner: { async next() { return { kind: 'stuck', why: 'Check the Notes form.' }; } },
    settle: { budgetMs: 2400, quietMs: 200 },
  });
  assert.deepEqual(requests, ['GET /']);
  assert.equal(result?.outcome.verdict, 'pass', JSON.stringify(result?.outcome));
});
