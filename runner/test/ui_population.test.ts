import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { startDefectApp, type DefectApp } from './fixtures/uidefects/server.ts';
import { limitCalls } from '../src/ui/limit.ts';
import { Watch } from '../src/ui/watch.ts';
import { probe } from '../src/ui/probe.ts';
import { drawUser, MIX, population } from '../src/ui/population.ts';
import type { OpenOptions } from '../src/ui/types.ts';
import { steady } from './fixtures/steady.ts';

let browser: Browser; let broken: DefectApp; let healthy: DefectApp;
before(async () => { [browser, broken, healthy] = await Promise.all([chromium.launch(), startDefectApp(['double-submit', 'overflow', 'crash']), startDefectApp([])]); });
after(async () => { await Promise.all([browser.close(), broken.close(), healthy.close()]); });
const open = async (o: OpenOptions) => {
  const c = await browser.newContext({ viewport: { width: o.viewport.width, height: o.viewport.height }, isMobile: o.viewport.mobile, hasTouch: o.viewport.mobile, ...(o.colorScheme ? { colorScheme: o.colorScheme } : {}), ...(o.reducedMotion ? { reducedMotion: o.reducedMotion } : {}) });
  const pw = await c.newPage(); limitCalls(pw); steady(pw); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
};
const crowd = (app: DefectApp, users = 12) => population({ open, starts: ['double-submit', 'overflow', 'crash'].map((p) => `${app.url}/${p}`), seed: 'crowd', users, steps: 4, inspect: (pw, touch) => probe(pw, { touch }) });

test('the crowd is the one in the table', () => {
  const n = 4000; const all = Array.from({ length: n }, (_, i) => drawUser('s', i));
  const near = (got: number, want: number, what: string) => assert.ok(Math.abs(got / n - want) < 0.03, `${what}: ${got / n} is not ${want}`);
  for (const d of MIX.device) near(all.filter((u) => u.viewport.name === d.viewport.name).length, d.share, d.viewport.name);
  for (const w of MIX.network) near(all.filter((u) => u.network.name === w.name).length, w.share, w.name);
  near(all.filter((u) => u.patienceMs < MIX.patienceMedianMs).length, 0.5, 'half wait less than the median');
  assert.deepEqual(drawUser('s', 7), drawUser('s', 7));
  assert.notDeepEqual(drawUser('s', 7), drawUser('t', 7));
});

test('a crowd on a healthy application reports nothing', async () => { assert.deepEqual((await crowd(healthy)).observations, []); });

test('a crowd finds it, says how often, and does the same thing again', async () => {
  const bad = await crowd(broken); const again = await crowd(broken);
  assert.deepEqual(bad.choices, again.choices);
  assert.equal(bad.users, 12);
  const wide = bad.rates.find((r) => r.observation.kind === 'page_overflow');
  assert.ok(wide, JSON.stringify(bad.rates));
  assert.match(wide.devices, /phone (\d+) of \1/, 'every phone that opened it met it');
  assert.doesNotMatch(wide.devices, /(?:laptop|desktop) [1-9]/, 'and nobody at a desk did');
  assert.ok(bad.rates.some((r) => r.observation.kind === 'uncaught_error'));
  for (const r of bad.rates) { assert.ok(r.users.affected <= r.users.exposed); assert.ok(r.users.low <= r.users.affected / r.users.exposed && r.users.high >= r.users.affected / r.users.exposed); }
});

test('what one visitor met because this machine lost a file is no finding of the crowd, and the report says so', { timeout: 60_000 }, async () => {
  let visitors = 0;
  const shop = async (o: OpenOptions) => {
    const p = await open(o); const unlucky = visitors++ === 1;
    await p.pw.context().route('http://shop.test/**', (r) => {
      if (!r.request().url().endsWith('/app.js')) return r.fulfill({ contentType: 'text/html', body: '<!doctype html><html lang="en"><title>Shop</title><link rel="icon" href="data:,"><p>Shop</p><script src="/app.js"></script><script>start()</script>' });
      return unlucky ? r.abort('internetdisconnected') : r.fulfill({ contentType: 'text/javascript', body: 'function start(){}' });
    });
    return p;
  };
  const r = await population({ open: shop, starts: ['http://shop.test/'], seed: 'lost', users: 4, steps: 1 });
  assert.deepEqual(r.observations, []);
  assert.equal(r.users, 4);
  assert.deepEqual(r.missing, ['The network of this machine changed while a page was loading, so what broke on that visit was not judged: / lost its script /app.js.']);
});
