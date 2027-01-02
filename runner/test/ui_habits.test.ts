import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { limitCalls } from '../src/ui/limit.ts';
import { habits } from '../src/ui/habits.ts';
import { sense } from '../src/ui/sense.ts';
import { Watch } from '../src/ui/watch.ts';
import { emptyWindow, tabOf } from './fixtures/window.ts';

// Small pages of my own for the rules the hard fixture has no page for. Each has
// a neighbour that does the same thing properly.
let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());
const PHONE = { name: 'phone', width: 390, height: 844, mobile: true };

async function on(...of: Parameters<typeof run>): Promise<string[]> { return (await run(...of)).kinds; }
async function run(check: typeof habits | typeof sense, body: string, api: (path: string, method: string, data: string) => string = () => '{}'): Promise<{ kinds: string[]; missing: string }> {
  const open = async (o: { viewport?: typeof PHONE } = {}) => {
    const v = o.viewport; const c = await emptyWindow(browser, v ? { viewport: { width: v.width, height: v.height }, isMobile: true, hasTouch: true } : {}); c.setDefaultTimeout(4_000);
    const pw = await tabOf(c); limitCalls(pw); const said: string[] = [];
    await pw.route('http://app.test/**', (r) => { const u = new URL(r.request().url()); return u.pathname.startsWith('/api') ? r.fulfill({ contentType: 'application/json', body: api(u.pathname + u.search, r.request().method(), said.join() + (r.request().postData() ?? '')) }).then(() => { said.push(r.request().postData() ?? ''); }) : r.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>x</title><meta name="viewport" content="width=device-width"></head><body><main tabindex="-1">${body}</main></body></html>` }); });
    return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
  };
  const state = { id: 'x', place: '/', url: 'http://app.test/', title: '', path: [], start: 'http://app.test/' };
  const r = await check({ open, state, seed: 's', phone: PHONE });
  return { kinds: [...new Set(r.observations.map((x) => x.kind))].sort(), missing: r.missing.join('\n') };
}

describe('each is found, and its healthy neighbour is not', { concurrency: 4 }, () => {
  const cases: Record<string, [typeof habits | typeof sense, string, string]> = {
    mouse_only: [habits, '<h1>Pick</h1><div style="cursor:pointer" onclick="o.textContent=\'Chosen\'">Choose a person</div><p id="o"></p>', '<h1>Pick</h1><button onclick="o.textContent=\'Chosen\'">Choose a person</button><p id="o"></p><div style="cursor:pointer">Only looks it</div>'],
    typing_swallowed: [habits, '<h1>Reply</h1><div contenteditable="true" aria-label="Reply" style="min-height:40px"></div><script>addEventListener("keydown",e=>{if(e.key==="j")e.preventDefault()})</script>', '<h1>Reply</h1><div contenteditable="true" aria-label="Reply" style="min-height:40px"></div><script>addEventListener("keydown",e=>{if(e.key==="j"&&!e.target.isContentEditable)e.preventDefault()})</script>'],
    enter_while_composing: [habits, '<h1>Tags</h1><label>Tag <input id="t"></label><p id="o"></p><script>t.onkeydown=e=>{if(e.key==="Enter"){o.textContent+=t.value;t.value=""}}</script>', '<h1>Tags</h1><label>Tag <input id="t"></label><p id="o"></p><script>t.onkeydown=e=>{if(e.key==="Enter"&&!e.isComposing){o.textContent+=t.value;t.value=""}}</script>'],
    new_tab_ignored: [habits, '<h1>List</h1><a id="a" href="/one">One</a><script>a.onclick=e=>{e.preventDefault();document.querySelector("h1").textContent="One"}</script>', '<h1>List</h1><a id="a" href="/one">One</a><script>a.onclick=e=>{if(e.metaKey||e.ctrlKey)return;e.preventDefault();document.querySelector("h1").textContent="One"}</script>'],
    // A search that keeps its question in the address is not a shortcut.
    enter_while_composing_in_a_search: [habits, '', '<h1>Find</h1><label>Title <input id="t"></label><p id="o"></p><script>t.oninput=()=>{history.replaceState(null,"","?q="+encodeURIComponent(t.value));o.textContent="Looking for "+t.value}</script>'],
    clock_drifts: [habits, '<h1>Held</h1><p id="o">9:59</p><script>let n=599;setInterval(()=>{n--;o.textContent=Math.floor(n/60)+":"+String(n%60).padStart(2,"0")},1000)</script>', '<h1>Held</h1><p id="o">9:59</p><script>const end=Date.now()+599000;setInterval(()=>{const n=Math.round((end-Date.now())/1000);o.textContent=Math.floor(n/60)+":"+String(n%60).padStart(2,"0")},1000)</script>'],
    wrong_order: [sense, ...['a.localeCompare(b)', 'a.slice(1)-b.slice(1)'].map((by) => `<h1>Prices</h1><table><thead><tr><th><button id="s">Price</button></th></tr></thead><tbody id="b">${['$9', '$120', '$30', '$2'].map((v) => `<tr><td>${v}</td></tr>`).join('')}</tbody></table><script>s.onclick=()=>{[...b.rows].sort((x,y)=>{const a=x.innerText,b=y.innerText;return ${by}}).forEach(r=>b.append(r))}</script>`) as [string, string]],
    typed_is_changed: [habits, ...['Account number', 'Seed'].map((l) => `<h1>Start</h1><form id="f"><label>${l} <input id="n" inputmode="numeric"></label><button>Start</button></form><p id="o"></p><script>f.onsubmit=e=>{e.preventDefault();fetch('/api/start',{method:'POST',body:JSON.stringify({n:Number(n.value)})}).then(()=>{o.textContent='Started.'})}</script>`) as [string, string]],
    copies_wrong: [sense, ...['l.textContent', 'l.title'].map((v) => `<h1>Share</h1><p id="l" title="https://app.test/join/abcdef">https://app.t\u2026cdef</p><button onclick="navigator.clipboard.writeText(${v}).then(()=>o.textContent='Link copied.')">Copy link</button><p id="o"></p>`) as [string, string]],
    placeholder_text: [sense, ...['120/n', 'n?120/n:0'].map((v) => `<h1>Report</h1><label>Place <select id="p" name="p"><option value="4">North</option><option value="0">Harbor</option></select></label><p id="o">Average: $30</p><script>p.onchange=()=>{const n=Number(p.value);o.textContent='Average: '+(n||${v === '120/n' ? 'true' : 'false'}?(n?120/n:NaN):'none yet')}</script>`) as [string, string]],
  };
  for (const [kind, [check, bad, fine]] of Object.entries(cases)) test(kind, { timeout: 60_000 }, async () => { const [a, b] = await Promise.all([on(check, bad), on(check, fine)]); assert.deepEqual([a, b], [bad ? [kind] : [], []]); });

  // The field for a code writes in capitals and keeps eight letters. A "/" that takes the focus leaves the beginning as it was typed.
  test('a field that writes in its own way has swallowed nothing, and a shortcut in the middle has', { timeout: 60_000 }, async () => {
    const own = '<h1>Go</h1><label>Code <input id="t"></label><script>t.oninput=()=>{const v=t.value.toUpperCase().replace(/[^A-Z]/g,"").slice(0,8);t.value=v.length>4?v.slice(0,4)+"-"+v.slice(4):v}</script>';
    const taken = '<h1>Go</h1><label>Title <input id="t"></label><label>Find <input id="q"></label><script>t.onkeydown=e=>{if(e.key==="/"){e.preventDefault();q.focus()}}</script>';
    assert.deepEqual([await on(habits, own), await on(habits, taken)], [[], ['typing_swallowed']]);
  });

  // The same tab goes to the page four times, and n says which visit it is.
  const MOVES = '<style>@keyframes in{to{opacity:1}}.in{opacity:0}@media (prefers-reduced-motion:no-preference){.in{animation:in .1s forwards}}</style>';
  const visits = (shown: string) => `${MOVES}<h1>Alerts</h1><p id="o"></p><script>const n=sessionStorage.n=Number(sessionStorage.n||0)+1;${shown}</script>`;
  test('lost_under_setting', { timeout: 60_000 }, async () => {
    const [bad, fine] = await Promise.all([on(habits, `${MOVES}<h1>Alerts</h1><p class="in">The timer is on</p>`), on(habits, `${MOVES}<style>@media (prefers-reduced-motion:reduce){.in{opacity:1}}</style><h1>Alerts</h1><p class="in">The timer is on</p>`)]);
    assert.deepEqual([bad, fine], [['lost_under_setting'], []]);
  });
  for (const [what, shown] of [['changed after the first visit', 'n===1'], ['was late on the second visit', 'n!==2'], ['comes and goes by itself', 'n===1||n===4']] as const)
    test(`a page that ${what} has lost nothing under a setting`, { timeout: 60_000 }, async () => {
      assert.deepEqual(await run(habits, visits(`if(${shown})o.textContent='The timer is off'`)), { kinds: [], missing: '' });
    });
  test('a page that was not reached a second time is named, and has lost nothing', { timeout: 60_000 }, async () => {
    const r = await run(habits, visits("if(n===1)o.textContent='The timer is off';else history.replaceState(null,'','/elsewhere')"));
    assert.deepEqual(r.kinds, []); assert.match(r.missing, /Could not check less motion on \/: the way to the page did not lead there again/);
  });

  test('stale_until_reload', { timeout: 60_000 }, async () => {
    const page = (update: string) => `<h1>News</h1><p id="n"></p><p id="o"></p><button id="b">Mark all as read</button><script>const show=u=>{n.textContent=u?u+' unread':'Nothing unread'};fetch('/api/n').then(r=>r.json()).then(r=>show(r.n));b.onclick=()=>fetch('/api/read',{method:'POST',body:'all'}).then(()=>{o.textContent='All read.';${update}})</script>`;
    const api = (p: string, _: string, said: string) => JSON.stringify(p === '/api/n' ? { n: said.includes('all') ? 0 : 3 } : {});
    assert.deepEqual([await on(habits, page(''), api), await on(habits, page('show(0)'), api)], [['stale_until_reload'], []]);
  });
  test('not_kept only checks the form whose edit was submitted', { timeout: 60_000 }, async () => {
    const page = (action: string) => `<h1>Settings</h1>
      <form id="timer"><button>Save</button></form>
      <form id="mail"><label>Mail <input id="draft" type="number" value="12"></label></form>
      ${action}<p id="o"></p>
      <script>document.onsubmit=e=>{
        e.preventDefault();
        if(draft.value==="13") fetch("/api/"+e.target.id,{method:"POST"}).then(()=>o.textContent="Changes saved.");
      }</script>`;
    const posts: string[] = [];
    const api = (path: string) => { posts.push(path); return '{}'; };
    assert.deepEqual(await run(habits, page('<button form="mail">Add</button>'), api), { kinds: [], missing: '' });
    assert.deepEqual(await run(habits, page('<button form="mail" disabled>Save</button><button form="mail" title="Delete">Save</button>'), api), { kinds: [], missing: '' });
    const shifted = page('<button form="mail">Add</button><form id="other"><input type="number"><button>Save</button></form><script>draft.oninput=()=>timer.remove()</script>');
    assert.deepEqual(await run(habits, shifted, api), { kinds: [], missing: '' });
    const shadow = page('<button form="mail">Save</button><script>mail.append(document.createElement("div"));mail.lastChild.attachShadow({mode:"open"}).innerHTML="<input type=number value=42>"</script>');
    assert.deepEqual(await run(habits, shadow, api), { kinds: [], missing: '' });
    assert.deepEqual(posts, []);
    const lost = '<form hidden></form>' + page('<button form="mail">Save</button>');
    assert.deepEqual(await run(habits, lost, api), { kinds: ['not_kept'], missing: '' });
    assert.deepEqual(posts, ['/api/mail', '/api/mail', '/api/mail']);
  });
  test('not_kept', { timeout: 60_000 }, async () => {
    const page = '<h1>Settings</h1><form id="f"><label>Phone <input type="tel" name="p" id="p"></label><button>Save</button></form><p id="o"></p><script>fetch("/api/get").then(r=>r.json()).then(r=>{p.value=r.p;p.defaultValue=r.p});f.onsubmit=e=>{e.preventDefault();fetch("/api/save",{method:"POST",body:p.value}).then(()=>o.textContent="Changes saved.")}</script>';
    const kept = (path: string, _: string, said: string) => JSON.stringify(path === '/api/get' ? { p: /555 014\d/.exec(said)?.[0] ?? '555 0142' } : {});
    assert.deepEqual([await on(habits, page, () => '{"p":"555 0142"}'), await on(habits, page, kept)], [['not_kept'], []]);
    // Ten checks share an account, and one of them saved the old number right after this one.
    let first = true; let disturbed = 0;
    const shared = (path: string, method: string, said: string) => { const saved = JSON.parse(kept(path, method, said)) as { p?: string }; if (first && saved.p && saved.p !== '555 0142') { first = false; disturbed++; return '{"p":"555 0142"}'; } return JSON.stringify(saved); };
    assert.deepEqual(await on(habits, page, shared), []); assert.equal(disturbed, 1, 'the control: the old number came back once');
  });
});
