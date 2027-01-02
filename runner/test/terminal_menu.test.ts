import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { once } from 'node:events';
import { createServer } from 'node:http';
import { verifiedCopies, withChoiceService } from '../src/choice-service.ts';
import { DecisionPath } from '../src/decisions.ts';
import { runTerminal } from '../src/drivers/terminal.ts';

const reader = `
  const fs = require('node:fs');
  const screens = JSON.parse(fs.readFileSync('screens', 'utf8'));
  const show = () => console.log('\\x1b[2J\\x1b[H' + screens.shift());
  process.stdin.setRawMode(true);
  process.stdin.on('data', key => {
    fs.appendFileSync('keys', key);
    if (screens.length === 1) {
      console.log('Loading');
      setTimeout(show, 1250);
    } else if (screens.length) show();
    else {
      console.log('Finished');
      process.exit();
    }
  });
  show();
`;

function fixture(t: TestContext, receipt = 'Finished') {
  const cwd = mkdtempSync(join(tmpdir(), 'af-menu-'));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  return async (screens: string[], followControls: string[], expected?: string[], never?: string[]) => {
    writeFileSync(join(cwd, 'screens'), JSON.stringify(screens));
    writeFileSync(join(cwd, 'keys'), '');
    const path = new DecisionPath(expected);
    const [result] = await runTerminal({ path, cwd, workflows: [{
      name: 'book', command: process.execPath, args: ['-e', reader], control: 'Open',
      ...(followControls.length ? { followControls } : {}),
      screen: { rows: 24, cols: 80 }, expect: [`"${receipt}"`],
      maxMs: screens[0] === screens[1] || !followControls.length ? 3000 : 10000,
      ...(never ? { never } : {}),
    }] });
    return { keys: readFileSync(join(cwd, 'keys'), 'utf8'), path, outcome: result!.outcome };
  };
}

test('discover and replay newly drawn menus without restarting the reader', async t => {
  const run = fixture(t);
  const screens = ['Finished\n1. Open', 'Finished\n2. Delete\n8. History', '3. Index'];
  const first = await run(screens, ['Index', 'History']);
  assert.equal(first.keys, '183');
  assert.equal(first.outcome.verdict, 'pass', first.outcome.detail);
  assert.deepEqual(first.path.events.map(event => event.split(' ')[1]), ['goal', 'choice', 'choice', 'choice', 'result']);
  assert.doesNotMatch(first.path.events.join(' '), /History|Delete|Index/);
  const replay = await run(screens, ['History', 'Index'], first.path.events);
  assert.equal(replay.keys, '183');
  assert.deepEqual(replay.path.events, first.path.events);
  const changed = await run(['Finished\n1. Open', 'Finished\n2. Delete\n9. History', '3. Index'], ['Index', 'History'], first.path.events);
  assert.equal(changed.keys, '1');
  assert.equal(changed.path.different, true);
  const changedPermission = await run(screens, ['Index'], first.path.events);
  assert.equal(changedPermission.keys, '');
  assert.equal(changedPermission.path.different, true);
});

for (const menu of ['2. Delete', '2. Index\n3. Index', '2. Index\n2. Delete', '2. Index\n3. History', '1. Open\n3. Index']) {
  test('do not guess or reuse a menu: ' + JSON.stringify(menu), async t => {
    const result = await fixture(t)(['1. Open\n3. Index', menu, '4. End'], ['Index', 'History']);
    assert.equal(result.keys, '1');
    assert.equal(result.outcome.cause, 'environment-incomplete');
  });
}

test('never type past a forbidden message or a confirmed result', async t => {
  const run = fixture(t);
  const forbidden = await run(['1. Open', 'FATAL\n3. Index', '4. End'], ['Index'], undefined, ['FATAL']);
  assert.equal(forbidden.keys, '1');
  assert.equal(forbidden.outcome.verdict, 'fail');
  const finished = await run(['1. Open', 'Finished\n3. Index', '4. End'], ['Index']);
  assert.equal(finished.keys, '1');
  assert.equal(finished.outcome.verdict, 'pass');
});

test('a single control never authorizes a second key', async t => {
  const result = await fixture(t)(['1. Open', '2. Open', '3. End'], []);
  assert.equal(result.keys, '1');
});

test('a previously used label cannot be selected again under another digit', async t => {
  const result = await fixture(t)(['1. Open', '2. Index', '3. Index', '4. End'], ['Index']);
  assert.equal(result.keys, '12');
  assert.equal(result.outcome.cause, 'environment-incomplete');
});

test('an updating clock does not hide stable numbered choices', async () => {
  const clock = `
    process.stdin.setRawMode(true);
    console.log('1. Open');
    process.stdin.once('data', () => {
      console.log('\\x1b[2J\\x1b[H1. Loading');
      setTimeout(() => console.log('\\x1b[2J\\x1b[H2. Index'), 1250);
      setInterval(() => process.stdout.write('\\r' + Date.now()), 100);
      process.stdin.once('data', key => {
        console.log('\\nSelected ' + key);
        process.exit();
      });
    });
  `;
  const [result] = await runTerminal({ workflows: [{
    name: 'clock', command: process.execPath, args: ['-e', clock], control: 'Open',
    followControls: ['Index'], screen: { rows: 24, cols: 80 }, expect: ['"Selected 2"'], maxMs: 5000,
  }] });
  assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
});

test('unchanged rows cannot join two unrelated words into a receipt', async t => {
  const result = await fixture(t, 'Order received')([
    '1. Open\nnot', 'Order\nnot\nreceived\n2. Index', '3. End',
  ], ['Index']);
  assert.equal(result.keys, '12');
  assert.notEqual(result.outcome.verdict, 'pass');
});

test('a receipt that disappeared can return on its original row', async t => {
  const result = await fixture(t, 'Saved')([
    'Saved\n1. Open', '2. Index', 'Saved',
  ], ['Index']);
  assert.equal(result.keys, '12');
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
});

test('an animated result confirms success before a transient receipt clears', async () => {
  const clock = `
    process.stdin.setRawMode(true);
    console.log('1. Open');
    process.stdin.once('data', () => {
      console.log('\\x1b[2J\\x1b[HFinished\\n2. Quit');
      setInterval(() => process.stdout.write('\\r' + Date.now()), 100);
      setTimeout(() => console.log('\\x1b[2J\\x1b[H2. Quit'), 2000);
    });
  `;
  const [result] = await runTerminal({ workflows: [{
    name: 'receipt', command: process.execPath, args: ['-e', clock], control: 'Open',
    followControls: ['Index'], screen: { rows: 24, cols: 80 }, expect: ['"Finished"'], maxMs: 5000,
  }] });
  assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
});

test('a moved receipt cannot skip the next menu', async t => {
  const result = await fixture(t, 'Saved')([
    'Saved\n1. Open', '2. Index\nSaved', '3. End',
  ], ['Index']);
  assert.equal(result.keys, '12');
  assert.notEqual(result.outcome.verdict, 'pass');
});

test('a new receipt above a stationary repeated line survives a redraw', async t => {
  const result = await fixture(t, 'Order saved')([
    '1. Open\n\nOrder', 'Order\nsaved\nOrder\n2. Index', '3. End',
  ], ['Index']);
  assert.equal(result.keys, '1');
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
});

const serviceFree = (...args: Parameters<typeof runTerminal>) =>
  withChoiceService({ base_url: '', choiceService: 'none' }, () => runTerminal(...args));

test('opening choices require fresh, unambiguous approval and never use a saved key', async t => {
  const cwd = mkdtempSync(join(tmpdir(), 'af-open-'));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  // Only the run that is about the rule gets it: on Windows a clean run with it is never a pass,
  // because text that was drawn and overwritten cannot be seen there.
  const run = async (screen: string, expected?: string[], alternativeControls = ['Delivery'], receipt = 'Finished', never?: string[]) => {
    writeFileSync(join(cwd, 'screens'), JSON.stringify([screen]));
    writeFileSync(join(cwd, 'keys'), '');
    const path = new DecisionPath(expected);
    const [result] = await serviceFree({ cwd, path, workflows: [{
      name: 'fulfillment', command: process.execPath, args: ['-e', reader],
      control: 'Pickup', alternativeControls, expect: [JSON.stringify(receipt)], ...(never ? { never } : {}),
      screen: { rows: 24, cols: 80 }, maxMs: 8000,
    }] });
    return { keys: readFileSync(join(cwd, 'keys'), 'utf8'), path, outcome: result!.outcome };
  };
  const menu = '6. Pickup\n3. Delivery\n5. Delete';
  const stale = await run('Old receipt' + '\n'.repeat(30) + menu, undefined, ['Delivery'], 'Old receipt');
  assert.equal(stale.keys, '63');
  assert.notEqual(stale.outcome.verdict, 'pass');
  const saved = await run(menu);
  assert.equal(saved.keys, '63');
  assert.equal(saved.outcome.verdict, 'pass', saved.outcome.detail);
  for (const screen of ['6. Pickup', menu + '\n4. Delivery', menu + '\n3. Other']) {
    const blocked = await run(screen);
    assert.equal(blocked.keys, '');
    assert.equal(blocked.outcome.verdict, 'blocked');
  }
  const forbidden = await run(menu + '\nFATAL', undefined, ['Delivery'], 'Finished', ['FATAL']);
  assert.equal(forbidden.keys, '');
  assert.equal(forbidden.outcome.verdict, 'fail');
  const moved = menu.replace('3.', '7.');
  assert.equal((await run(moved)).keys, '67');
  const replay = await run(moved, saved.path.events);
  assert.equal(replay.keys, '');
  assert.equal(replay.path.different, true);
  const changed = await run(menu, saved.path.events, ['Delete']);
  assert.equal(changed.keys, '');
  assert.equal(changed.path.different, true);
});

const order = `
  const fs = require('node:fs');
  const draw = text => console.log('\\x1b[2J\\x1b[H' + text);
  process.stdin.setRawMode(true);
  draw('1. Delivery\\n2. Pickup\\n9. Delete');
  process.stdin.on('data', key => {
    fs.appendFileSync('keys', key);
    if (String(key) === '1') return draw(fs.readFileSync('menu', 'utf8'));
    draw(String(key) === '4' && !fs.existsSync('fixed') ? 'Rejected' : 'Saved');
    process.exit();
  });
`;

function orders(t: TestContext, service = false) {
  const cwd = mkdtempSync(join(tmpdir(), 'af-orders-'));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const workflow = {
    name: 'order', command: process.execPath, args: ['-e', order],
    control: 'Delivery', alternativeControls: ['Pickup'],
    nestedControls: { Delivery: ['Standard', 'Express'] },
    screen: { rows: 24, cols: 80 }, expect: ['"Saved"'], maxMs: 10000,
  };
  const run = async (expected?: string[], menu = '3. Standard\n4. Express\n5. Cancel') => {
    writeFileSync(join(cwd, 'keys'), '');
    writeFileSync(join(cwd, 'menu'), menu);
    const path = new DecisionPath(expected);
    const [result] = await (service ? runTerminal : serviceFree)({ cwd, path, workflows: [workflow] });
    return { path, result: result!, keys: readFileSync(join(cwd, 'keys'), 'utf8') };
  };
  return { run, repair: () => writeFileSync(join(cwd, 'fixed'), '') };
}

test('one order task finds a broken delivery option and replay stops at its repair', async t => {
  const { run, repair } = orders(t);
  const first = await run();
  assert.equal(first.keys, '13142');
  assert.equal(first.result.outcome.verdict, 'fail');
  assert.match(first.result.outcome.detail, /Delivery > Express/);
  assert.deepEqual(first.result.controlVerdicts, ['pass', 'fail', 'pass']);
  assert.doesNotMatch(first.path.events.join(' '), /Express|Delivery|Rejected/);
  const repeat = await run(first.path.events);
  assert.deepEqual(repeat.path.events, first.path.events);
  assert.equal(repeat.path.different, false);
  repair();
  const replay = await run(first.path.events);
  assert.equal(replay.path.different, true);
  assert.equal(replay.keys, '1314');
  assert.equal(replay.result.outcome.verdict, 'blocked');
  assert.deepEqual(replay.result.controlLeaves, [
    { labels: ['Delivery', 'Standard'], status: 'pass' },
    { labels: ['Delivery', 'Express'], status: 'changed' },
    { labels: ['Pickup'], status: 'not-run' },
  ]);
  assert.deepEqual((await run()).result.controlVerdicts, ['pass', 'pass', 'pass']);
});

test('no second key without both unique live options and matching replay evidence', async t => {
  const { run } = orders(t);
  for (const menu of ['3. Standard', '3. Standard\n4. Express\n5. Express',
    '3. Standard\n3. Express', 'Saved\n3. Standard\n4. Express']) {
    const blocked = await run(undefined, menu);
    assert.equal(blocked.keys, '1');
    assert.deepEqual(blocked.result.controlLeaves?.map(leaf => leaf.status), ['blocked', 'not-run', 'not-run']);
  }
  const saved = await run();
  const moved = await run(saved.path.events, '7. Standard\n4. Express');
  assert.equal(moved.keys, '1');
  assert.equal(moved.path.different, true);
});

test('each delivery option needs its own matching service copy before even the first key', async t => {
  const { run } = orders(t, true);
  const ids = new Set<string>();
  const stages: string[] = [];
  const server = createServer((req, res) => {
    const id = String(req.headers['af-choice-copy']);
    ids.add(id);
    stages.push(req.url!.split('/').at(-1)!);
    res.writeHead(204, {
      'AF-Choice-Copy': id,
      'AF-Choice-Digest': (ids.size === 1 ? 'a' : 'b').repeat(64),
    }).end();
  });
  t.after(() => { server.close(); });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  await withChoiceService({ base_url: 'http://127.0.0.1:' + address.port, choiceService: 'local-v1' }, async () => {
    const stopped = await run();
    assert.equal(stopped.keys, '13');
    assert.deepEqual(stages, ['open', 'seal', 'open', 'seal']);
    assert.equal(verifiedCopies(), 1);
    assert.deepEqual(stopped.result.controlLeaves?.map(leaf => leaf.status), ['pass', 'blocked', 'not-run']);
  });
});

async function secondPrompt(script: string) {
  const [result] = await serviceFree({ workflows: [{
    name: 'nested', command: process.execPath, args: ['-e', `
      process.stdin.setRawMode(true);
      console.log('1. Delivery');
      process.stdin.once('data', () => { ${script} });
    `], control: 'Delivery', nestedControls: { Delivery: ['Standard', 'Express'] },
    screen: { rows: 24, cols: 80 }, expect: ['"Saved"'], maxMs: 8000,
  }] });
  return result!;
}

test('a crash before the second menu is an application failure', async () => {
  const result = await secondPrompt('process.exit(17)');
  assert.deepEqual(result.controlVerdicts, ['fail', 'fail']);
  assert.match(result.outcome.detail, /code 17/);
});

test('a clock does not hide stable nested choices', async () => {
  const result = await secondPrompt(String.raw`
    console.log('\x1b[2J\x1b[H2. Standard\n3. Express');
    setInterval(() => process.stdout.write('\r' + Date.now()), 70);
    process.stdin.once('data', () => { console.log('\nSaved'); process.exit(); });
  `);
  assert.deepEqual(result.controlVerdicts, ['pass', 'pass'], result.outcome.detail);
});

test('a live nested menu must finish resolving duplicate keys before input', async () => {
  const result = await secondPrompt(String.raw`
    console.log('\x1b[2J\x1b[H2. Standard\n2. Express');
    setInterval(() => process.stdout.write('\r' + Date.now()), 60);
    setTimeout(() => {
      console.log('\x1b[2J\x1b[H2. Standard\n3. Express');
      process.stdin.once('data', () => { console.log('\nSaved'); process.exit(); });
    }, 1000);
  `);
  assert.deepEqual(result.controlVerdicts, ['pass', 'pass'], result.outcome.detail);
});
