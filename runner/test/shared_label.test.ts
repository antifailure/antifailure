// Two controls with one label. Pressing the first is what a person does in a list of
// products, and never what anybody does with two bills.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run, type Job } from '../src/execute.ts';
import { DecisionPath } from '../src/decisions.ts';
import { explore } from '../src/explore.ts';

async function drive(body: string, description: string, more: Partial<Job> = {}) {
  const sent: string[] = [];
  const app = createServer((q, r) => {
    r.writeHead(200, { 'content-type': 'text/html' });
    if (q.method === 'POST') sent.push(q.url!);
    r.end(q.method === 'POST' || q.url === '/prices' ? '<h1>Done</h1><p>Receipt 1</p>' : body);
  });
  app.listen(0, '127.0.0.1');
  await once(app, 'listening');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-shared-label-'));
  try {
    const [result] = await run({
      baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, personas: [], headless: true, attempts: 1,
      workflows: [{ name: 'shared', description, expect: ['"Receipt 1"'], startPath: '/' }], ...more,
    });
    return { ...result!, sent };
  } finally {
    app.closeAllConnections();
    app.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
}

const form = (action: string, label: string) => `<form method="post" action="${action}"><button>${label}</button></form>`;
const products = form('/cart/1', 'Add to cart') + form('/cart/2', 'Add to cart');

test('a list of products with one button each is used from the top', async () => {
  for (const description of ['Click Add to cart.', 'Put a product in the cart with Add to cart.']) {
    const { outcome, sent } = await drive(products, description);
    assert.equal(outcome.verdict, 'pass', `${description} ${outcome.detail}`);
    assert.deepEqual(sent, ['/cart/1']);
  }
});

test('a link in the header and in the footer is one link', async () => {
  const link = '<a href="/prices">Prices</a>';
  const { outcome } = await drive(`<header>${link}</header><footer>${link}</footer>`, 'Click Prices.');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('of two bills neither is paid', async () => {
  for (const description of ['Press Pay.', 'Settle the bill with Pay.']) {
    const { outcome, sent } = await drive(form('/bills/1', 'Pay') + form('/bills/2', 'Pay'), description);
    assert.equal(outcome.verdict, 'blocked', outcome.detail);
    assert.deepEqual(sent, []);
  }
});

test('two bills are two in any case of their labels', async () => {
  const { outcome, sent } = await drive(form('/bills/1', 'Pay') + form('/bills/2', 'PAY'), 'Press Pay.');
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.deepEqual(sent, []);
});

test('links without an address of their own and buttons that send something else are two', async () => {
  const send = "onclick=\"fetch('/bills/1',{method:'POST'})\"";
  const one = (attributes: string) => `<form method="post" action="/bills/1"><button>Pay</button><p>12 euro</p><button ${attributes}>Pay</button></form>`;
  for (const body of [
    '<a href="#">Pay</a><a href="#">Pay</a>',
    '<a href="javascript:void 0">Pay</a><a href="javascript:void 0">Pay</a>',
    `<a href="/prices" ${send}>Pay</a><a href="/prices">Pay</a>`,
    `<a href="/prices">Pay</a><a href="/prices" ${send}>Pay</a>`,
    one('formmethod="get"'), one('value="all"'), one(send), one('formaction="/bills/2"'), one('name="bill"'),
  ]) {
    const { outcome, sent } = await drive(body, 'Press Pay.');
    assert.equal(outcome.verdict, 'blocked', `${body} ${outcome.detail}`);
    assert.deepEqual(sent, [], body);
  }
});

test('with a link and a button of one name the button is pressed and its form is the one filled in', async () => {
  const other = '<form action="/news"><label>Phone <input name="phone" required></label><button>Subscribe</button></form>';
  const order = '<form method="post" action="/orders"><label>Email <input name="email" type="email" required></label><button>Order</button></form>';
  const body = `<a href="/nothing">Order</a>${other}${order}`;
  const { outcome, sent, steps } = await drive(body, 'Press Order.');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.deepEqual(sent, ['/orders']);
  assert.ok(!JSON.stringify(steps).includes('Fill Phone'), JSON.stringify(steps));
  for (const description of ['Press Order.', 'Get the receipt with Order.']) {
    const saved = await drive('<a href="/nothing">Order</a>' + form('/orders', 'Order'), description, { path: new DecisionPath() });
    assert.equal(saved.outcome.verdict, 'blocked', saved.outcome.detail);
    assert.deepEqual(saved.sent, []);
  }
});

test('one bill with a button at the top and at the bottom is paid once', async () => {
  const { outcome, sent } = await drive('<form method="post" action="/bills/1"><button>Pay</button><p>12 euro</p><button>Pay</button></form>', 'Press Pay.');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.deepEqual(sent, ['/bills/1']);
});

test('saved decisions never hold a press that two controls could answer', async () => {
  for (const description of ['Click Add to cart.', 'Put a product in the cart with Add to cart.']) {
    const { outcome, sent } = await drive(products, description, { path: new DecisionPath() });
    assert.equal(outcome.verdict, 'blocked', outcome.detail);
    assert.deepEqual(sent, []);
  }
});

test('an exploration goes past a label that two bills share and follows a link that is there twice', async () => {
  const paid: string[] = [];
  const app = createServer((q, r) => {
    r.writeHead(200, { 'content-type': 'text/html' });
    if (q.method === 'POST') paid.push(q.url!);
    const link = '<a href="/prices">Prices</a>';
    r.end(q.url === '/' ? `<h1>Bills</h1>${link}${form('/bills/1', 'Pay')}${form('/bills/2', 'Pay')}${link}` : '<h1>Prices</h1><a href="/">Home</a>');
  });
  app.listen(0, '127.0.0.1');
  await once(app, 'listening');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-shared-label-'));
  try {
    const [result] = await explore({
      baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, personas: [], headless: true,
      goals: [{ name: 'look', goal: 'find the refund rules', seed: 'one', maxSteps: 10 }],
    });
    assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
    assert.equal(result!.visited.length, 2);
    assert.deepEqual(paid, []);
  } finally {
    app.closeAllConnections();
    app.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
});
