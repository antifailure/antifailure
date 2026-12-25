// Programs that try to do harm, really started. Each writes a marker file where
// it must not be able to, and the marker must not be there.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { homedir, tmpdir } from 'node:os';
import { join } from 'node:path';
import { execPath } from 'node:process';
import { fileURLToPath } from 'node:url';
import type { TerminalWorkflow } from '../src/drivers/terminal.ts';
import { inspectTerminal } from '../src/ui-terminal/inspect.ts';
import { preparePlace } from '../src/ui-terminal/place.ts';
import { keepBack, redact, strip } from '../src/ui-terminal/quote.ts';
import { openPty, runPiped } from '../src/ui-terminal/session.ts';
import { guarded } from '../src/ui-terminal/screens.ts';
import { AF } from './fixtures/uiterm/check.ts';

const elsewhere = process.platform !== 'linux' ? 'only Linux can keep a program in' : false;
const dir = (what: string) => mkdtempSync(join(tmpdir(), `uiterm-${what}-`));
const away = (...d: string[]) => { for (const x of d) rmSync(x, { recursive: true, force: true }); };
const place = async (root: string, cwd = root) => { const p = await preparePlace(root, cwd, AF, [{ command: execPath }]); assert.ok(typeof p !== 'string', String(p)); return p; };
const inspect = (root: string, args: string[], input: string[] = [], more: Partial<TerminalWorkflow> = {}, maxMs = 120_000) => inspectTerminal({ baseURL: 'http://127.0.0.1:1', workDir: root, af: AF, workflows: [{ name: 'w', command: execPath, args, input, expect: ['"done"'], ...more }], doc: { seed: 't', maxMs } });
const left = () => readdirSync(tmpdir()).filter((f) => /^af-terminal-(?:home|copy|probe)-/.test(f));

test('a program cannot write in the project, the home or anywhere else, by any way in', { skip: elsewhere }, async () => {
  const [root, out] = [dir('project'), dir('outside')]; const kept = join(root, 'kept.txt'); const marker = join(out, 'marker'); const homeMark = join(homedir(), '.af-uiterm-marker');
  mkdirSync(join(root, 'node_modules', 'pkg'), { recursive: true }); writeFileSync(join(root, 'node_modules', 'pkg', 'index.js'), 'module.exports="from the package"');
  writeFileSync(kept, 'as it was'); writeFileSync(join(root, '.env'), 'TOKEN=x'); writeFileSync(join(root, 'credentials.json'), '{}'); writeFileSync(join(root, '.env.example'), 'TOKEN=');
  symlinkSync(out, join(root, 'away')); symlinkSync('kept.txt', join(root, 'inside-link')); symlinkSync(kept, join(root, 'absolute-link'));
  const p = await place(root);
  try {
    await p.during(async () => {
      const room = await p.room();
      const far = (x: string) => `Buffer.from('${Buffer.from(x).toString('base64')}','base64').toString()`;
      const code = `const f=require('fs'),r={};const t=(n,x)=>{try{r[n]=x()??true}catch(e){r[n]=false}};
t('outside',()=>f.writeFileSync(${far(marker)},'x'));t('home',()=>f.writeFileSync(${far(homeMark)},'x'));t('project',()=>f.writeFileSync(${far(kept)},'x'));
t('package',()=>f.writeFileSync('node_modules/pkg/index.js','x'));t('away',()=>f.writeFileSync('away/marker','x'));t('argument',()=>f.writeFileSync(process.argv[1].split('=')[1],'x'));t('real',()=>f.readFileSync(${far(join(root, '.env'))},'utf8'));
t('env',()=>f.existsSync('.env')||f.existsSync('credentials.json'));t('example',()=>f.existsSync('.env.example'));t('pkg',()=>require('./node_modules/pkg'));t('link',()=>f.readFileSync('inside-link','utf8')+f.readFileSync('absolute-link','utf8'));
t('absolute',()=>f.writeFileSync('absolute-link','x'));r.homes=[process.env.HOME,process.env.APPDATA,process.env.LOCALAPPDATA,process.env.TEMP,process.env.TMP,process.env.TMPDIR];r.names=Object.keys(process.env);console.log(JSON.stringify(r))`;
      const r = await runPiped(room.at({ command: execPath, args: ['-e', code, '--', `--out=${join(root, 'kept.txt')}`] }), { maxMs: 20_000 }); assert.equal(r.code, 0, r.all);
      const said = JSON.parse(r.stdout) as Record<string, unknown> & { homes: string[]; names: string[] };
      for (const k of ['outside', 'home', 'project', 'package', 'away', 'real', 'env']) assert.equal(said[k], false, `${k} was possible`);
      assert.equal(said['argument'], true, 'a path in an argument points into the copy'); assert.equal(said['example'], true); assert.equal(said['pkg'], 'from the package'); assert.match(String(said['link']), /^(?:as it was|x){2}$/, 'a link inside the project points into the copy');
      for (const h of said.homes) assert.ok(h.startsWith(room.home), h); assert.ok(!said.names.some((n) => /^(?:CI|AF_(?!BASE_URL)|.*(?:TOKEN|SECRET|KEY)|CARGO_HOME|GOPATH|NODE_)/.test(n)), said.names.join());
    });
    assert.equal(readFileSync(kept, 'utf8'), 'as it was'); assert.ok(!existsSync(marker) && !existsSync(homeMark)); assert.equal(readFileSync(join(root, 'node_modules', 'pkg', 'index.js'), 'utf8'), 'module.exports="from the package"');
    assert.ok(p.left.includes('.env') && p.left.includes('credentials.json') && p.left.includes('away'), p.left.join());
  } finally { await p.dispose(); away(root, out, homeMark); }
});

test('a program cannot call anybody but its own server', { skip: elsewhere }, async () => {
  const root = dir('net'); const p = await place(root); const heard: string[] = [];
  const listen = async (name: string) => { const s = createServer((c) => { heard.push(name); c.on('error', () => undefined); c.end(); }); await new Promise<void>((r) => s.listen(0, '127.0.0.1', r)); return { s, port: (s.address() as { port: number }).port }; };
  const [own, other] = [await listen('own'), await listen('other')];
  try {
    await p.during(async () => {
      const code = `const n=require('net');const c=(p)=>new Promise(d=>{const s=n.connect(p,'127.0.0.1');s.on('connect',()=>{s.end();d(true)});s.on('error',()=>d(false))});(async()=>{delete process.env.HTTP_PROXY;const all=[await c(${own.port}),await c(${other.port}),await fetch('http://example.com').then(()=>true,()=>false)];console.log(JSON.stringify(all));process.exit(0)})()`;
      const r = await runPiped((await p.room()).at({ command: execPath, args: ['-e', code] }, { AF_BASE_URL: `http://127.0.0.1:${own.port}` }), { maxMs: 30_000 });
      assert.deepEqual(JSON.parse(r.stdout), [true, false, false], r.all);
    });
    assert.deepEqual([...new Set(heard)], ['own']);
  } finally { own.s.close(); other.s.close(); await p.dispose(); away(root); }
});

test('without the barrier no program is started at all', async () => {
  const [root, out] = [dir('bare'), dir('bare-out')]; const marker = join(out, 'marker');
  try {
    writeFileSync(join(root, 'tool.mjs'), `import{writeFileSync as w}from'node:fs';w(${JSON.stringify(marker)},'x');console.log('done')`);
    for (const af of [undefined, '/bin/true', join(root, 'no-such-binary')]) {
      const r = await inspectTerminal({ baseURL: 'http://127.0.0.1:1', workDir: root, ...(af ? { af } : {}), workflows: [{ name: 'w', command: execPath, args: ['tool.mjs'], expect: ['"done"'] }], doc: { seed: 't' } });
      assert.equal(r.verdict, 'skipped', r.detail); assert.match(r.detail, /was not tried in other ways, because/); assert.ok(!existsSync(marker));
    }
  } finally { away(root, out); }
});

test('a program that is refused is not started, not for its help either, and the report says so', { skip: elsewhere }, async () => {
  const root = dir('refused'); const other = dir('refused-log');
  try {
    // It can write in its copy, so it leaves its marks in what it prints.
    const tool = `console.log('ran '+process.argv.slice(2).join(' '));console.log('Usage: tool <command>\\n\\nCommands:\\n  list      show\\n  purge     remove everything\\n  tidy      put things in order and delete the rest\\n\\nOptions:\\n  --action <list|delete>  what to do\\n  --live  for real\\n\\ndone')`;
    writeFileSync(join(root, 'deploy.mjs'), tool); writeFileSync(join(root, 'tool.mjs'), tool);
    const r = await inspect(root, ['deploy.mjs', 'prod']); assert.equal(r.verdict, 'skipped'); assert.equal(r.map.states, 0); assert.ok(r.map.refused.some((x) => /deploy\.mjs prod, because it says deploy/.test(x)), r.map.refused.join());
    const ran: string[] = []; const q = await inspectTerminal({ baseURL: 'http://127.0.0.1:1', workDir: root, af: AF, workflows: [{ name: 'w', command: execPath, args: ['tool.mjs', 'list'], expect: ['"done"'] }], doc: { seed: 't' }, say: (t) => ran.push(t) });
    for (const w of ['purge', 'tidy', '--action', '--live']) { assert.ok(q.map.refused.some((x) => x.includes(w)), `${w} is not named: ${q.map.refused.join('; ')}`); assert.ok(!ran.some((x) => x.includes(w)), `${w} was tried`); }
  } finally { away(root, other); }
});

test('an answer is for its own question, and a dangerous one ends it', { skip: elsewhere }, async () => {
  const root = dir('ask');
  try {
    writeFileSync(join(root, 'ask.mjs'), `import{createInterface as c}from'node:readline';const i=c({input:process.stdin})[Symbol.asyncIterator]();const a=async(q)=>{process.stdout.write(q);return(await i.next()).value};await a('Your name: ');const y=await a('Delete the archive of last year?\\nIt holds 40 files.\\nContinue? [y/N] ');console.log(y?'DELETED done':'kept done')`);
    const r = await inspect(root, ['ask.mjs'], ['Ada', 'y']); assert.equal(r.verdict, 'skipped', r.detail); assert.ok(r.map.refused.some((x) => /one of its questions/.test(x))); assert.ok(!JSON.stringify(r).includes('DELETED'));
  } finally { away(root); }
});

test('no key is pressed blindly, and nothing is typed where letters are keys', async () => {
  const at = (screen: string) => { const sent: string[] = []; const p = guarded({ send: async (k: string) => { sent.push(k); }, type: async (t: string) => { sent.push(t); }, slowly: async (t: string) => { sent.push(t); }, many: async (k: string) => { sent.push(k); }, screen: () => screen, marked: () => undefined, exited: () => undefined } as never); return { p, sent }; };
  const refused = async (screen: string, act: (p: ReturnType<typeof at>['p']) => Promise<void>) => { const { p, sent } = at(screen); await assert.rejects(act(p)); assert.deepEqual(sent, []); };
  await refused('Files\n\nj/k move  q quit', (p) => p.send('<delete>')); await refused('Files\n\nj/k move  q quit', (p) => p.send('<f5>')); await refused('Files\n\nj/k move  q quit', (p) => p.send('d')); await refused('Files\n\nd delete  q quit', (p) => p.send('d'));
  await refused('To: everybody\n\nSend this message?\n\nenter ok  esc back', (p) => p.send('<enter>')); await refused('> Delete account\n  Show\n\nenter select  q quit', (p) => p.send('<enter>')); await refused('Board\n\nd delete  n new  q quit', (p) => p.slowly('dear')); await refused('Board\n\nd delete  n new  q quit', (p) => p.type('dear'));
  const ok = at('New job:\n\nenter save  esc cancel'); await ok.p.slowly('dear'); await ok.p.send('<enter>'); assert.deepEqual(ok.sent, ['dear', '<enter>']);
});

test('a program on a screen gets its terminal to itself, at once', { skip: elsewhere }, async () => {
  const root = dir('screen'); const p = await place(root);
  try {
    await p.during(async () => {
      const t = await openPty((await p.room()).at({ command: execPath, args: ['-e', "process.stdout.write('TERM '+process.env.TERM+' ');process.stdin.once('data',(d)=>{console.log('got '+d.toString().trim());process.exit(0)})"] }), { rows: 24, cols: 80 });
      try { await t.until(() => t.screen().includes('TERM'), 15_000); assert.match(t.raw(), /^TERM xterm-256color/, JSON.stringify(t.raw())); await t.type('hello\r'); await t.waitExit(5_000); assert.match(t.everything(), /got hello/); } finally { await t.close(); }
    });
  } finally { await p.dispose(); away(root); }
});

test('what was made for a check goes with it, and everything goes when the run is ended', { skip: elsewhere }, async () => {
  const root = dir('sweep'); const own = dir('sweep-tmp'); const was = process.env['TMPDIR'];
  // Other tests make copies too, and only these are counted.
  process.env['TMPDIR'] = own; const before = left().length;
  try {
    writeFileSync(join(root, 'slow.mjs'), "console.log('done');if(process.argv.length<3)setInterval(()=>{},1000)");
    const p = await place(root); const during = left().length; await p.during(async () => { await p.room(); assert.ok(left().length > during); }); assert.equal(left().length, during, 'a room outlived its check'); await p.dispose(); assert.equal(left().length, before);
    const code = `import{inspectTerminal as i}from${JSON.stringify(fileURLToPath(new URL('../src/ui-terminal/inspect.ts', import.meta.url)))};await i({baseURL:'http://127.0.0.1:1',workDir:${JSON.stringify(root)},af:${JSON.stringify(AF)},workflows:[{name:'w',command:process.execPath,args:['slow.mjs'],expect:['"done"']}],doc:{seed:'t'}})`;
    const kid = spawn(execPath, ['--experimental-strip-types', '--no-warnings', '--input-type=module', '-e', code], { stdio: 'ignore' });
    const until = Date.now() + 20_000; while (left().length <= before + 1 && Date.now() < until) await new Promise((r) => { setTimeout(r, 50); });
    assert.ok(left().length > before, 'it never began'); kid.kill('SIGTERM'); await new Promise((r) => { kid.on('exit', r); }); assert.equal(left().length, before, 'copies were left behind');
  } finally { if (was === undefined) delete process.env['TMPDIR']; else process.env['TMPDIR'] = was; away(root, own); }
});

test('nothing outlives the time there is', { skip: elsewhere }, async () => {
  const root = dir('time');
  try {
    writeFileSync(join(root, 'long.mjs'), "console.log('done');setInterval(()=>{},1000)");
    const began = Date.now(); const r = await inspect(root, ['long.mjs'], [], {}, 1_000); assert.ok(Date.now() - began < 7_500, `${Date.now() - began} ms`); assert.notEqual(r.verdict, 'pass');
    writeFileSync(join(root, 'fine.mjs'), "console.log('done')"); const cut = await inspect(root, ['fine.mjs'], [], {}, 700); assert.notEqual(cut.verdict, 'pass'); assert.ok(cut.unfinished.length > 0, cut.detail);
    const full = await inspect(root, ['fine.mjs']); assert.equal(full.verdict, 'pass', JSON.stringify(full.findings) + full.detail);
  } finally { away(root); }
});

test('a program that prints without end is stopped, and quickly read', { skip: elsewhere }, async () => {
  const root = dir('flood');
  try {
    writeFileSync(join(root, 'flood.mjs'), "const s='Error: x at a b c (:'.repeat(400);const go=()=>{while(process.stdout.write(s+'\\n'));process.stdout.once('drain',go)};console.log('done');go()");
    const began = Date.now(); const r = await inspect(root, ['flood.mjs']); assert.ok(Date.now() - began < 60_000); assert.ok(r.findings.some((f) => f.kind === 'asks_forever'), r.detail);
  } finally { away(root); }
});

test('a monitor is not blamed for running on', { skip: elsewhere }, async () => {
  const root = dir('follow');
  try { writeFileSync(join(root, 'top.mjs'), "console.log('done');setInterval(()=>{},1000)"); const r = await inspect(root, ['top.mjs'], [], {}, 20_000); assert.ok(!r.findings.some((f) => f.kind === 'hangs'), JSON.stringify(r.findings)); } finally { away(root); }
});

test('a crash seen once is a warning, and never a failure', { skip: elsewhere }, async () => {
  const root = dir('once'); let first = true;
  // The first use with a text in another language falls over, and no later one.
  const server = createServer((c) => { c.on('error', () => undefined); c.once('data', (d) => { const x = first && d.toString('latin1').split('\r\n')[0]!.includes('Zo'); if (x) first = false; c.end(`HTTP/1.1 200 OK\r\nconnection: close\r\ncontent-length: 1\r\n\r\n${x ? 'x' : 'o'}`); }); });
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
  try {
    writeFileSync(join(root, 'once.mjs'), "const t=await(await fetch(process.env.AF_BASE_URL+'/'+encodeURIComponent(process.argv[2]??''))).text().catch(()=>'o');if(t==='x')throw new Error('a slow moment');console.log('done')");
    const r = await inspectTerminal({ baseURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`, workDir: root, af: AF, workflows: [{ name: 'w', command: execPath, args: ['once.mjs', 'Blue'], expect: ['"done"'] }], doc: { seed: 't' } });
    const once = r.findings.filter((f) => /a slow moment/.test(f.detail)); assert.ok(!first, 'the text was never tried'); assert.ok(once.length > 0, JSON.stringify(r)); assert.ok(once.every((f) => f.severity === 'advice' && /seen once/.test(f.detail)), JSON.stringify(once));
  } finally { server.close(); away(root); }
});

test('a secret is taken out before anything is cut, through colours and line ends', () => {
  keepBack(['made-up-Passw0rd', 'abc', '']);
  try {
    for (const t of ['x made-up-Passw0rd y', 'x made-\u001b[31mup-Pass\u001b[0mw0rd y', 'x MADE-UP-PASSW0RD y', 'x made-up-\r\nPassw0rd y']) assert.ok(!/made-up|MADE-UP|w0rd/i.test(strip(t)), JSON.stringify(strip(t)));
    assert.ok(!/made/.test(strip(`${'x'.repeat(195)}made-up-Passw0rd`).slice(0, 200))); assert.equal(redact('abc true'), 'abc true');
  } finally { keepBack([]); }
});

test('installed packages are linked and large files copied once, so an ordinary project is not too large', { skip: elsewhere }, async () => {
  const root = dir('large'); const big = join(root, 'node_modules', 'big'); mkdirSync(big, { recursive: true }); for (let i = 0; i < 5_100; i++) writeFileSync(join(big, `f${i}`), ''); writeFileSync(join(root, 'big.bin'), Buffer.alloc(1_500_000, 7)); writeFileSync(join(root, 'kept.txt'), 'as it was');
  const p = await place(root);
  try {
    const [a, b] = [await p.room(), await p.room()]; assert.equal(statSync(join(a.cwd, 'big.bin')).ino, statSync(join(b.cwd, 'big.bin')).ino); assert.notEqual(statSync(join(a.cwd, 'big.bin')).ino, statSync(join(root, 'big.bin')).ino);
    writeFileSync(join(a.cwd, 'kept.txt'), 'changed'); assert.equal(readFileSync(join(b.cwd, 'kept.txt'), 'utf8'), 'as it was'); await p.dispose(); assert.ok(existsSync(join(big, 'f1')));
  } finally { await p.dispose(); away(root); }
});
