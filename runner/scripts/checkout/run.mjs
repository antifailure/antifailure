import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { chromium } from 'playwright';
import { cart, checkout } from '../../src/checkout.ts';
import { Coverage, compare, executePath, generate } from '../../src/decision.ts';

const html = readFileSync(new URL('app.html', import.meta.url), 'utf8');
const [mode, directory, seed = 'checkout'] = process.argv.slice(2);
if (!directory || !['cases', 'pilot', 'replay'].includes(mode)) {
  throw Error('Usage: node run.mjs cases|pilot|replay DIRECTORY [SEED]');
}

const file = name => join(directory, name + '.json');
function save(name, data) {
  writeFileSync(file(name), JSON.stringify(data, null, 2) + '\n');
}

async function run(page, path) {
  const db = new DatabaseSync(':memory:');
  try {
    db.exec('CREATE TABLE cart(quantity INTEGER); CREATE TABLE attempts(reply TEXT); CREATE TABLE orders(quantity INTEGER)');
    await page.exposeFunction('saveCart', quantity => {
      db.prepare('INSERT INTO cart VALUES (?)').run(quantity);
    });
    let reply;
    await page.exposeFunction('bank', () => {
      db.prepare('INSERT INTO attempts VALUES (?)').run(reply);
      return reply;
    });
    await page.exposeFunction('saveOrder', quantity => {
      db.prepare('INSERT INTO orders VALUES (?)').run(quantity);
    });
    await page.setContent(html);
    return await executePath(path, cart, checkout, async choice => {
      reply = choice.reply;
      const { action, screen } = await page.evaluate(async label => {
        const button = [...document.querySelectorAll('button')].find(b => b.innerText === label);
        if (!button) throw Error('Missing button: ' + label);
        button.click();
        await window.pending;
        return { action: window.clicked, screen: document.querySelector('h1').innerText };
      }, choice.action);
      const { quantity } = db.prepare('SELECT quantity FROM cart').get();
      const orders = db.prepare('SELECT quantity FROM orders ORDER BY rowid').all().map(row => row.quantity);
      const attempts = db.prepare('SELECT count(*) AS n FROM attempts').get().n;
      return { action, result: { screen, quantity, orders, attempts } };
    });
  } finally {
    db.close();
    await page.close();
  }
}

async function batch(context) {
  mkdirSync(directory, { recursive: true });
  const { possible, paths } = generate(cart, checkout, seed, mode === 'pilot' ? 1000 : 100);
  const coverage = new Coverage();
  const counts = { seed, possible, generated: paths.length, executed: 0, interrupted: 0, completed: 0, failed: 0 };
  save('paths', paths);
  for (const path of paths) {
    counts.executed++;
    try {
      const trace = await run(await context.newPage(), path);
      save('case-' + path.id, { path, trace });
      counts.completed++;
      coverage.record(trace);
      if (trace.outcome === 'failed') counts.failed++;
    } catch (error) {
      counts.interrupted++;
      save('case-' + path.id, { path, error: error.message });
    }
    save('summary', { ...counts, ...coverage.counts() });
    if (counts.interrupted >= 3) break;
  }
  console.log({ ...counts, ...coverage.counts() });
  if (counts.interrupted || counts.failed) process.exitCode = 1;
}

async function replay(context) {
  const load = name => JSON.parse(readFileSync(file(name), 'utf8'));
  save('replays', []);
  const paths = load('paths').slice(0, 20);
  if (new Set(paths.map(path => path.id)).size !== 20) throw Error('Need 20 distinct paths');
  const results = [];
  for (const path of paths) {
    for (let repeat = 1; repeat <= 5; repeat++) {
      try {
        const { trace } = load('case-' + path.id);
        if (!trace) throw Error('No trace for ' + path.id);
        const actual = await run(await context.newPage(), path);
        const checks = compare(trace, actual);
        const matched = Object.values(checks).every(Boolean);
        results.push({ id: path.id, repeat, checks, matched, actual });
        if (!matched || actual.outcome === 'failed') process.exitCode = 1;
      } catch (error) {
        results.push({ id: path.id, repeat, matched: false, interrupted: true, error: error.message });
        process.exitCode = 1;
      }
      save('replays', results);
    }
  }
  console.log({ replays: results.length, matched: results.filter(r => r.matched).length });
}

const browser = await chromium.launch();
try {
  const context = await browser.newContext({ offline: true, serviceWorkers: 'block' });
  if (mode === 'replay') await replay(context);
  else await batch(context);
} finally {
  await browser.close();
}
