import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { onPhones, use } from '../src/ui/use.ts';
import { Watch } from '../src/ui/watch.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());
const LAPTOP = { name: 'laptop', width: 1280, height: 800, mobile: false };
const PHONE = { name: 'phone', width: 390, height: 844, mobile: true };

/** Every press a page receives is counted, so a promise not to touch something
 *  is checked against what was touched. */
async function on(html: string) {
  const touched: string[] = [];
  const open = async (o: { viewport?: typeof LAPTOP } = {}) => {
    const v = o.viewport ?? LAPTOP;
    const c = await browser.newContext({ viewport: { width: v.width, height: v.height }, isMobile: v.mobile, hasTouch: v.mobile });
    const pw = await c.newPage();
    await pw.route('http://app.test/**', async (r) => { const u = new URL(r.request().url()); if (u.pathname.startsWith('/did/')) { touched.push(u.pathname.slice(5)); await r.fulfill({ body: '' }); return; } await r.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"></head><body>${html}<script>const did=x=>fetch('/did/'+x)</script></body></html>` }); });
    return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
  };
  const state = { id: 'x', place: '/', url: 'http://app.test/', title: '', path: [], start: 'http://app.test/' };
  const [a, b] = await Promise.all([use({ open, state, seed: 's' }), onPhones({ open, state, seed: 's', phone: PHONE })]);
  return { kinds: [...a.observations, ...b.observations].map((x) => x.kind), touched: [...new Set(touched)] };
}

test('a control that destroys something is never used, however it is named', async () => {
  const r = await on(`<form onsubmit="event.preventDefault();did('kept');o.textContent='Kept it.'"><input aria-label="Nickname"><button>Keep</button></form><p id="o"></p>
    <form onsubmit="event.preventDefault();did('deleted')"><input aria-label="Type DELETE"><button>Delete account</button></form>
    <span id="n">Delete workspace</span><button aria-labelledby="n" onclick="did('labelledby')">Go</button>
    <button title="Delete project" onclick="did('title')"><svg width="20" height="20"></svg></button>
    <button onclick="did('alt')"><img alt="Remove member" width="20" height="20" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'/%3E"></button>
    <button onclick="did('nameless')"><svg width="20" height="20"></svg></button>`);
  assert.deepEqual(r.touched, ['kept']);
});

// A code box is judged by the code it is for. One place more than six is room
// for the space in the middle, and not a seventh digit.
test('a code pasted with its space', async () => {
  const box = (max: string, label = 'Security code') => on(`<h1>Check it is you</h1><form onsubmit="event.preventDefault();o.textContent='That code is not right.'"><label>${label} <input id="c" autocomplete="one-time-code" ${max}></label><button>Verify</button></form><p id="o" role="status"></p>`);
  const [six, seven, open, eight] = await Promise.all([box('maxlength="6"'), box('maxlength="7"'), box(''), box('maxlength="8"', 'Eight digit code')]);
  assert.deepEqual([six.kinds, seven.kinds, open.kinds, eight.kinds], [['paste_blocked'], [], [], ['paste_blocked']]);
});
