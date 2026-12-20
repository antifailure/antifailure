// The console lines and the failed requests a session keeps are bounded, like
// every other stream of evidence beside them.
//
// They were the two lists with no cap. A page that logged in a loop wrote a
// line each time for as long as the workflow ran, and each one was held,
// scrubbed, written into the result document and read back by the engine.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { MAX_LINES, MAX_LINE_CHARS, RAW_LINE_CHARS, Session, keepLine, withDropped } from '../src/browser.ts';

test('a list keeps its first lines and refuses the rest', () => {
  const list: string[] = [];
  for (let i = 0; i < MAX_LINES; i++) assert.equal(keepLine(list, `line ${i}`), true);
  assert.equal(keepLine(list, 'one too many'), false);
  assert.equal(list.length, MAX_LINES);
  assert.equal(list[0], 'line 0', 'the first line is the one most likely to be the cause');
  assert.ok(!list.includes('one too many'));
});

test('a line over the raw cap is cut without a note', () => {
  const list: string[] = [];
  keepLine(list, 'x'.repeat(RAW_LINE_CHARS + 123));
  assert.equal(list[0], 'x'.repeat(RAW_LINE_CHARS));
  assert.ok(!list[0]!.includes('more characters'), 'keepLine keeps no note; the clip comes later');
  keepLine(list, 'short');
  assert.equal(list[1], 'short', 'a line under the cap is kept as written');
});

test('a list that left lines out says how many, and one that did not says nothing', () => {
  assert.deepEqual(withDropped(['a'], 0, 'Console lines'), ['a']);
  const kept = ['a', 'b'];
  const reported = withDropped(kept, 7, 'Console lines');
  assert.equal(reported.length, 3);
  assert.match(reported[2]!, /^Console lines past the first \d+ were not kept: 7\.$/);
  assert.equal(kept.length, 2, 'the note is added to the report, never to the list itself');
});

// A real browser against a real page, because the lists are filled by browser
// events and a fake would only prove the arithmetic above a second time.
test('a page that logs and fails in a loop leaves a bounded record', { timeout: 120_000 }, async () => {
  const flood = MAX_LINES * 3;
  const server = createServer((req, res) => {
    if (req.url === '/') {
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end(`<html><body><h1>Busy</h1><script>
        console.error('${'y'.repeat(50)}'.repeat(${Math.ceil((MAX_LINE_CHARS * 2) / 50)}));
        for (let i = 0; i < ${flood}; i++) console.error('rerender ' + i);
        for (let i = 0; i < 3; i++) fetch('/dropped/' + i).catch(() => {});
      </script></body></html>`);
      return;
    }
    // Every other request is dropped on the floor, which the browser reports
    // as a request it could not make.
    req.socket.destroy();
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  const base = `http://127.0.0.1:${address.port}`;
  const dir = mkdtempSync(join(tmpdir(), 'af-evidence-bounds-'));
  let session: Session | undefined;
  try {
    session = await Session.open({ artifacts: dir, headless: true });
    await session.page().goto(base);
    const snapshot = await session.snapshot();
    assert.ok(snapshot.text.includes('Busy'));
    const evidence = await session.close('bounds');
    session = undefined;
    assert.equal(evidence.console.length, MAX_LINES + 1, 'the kept lines and one line saying what was left out');
    assert.equal(
      evidence.console[0]!.length,
      RAW_LINE_CHARS,
      'the long first line is cut at the raw cap and keeps no note',
    );
    // Every console line is recorded with its level in front, as the next
    // line's 'error: rerender 0' shows, so the cut keeps the level and fills
    // the rest of the raw cap with the page's own characters.
    assert.equal(evidence.console[0], 'error: ' + 'y'.repeat(RAW_LINE_CHARS - 'error: '.length));
    assert.ok(!evidence.console[0]!.includes('more characters'));
    assert.equal(evidence.console[1], 'error: rerender 0');
    // Three requests the page could not make, under the cap, so all three are
    // kept and nothing says a line was left out.
    assert.equal(evidence.failed.filter((line) => line.includes('/dropped/')).length, 3, JSON.stringify(evidence.failed));
    assert.ok(!evidence.failed.some((line) => line.includes('were not kept')));
    // The long line, the flood, and one line the browser itself prints for each
    // of the three requests it could not make.
    const logged = 1 + flood + 3;
    assert.equal(
      evidence.console[MAX_LINES],
      `Console lines past the first ${MAX_LINES} were not kept: ${logged - MAX_LINES}.`,
    );
    for (const line of evidence.console) {
      assert.ok(line.length <= RAW_LINE_CHARS, `a console line of ${line.length} characters was kept whole`);
    }
  } finally {
    if (session) await session.close('bounds').catch(() => undefined);
    await new Promise<void>((resolve) => server.close(() => resolve()));
    rmSync(dir, { recursive: true, force: true });
  }
});
