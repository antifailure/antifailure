import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { equip, follow, unhurried, whyNot } from '../src/ui/control.ts';
import { notLooked } from '../src/ui/inspect.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());
const press = async (body: string, longer?: number): Promise<string> => {
  const c = await browser.newContext(); await equip(c); const pw = await c.newPage(); follow(pw);
  try {
    await pw.setContent(`<!doctype html><button style="width:120px;height:48px">Send</button>${body}`);
    const act = () => pw.locator('button').click({ timeout: 700 });
    return await (longer ? unhurried.run(longer, act) : act()).then(() => 'pressed', (e: unknown) => (e as Error).message.split('\n')[0]!);
  } finally { await c.close(); }
};
const COVER = '<div class="bar" title="Ada Lovelace" aria-label="ada@example.com, 12 Main Street" style="position:fixed;inset:0;background:#fff">Ada Lovelace, 12 Main Street</div>';

test('a control that is only late is pressed when the check is made again with more time', async () => {
  const late = `${COVER}<script>setTimeout(() => document.querySelector('.bar').remove(), 1_800)</script>`;
  assert.match(await press(late), /Timeout/, 'the control: it is late'); assert.equal(await press(late, 5), 'pressed');
});

test('one that something lies on says what, with nothing the page wrote', async () => {
  const long = await press(COVER, 3);
  assert.match(long, /<div> intercepts pointer events$/); assert.doesNotMatch(long, /Lovelace|Main Street|ada@|title|aria|bar/);
  assert.match(await press("<script>document.querySelector('button').disabled = true</script>", 3), /element is not enabled/);
});

test('without a reason in the page there is no answer', () => {
  assert.equal(whyNot(new Error('locator.click: Timeout 2500ms exceeded.\nCall log:\n  - waiting for locator')), 'locator.click: Timeout 2500ms exceeded.');
  assert.ok(notLooked({ observations: [], missing: ['a', 'b'].map((x) => `Could not check ${x} on /: locator.click: Timeout 2500ms exceeded.`), tried: 6 }));
});
