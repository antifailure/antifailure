import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { limitCalls } from '../src/ui/limit.ts';
import { looks, preview } from '../src/ui/looks.ts';
import { emptyWindow, tabOf, windowOf } from './fixtures/window.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());
const on = async (html: string, o: { touch?: boolean; head?: string; answers?: Record<string, string> } = {}): Promise<string[]> => {
  const c = await emptyWindow(browser, o.touch ? { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } : { viewport: { width: 1280, height: 800 } });
  try {
    const pw = await tabOf(c); limitCalls(pw);
    await c.route('http://app.test/**', (r) => { const type = o.answers?.[new URL(r.request().url()).pathname]; return type ? r.fulfill({ contentType: type, body: 'x' }) : new URL(r.request().url()).pathname === '/' ? r.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="en"><head><title>x</title><meta name="viewport" content="width=device-width">${o.head ?? ''}</head><body style="margin:0;font:16px sans-serif">${html}</body></html>` }) : r.fulfill({ status: 404, body: '' }); });
    await pw.goto('http://app.test/');
    return [...(await looks(pw, { touch: !!o.touch })).observations, ...(await preview(pw)).observations].map((x) => { assert.equal(x.severity, 'advice'); return x.kind; });
  } finally { await c.close(); }
};
const rows = (margin: string) => `<ul style="margin:0;padding:0;list-style:none">${['One', 'Two', 'Three', 'Four', 'Five'].map((t, i) => `<li style="margin-left:${i === 2 ? margin : '0'}">${t}</li>`).join('')}</ul>`;
const TOKENS = '<style>:root{--a:#1f6f4a;--b:#ffffff;--c:#222222;--d:#d33333;--e:#eeeeee}</style>';

describe('each is found, and its healthy neighbour is not', { concurrency: 6 }, () => {
  for (const [name, bad, fine, o] of [
    ['button_wraps', '<button style="width:70px">Save changes</button>', '<button style="width:160px">Save changes</button><button style="width:150px">Send this to everybody in the whole workspace</button>'],
    ['thin_small_text', '<p style="font-size:12px;font-weight:300">Terms apply</p>', '<p style="font-size:12px">Terms apply</p><h1 style="font-weight:200;font-size:48px">Welcome</h1>'],
    ['out_of_line', rows('3px'), rows('24px') + rows('0')],
    ['animates_layout', '<style>@keyframes g{from{width:10px}to{width:200px}}</style><div style="animation:g 9s infinite;height:20px;background:#ccc">x</div>', '<style>@keyframes g{from{transform:none}to{transform:translateX(20px)}}</style><div style="animation:g 9s infinite;height:20px;background:#ccc">x</div>'],
    ['almost_a_token', `${TOKENS}<button style="color:#fff;background:#1f6f4d">Go</button>`, `${TOKENS}<button style="color:var(--b);background:var(--a)">Go</button><h1 style="color:#0044cc">Blue on purpose</h1>`],
    ['under_browser_bar', '<style>.s{height:100vh;position:relative}.s button{position:absolute;bottom:8px}</style><div class="s"><button>Next</button></div>', '<style>.s{height:100vh;height:100svh;position:relative}.s button{position:absolute;bottom:8px}</style><div class="s"><button>Next</button></div>', { touch: true }],
  ] as const) {
    test(name, async () => { assert.deepEqual(await on(bad, o), [name]); assert.deepEqual(await on(fine, o), []); });
  }
  test('a word broken in the middle is a defect', async () => {
    const { c, pw } = await windowOf(browser); limitCalls(pw);
    await pw.setContent('<div style="width:60px;overflow-wrap:anywhere;font:16px sans-serif"><button style="width:50px;padding:0 18px;font:inherit">Edit</button></div>');
    assert.deepEqual((await looks(pw, { touch: false })).observations.map((x) => [x.kind, x.severity]), [['button_wraps', 'defect']]); await c.close();
  });
  const og = (image: string) => `<meta property="og:title" content="A"><meta property="og:description" content="B">${image ? `<meta property="og:image" content="${image}">` : ''}`;
  test('poor_preview', async () => {
    assert.deepEqual(await on('', { head: og('') }), ['poor_preview']);
    assert.deepEqual(await on('', { head: og('/card.png'), answers: { '/card.png': 'image/png' } }), ['poor_preview']);
    assert.deepEqual(await on('', { head: og('http://app.test/gone.png') }), ['poor_preview']);
    assert.deepEqual(await on('', { head: og('http://app.test/card.png'), answers: { '/card.png': 'image/png' } }), []);
    assert.deepEqual(await on('', {}), [], 'a page that never asked to be shared is left alone');
  });
});
