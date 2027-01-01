import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer } from 'node:http';
import { test } from 'node:test';
import { withChoiceService } from '../src/choice-service.ts';
import { DecisionPath, exploreControls } from '../src/decisions.ts';

test('a changed seed or a stale receipt stops the driver before the next input', async t => {
  let opens = 0;
  let stale = false;
  const server = createServer((req, res) => {
    if (req.url?.endsWith('/open')) opens++;
    res.writeHead(204, {
      'AF-Choice-Copy': stale ? 'previous' : req.headers['af-choice-copy'],
      'AF-Choice-Digest': (opens === 1 ? 'a' : 'b').repeat(64),
    }).end();
  });
  t.after(() => { server.close(); });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  assert.ok(address && typeof address !== 'string');
  const base_url = 'http://127.0.0.1:' + address.port;
  const seen: number[] = [];
  const run = () => withChoiceService({ base_url, choiceService: 'local-v1' }, () =>
    exploreControls('terminal', ['A', 'B'], Date.now() + 5000, new DecisionPath(), async choice => {
      seen.push(choice.ordinal);
      return { cause: 'succeeded', detail: '', output: '' };
    }));
  assert.deepEqual((await run()).controlVerdicts, ['pass', 'blocked']);
  stale = true;
  assert.equal((await run()).outcome.cause, 'environment-incomplete');
  assert.deepEqual(seen, [1]);
});

test('unknown and nonlocal services are not service-free', async () => {
  const run = () => exploreControls('web', ['A', 'B'], Date.now() + 5000, undefined,
    async () => ({ cause: 'succeeded', detail: '', output: '' }));
  const base_url = 'https://example.invalid';
  assert.equal((await run()).outcome.cause, 'environment-incomplete');
  assert.equal((await withChoiceService({ base_url }, run)).outcome.cause, 'environment-incomplete');
  assert.equal((await withChoiceService({ base_url, choiceService: 'local-v1' }, run)).outcome.cause, 'environment-incomplete');
  assert.deepEqual((await withChoiceService({ base_url: '', choiceService: 'none' }, run)).controlVerdicts, ['pass', 'pass']);
});
