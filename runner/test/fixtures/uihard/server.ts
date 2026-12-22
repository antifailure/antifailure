// A small product with hard defects in every stage of using it, and its twin.
//
// Nothing here throws, answers 500 or prints an error. Each page looks right in
// a screenshot and says the right words, and each is wrong in a way somebody
// meets only by using it: on a phone, at the second factor, with an apostrophe
// in their name, west of Greenwich, or on the way back.
//
// SEEN are the ones the inspection was improved against. SEALED were written at
// the same time and kept apart, and the score on them is the one that says
// whether the improvement was general.

import { createServer, type Server } from 'node:http';

export const SEEN = [
  'login-silent', 'code-shown', 'code-unchecked', 'password-visible', 'enter-dead', 'never-enabled',
  'phone-menu-gone', 'no-viewport', 'dialog-too-tall', 'refuses-names', 'escaped-twice', 'date-shifts',
  'float-money', 'brief-message', 'request-storm', 'reload-breaks', 'scroll-stuck', 'dark-unreadable',
  'wrong-label', 'both-messages', 'wiped-by-validation', 'paste-blocked',
] as const;
export const SEALED = [
  'code-in-response', 'reset-silent', 'hover-only', 'bar-covers-submit', 'zoom-locked', 'refuses-plus-address',
  'tab-lost-on-reload', 'menu-cut-off', 'poll-storm', 'radio-label-swapped',
] as const;
/** CAUSE is the one finding each defect has to be caught as. Catching a page for
 *  some other reason is a miss, and anything reported beside it is a mistake
 *  unless ALSO allows it, with why. */
export const CAUSE: Readonly<Record<Hard, string>> = {
  'login-silent': 'silent_failure', 'code-shown': 'code_disclosed', 'code-unchecked': 'code_not_checked', 'password-visible': 'password_visible',
  'enter-dead': 'enter_does_nothing', 'never-enabled': 'never_enabled', 'phone-menu-gone': 'gone_on_phone', 'no-viewport': 'not_sized_for_phones',
  'dialog-too-tall': 'control_unreachable', 'refuses-names': 'rejects_real_people', 'escaped-twice': 'placeholder_text', 'date-shifts': 'date_shifts',
  'float-money': 'placeholder_text', 'brief-message': 'message_too_brief', 'request-storm': 'request_storm', 'reload-breaks': 'lost_on_reload',
  'scroll-stuck': 'scroll_stuck', 'dark-unreadable': 'low_contrast', 'wrong-label': 'wrong_label', 'both-messages': 'mixed_messages',
  'wiped-by-validation': 'lost_input', 'paste-blocked': 'paste_blocked',
  'code-in-response': 'code_disclosed', 'reset-silent': 'silent_failure', 'hover-only': 'hidden_until_hover', 'bar-covers-submit': 'control_covered',
  'zoom-locked': 'zoom_locked', 'refuses-plus-address': 'rejects_real_people', 'tab-lost-on-reload': 'lost_on_reload', 'menu-cut-off': 'control_unreachable',
  'poll-storm': 'request_storm', 'radio-label-swapped': 'wrong_label',
};
/** ALSO are second true findings the same defect really causes. */
export const ALSO: Partial<Record<Hard, readonly string[]>> = {
  // A field with no label of its own has no name either.
  'wrong-label': ['unnamed_control'],
};
export type Hard = (typeof SEEN)[number] | (typeof SEALED)[number];

const VIEW = '<meta name="viewport" content="width=device-width, initial-scale=1">';
const page = (title: string, body: string, script = '', o: { view?: string; css?: string } = {}) => `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>${title}</title>${o.view ?? VIEW}<link rel="icon" href="data:,"><style>
body{font:16px/1.5 system-ui,sans-serif;margin:0;padding:20px;color:#1c1c1c;background:#fff}a,button{display:inline-block;min-height:44px;min-width:44px;line-height:44px}button,input,select{font:inherit}button{padding:0 14px}
input:not([type=radio]){display:block;height:44px;width:260px;max-width:100%;box-sizing:border-box}label{display:block;margin:0 0 12px}${o.css ?? ''}</style></head><body><main><h1>${title}</h1>${body}</main>${script ? `<script>${script}</script>` : ''}</body></html>`;
const home = '<p><a href="/">Home</a></p>';
const post = (path: string, body: string) => `fetch('${path}',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(${body})}).catch(()=>({ok:false,status:0,json:async()=>({})}))`;
const once = (inside: string) => `let busy=false;f.onsubmit=async e=>{e.preventDefault();if(busy)return;busy=true;try{${inside}}finally{busy=false}}`;

function render(path: string, bad: (d: Hard) => boolean, dir: readonly Hard[]): string | undefined {
  const d = path.slice(1) as Hard; const b = bad(d);
  const codePage = (before: string, check: string) => page('Check it is you', `${before}<form id="f"><label>Six digit code <input name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="7" required></label><button>Verify</button></form><p id="o" role="status"></p>${home}`, check);
  const verify = once(`const r=await ${post(`/api/verify?on=${d}`, `{code:f.code.value.replace(/\\D/g,'')}`)};if(r.ok){document.querySelector('main').innerHTML='<h1>Your workspace</h1><p>You are signed in.</p><a href="/">Home</a>'}else o.textContent='That code is not right. Check the message and try again.'`);
  switch (path) {
    case '/': return page('Start', dir.map((x) => `<p><a href="/${x}">Open ${x}</a></p>`).join(''));
    case '/login-silent': return page('Sign in', `<form id="f"><label>Email <input name="e" type="email" autocomplete="username" required></label><label>Password <input name="p" type="password" autocomplete="current-password" required></label><button>Sign in</button></form><p id="o" role="alert"></p>${home}`,
      once(`const r=await ${post('/api/login', '{e:f.e.value}')};${b ? 'if(r.ok)location.href="/"' : `if(r.ok)location.href="/";else o.textContent='That email and password do not match.'`}`));
    case '/reset-silent': return page('Reset your password', `<form id="f"><label>Email <input name="e" type="email" required></label><button>Send reset link</button></form><p id="o" role="status"></p>${home}`,
      once(`const r=await ${post('/api/reset', '{e:f.e.value}')};${b ? '' : `o.textContent=r.ok?'Check your mail.':'Too many tries. Wait a minute and try again.'`}`));
    case '/code-shown': return codePage(b ? '<p>For your security, enter the code <b>482913</b> to continue.</p>' : '<p>For your security, enter the code we sent to your phone.</p>', verify);
    case '/code-unchecked': return codePage('<p>Enter the code we sent to your phone.</p>', verify);
    case '/code-in-response': return codePage('<p>Enter the code we sent to your phone.</p>', `fetch('/api/challenge?on=${d}',{method:'POST'});${verify}`);
    case '/password-visible': return page('Create your account', `<form id="f"><label>Email <input type="email" name="e" required></label><label>Password <input type="${b ? 'text' : 'password'}" name="p" autocomplete="new-password" required></label><button>Create account</button></form><p id="o" role="status"></p>${home}`, once(`o.textContent='Account ready.'`));
    case '/enter-dead': return page('Find a workspace', `<${b ? 'div' : 'form'} id="f"><label>Workspace name <input name="w" id="w"></label><button id="g" type="${b ? 'button' : 'submit'}">Continue</button></${b ? 'div' : 'form'}><p id="o" role="status"></p>${home}`, `const go=e=>{e&&e.preventDefault();o.textContent=w.value?'Opening '+w.value:'Type a name first.'};${b ? 'g.onclick=go' : 'f.onsubmit=go'}`);
    case '/never-enabled': return page('Your profile', `<form id="f"><label>Full name <input name="n" id="n"></label><label>Phone <input name="p" id="p"></label><button id="g" disabled>Continue</button></form><p id="o" role="status"></p>${home}`, `n.${b ? 'onchange' : 'oninput'}=p.oninput=()=>{g.disabled=!(n.value&&${b ? 'p.value&&p.dataset.touched' : 'p.value'})};f.onsubmit=e=>{e.preventDefault();o.textContent='Profile kept.'}`);
    case '/phone-menu-gone': return page('Projects', `<nav class="n"><a href="/">Home</a> <a href="/refuses-names">People</a> <a href="/float-money">Billing</a></nav>${b ? '' : '<details class="m"><summary>Menu</summary><a href="/">Home</a> <a href="/refuses-names">People</a> <a href="/float-money">Billing</a></details>'}<p>Two projects are active.</p>`, '', { css: '.m{display:none}summary{min-height:44px;line-height:44px}@media(max-width:600px){.n{display:none}.m{display:block}}' });
    case '/hover-only': return page('Files', `<div class="r" tabindex="-1"><span>Quarterly report</span> <button class="x" onclick="o.textContent='Renamed.'">Rename</button></div><p id="o" role="status"></p>${home}`, '', { css: b ? '.x{opacity:0}.r:hover .x{opacity:1}' : '' });
    case '/no-viewport': return page('Reports', `<p>Three reports are ready to read.</p>${home}`, '', b ? { view: '' } : {});
    case '/zoom-locked': return page('Notes', `<p>Four notes from this week.</p>${home}`, '', b ? { view: '<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no">' } : {});
    case '/dialog-too-tall': return page('Plan', `<button id="g">Change plan</button><p id="o" role="status">You are on Free.</p>${home}<div id="d" role="dialog" aria-modal="true" aria-label="Change plan" hidden><p>Team adds seats and history.</p><div style="height:900px"></div><button id="k">Confirm plan</button> <button id="c">Close</button></div>`, `g.onclick=()=>{d.hidden=false};c.onclick=()=>{d.hidden=true};k.onclick=()=>{d.hidden=true;o.textContent='You are on Team.'}`, { css: `#d:not([hidden]){position:fixed;inset:0;background:#fff;padding:20px;${b ? 'overflow:hidden' : 'overflow:auto'}}` });
    case '/bar-covers-submit': return page('Address', `<form id="f"><label>Street <input name="s"></label><div style="height:700px"></div><button>Save address</button></form><p id="o" role="status"></p>${home}<div class="b">3 days left in your trial</div>`, once(`o.textContent='Address kept.'`), { css: `.b{position:fixed;left:0;right:0;bottom:0;height:${b ? '190px' : '48px'};background:#eee}${b ? '' : 'body{padding-bottom:80px}'}` });
    case '/menu-cut-off': return page('Table', `<div class="t"><button id="g" aria-expanded="false">Row actions</button><div id="m" hidden><button onclick="o.textContent='Copied.'">Duplicate row</button><br><button onclick="o.textContent='Moved.'">Move row</button></div></div><p id="o" role="status"></p>${home}`, `g.onclick=()=>{m.hidden=!m.hidden;g.ariaExpanded=String(!m.hidden)}`, { css: `.t{position:relative;height:60px;${b ? 'overflow:hidden' : ''}}#m{position:absolute;top:58px;left:0;background:#fff;z-index:2}${b ? '' : '.t:has(#m:not([hidden])){margin-bottom:110px}'}` });
    case '/refuses-names': case '/refuses-plus-address': {
      const plus = path === '/refuses-plus-address';
      return page(plus ? 'Newsletter' : 'Add a person', `<form id="f"><label>${plus ? 'Email' : 'Full name'} <input name="n" ${plus ? 'inputmode="email"' : ''} required></label><button>Add</button></form><p id="o" role="status"></p>${home}`,
        once(b ? `o.textContent=/^[A-Za-z0-9 ${plus ? '@.' : ''}]+$/.test(f.n.value)?'Added to the list.':'Invalid ${plus ? 'email' : 'name'}.'` : `o.textContent='Added to the list.'`));
    }
    case '/escaped-twice': return page('Team', `<p>Research ${b ? '&amp;amp;' : '&amp;'} Development has 4 people.</p>${home}`);
    case '/date-shifts': return page('Book a room', `<form id="f"><label>Day <input type="date" name="d" required></label><button>Book</button></form><p id="o" role="status"></p>${home}`, once(`o.textContent='Booked for '+new Date(f.d.value${b ? '' : `+'T12:00'`}).toLocaleDateString('en-US',{month:'long',day:'numeric',year:'numeric'})`));
    case '/float-money': return page('Billing', `<p id="o"></p>${home}`, b ? `o.textContent='Total: $'+(0.1+0.2+30)*1.1` : `o.textContent='Total: $33.33'`);
    case '/brief-message': return page('Settings', `<button id="g">Rotate key</button><p id="o" role="status"></p>${home}`, `let t;g.onclick=()=>{o.textContent='Copy your new key now. It is shown once.';clearTimeout(t);t=setTimeout(()=>o.textContent='',${b ? 500 : 60000})}`);
    case '/request-storm': case '/poll-storm': return page('Activity', `<p id="o">Nothing new since this morning.</p>${home}`, b ? (path === '/poll-storm' ? `setInterval(()=>fetch('/api/feed?t='+Date.now()),120)` : `const go=()=>fetch('/api/feed').then(go);go()`) : `fetch('/api/feed')`);
    case '/reload-breaks': return page('Library', `<button id="g">Open guide</button><p id="o" role="status"></p>${home}`, `g.onclick=()=>{history.pushState({},'','${b ? '/library/guide' : '/reload-breaks?open=guide'}');document.querySelector('h1').textContent='Guide';o.textContent='How to begin.';g.remove()};addEventListener('popstate',()=>location.reload());${b ? '' : `if(location.search)g.click()`}`);
    case '/tab-lost-on-reload': return page('Account', `<button id="g">Security</button><p id="o" role="status">Your details.</p>${home}`, `const s=()=>{o.textContent='Your sign in methods.';document.querySelector('h1').textContent='Security';g.remove()};g.onclick=()=>{history.pushState({},'','?tab=security');s()};addEventListener('popstate',()=>location.reload());${b ? '' : `if(location.search)s()`}`);
    case '/scroll-stuck': return page('Gallery', `<button id="g">Preview</button><div id="d" role="dialog" aria-modal="true" aria-label="Preview" hidden><button id="c">Close</button></div><div style="height:1800px">Pictures from the spring.</div>${home}`, `g.onclick=()=>{d.hidden=false;document.body.style.overflow='hidden'};c.onclick=()=>{d.hidden=true;${b ? '' : `document.body.style.overflow=''`}}`, { css: '#d:not([hidden]){position:fixed;inset:0;background:#fff;padding:20px}' });
    case '/dark-unreadable': return page('Digest', `<p>Your weekly digest is ready to read.</p>${home}`, '', { css: `@media(prefers-color-scheme:dark){body{background:#111;color:${b ? '#1c1c1c' : '#eee'}}a{color:#9cf}}` });
    case '/wrong-label': return page('Contact', `<form id="f"><label for="a">First name</label><input id="a" name="a"><label for="${b ? 'a' : 'z'}">Last name</label><input id="z" name="z"><button>Keep</button></form><p id="o" role="status"></p>${home}`, once(`o.textContent='Kept.'`));
    case '/radio-label-swapped': return page('Delivery', `<form id="f"><input type="radio" name="d" id="s"><label for="${b ? 'x' : 's'}" style="display:inline">Standard</label><br><input type="radio" name="d" id="x"><label for="${b ? 's' : 'x'}" style="display:inline">Express</label><br><button>Choose</button></form><p id="o" role="status"></p>${home}`, once(`o.textContent='Chosen.'`));
    case '/both-messages': return page('Nickname', `<form id="f"><label>Nickname <input name="n"></label><button>Keep nickname</button></form><p id="x" role="alert"></p><p id="o" role="status"></p>${home}`, once(`if(!f.n.value){x.textContent='Could not save: type a nickname.';return}${b ? '' : `x.textContent='';`}o.textContent='Nickname saved.'`));
    case '/wiped-by-validation': return page('Apply', `<form id="f" novalidate><label>Full name <input name="n"></label><label>Phone <input name="p"></label><label>Website <input name="w"></label><button>Apply</button></form><p id="o" role="alert"></p>${home}`, once(`if(!/^https:/.test(f.w.value)){o.textContent='Website must begin with https.';${b ? 'f.reset()' : ''};return}o.textContent='Application kept.'`));
    case '/paste-blocked': return page('Confirm email', `<form id="f"><label>Email <input name="e" type="email" ${b ? 'onpaste="return false"' : ''}></label><button>Confirm</button></form><p id="o" role="status"></p>${home}`, once(`o.textContent='Confirmed.'`));
    default: return undefined;
  }
}

export interface HardApp { readonly url: string; close(): Promise<void> }
export async function startHardApp(planted: readonly Hard[], pages: readonly Hard[] = [...SEEN, ...SEALED]): Promise<HardApp> {
  const bad = (d: Hard) => planted.includes(d);
  const server: Server = createServer((q, r) => {
    const u = new URL(q.url ?? '/', 'http://x'); const json = (code: number, body: unknown) => { r.writeHead(code, { 'content-type': 'application/json' }); r.end(JSON.stringify(body)); };
    if (u.pathname.startsWith('/api/')) {
      let body = ''; q.on('data', (c: Buffer) => { body += c.toString(); }); q.on('end', () => {
        const on = u.searchParams.get('on') as Hard;
        if (u.pathname === '/api/verify') { const code = (JSON.parse(body || '{}') as { code?: string }).code; json(code === '482913' || (on === 'code-unchecked' && bad(on)) ? 200 : 422, {}); }
        else if (u.pathname === '/api/challenge') json(200, bad('code-in-response') ? { sent: true, debugCode: '482913' } : { sent: true });
        else if (u.pathname === '/api/login') json(401, { reason: 'credentials' });
        else if (u.pathname === '/api/reset') json(429, {});
        else setTimeout(() => json(200, []), 15);
      });
      return;
    }
    const html = render(u.pathname, bad, pages);
    r.writeHead(html ? 200 : 404, { 'content-type': 'text/html' }); r.end(html ?? page('Not found', home));
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, close: () => new Promise((ok) => { server.closeAllConnections(); server.close(() => ok()); }) };
}
