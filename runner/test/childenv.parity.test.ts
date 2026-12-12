// The allowlist in the runner must be the allowlist the engine uses for a
// check. The Go file is the reference: this test reads its string literals and
// compares every list with the one childenv.ts exports. A name added to one
// side and not the other fails here.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { policyLists } from '../src/drivers/childenv.ts';

const goPath = fileURLToPath(new URL('../../engine/internal/check/env_policy.go', import.meta.url));

/** goSlice returns the string literals of one Go slice declared as
 *  `var NAME = []string{ ... }`, read up to its closing brace. Comments are
 *  removed first, so a word in a comment is never read as a name. */
function goSlice(source: string, name: string): string[] {
  const match = new RegExp(`var ${name} = \\[\\]string\\{([^}]*)\\}`).exec(source);
  assert.ok(match, `${name} was not found in ${goPath}`);
  const body = match[1]!.replace(/\/\/[^\n]*/g, '');
  return [...body.matchAll(/"([^"]*)"/g)].map((m) => m[1]!);
}

const source = readFileSync(goPath, 'utf8');

for (const name of Object.keys(policyLists) as (keyof typeof policyLists)[]) {
  test(`${name} matches the Go policy exactly`, () => {
    const fromGo = goSlice(source, name).sort();
    const fromRunner = [...policyLists[name]].sort();
    assert.ok(fromGo.length > 0, `${name} read as empty from the Go file`);
    assert.deepEqual(fromRunner, fromGo, `${name} differs from ${goPath}`);
  });
}
