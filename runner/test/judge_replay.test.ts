import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const tool = fileURLToPath(new URL('./tools/judge-replay.ts', import.meta.url));
for (const mode of ['perfect', 'always met', 'missing']) {
  test('replay ' + mode, (t) => {
    const dir = mkdtempSync(join(tmpdir(), 'judge-replay-'));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const set = join(dir, 'set.json');
    const out = join(dir, 'requests.jsonl');
    const answers = join(dir, 'answers.jsonl');
    writeFileSync(set, JSON.stringify([
      { id: 'local', sentence: 'Dashboard', surface: 'phone', text: 'Dashboard', truth: true },
      { id: 'good', sentence: 'Order shipped', surface: 'web', text: 'Order shipped', truth: true },
      { id: 'bad', sentence: 'Order shipped', surface: 'desktop', text: 'Order pending', truth: false },
    ]));
    const call = (cmd: string, path: string, ...extra: string[]) =>
      spawnSync(process.execPath, ['--experimental-strip-types', tool, cmd, set, path, ...extra], { encoding: 'utf8' });
    const asked = call('ask', out);
    assert.equal(asked.status, 0, asked.stderr);
    const requests = readFileSync(out, 'utf8').trim().split('\n').map((line) => JSON.parse(line));
    assert.deepEqual(requests.map((r) => r.surface), ['web', 'desktop']);
    for (const r of requests) {
      assert.deepEqual(Object.keys(r).sort(), ['id', 'surface', 'system', 'user']);
      assert.match(r.id, /^[0-9a-f]{64}$/);
      assert.match(r.user, /Order shipped/);
    }
    writeFileSync(answers, requests.slice(0, mode === 'missing' ? 1 : 2).map((r, i) =>
      JSON.stringify({ id: r.id, answer: { answers: [{ n: 1, answer: i && mode === 'perfect' ? 'not met' : 'met',
        quotes: [i ? 'Order pending' : 'Order shipped'] }] } })).join('\n'));
    assert.equal(call('ask', out, answers).status, 0);
    const second = readFileSync(out, 'utf8').trim().split('\n').map((line) => JSON.parse(line));
    assert.equal(second.length, 2);
    assert.match(second[0].user, /Your job is to find out/);
    const secondFile = join(dir, 'second.jsonl');
    if (mode !== 'missing') {
      writeFileSync(secondFile, second.map((r, i) =>
        JSON.stringify({ id: r.id, text: i && mode === 'perfect' ? 'VERDICT: false' : 'VERDICT: true' })).join('\n'));
    }
    const scored = call('score', answers, ...(mode === 'missing' ? [] : [secondFile]));
    if (mode === 'missing') {
      assert.notEqual(scored.status, 0);
      assert.match(scored.stderr, /Missing answer/);
      assert.equal(scored.stdout, '');
    } else {
      assert.equal(scored.status, 0, scored.stderr);
      writeFileSync(answers, readFileSync(answers, 'utf8') + '\n' + readFileSync(secondFile, 'utf8'));
      assert.equal(call('score', answers).stdout, scored.stdout);
      const result = JSON.parse(scored.stdout);
      assert.deepEqual(result.true, { met: 2, unclear: 0, failed: 0 });
      assert.deepEqual(result.false, { met: +(mode === 'always met'), unclear: 0, failed: +(mode === 'perfect') });
      assert.deepEqual(result.details.map((d: { id: string }) => d.id), mode === 'perfect' ? [] : ['bad']);
      if (mode === 'always met') assert.doesNotMatch(result.details[0].reason, /Order pending/);
    }
    assert.equal(call('ask', out, answers).status, 0);
    assert.equal(readFileSync(out, 'utf8').split('\n').filter(Boolean).length, mode === 'missing' ? 2 : 0);
  });
}
