import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, rmSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { runTerminal } from '../src/drivers/terminal.ts';
import { cases, checkOutcome, checkSetup, rounds } from './platform-cases.ts';
import { shopRoundCheck } from './shop-rounds.ts';

const screen = { rows: 24, cols: 80 };

test('terminal: a command can use the parent of a linked folder', { skip: process.platform === 'win32' }, async t => {
  const cwd = mkdtempSync(join(tmpdir(), 'af-shop-'));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  mkdirSync(join(cwd, 'actual/bin'), { recursive: true });
  symlinkSync('actual/bin', join(cwd, 'link'));
  symlinkSync(process.execPath, join(cwd, 'actual/node'));
  const [result] = await runTerminal({
    cwd, workflows: [{
      name: 'shop', command: 'link/../node', args: ['-e', 'console.log("Shop")'], screen, expect: ['"Shop"'],
    }],
  });
  checkOutcome('pass', result!.outcome);
});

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
type ShopCase = typeof cases[number];

async function submit(item: ShopCase, cols: number, broken = item.injectBug) {
  const key = String(menu.findIndex(choice => choice.id === item.id) + 1);
  const [result] = await runTerminal({
    workflows: [{
      name: item.name, command: process.execPath, args: [shop, broken ? 'broken' : 'working'],
      screen: { ...screen, cols }, input: [key], expect: [`"${item.expected}"`], maxMs: 10_000,
    }],
  });
  assert.ok(result);
  return { ...result, key };
}

test('terminal: flag a changed receipt and its recovery in the next round', async () => {
  const item = cases.find(choice => choice.name === 'checkout-working')!;
  const checkRound = shopRoundCheck('terminal');
  for (const round of rounds) {
    const { outcome, steps } = await submit(item, screen.cols, round === 2);
    assert.ok(steps.some(step => step.includes('Submitted: ' + item.action) &&
      step.includes(round === 2 ? item.broken : item.expected)));
    const check = () => checkRound(round, item, outcome);
    if (round === 1) check();
    if (round === 2) assert.throws(check,
      /terminal checkout-working changed from round 1: pass \(succeeded\) to round 2: fail \(expectation-not-met\)/);
    if (round === 3) assert.throws(check,
      /terminal checkout-working changed from round 2: fail \(expectation-not-met\) to round 3: pass \(succeeded\)/);
  }
});

const checkRound = shopRoundCheck('terminal');
for (const round of [...rounds, 'wide'] as const) {
  const cols = round === 'wide' ? 160 : screen.cols;
  for (const item of cases) {
    test(`terminal round ${round}: ${item.name} should ${item.verdict}`, async () => {
      const { outcome, steps, key } = await submit(item, cols);
      if (round === 'wide') checkOutcome(item.verdict, outcome);
      else checkRound(round, item, outcome);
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
