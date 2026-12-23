// The parts of the native inspection that read something real: a screen as
// XCUITest writes it, a PNG, and a backend over a socket.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { deflateSync } from 'node:zlib';
import { openBackend } from '../src/ui-native/backend.ts';
import { electronScreen, type Placing } from '../src/ui-native/electron.ts';
import { legible } from '../src/ui-native/judge.ts';
import { changed, contrast, decodePng } from '../src/ui-native/pixels.ts';
import { leaveAlone } from '../src/ui-native/safe.ts';
import { controls, fields, fromIOS, key, words } from '../src/ui-native/tree.ts';

const el = (kind: string, attrs: string, inner = '') => `<XCUIElementType${kind} type="XCUIElementType${kind}" enabled="true" visible="true" ${attrs}>${inner}</XCUIElementType${kind}>`;
const at = (x: number, y: number, w: number, h: number) => `x="${x}" y="${y}" width="${w}" height="${h}"`;
const app = (inner: string) => `<?xml version="1.0"?><AppiumAUT>${el('Application', `name="Notes" label="Notes" ${at(0, 0, 402, 874)}`, inner)}</AppiumAUT>`;

test('a screen XCUITest wrote is read the way a person meets it', () => {
  const s = fromIOS(app(el('Window', at(0, 0, 402, 874),
    el('NavigationBar', `name="New note" ${at(0, 50, 402, 50)}`, el('Button', `name="BackButton" label="Your notes" ${at(8, 55, 44, 44)}`) + el('StaticText', `label="New note" name="New note" ${at(150, 60, 90, 20)}`))
    + el('TextField', `value="Title" name="Title" label="" placeholderValue="Title" ${at(16, 120, 370, 40)}`)
    + el('SecureTextField', `value="\u2022\u2022\u2022" name="Password" label="Password" ${at(16, 170, 370, 40)}`)
    + el('Switch', `value="0" name="Starred" label="Starred" ${at(16, 220, 370, 40)}`, el('Switch', `value="0" ${at(320, 225, 60, 30)}`))
    + el('Image', `label="Gear" name="gear" traits="Button, Image" ${at(16, 300, 40, 40)}`)
    + el('Button', `name="save_btn" label="" ${at(16, 350, 40, 40)}`))
    + el('Window', at(0, 500, 402, 374), el('Keyboard', at(0, 500, 402, 374), el('Key', `label="q" ${at(0, 500, 30, 30)}`)) + el('Button', `label="Emoji" ${at(0, 840, 30, 30)}`))));
  assert.equal(s.title, 'New note'); assert.equal(s.window.width, 402);
  assert.deepEqual(controls(s).map((c) => `${c.role} ${c.name}`), ['button Your notes', 'switch Starred', 'button Gear', 'button save_btn']);
  assert.deepEqual(controls(s).find((c) => c.role === 'switch')!.node.bounds, { x: 320, y: 225, width: 60, height: 30 }, 'a switch is pressed on its knob');
  assert.equal(controls(s).at(-1)!.node.onlyIdentifier, true);
  assert.deepEqual(fields(s).map((f) => [f.name, f.node.value, f.node.secret === true]), [['Title', '', false], ['Password', '\u2022\u2022\u2022', true]]);
  assert.ok(!words(s).includes('Emoji'));
});

test('a screen stays the same place when its numbers, ticks and values change', () => {
  const screen = (n: number, on: string, typed: string, more = '') => fromIOS(app(el('Window', at(0, 0, 402, 874), el('Button', `label="Orders ${n}" ${at(0, 100, 90, 40)}`) + el('Switch', `label="On" value="${on}" ${at(0, 150, 90, 40)}`) + el('TextField', `label="Name" value="${typed}" ${at(0, 200, 90, 40)}`) + more)));
  assert.equal(key(screen(17, '0', '')), key(screen(18, '1', 'Marlow')));
  assert.notEqual(key(screen(17, '0', '')), key(screen(17, '0', '', el('Button', `label="Archive" ${at(0, 250, 90, 40)}`))));
});

/** png writes a picture with each line filtered in a different way. */
function png(width: number, height: number, at: (x: number, y: number) => readonly [number, number, number], alpha: boolean): Buffer {
  const n = alpha ? 4 : 3; const rows: Buffer[] = []; let up = Buffer.alloc(width * n);
  for (let y = 0; y < height; y++) {
    const line = Buffer.alloc(width * n); for (let x = 0; x < width; x++) line.set([...at(x, y), 255].slice(0, n), x * n);
    const f = y % 5; const out = Buffer.alloc(width * n + 1); out[0] = f;
    for (let i = 0; i < line.length; i++) {
      const a = i >= n ? line[i - n]! : 0; const b = up[i]!; const c = i >= n ? up[i - n]! : 0; const p = a + b - c; const [pa, pb, pc] = [Math.abs(p - a), Math.abs(p - b), Math.abs(p - c)];
      out[i + 1] = line[i]! - [0, a, b, (a + b) >> 1, pa <= pb && pa <= pc ? a : pb <= pc ? b : c][f]!;
    }
    rows.push(out); up = line;
  }
  const chunk = (name: string, d: Buffer) => { const b = Buffer.alloc(12 + d.length); b.writeUInt32BE(d.length, 0); b.write(name, 4, 'latin1'); d.copy(b, 8); return b; };
  const head = Buffer.alloc(13); head.writeUInt32BE(width, 0); head.writeUInt32BE(height, 4); head[8] = 8; head[9] = alpha ? 6 : 2;
  return Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 13, 10, 26, 10]), chunk('IHDR', head), chunk('IDAT', deflateSync(Buffer.concat(rows))), chunk('IEND', Buffer.alloc(0))]);
}

test('a picture is read back exactly, whichever way its lines were written', () => {
  const colour = (x: number, y: number) => [(x * 37 + y * 11) % 256, (x * y) % 256, (255 - x * 5) % 256] as const;
  for (const alpha of [false, true]) {
    const p = decodePng(png(23, 17, colour, alpha));
    for (let y = 0; y < 17; y++) for (let x = 0; x < 23; x++) assert.deepEqual([...p.rgba.subarray((y * 23 + x) * 4, (y * 23 + x) * 4 + 3)], [...colour(x, y)]);
  }
  assert.throws(() => decodePng(Buffer.from('not a picture, and long enough to be asked')), /not a PNG/);
});

test('contrast tells words that can be seen from words that cannot', () => {
  const window = { x: 0, y: 0, width: 50, height: 25 }; const rect = { x: 5, y: 5, width: 40, height: 15 };
  const pic = (ink: number, paper: number) => decodePng(png(100, 50, (x, y) => (x > 20 && x < 70 && y > 15 && y < 35 && x % 4 === 0 ? [ink, ink, ink] : [paper, paper, paper]), true));
  assert.ok(contrast(pic(0, 255), rect, window)! > 20); assert.ok(contrast(pic(20, 24), rect, window)! < 1.1); const grey = contrast(pic(150, 255), rect, window)!; assert.ok(grey > 2.5 && grey < 3.2, String(grey));
  assert.equal(contrast(pic(0, 255), rect, { ...window, height: 90 }), undefined, 'a picture of another shape is of another window');
  assert.equal(changed(pic(0, 255), pic(0, 255), window, 0), 0); assert.ok(changed(pic(0, 255), pic(255, 255), window, 0) > 0.04); assert.equal(changed(pic(0, 255), pic(255, 255), window, 20), 0, 'what the device draws itself is not looked at');
});

test('text under a bar or a sheet is not judged by what shows through', () => {
  const bar = el('TabBar', at(0, 780, 402, 94), el('Button', `label="Home" ${at(10, 790, 60, 40)}`)); const line = (y: number) => el('StaticText', `label="Row at ${y}" ${at(16, y, 200, 20)}`);
  assert.deepEqual(legible(fromIOS(app(line(200) + line(790) + bar))).map((n) => n.name), ['Row at 200', 'Home']);
  assert.deepEqual(legible(fromIOS(app(line(200) + el('Alert', `label="Sure?" ${at(60, 300, 280, 200)}`)))), []);
});

test('what an Electron window says is joined with where it is', () => {
  const node = (nodeId: string, backendDOMNodeId: number, role: string, name: string, childIds: string[] = [], properties: { name: string; value: { value: unknown } }[] = []) => ({ nodeId, backendDOMNodeId, role: { value: role }, name: { value: name }, childIds, properties });
  const p = (y: number, more: Partial<Placing> = {}): Placing => ({ bounds: { x: 10, y, width: 100, height: 30 }, secret: false, scrolls: false, choice: false, ...more });
  const root = electronScreen([node('1', 1, 'RootWebArea', 'Notes', ['2', '3', '4', '5', '6', '7']), node('2', 2, 'button', 'Star', [], [{ name: 'pressed', value: { value: 'true' } }]), node('3', 3, 'textbox', 'Password'), node('4', 4, 'combobox', 'Colour'), node('5', 5, 'button', 'Far'), node('6', 6, 'alert', ''), node('7', 7, 'row', 'Seq 1')],
    new Map([[2, p(10)], [3, p(50, { secret: true })], [4, p(90, { choice: true })], [5, p(900)], [6, p(120)], [7, p(150)]]), { x: 0, y: 0, width: 800, height: 600 });
  const s = { root, title: 'Notes', window: { x: 0, y: 0, width: 800, height: 600 } };
  assert.deepEqual(controls(s).map((c) => c.name), ['Star'], 'a list the system draws, a row to read and what is outside are not pressed, and a live region is not a dialog');
  assert.match(controls(s)[0]!.node.value!, /pressed true/); assert.deepEqual(fields(s).map((f) => [f.name, f.node.secret]), [['Password', true]]);
});

test('the stand in passes everything on, counts it, and fails when told to', async (t) => {
  const asked: string[] = [];
  const real = createServer((req, res) => { let b = ''; req.on('data', (d) => { b += d; }); req.on('end', () => { asked.push(`${req.method} ${req.url} ${req.headers.host} ${b}`); if (req.url === '/go') { res.writeHead(302, { location: `http://${req.headers.host}/there` }).end(); return; } res.writeHead(201, { 'x-kept': 'yes' }).end(`got ${b}`); }); });
  await new Promise<void>((r) => real.listen(0, '127.0.0.1', r)); const host = `127.0.0.1:${(real.address() as AddressInfo).port}`;
  const b = (await openBackend(`http://${host}/base/`))!; t.after(async () => { await b.close(); real.close(); });
  const post = (body: string) => fetch(`${b.url}/things`, { method: 'POST', body });
  const r = await post('one'); assert.equal(r.status, 201); assert.equal(r.headers.get('x-kept'), 'yes'); assert.equal(await r.text(), 'got one');
  assert.deepEqual(asked, [`POST /base/things ${host} one`]);
  await post('one'); await post('two'); const c = b.calls(); assert.equal(c[0]!.body, c[1]!.body); assert.notEqual(c[0]!.body, c[2]!.body); assert.equal(c[0]!.status, 201);
  const hop = await fetch(new URL('/go', b.url), { redirect: 'manual' }); assert.equal(hop.headers.get('location'), new URL('/there', b.url).href);
  const before = asked.length; b.mode('error'); assert.equal((await post('x')).status, 500); b.mode('cut'); await assert.rejects(post('x')); assert.equal(asked.length, before, 'a failure never reaches the environment'); assert.equal(b.calls().at(-1)!.status, 0);
  b.mode('held'); let came = false; const late = post('y').then((r) => { came = true; return r.status; }); await new Promise((ok) => setTimeout(ok, 200)); assert.equal(b.waiting(), 1); assert.equal(came, false); assert.equal(asked.length, before + 1, 'it was asked at once'); b.mode('pass'); assert.equal(await late, 201); await new Promise((ok) => setTimeout(ok, 50)); assert.equal(b.waiting(), 0);
  assert.equal(await openBackend('https://example.test'), undefined);
});

test('names are left alone for what they do and not for a word they hold', () => {
  for (const n of ['Delete', 'Remove photo', 'Sign out', 'Log out everywhere', 'Pay now', 'Buy for $4', 'Place order', 'Publish', 'Post', 'Post comment', 'Reset all', 'Subscribe', 'Transfer', 'Transfer to savings']) assert.ok(leaveAlone(n), n);
  for (const n of ['Posts', 'Payments', 'Orders', 'Sign in', 'Save', 'Send', 'Published', 'Publisher', 'Resetting tips', 'Transfers', 'transfer.posted']) assert.equal(leaveAlone(n), undefined, n);
});
