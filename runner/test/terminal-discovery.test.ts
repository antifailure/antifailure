import assert from 'node:assert/strict';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { discoverMenu, menuChoices, replayMenu, type TestMenu } from '../src/drivers/terminal-menu.ts';
import { runTerminal } from '../src/drivers/terminal.ts';
import { cases, checkOutcome, checkSetup, rounds } from './platform-cases.ts';

function shop(cols: number, broken: boolean): TestMenu {
  const screen = { rows: 24, cols };
  const fixture = fileURLToPath(new URL('./fixtures/shop-tui.ts', import.meta.url));
  return {
    run: ({ workflows, ...options }) => runTerminal({
      ...options,
      workflows: workflows.map(workflow => ({
        ...workflow, screen, command: process.execPath, args: [fixture, broken ? 'broken' : 'working'], maxMs: 10_000,
      })),
    }),
    screen,
    heading: `Shop at ${cols} columns`,
    checks: new Map<string, string>(cases.map(item => [item.action, item.expected])),
  };
}

test('terminal discovery reads visible keys, not the order of the checks', () => {
  const app = { ...shop(80, false), checks: new Map([['Help', 'Instructions'], ['Back', 'Home']]) };
  assert.deepEqual(menuChoices(app, app.heading + '\n7. Back\n2. Help'), [
    { key: '7', action: 'Back' }, { key: '2', action: 'Help' },
  ]);
  for (const menu of ['1. Help', '1. Help\n1. Back', '1. Back\n2. Back', '1. Help\n2. Delete',
    '1. Help\n<enter>. Back', '1. Help\n2. Back\n3. Send']) {
    assert.throws(() => menuChoices(app, app.heading + '\n' + menu), /No key was sent/);
  }
});

test('an ignored key cannot join the bottom and top of a menu into a result', async () => {
  const [result] = await runTerminal({
    requiredOpening: 'Reader\n3. Next page',
    workflows: [{
      name: 'Next page', screen: { rows: 24, cols: 80 }, command: process.execPath,
      args: ['-e', "process.stdin.setRawMode(true).once('data', () => process.stdin.pause()); console.log('Reader\\n3. Next page')"],
      input: ['3'], expect: ['"Next page Reader"'], maxMs: 5000,
    }],
  });
  checkOutcome('fail', result!.outcome);
});

test('menu replay keeps a confirmation captured before the menu returns', async () => {
  const app = `
    const menu = 'Reader\\n3. Next page';
    process.stdin.setRawMode(true).once('data', () => {
      process.stdin.pause();
      setTimeout(() => process.stdout.write('\\x1b[2J\\x1b[HPage two'), 40);
      setTimeout(() => process.stdout.write('\\x1b[2J\\x1b[H' + menu), 450);
    });
    console.log(menu);
  `;
  const [result] = await runTerminal({
    requiredOpening: 'Reader\n3. Next page',
    workflows: [{
      name: 'Next page', screen: { rows: 24, cols: 80 }, command: process.execPath,
      args: ['-e', app], input: ['3'], expect: ['"Page two"'], maxMs: 5000,
    }],
  });
  assert.ok(result!.steps.includes('Page two'), result!.steps.join('\n'));
  assert.equal(result!.steps.at(-1), 'Reader\n3. Next page');
  checkOutcome('pass', result!.outcome);
});

test('terminal replay refuses changed screens and untrusted instructions', async () => {
  const app = shop(80, false);
  const saved = await discoverMenu(app);
  const checks = new Map(app.checks);
  checks.set('Add another', 'add ANOTHER');
  await assert.rejects(replayMenu({ ...app, checks }, saved), /already on the menu/);
  for (const extra of [{ command: 'other' }, { cols: 160 }, { opening: '1. Delete' }, { input: ['x'] }]) {
    await assert.rejects(replayMenu(app, { ...saved, ...extra }), /No key was sent/);
  }
  const [choice] = await replayMenu({ ...app, checks: new Map([['Help', 'Instructions']]) },
    { ...saved, opening: app.heading + '\n1. Help' });
  checkSetup(choice!.result.outcome, /No key was sent/);
  assert.deepEqual(choice!.result.outcome.reproduction, []);
  assert.ok(!choice!.result.steps.some(step => step.startsWith('Type ') || step.includes('Submitted:')));
  await assert.rejects(runTerminal({
    requiredOpening: saved.opening,
    workflows: [{ name: 'no screen', command: process.execPath, expect: [] }],
  }), /needs a terminal screen/);
});

for (const cols of [80, 160]) {
  for (const broken of [false, true]) {
    test(`terminal discovery: ${cols} columns, ${broken ? 'broken' : 'working'} shop`, async t => {
      const app = shop(cols, broken);
      const saved = JSON.stringify(await discoverMenu(app));
      const items = cases.filter(item => item.injectBug === broken);
      for (const round of cols === 80 ? rounds : ['wide']) {
        const runs = await replayMenu(app, JSON.parse(saved));
        assert.equal(runs.length, items.length);
        for (const item of items) {
          await t.test(`round ${round}: ${item.name} should ${item.verdict}`, () => {
            const run = runs.find(choice => choice.action === item.action);
            assert.ok(run);
            const { outcome, steps } = run.result;
            checkOutcome(item.verdict, outcome);
            assert.ok(steps.some(step => step.includes(`Submitted: ${item.action}`) &&
              step.includes(broken ? item.broken : item.expected)), steps.join('\n'));
            if (broken) {
              assert.ok(outcome.detail.includes(item.expected), outcome.detail);
              assert.ok(outcome.detail.includes(item.broken), outcome.detail);
              assert.ok(outcome.reproduction.some(step => step.includes(`Type "${run.key}"`)));
            }
          });
        }
      }
    });
  }
}
