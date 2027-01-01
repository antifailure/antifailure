import assert from 'node:assert/strict';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { runTerminal } from '../src/drivers/terminal.ts';
import { cases, checkOutcome, checkSetup, rounds } from './platform-cases.ts';

const screen = { rows: 24, cols: 80 };

test('terminal: a missing shop command blocks the check without blaming the app', async () => {
  const [result] = await runTerminal({
    workflows: [{ name: 'setup', command: 'af-missing-shop', screen, expect: ['"Shop"'] }],
  });
  checkSetup(result!.outcome, /af-missing-shop/);
});

test('terminal: an installed program exiting with code 1 is still an app failure', async () => {
  const [result] = await runTerminal({
    workflows: [{
      name: 'crash', command: process.execPath, args: ['-e', 'process.exit(1)'], screen, expect: ['"Shop"'],
    }],
  });
  assert.equal(result!.outcome.verdict, 'fail');
  assert.equal(result!.outcome.cause, 'application-error');
});

const shop = fileURLToPath(new URL('./fixtures/shop-tui.ts', import.meta.url));
const menu = cases.filter(item => !item.injectBug);
for (const round of [...rounds, 'wide']) {
  const cols = round === 'wide' ? 160 : 80;
  for (const item of cases) {
    test(`terminal round ${round}: ${item.name} should ${item.verdict}`, async () => {
      const key = String(menu.findIndex(choice => choice.id === item.id) + 1);
      const [result] = await runTerminal({
        workflows: [{
          name: item.name, command: process.execPath, args: [shop, item.injectBug ? 'broken' : 'working'],
          screen: { ...screen, cols }, input: [key], expect: [`"${item.expected}"`], maxMs: 10_000,
        }],
      });
      assert.ok(result);
      const { outcome, steps } = result;
      checkOutcome(item.verdict, outcome);
      assert.ok(steps.some(s => s.includes(`Shop at ${cols} columns`) && s.includes(`${key}. ${item.action}`)));
      assert.ok(steps.some(s => s.includes(`Submitted: ${item.action}`) &&
        s.includes(item.injectBug ? item.broken : item.expected)), steps.join('\n'));
      if (item.injectBug) {
        assert.ok(outcome.detail.includes(item.expected), outcome.detail);
        assert.ok(outcome.detail.includes(item.broken), outcome.detail);
        const replay = outcome.reproduction.join('\n');
        assert.ok(replay.includes(`24 by ${cols} terminal`), replay);
        assert.ok(replay.includes(`Type "${key}"`), replay);
      }
    });
  }
}
