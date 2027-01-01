// A button that cannot be pressed before its form is filled in, and "Save" that cannot
// be pressed before something is different. Such a form was never sent.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium } from 'playwright';
import { ready } from '../src/ui/conditions.ts';
import { inspectUI } from '../src/ui/inspect.ts';
import { listControls } from '../src/ui/sweep.ts';

const servers: Server[] = [];
after(() => { for (const s of servers) { s.closeAllConnections(); s.close(); } });

const page = (title: string, main: string) => `<!doctype html><html lang="en"><head><title>${title}</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><style>body{font:16px/1.5 sans-serif;margin:24px;color:#111;background:#fff}a,button,input{font:inherit;padding:14px;min-height:48px}a{display:inline-block}</style></head><body><main><h1>${title}</h1>${main}</main></body></html>`;
const safe = (k: string) => k.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
const HOME = '<p>Hello.</p><ul><li><a href="/invite">Team</a></li><li><a href="/settings">Settings</a></li><li><a href="/code">Join</a></li><li><a href="/close">Project</a></li><li><a href="/tags">Tags</a></li></ul>';
/** send is what a page does with its form. A broken one says it worked whatever the
 *  answer was, or may be pressed again while the first is on its way. */
const send = (to: string, o: { readonly lies?: boolean; readonly twice?: boolean }) => `let busy = false; const go = async (body, done) => { if (busy${o.twice ? ' && false' : ''}) return; busy = true; said.textContent = ''; try { const r = await fetch('${to}', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) }); if (${o.lies ? 'true' : 'r.ok'}) done(); else said.textContent = 'That did not work. Try again in a moment.'; } catch { ${o.lies ? 'done();' : "said.textContent = 'That did not work. Try again in a moment.';"} } finally { busy = false; } };`;
const INVITE = (lies: boolean) => `<form><label for="who">Email address</label> <input id="who" type="email" autocomplete="email"> <button disabled>Send invitation</button></form><p id="said" role="status"></p><script>
  const said = document.getElementById('said'), who = document.getElementById('who'), form = document.querySelector('form'), b = form.querySelector('button'); ${send('/api/invite', { lies })}
  who.oninput = () => { b.disabled = who.value.trim().length < 3; };
  form.onsubmit = (e) => { e.preventDefault(); go({ who: who.value }, () => { form.outerHTML = '<h2>Invitation sent</h2><p>Give them this link.</p><button type="button" onclick="location.href=\\'/invite\\'">Invite somebody else</button>'; }); };
</script>`;
const SETTINGS = (twice: boolean, [name, web]: readonly string[]) => `<form><label for="name">Project name</label> <input id="name" name="called" value="${name}" autocomplete="off"> <label for="web">Web address</label> <input id="web" name="web" value="${web}" autocomplete="off"> <button disabled>Save changes</button></form><p id="said" role="status"></p><script>
  const said = document.getElementById('said'), form = document.querySelector('form'), b = form.querySelector('button'); const all = [...form.querySelectorAll('input')]; const now = () => JSON.stringify(all.map((i) => i.value)); let was = now(); ${send('/api/settings', { twice })}
  form.oninput = () => { b.disabled = now() === was; };
  form.onsubmit = (e) => { e.preventDefault(); const is = now(); go({ called: form.called.value, web: form.web.value, changed: all.filter((i, n) => i.value !== JSON.parse(was)[n]).map((i) => i.name) }, () => { was = is; b.disabled = now() === was; said.textContent = 'Saved.'; }); };
</script>`;
const CODE = `<form><label for="code">Code from your letter</label> <input id="code" autocomplete="off" aria-describedby="how"> <p id="how">It is in the letter we sent you.</p> <button disabled>Join</button></form><p id="said" role="status"></p>
  <script>const c = document.getElementById('code'); c.oninput = () => { const no = c.value !== 'only the letter says it'; document.querySelector('button').disabled = no; document.getElementById('said').textContent = no && c.value ? 'That is not the code in the letter.' : ''; };</script>`;
const CLOSE = `<form><p>This cannot be taken back.</p><label for="sure">Type acme to confirm</label> <input id="sure" autocomplete="off"> <button disabled>Continue</button></form>
  <script>const s = document.getElementById('sure'); s.oninput = () => { document.querySelector('button').disabled = s.value !== 'acme'; }; document.querySelector('form').onsubmit = (e) => { e.preventDefault(); fetch('/api/close', { method: 'POST' }); };</script>`;

// No form around the field, as in many applications, and a table whose only page is this one.
const TAGS = (tags: readonly string[]) => `<div><label for="tag">New tag</label> <input id="tag" autocomplete="off"> <button id="add" type="button" disabled>Add tag</button></div><p id="said" role="status"></p>
  <div><label for="find">Find a tag</label> <input id="find" type="search" autocomplete="off"><table><thead><tr><th>Tag</th></tr></thead><tbody>${tags.map((t) => `<tr><td>${t}</td></tr>`).join('')}</tbody></table><button type="button" disabled>Previous page</button> <button type="button" disabled>Next page</button></div><script>
  const said = document.getElementById('said'), tag = document.getElementById('tag'), add = document.getElementById('add'), find = document.getElementById('find'); ${send('/api/tags', {})}
  tag.oninput = () => { add.disabled = tag.value.trim() === ''; };
  find.oninput = () => { for (const r of document.querySelectorAll('tbody tr')) r.hidden = !r.textContent.toLowerCase().includes(find.value.toLowerCase()); };
  add.onclick = () => { const t = tag.value; go({ tag: t }, () => { const r = document.querySelector('tbody').insertRow(); r.insertCell().textContent = t; tag.value = ''; add.disabled = true; said.textContent = 'Added.'; }); };
</script>`;

const app = async (broken: boolean) => {
  // Only what a page sent. The inspection also asks the server itself, with answers no page gives.
  const got: Record<string, Record<string, unknown>[]> = { '/api/invite': [], '/api/settings': [], '/api/close': [], '/api/tags': [] }; let kept = ['Acme', 'acme']; const tags = new Set(['blue', 'green']);
  const wants: Record<string, readonly string[]> = { '/api/invite': ['who'], '/api/settings': ['called', 'web'], '/api/close': [], '/api/tags': ['tag'] };
  const server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname; let body = '';
    q.on('data', (d) => { body += d; }).on('end', () => {
      if (path in got) {
        let is: Record<string, unknown> = {}; try { is = Object(JSON.parse(body || '{}')) as Record<string, unknown>; } catch { /* refused below */ }
        const ok = q.method === 'POST' && wants[path]!.every((k) => typeof is[k] === 'string' && (is[k] as string).trim() !== '' && (is[k] as string).length < 200 && !(is[k] as string).includes('\0'));
        if (ok && q.headers['sec-fetch-site'] === 'same-origin') got[path]!.push(is);
        if (ok && path === '/api/settings') kept = [is.called as string, is.web as string]; if (ok && path === '/api/tags') tags.add(is.tag as string);
        setTimeout(() => { r.writeHead(ok ? 200 : 400, { 'content-type': 'application/json' }); r.end(ok ? '{"ok":true}' : '{"error":"Fill in every field."}'); }, 40); return;
      }
      const all: Record<string, string> = { '/': page('Home', HOME), '/invite': page('Team', INVITE(broken)), '/settings': page('Settings', SETTINGS(broken, kept.map(safe))), '/code': page('Join', CODE), '/close': page('Project', CLOSE), '/tags': page('Tags', TAGS([...tags].map(safe))) };
      r.writeHead(path in all ? 200 : 404, { 'content-type': 'text/html' }); r.end(all[path] ?? page('Nothing here', '<p><a href="/">Home</a></p>'));
    });
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok)); servers.push(server);
  const r = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 2, maxMs: 120_000 } });
  return { r, got, defects: r.findings.filter((f) => f.severity === 'defect').map((f) => `${f.kind} ${f.control ?? ''} ${f.url}`) };
};

test('a form that has to be filled in or changed before it can be sent is sent, and what comes after it is looked at', { timeout: 240_000 }, async () => {
  const { r, got, defects } = await app(false);
  assert.deepEqual(defects, [], 'nothing is wrong with it');
  assert.ok(r.map!.flows.some((f) => f.endsWith('Team > Send invitation')), r.map!.flows.join('\n'));
  assert.ok(r.map!.flows.some((f) => f.endsWith('Team > Send invitation > Invite somebody else')), `behind it: ${r.map!.flows.join('\n')}`);
  assert.ok(r.map!.flows.some((f) => f.endsWith('Settings > Save changes')), r.map!.flows.join('\n'));
  assert.ok(r.map!.flows.some((f) => f.endsWith('Tags > Add tag')) && got['/api/tags']!.length > 0, r.map!.flows.join('\n'));
  assert.ok(!r.missing.some((m) => /(?:Next|Previous) page/.test(m)), 'the next page of a table is not waiting for anybody');
  assert.ok(!r.map!.flows.some((f) => /(?:Send invitation|Save changes|Join) \(left empty\)/.test(f)), 'nobody can send those empty');
  // One thing is changed, and the address people find it by is never that one.
  const changed = got['/api/settings']!.map((b) => String(b.changed));
  assert.ok(changed.includes('called') && !changed.includes('web'), changed.join(' | '));
  // What cannot be sent is named, once and as it is.
  assert.ok(r.missing.some((m) => m.includes('"Join"') && /stays disabled with what the agents type/.test(m)), r.missing.join('\n'));
  assert.deepEqual(got['/api/close'], [], 'what a person has to type a name for is left alone');
});

test('what is wrong behind such a button is found', { timeout: 240_000 }, async () => {
  const { r, defects } = await app(true);
  assert.ok(defects.some((d) => /^false_success Send invitation/.test(d)), `it says sent when it was not: ${defects.join(', ')}\n${r.missing.join('\n')}`);
  assert.ok(defects.some((d) => /^double_submit Save changes/.test(d)), `it can be sent twice: ${defects.join(', ')}\n${r.missing.join('\n')}`);
});

test('a button that waits does not stand for one of the same name that can be pressed', { timeout: 60_000 }, async () => {
  const browser = await chromium.launch();
  try {
    const pw = await browser.newPage();
    const card = (label: string, off: string) => `<form onsubmit="return false"><label>${label} <input readonly value="x"><input aria-label="More ${label}" required></label><button ${off}>Save</button></form>`;
    await pw.setContent(card('Name', 'disabled') + card('Mail', '') + '<form><input aria-label="Tag"><button disabled>Add</button></form>');
    assert.deepEqual((await listControls(pw, true)).map((c) => [c.name, c.waits ?? false]), [['Save', false], ['Add', true]]);
    assert.deepEqual((await listControls(pw)).map((c) => c.name), ['Save'], 'and only that one can be pressed now');
    assert.equal((await ready(pw, { name: 'Save' }, 's')).on, true);
    assert.equal((await ready(pw, { name: 'Add' }, 's')).on, false, 'nothing enables it');
  } finally { await browser.close(); }
});

// A button that waits for a change. What is changed is then saved, in the copy that every
// later page is opened in. It is not called "Save" here, because the check that what was
// saved stays saved sends every form with such a button by itself.
const KEEPS = (path: string, fields: string) => `<form>${fields} <button disabled>Confirm</button></form><p id="said" role="status"></p><script>
  const said = document.getElementById('said'), form = document.querySelector('form'), b = form.querySelector('button'); const now = () => JSON.stringify([...form.querySelectorAll('input, select')].map((i) => i.type === 'checkbox' ? i.checked : i.value)); let was = now(), busy = false;
  form.oninput = form.onchange = () => { b.disabled = now() === was; };
  form.onsubmit = async (e) => { e.preventDefault(); if (busy) return; busy = true; said.textContent = ''; const is = now(); const ok = await fetch('${path}', { method: 'POST', body: is }).then((r) => r.ok, () => false); busy = false; if (ok) { was = is; b.disabled = now() === was; } said.textContent = ok ? 'Saved.' : 'That did not work. Try again in a moment.'; };
</script>`;
const ROLE = '<label for="role">Your role</label> <select id="role"><option selected>Owner</option><option>Viewer</option></select>';
const SAFE = '<label><input type="checkbox" checked> Warn me about new devices</label>';
const DIGEST = '<label for="digest">Summary by mail</label> <select id="digest"><option selected>Weekly</option><option>Daily</option></select>';

test('a role and a ticked box stay as they are, and a harmless form beside them is sent', { timeout: 240_000 }, async () => {
  const got: Record<string, string[]> = { '/api/member': [], '/api/devices': [], '/api/mail': [] };
  const all: Record<string, string> = {
    '/': page('Home', '<p>Hello.</p><ul><li><a href="/member">Member</a></li><li><a href="/devices">Devices</a></li><li><a href="/mail">Mail</a></li></ul>'),
    '/member': page('Member', KEEPS('/api/member', ROLE)), '/devices': page('Devices', KEEPS('/api/devices', SAFE)), '/mail': page('Mail', KEEPS('/api/mail', DIGEST)),
  };
  const server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname; let body = '';
    q.on('data', (d) => { body += d; }).on('end', () => {
      if (path in got) { if (q.method === 'POST' && q.headers['sec-fetch-site'] === 'same-origin') got[path]!.push(body); setTimeout(() => { r.writeHead(200, { 'content-type': 'application/json' }); r.end('{"ok":true}'); }, 40); return; }
      r.writeHead(path in all ? 200 : 404, { 'content-type': 'text/html' }); r.end(all[path] ?? page('Nothing here', '<p><a href="/">Home</a></p>'));
    });
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok)); servers.push(server);
  const r = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 2, maxMs: 120_000 } });
  assert.deepEqual({ member: got['/api/member'], devices: got['/api/devices'] }, { member: [], devices: [] }, 'nobody loses a right or a warning');
  assert.ok(got['/api/mail']!.includes('["Daily"]'), `the harmless one is sent: ${got['/api/mail']!.join()}`);
  assert.deepEqual(r.findings.filter((f) => f.severity === 'defect').map((f) => `${f.kind} ${f.control ?? ''} ${f.url}`), [], 'and none of it is a fault');
  assert.ok(r.missing.some((m) => m.includes('"Confirm" on /member') && /stays disabled with what the agents type/.test(m)), `what was not sent is named: ${r.missing.join('\n')}`);
});

test('what a form is made different with is never a right, an end or a tick that goes away', { timeout: 120_000 }, async () => {
  const browser = await chromium.launch();
  try {
    const choice = (label: string, options: readonly string[], name = 'x') => `<label for="c">${label}</label> <select id="c" name="${name}">${options.map((o) => `<option>${o}</option>`).join('')}</select>`;
    const on = async (fields: string) => {
      const pw = await browser.newPage();
      try {
        await pw.setContent(KEEPS('/api/none', fields)); const values = () => pw.evaluate(() => [...document.querySelectorAll<HTMLInputElement>('form input, form select')].map((i) => i.type === 'checkbox' ? i.checked : i.value));
        const before = await values(); const is = (await ready(pw, { name: 'Confirm' }, 's')).on;
        return { on: is, same: JSON.stringify(before) === JSON.stringify(await values()) };
      } finally { await pw.close(); }
    };
    const kept = { on: false, same: true }; const sent = { on: true, same: false };
    assert.deepEqual({
      role: await on(choice('Your role', ['Owner', 'Viewer'])), name: await on(choice('Level', ['Full', 'Read'], 'accessLevel')), status: await on(choice('Status', ['Active', 'Paused'])),
      label: await on(choice('Delete old runs', ['Never', 'Weekly'])), option: await on(choice('Old runs', ['Keep', 'Delete all'])), code: await on(choice('Old runs', ['No', 'Yes'], 'auto_delete')), ticked: await on('<label><input type="checkbox" checked> Warn me about new devices</label>'),
    }, { role: kept, name: kept, status: kept, label: kept, option: kept, code: kept, ticked: kept });
    assert.deepEqual({ choice: await on(choice('Summary by mail', ['Weekly', 'Daily'])), beside: await on(ROLE + choice('Summary by mail', ['Weekly', 'Daily'])) }, { choice: sent, beside: sent });
  } finally { await browser.close(); }
});

test('a saved name can take time to accept an edit before Save comes on', { timeout: 120_000 }, async () => {
  const browser = await chromium.launch();
  try {
    const pw = await browser.newPage();
    await pw.setContent(page('Profile', `<form><label>Full name <input value="Ada"></label><button disabled>Save name</button></form>
      <script>
        const field = document.querySelector('input');
        field.oninput = () => { document.querySelector('button').disabled = field.value === 'Ada'; };
        // Delay the edit itself, not the time spent finding the field.
        new MutationObserver(() => {
          field.readOnly = true;
          setTimeout(() => { field.readOnly = false; }, 1900);
        }).observe(field, { attributes: true, attributeFilter: ['data-af-change'] });
      </script>`));
    assert.equal((await ready(pw, { name: 'Save name' }, 's')).on, true);
    assert.notEqual(await pw.locator('input').inputValue(), 'Ada');
  } finally { await browser.close(); }
});
