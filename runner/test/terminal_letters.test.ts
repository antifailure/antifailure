// A letter of several bytes can arrive in two pieces. Read piece by piece it
// became two broken signs, so a text that was on the screen did not count.

import { test } from 'node:test';
import assert from 'node:assert/strict';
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
