import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { answers, ask, blocking, changeAt, inspect, name } from './ui_asked_app.ts';
import { BUILDS } from './ui_minified.ts';

test('a second component that throws the error of an old one is new', { timeout: 400_000 }, async () => {
  const crash = async (bundle: keyof typeof BUILDS) => { const found = (await blocking({ clean: true, bundle })).filter((f) => f.kind === 'uncaught_error'); assert.equal(found.length, 1, JSON.stringify(found.map(name))); assert.match(found[0]!.detail, /reading 'map'\)/); assert.ok(!('place' in found[0]!)); return found; };
  const said = async (was: keyof typeof BUILDS, now: keyof typeof BUILDS) => Object.values(await answers({ clean: true, bundle: was }, { clean: true, bundle: now }, await crash(now)))[0]!;
  const fresh = await said('old', 'both'); assert.equal(fresh.answer, 'not seen', fresh.why); assert.match(fresh.why, /^the target branch has the same error from 1 place in the code, and this change has it from 2$/);
  assert.equal((await said('old', 'moved')).answer, 'seen', 'the lines of the file moved');
  assert.equal((await said('old', 'twice')).answer, 'seen', 'one place that throws twice is one');
  assert.equal((await said('both', 'old')).answer, 'seen', 'one of two went away');
});
test('a page the target branch does not have is new', { timeout: 400_000 }, async () => {
  const found = (await blocking({ page: true })).filter((f) => f.url === '/reports'); assert.equal(found.length, 1);
  assert.deepEqual(Object.values(await ask({}, { page: true }, found)), ['not seen']);
});
test('a page opened by its address that the target branch does not have is new', { timeout: 400_000 }, async () => {
  const found = (await blocking({ page: true }, ['/reports'])).filter((f) => f.url === '/reports'); assert.equal(found.length, 1);
  assert.deepEqual(Object.values(await ask({}, { page: true }, found)), ['not seen']);
});
test('a target branch that does not work has no answer', { timeout: 400_000 }, async () => {
  const found = (await blocking({})).slice(0, 1);
  assert.deepEqual(Object.values(await ask({ down: true }, {}, found)), ['no answer']);
});
test('what does not show again on this change is not called new and is not dropped', { timeout: 400_000 }, async () => {
  const found = await blocking({}); const said = await answers({ clean: true, button: true }, { clean: true, button: true }, found);
  for (const [k, a] of Object.entries(said)) { assert.equal(a.answer, 'no answer', k); assert.match(a.why, /did not show again/, k); }
});
test('a change that does not answer a second time sets nothing aside', { timeout: 400_000 }, async () => {
  const found = (await blocking({})).slice(0, 1); const [a] = Object.values(await answers({ clean: true }, { down: true }, found));
  assert.equal(a!.answer, 'no answer'); assert.equal(a!.aside, undefined);
});
test('a new defect that shows every second time is new or is said to be open', { timeout: 400_000 }, async () => {
  const found = (await blocking({ odd: true })).filter((f) => name(f) === 'uncaught_error the odd one broke'); assert.equal(found.length, 1);
  const [a] = Object.values(await answers({}, { odd: true }, found));
  assert.ok(a!.answer === 'not seen' || /did not show again/.test(a!.why), JSON.stringify(a));
});
test('a new faint text beside an old one is named', { timeout: 400_000 }, async () => {
  const found = (await blocking({ planted: 'low_contrast' })).filter((f) => f.kind === 'low_contrast'); assert.equal(found.length, 1);
  const [a] = Object.values(await answers({}, { planted: 'low_contrast' }, found));
  assert.equal(a!.answer, 'not seen'); assert.match(a!.why, /^the target branch shows some of it, and not "/);
});
// Many pages move only sometimes, by what happens to arrive late. The page here does so three
// times in twenty, one after the other, because one look opens it three times.
test('a page that really moves only now and then does not count as made by this change', { timeout: 400_000 }, async () => {
  const words = 'All the words of this page stand here for everybody to read. '.repeat(90);
  const serve = async () => {
    const page = { opened: 0, moves: (_: number) => true, url: '', close: () => { s.closeAllConnections(); s.close(); } };
    const s = createServer((q, r) => {
      if (q.url !== '/board') { r.writeHead(404).end(); return; }
      r.writeHead(200, { 'content-type': 'text/html' }).end(`<!doctype html><html lang="en"><title>Board</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><h1>Board</h1><div id="late"></div><p>${words}</p>${page.moves(++page.opened) ? '<script>setTimeout(() => { late.style.height = "600px"; }, 300);</script>' : ''}`);
    });
    await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok));
    page.url = `http://127.0.0.1:${(s.address() as { port: number }).port}`; return page;
  };
  const [target, change] = [await serve(), await serve()]; const again = await changeAt(change.url);
  const [always, never] = [() => true, () => false]; const after = (opened: number) => (n: number) => (opened + n - 1) % 20 < 3;
  const why = (shown: number, looks: number) => `it showed in ${shown} of 2 more looks at this change and in 0 of ${looks} looks at the target branch`;
  try {
    const found = (await inspect(change.url, {})).findings.filter((f) => f.kind === 'layout_shift'); assert.deepEqual(found.map((f) => f.severity), ['defect']);
    for (const [here, there, looks, answer, says] of [
      [never, never, true, 'no answer', why(0, 2)],
      // One page on both sides. It happens to be due here, and there it was a moment ago.
      [after(0), after(3), true, 'no answer', why(1, 4)], [after(0), after(0), true, 'seen', ''],
      [always, never, true, 'not seen', /It showed both times/], [after(0), never, false, 'not seen', /It showed one of the two times/],
    ] as const) {
      [change.moves, target.moves, change.opened, target.opened] = [here, there, 0, 0];
      const [a] = (await inspect(target.url, { asks: [{ key: 'k', ask: found[0]!.ask!, ...(looks ? { looks } : {}) }], again: again.at, maxMs: 90_000 })).answers!;
      const which = JSON.stringify(a); assert.equal(a!.answer, answer, which); if (typeof says === 'string') assert.equal(a!.why, says, which); else assert.match(a!.why, says, which);
    }
  } finally { target.close(); change.close(); again.close(); }
});
