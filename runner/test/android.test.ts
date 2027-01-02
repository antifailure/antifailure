import assert from 'node:assert/strict';
import { test, type TestContext } from 'node:test';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { deflateRawSync } from 'node:zlib';
import { androidPlatform, defaultSdkRoot, disposableAndroidPlatform, sdkRoot, installApk, requireEmulator, scrollAreas, prepareAndroid } from '../src/drivers/android.ts';
import { apkPackage } from '../src/drivers/apk.ts';
import { Keeper } from '../src/drivers/keeper.ts';
import { fromAndroid } from '../src/drivers/axsource.ts';
import { walk } from '../src/drivers/ax.ts';
import { mobileSnapshot } from '../src/drivers/mobile.ts';
import { WebDriverSession as RealSession } from '../src/drivers/webdriver.ts';

test('reject phones, remote endpoints and mismatched packages before setup', async () => {
  const id = 'dev.antifailure.probe';
  const device = { serial: 'phone' };
  await assert.rejects(requireEmulator(device.serial), /emulator/);
  for (const server of ['ftp://localhost', 'https://remote.invalid', 'http://user@localhost']) {
    await assert.rejects(prepareAndroid({ id, server }, device));
    await assert.rejects(prepareAndroid({ id }, device, server));
  }
  await assert.rejects(prepareAndroid({ id, app: apk('dev.other') }, device), /differ/);
});

test('another package cannot supply Android controls or scroll targets', () => {
  const source = '<hierarchy><a package="other" text="Private" clickable="true" scrollable="true" bounds="[0,0][500,500]"/></hierarchy>';
  assert.deepEqual(scrollAreas(source, 'dev.probe'), []);
  assert.ok(!JSON.stringify(fromAndroid(source, 'dev.probe')).includes('Private'));
});

/** apk writes a file with a manifest in it that names a package, in either way
 *  the strings of one are written, packed or not. */
function apk(name: string, how: { utf16?: boolean; stored?: boolean; twice?: boolean; method?: number } = {}): string {
  const words = ['package', 'manifest', name];
  const encoded = words.map((word) => (how.utf16
    ? Buffer.concat([u16(word.length), Buffer.from(word, 'utf16le'), u16(0)])
    : Buffer.concat([Buffer.from([word.length, Buffer.byteLength(word)]), Buffer.from(word), Buffer.from([0])])));
  let at = 0;
  const offsets = encoded.map((one) => { const here = at; at += one.length; return u32(here); });
  const data = Buffer.concat(encoded);
  const pool = Buffer.concat([
    u16(1), u16(28), u32(28 + 12 + data.length), u32(3), u32(0), u32(how.utf16 ? 0 : 0x100), u32(40), u32(0),
    ...offsets, data,
  ]);
  const element = Buffer.concat([
    u16(0x102), u16(16), u32(56), u32(1), u32(0xffffffff),
    u32(0xffffffff), u32(1), u16(20), u16(20), u16(1), u16(0), u16(0), u16(0),
    u32(0xffffffff), u32(0), u32(2), u16(8), Buffer.from([0, 3]), u32(2),
  ]);
  const xml = Buffer.concat([u16(3), u16(8), u32(8 + pool.length + element.length), pool, element]);
  const packed = how.stored ? xml : deflateRawSync(xml);
  const file = Buffer.from('AndroidManifest.xml');
  const method = how.method ?? (how.stored ? 0 : 8);
  const local = Buffer.concat([
    u32(0x04034b50), u16(20), u16(0), u16(method), u32(0), u32(0), u32(packed.length), u32(xml.length),
    u16(file.length), u16(0), file, packed,
  ]);
  const one = Buffer.concat([
    u32(0x02014b50), u16(20), u16(20), u16(0), u16(method), u32(0), u32(0), u32(packed.length), u32(xml.length),
    u16(file.length), u16(0), u16(0), u16(0), u16(0), u32(0), u32(0), file,
  ]);
  const listed = how.twice ? Buffer.concat([one, one]) : one;
  const end = Buffer.concat([
    u32(0x06054b50), u16(0), u16(0), u16(1), u16(1), u32(listed.length), u32(local.length), u16(0),
  ]);
  const path = join(mkdtempSync(join(tmpdir(), 'af-apk-')), 'app.apk');
  writeFileSync(path, Buffer.concat([local, listed, end]));
  return path;
}
function u16(n: number): Buffer { const b = Buffer.alloc(2); b.writeUInt16LE(n); return b; }
function u32(n: number): Buffer { const b = Buffer.alloc(4); b.writeUInt32LE(n); return b; }

test('the name is read from an apk however it is written, and from nothing else', async () => {
  for (const how of [{}, { utf16: true }, { stored: true }, { utf16: true, stored: true }]) {
    assert.equal(await apkPackage(apk('com.example.ledger', how)), 'com.example.ledger', JSON.stringify(how));
  }
  await assert.rejects(apkPackage(apk('com.example.ledger', { twice: true })), /it has 2 files called AndroidManifest\.xml/);
  await assert.rejects(apkPackage(apk('com.example.ledger', { method: 14 })), /packed in a way Android does not use \(14\)/);
  await assert.rejects(apkPackage(apk("x'; rm -rf /")), /package name is not one Android accepts/);
  const junk = join(mkdtempSync(join(tmpdir(), 'af-apk-')), 'junk.apk');
  writeFileSync(junk, 'not a zip at all');
  await assert.rejects(apkPackage(junk), /could not be read as an apk/);
  // Cut anywhere, it is refused and never misread.
  const whole = readFileSync(apk('com.example.ledger'));
  for (let length = 0; length < whole.length; length += 1) {
    writeFileSync(junk, whole.subarray(0, length));
    await assert.rejects(apkPackage(junk), Error, `${length} of ${whole.length} bytes`);
  }
});
test('what is owed is paid when the runner is killed, newest first', async () => {
  const at = mkdtempSync(join(tmpdir(), 'af-keeper-'));
  const note = (word: string) => ({ name: word, run: [process.execPath, '-e',
    `require('fs').appendFileSync(${JSON.stringify(join(at, 'paid'))}, ${JSON.stringify(`${word}\n`)})`] });
  const script = join(at, 'runner.ts');
  writeFileSync(script, `
import { spawn } from 'node:child_process';
import { Keeper } from ${JSON.stringify(new URL('../src/drivers/keeper.ts', import.meta.url).href)};
const keeper = await Keeper.start();
const started = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { detached: true, stdio: 'ignore' });
await keeper.owe({ name: 'a process', end: started.pid });
await keeper.owe(${JSON.stringify(note('first'))});
await keeper.owe(${JSON.stringify(note('second'))});
process.stdout.write(started.pid + '\\n');
setInterval(() => {}, 1000);
`);
  const runner = spawn(process.execPath, ['--experimental-strip-types', '--no-warnings', script], { stdio: ['ignore', 'pipe', 'inherit'] });
  const [line] = await once(runner.stdout, 'data') as [Buffer];
  const pid = Number(String(line).trim());
  process.kill(pid, 0);
  runner.kill('SIGKILL');
  const alive = () => { try { process.kill(pid, 0); return true; } catch { return false; } };
  for (const until = Date.now() + 30_000; alive() && Date.now() < until;) await new Promise((r) => setTimeout(r, 100));
  assert.equal(alive(), false, 'a process the killed runner had started is still running');
  assert.equal(readFileSync(join(at, 'paid'), 'utf8'), 'second\nfirst\n');
});

test('a press sends a JSON object, because a current Appium refuses a POST without one', async () => {
  // Found on a real emulator: with Appium 4 every press was refused with "HTTP
  // request body must be a JSON object", so nothing on a phone could be tapped.
  const { createServer } = await import('node:http');
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      const refused = req.method === 'POST' && !body.startsWith('{');
      res.writeHead(refused ? 400 : 200, { 'content-type': 'application/json' }).end(JSON.stringify({
        value: refused
          ? { error: 'invalid argument', message: 'HTTP request body must be a JSON object' }
          : req.url === '/session' ? { sessionId: 'fixture' } : null,
      }));
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const { port } = server.address() as { port: number };
    const session = await RealSession.create({ serverURL: `http://127.0.0.1:${port}` }, {}, 5_000);
    await session.click('button');
    await session.clear('field');
  } finally {
    server.close();
  }
});

// What an API 36 emulator returned, from the runs that drove the probe on it.
function captured(name: 'launch' | 'typed' | 'list'): string {
  if (name === 'list') return '<hierarchy><list class="android.widget.ListView" scrollable="true" bounds="[0,0][1080,2400]"/></hierarchy>';
  const empty = name === 'launch';
  return `<hierarchy>
    <field class="android.widget.EditText" content-desc="Email" text="${empty ? 'Email' : 'Núñez'}" hint="Email" showing-hint="${empty}" enabled="true"/>
    <button class="android.widget.Button" text="SIGN IN" content-desc="Sign In" clickable="true" enabled="true"/>
    <row class="android.widget.LinearLayout" clickable="true" enabled="true">
      <label class="android.widget.TextView" text="Check Connection" enabled="true"/>
    </row>
  </hierarchy>`;
}

const seen = (source: string) => mobileSnapshot(fromAndroid(source), { url: 'android://probe', title: 'probe' });

test('an empty Android field that reports its hint as its text reads as empty', () => {
  assert.match(captured('launch'), /text="Email"[^>]*showing-hint="true"/, 'the capture no longer shows the case');
  assert.deepEqual(seen(captured('launch')).fields.map((f) => [f.name, f.filled]), [['Email', false]]);
  assert.deepEqual(seen(captured('typed')).fields.map((f) => [f.name, f.filled]), [['Email', true]]);
});

test('an Android field with only a hint keeps its name, and what is typed is never on the screen', () => {
  const bare = captured('typed').replace('content-desc="Email" ', '');
  assert.notEqual(bare, captured('typed'));
  const screen = seen(bare);
  assert.deepEqual(screen.fields.map((f) => [f.name, f.filled]), [['Email', true]]);
  assert.ok(!screen.text.includes('Núñez'), `typed words counted as the application's: ${screen.text}`);
});

test('an Android row that can be pressed is a button named by the words inside it', () => {
  // What a Compose or a React Native button is on a device.
  const screen = seen(captured('launch'));
  assert.ok(screen.controls.includes('Check Connection'), JSON.stringify(screen.controls));
});

test('a control inside a pressable row keeps its own name and is left out of the row', () => {
  const row = `<hierarchy><a class="android.view.ViewGroup" clickable="true" enabled="true">
    <b class="android.widget.TextView" text="Order 5" clickable="false" enabled="true"/>
    <c class="android.view.View" clickable="true" enabled="true"><d class="android.widget.TextView" text="Cancel" clickable="false" enabled="true"/></c>
    <e class="android.widget.ImageView" content-desc="More" clickable="true" enabled="true"/></a></hierarchy>`;
  assert.deepEqual(seen(row).controls, ['Order 5', 'Cancel', 'More']);
});

test('visible Android words are kept beside a description that says something else', () => {
  const price = '<hierarchy><a class="android.widget.TextView" text="$12.00" content-desc="twelve dollars" enabled="true"/></hierarchy>';
  assert.equal(seen(price).text, 'twelve dollars\n$12.00');
  assert.ok(!seen(captured('launch')).text.includes('SIGN IN'), 'a button in capitals was read twice');
});

test('an Android radio group is one choice', () => {
  const group = (on: string) => `<hierarchy><g class="android.widget.RadioGroup" enabled="true">
    <r class="android.widget.RadioButton" text="Monthly" checkable="true" checked="${on}" enabled="true"/>
    <r class="android.widget.RadioButton" text="Yearly" checkable="true" checked="false" enabled="true"/></g></hierarchy>`;
  assert.deepEqual(seen(group('true')).fields.map((f) => f.filled), [true, true]);
  assert.deepEqual(seen(group('false')).fields.map((f) => f.filled), [false, false]);
});

test('every Android node is found by its place and by what was read there', () => {
  const refs = [...walk(fromAndroid(captured('launch')))].map(({ node }) => node.ref!);
  assert.equal(new Set(refs).size, refs.length, 'two nodes share one address');
  assert.ok(refs.every((ref) => ref.startsWith('/hierarchy')));
  const email = refs.find((ref) => ref.includes('EditText'))!;
  assert.match(email, /@content-desc='Email'/);
  // A field with no description has only its contents to tell it by, and typing
  // changes those.
  const bare = captured('typed').replace('content-desc="Email" ', '');
  const field = [...walk(fromAndroid(bare))].map(({ node }) => node.ref!).find((ref) => ref.includes('EditText'))!;
  assert.ok(!field.includes('@text'), field);
  assert.match(refs.find((ref) => ref.includes('LinearLayout') && ref.includes("'Check Connection'"))!,
    /\.\/\/\*\[normalize-space\(@text\)='Check Connection'/);
});

test('a scroll stays away from the edge that leaves the application', () => {
  // The list runs to the bottom of a 1080 by 2400 screen. A swipe from there
  // opened the recent applications on a real device.
  const [area] = scrollAreas(captured('list'));
  assert.ok(area, 'the list was not found');
  assert.ok(area.top + area.height < 2400 * 0.9, JSON.stringify(area));
  assert.ok(area.left > 50 && area.left + area.width < 1030, JSON.stringify(area));
  assert.deepEqual(scrollAreas(captured('launch')), []);
  assert.deepEqual(scrollAreas(captured('list').replaceAll('android.widget.ListView', 'androidx.viewpager.widget.ViewPager')), []);
});

test('a row cannot take a typed value as its accessible name', () => {
  const screen = seen('<hierarchy><row class="android.view.View" clickable="true" enabled="true">' +
    '<field class="android.widget.EditText" text="Private" enabled="true"/></row></hierarchy>');
  assert.ok(!screen.text.includes('Private'));
  assert.ok(!screen.controls.includes('Private'));
});

function fakeSdk(t: TestContext): string {
  const sdk = mkdtempSync(join(tmpdir(), 'af-android-'));
  const previous = process.env['ANDROID_HOME'];
  t.after(() => {
    if (previous === undefined) delete process.env['ANDROID_HOME'];
    else process.env['ANDROID_HOME'] = previous;
    rmSync(sdk, { recursive: true, force: true });
  });
  process.env['ANDROID_HOME'] = sdk;
  mkdirSync(join(sdk, 'platform-tools'));
  return sdk;
}

test('an Android 11 cold start retries while storage is not ready', {
  skip: process.platform === 'win32',
}, async t => {
  const sdk = fakeSdk(t);
  writeFileSync(join(sdk, 'platform-tools', 'adb'), `#!/bin/sh
if [ ! -f "$ANDROID_HOME/started" ]; then
  touch "$ANDROID_HOME/started"
  echo "PackageManagerInternal.freeStorage on a null object reference" >&2
  exit 1
fi
echo Success
`, { mode: 0o755 });
  await installApk('emulator-5554', 'probe.apk', { timeoutMs: 10_000 });
});

test('opening choices need an installation of their own, start clean and remove it', {
  skip: process.platform === 'win32',
}, async t => {
  const sdk = mkdtempSync(join(tmpdir(), 'af-choices-'));
  const previous = process.env['ANDROID_HOME'];
  t.after(() => {
    if (previous === undefined) delete process.env['ANDROID_HOME'];
    else process.env['ANDROID_HOME'] = previous;
    rmSync(sdk, { recursive: true, force: true });
  });
  process.env['ANDROID_HOME'] = sdk;
  const id = 'dev.antifailure.probe';
  const app = apk(id);
  const hash = createHash('sha256').update(readFileSync(app)).digest('hex');
  const log = join(sdk, 'log');
  const installed = join(sdk, 'installed');
  mkdirSync(join(sdk, 'platform-tools'));
  writeFileSync(join(sdk, 'platform-tools', 'adb'), `#!/bin/sh
echo "$*" >> '${log}'
case "$*" in
  *ro.boot.qemu*) echo 1;;
  *"list packages"*) echo package:android; if [ -f '${installed}' ]; then echo package:${id}; fi;;
  *" install "*) touch '${installed}'; echo Success;;
  *"pm uninstall"*) rm -f '${installed}'; echo Success;;
  *"pm path"*) echo package:/data/app/base.apk;;
  *sha256sum*) echo "${hash}  /data/app/base.apk";;
  *"pm clear"*) echo Success;;
  *) echo "Status: ok";;
esac
`, { mode: 0o755 });
  const calls = (word: string) => readFileSync(log, 'utf8').split('\n').filter(line => line.includes(word));
  const target = { serial: 'emulator-5554', appPackage: id, appActivity: '.MainActivity', app };

  writeFileSync(installed, '');
  await assert.rejects(disposableAndroidPlatform(target), /clean emulator/);
  assert.deepEqual([...calls(' install '), ...calls('pm clear'), ...calls('pm uninstall')], []);

  rmSync(installed);
  const platform = await disposableAndroidPlatform(target);
  assert.match(calls(' install ')[0]!, / -R /);
  const choice = { ordinal: 1, count: 2, menuSize: 2, label: 'Pickup', resolve: () => undefined };
  assert.equal(platform.capabilities(choice)['appium:autoLaunch'], false);
  const session = { execute: async () => undefined } as unknown as RealSession;
  await platform.restart(session, choice);
  await platform.restart(session, { ...choice, ordinal: 2 });
  assert.equal(calls('pm clear').length, 2);
  assert.deepEqual(await platform.release!(), []);
  assert.equal(calls('pm uninstall').length, 1);
  assert.equal(existsSync(installed), false);
});

test('a killed runner waits for a pending install before cleanup', {
  skip: process.platform === 'win32',
}, async t => {
  const home = mkdtempSync(join(tmpdir(), 'af-pending-'));
  t.after(() => rmSync(home, { recursive: true, force: true }));
  mkdirSync(join(home, 'platform-tools'));
  writeFileSync(join(home, 'platform-tools', 'adb'), `#!/bin/sh
touch "$ANDROID_HOME/started"
sleep 1
echo install >> "$ANDROID_HOME/order"
echo Success
`, { mode: 0o755 });
  const script = join(home, 'runner.mjs');
  writeFileSync(script, `
import { Keeper } from ${JSON.stringify(new URL('../src/drivers/keeper.ts', import.meta.url).href)};
const keeper = await Keeper.start();
await keeper.owe({ name: 'APK', run: ['sh', '-c', 'echo remove >> "$ANDROID_HOME/order"'] });
await keeper.install('emulator-5554', 'probe.apk');
`);
  const runner = spawn(process.execPath, ['--experimental-strip-types', script], {
    env: { ...process.env, ANDROID_HOME: home },
  });
  const waitFor = async (file: string, word: string) => {
    for (const until = Date.now() + 15_000; Date.now() < until;) {
      try {
        const data = readFileSync(join(home, file), 'utf8');
        if (data.includes(word)) return data;
      } catch { /* Not created yet. */ }
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    assert.fail('Missing ' + file);
  };
  await waitFor('started', '');
  assert.ok(runner.kill('SIGKILL'));
  assert.equal(await waitFor('order', 'remove'), 'install\nremove\n');
});

test('a row locator matches the same normalized child words as its label', () => {
  const row = fromAndroid(`<hierarchy><a class="android.view.View" clickable="true">
    <b text="Pay   the
  bill"/><c content-desc="with    card"/></a></hierarchy>`);
  const control = [...walk(row)].find(({ node }) => node.name === 'Pay the bill with card');
  assert.match(control?.node.ref ?? '', /normalize-space\(@text\)=['"]Pay the bill['"]/);
  assert.match(control?.node.ref ?? '', /normalize-space\(@content-desc\)=['"]with card['"]/);
});

test('only the three largest Android scroll areas are tried', async () => {
  const areas = Array.from({ length: 500 }, (_, i) =>
    `<a package="dev.probe" scrollable="true" bounds="[0,0][100,${(i + 1) * 10}]"/>`);
  const sizes: number[] = [];
  const session = { async execute(_: string, args: { height: number }[]) {
    sizes.push(args[0]!.height);
    throw new Error('not scrollable');
  } } as unknown as RealSession;
  const platform = androidPlatform({ serial: 'emulator-5554', appPackage: 'dev.probe' });
  assert.equal(await platform.further!(session, areas.join('')), false);
  assert.deepEqual(sizes, [3500, 3493, 3486]);
});

test('a mixed screen keeps only the tested package, even inside another window', () => {
  const app = androidPlatform({ serial: 'emulator-5554', appPackage: 'dev.probe' });
  const tree = app.parse(`<hierarchy><a package="other" text="Private">
    <b class="android.widget.Button" package="dev.probe" text="Continue" clickable="true"/>
  </a></hierarchy>`);
  assert.doesNotMatch(JSON.stringify(tree), /Private/);
  const button = [...walk(tree)].find(({ node }) => node.name === 'Continue')!.node;
  assert.match(app.locator('Continue', 'click', button).value, /@package=['"]dev.probe['"]/);
  assert.ok(button.ref && app.locator('Continue', 'click', button).value.startsWith(button.ref), 'the element that was read is the one that is used');
});

test('an emulator serial alone is insufficient and an existing different APK is never replaced', {
  skip: process.platform === 'win32',
}, async t => {
  const sdk = fakeSdk(t);
  assert.equal(sdkRoot(), sdk);
  assert.equal(defaultSdkRoot('linux', sdk), join(sdk, 'Android', 'Sdk'));
  writeFileSync(join(sdk, 'platform-tools', 'adb'), `#!/bin/sh
echo "$*" >> "$ANDROID_HOME/calls"
case "$*" in
  *5556*getprop*) echo 0;;
  *getprop*) echo 1;;
  *"pm list packages"*) echo package:dev.probe;;
  *"resolve-activity"*) echo android/.Chooser;;
  *"query-activities"*) echo dev.probe/library.Tool; echo dev.probe/.MainActivity;;
  *"pm path"*) echo package:/test.apk;;
  *sha256sum*) echo ${'0'.repeat(64)};;
  *) exit 1;;
esac
`, { mode: 0o755 });
  await assert.rejects(requireEmulator('emulator-5556'), /Only an Android emulator/);
  await assert.rejects(prepareAndroid({ id: 'dev.probe', app: apk('dev.probe') },
    { serial: 'emulator-5554' }), /verify the installed APK/);
  const existing = await prepareAndroid({ id: 'dev.probe' }, { serial: 'emulator-5554' });
  assert.equal(existing.capabilities()['appium:appActivity'], '.MainActivity');
  assert.deepEqual(await existing.release!(), []);
  const calls = readFileSync(join(sdk, 'calls'), 'utf8');
  assert.match(calls, /sha256sum/);
  assert.doesNotMatch(calls, /install|clear|am start/);
});

test('recording cleanup checks the file even when the removal command lies', {
  skip: process.platform === 'win32',
}, async t => {
  const sdk = fakeSdk(t);
  writeFileSync(join(sdk, 'platform-tools', 'adb'), `#!/bin/sh
case "$*" in
  *"shell screenrecord"*) basename "$7" > "$ANDROID_HOME/file";;
  *"rm -f"*) if [ -f "$ANDROID_HOME/remove" ]; then rm "$ANDROID_HOME/file"; exit 1; fi;;
  *"ls /sdcard/"*) if [ -f "$ANDROID_HOME/file" ]; then cat "$ANDROID_HOME/file"; fi;;
esac
`, { mode: 0o755 });
  for (const remains of [true, false]) {
    if (!remains) writeFileSync(join(sdk, 'remove'), '');
    const keeper = await Keeper.start();
    const app = androidPlatform({ serial: 'emulator-5554', appPackage: 'dev.probe', keeper });
    assert.equal(await app.record(join(sdk, 'video')), undefined);
    const left = await keeper.settle();
    assert.equal(left.length, remains ? 1 : 0);
    if (remains) assert.match(left[0]!, /screen recording/);
  }
});

test('an empty recording gets time for a frame without showing the home screen', {
  skip: process.platform === 'win32',
}, async t => {
  const sdk = fakeSdk(t);
  writeFileSync(join(sdk, 'platform-tools', 'adb'), `#!/bin/sh
echo "$*" >> "$ANDROID_HOME/calls"
case "$*" in
  *"shell screenrecord"*) while [ ! -f "$ANDROID_HOME/done" ]; do sleep 0.1; done;;
  *"stat -c"*) if [ -f "$ANDROID_HOME/seen" ]; then echo 4096; else touch "$ANDROID_HOME/seen"; echo 0; fi;;
  *"pidof screenrecord"*) touch "$ANDROID_HOME/done";;
esac
`, { mode: 0o755 });
  const app = androidPlatform({ serial: 'emulator-5554', appPackage: 'dev.probe' });
  const recorder = await app.record(join(sdk, 'video'));
  assert.ok(recorder);
  assert.equal(await recorder.stop(), undefined);
  const calls = readFileSync(join(sdk, 'calls'), 'utf8');
  assert.equal(calls.match(/stat -c/g)?.length, 2);
  assert.doesNotMatch(calls, /KEYCODE_HOME/);
});
