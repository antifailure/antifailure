// A letter of several bytes can arrive in two pieces. Read piece by piece it
// became two broken signs, so a text that was on the screen did not count.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execPath } from 'node:process';
import { runTerminal } from '../src/drivers/terminal.ts';

for (const stream of ['stdout', 'stderr']) {
  // The cut is inside the first letter of "été", and the rest comes later.
  const program = `const text = Buffer.from("Fin de l'été\\n"); const at = text.indexOf("é") + 1; ` +
    `process.${stream}.write(text.subarray(0, at)); setTimeout(() => process.${stream}.write(text.subarray(at)), 400);`;

  test(`a letter that arrives in two pieces on ${stream} is read as one`, async () => {
    const [seen, forbidden] = await runTerminal({
      workflows: [
        { name: 'seen', command: execPath, args: ['-e', program], expect: ['été'] },
        { name: 'forbidden', command: execPath, args: ['-e', program], expect: ['Fin'], never: ['été'] },
      ],
    });
    assert.equal(seen!.outcome.verdict, 'pass', seen!.outcome.detail);
    assert.equal(seen!.steps.at(-1), "Fin de l'été");
    assert.equal(forbidden!.outcome.verdict, 'fail', forbidden!.outcome.detail);
  });
}

test('a forbidden startup message fails even when the menu never appears', async () => {
  const [result] = await runTerminal({
    workflows: [{
      name: 'startup', command: execPath, args: ['-e', 'console.log("FATAL")'],
      control: 'Pickup', screen: { rows: 24, cols: 80 }, expect: ['Ready'], never: ['FATAL'],
    }],
  });
  assert.equal(result!.outcome.verdict, 'fail', result!.outcome.detail);
  assert.equal(result!.outcome.cause, 'expectation-not-met');
});

test('a forbidden opening prevents the menu key from reaching the reader', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'reader-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const log = join(dir, 'keys');
  for (const opening of ['FATAL', 'FATAL\n3. Pickup', '3. Pickup']) {
    await writeFile(log, '');
    const reader = `
      process.stdin.setRawMode(true);
      process.stdin.once('data', key => {
        require('node:fs').appendFileSync(process.argv[1], key);
        console.log('Ready');
        process.exit();
      });
      console.log(process.argv[2]);
      setTimeout(() => process.exit(), 3000);
    `;
    const [result] = await runTerminal({
      workflows: [{
        name: 'reader', command: execPath, args: ['-e', reader, log, opening],
        control: 'Pickup', screen: { rows: 24, cols: 80 }, expect: ['Ready'], never: ['FATAL'],
      }],
    });
    const forbidden = opening.includes('FATAL');
    // A clean run is not a pass on Windows: text that was drawn and overwritten cannot be seen there.
    const clean = process.platform === 'win32' ? 'blocked' : 'pass';
    assert.equal(await readFile(log, 'utf8'), forbidden ? '' : '3');
    assert.equal(result!.outcome.verdict, forbidden ? 'fail' : clean, result!.outcome.detail);
  }
});
