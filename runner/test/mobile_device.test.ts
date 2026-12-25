// Which device a run may touch, what it leaves behind, and what it says when it
// could not look.
//
// The device here is a script that answers for adb and keeps what is installed in
// files, so the questions asked of it can be read afterwards. What a real one
// does is proved by .github/workflows/android.yml.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { deflateRawSync } from 'node:zlib';
import { ALLOW_DEVICE, crashAnswer, androidPlatform, mappedTo, prepareAndroid } from '../src/drivers/android.ts';
import { apkPackage } from '../src/drivers/apk.ts';
import { prepareIOS } from '../src/drivers/ios.ts';
import { Keeper } from '../src/drivers/keeper.ts';
import { fromAndroid } from '../src/drivers/axsource.ts';
import { walk } from '../src/drivers/ax.ts';
import { runMobile, type CrashAnswer, type MobilePlatform } from '../src/drivers/mobile.ts';
import { runDesktop } from '../src/drivers/desktop.ts';
import type { AxSurface } from '../src/drivers/surface.ts';
import type { WebDriverSession } from '../src/drivers/webdriver.ts';
import type { Workflow } from '../src/workflow.ts';

const SCRIPTS = { skip: process.platform === 'win32' ? 'the stand-in device is a shell script' : false };
const PROBE = 'dev.antifailure.probe';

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

interface Attached { readonly emulator: boolean; readonly packages?: readonly string[] }

/** machine is an SDK whose adb answers for these devices. */
function machine(attached: Record<string, Attached>, more: { reverse?: string; becomes?: string; images?: boolean; dumpsys?: string } = {}) {
  const home = mkdtempSync(join(tmpdir(), 'af-device-'));
  mkdirSync(join(home, 'platform-tools'));
  const put = (name: string, text: string) => writeFileSync(join(home, name), text);
  put('devices', `List of devices attached\n${Object.keys(attached).map((s) => `${s}\tdevice\n`).join('')}`);
  put('reverse', more.reverse ?? '');
  put('dumpsys', more.dumpsys ?? '    versionCode=1 minSdk=24 targetSdk=36\n');
  for (const [serial, one] of Object.entries(attached)) {
    put(`${serial}.qemu`, one.emulator ? '1\n' : '\n');
    put(`${serial}.packages`, ['android', ...(one.packages ?? [])].map((p) => `package:${p}\n`).join(''));
  }
  writeFileSync(join(home, 'platform-tools', 'adb'), `#!/bin/sh
d='${home}'
if [ "$1" = -s ]; then s="$2"; shift 2; fi
printf '%s\\n' "$s $*" >> "$d/calls"
for last in "$@"; do :; done
case "$*" in
  devices) cat "$d/devices";;
  *ro.serialno*) cat "$d/$s.serialno" 2>/dev/null || echo "$s";;
  *getprop*) cat "$d/$s.qemu";;
  *'pm list '*) cat "$d/$s.packages";;
  'shell dumpsys package '*) cat "$d/dumpsys";;
  uninstall*) grep -v "^package:$last\$" "$d/$s.packages" > "$d/kept"; mv "$d/kept" "$d/$s.packages";;
  install*) cp "$last" "$d/$s.apk"; echo 'package:${more.becomes ?? PROBE}' >> "$d/$s.packages";;
  "shell pm path "*) grep -q "^package:$(echo "$last" | tr -d "'")\\$" "$d/$s.packages" && [ -f "$d/$s.apk" ] && echo package:/data/app/base.apk;;
  "shell sha256sum "*) (sha256sum "$d/$s.apk" 2>/dev/null || shasum -a 256 "$d/$s.apk");;
  'reverse --list') cat "$d/reverse";;
esac
exit 0
`, { mode: 0o755 });
  if (more.images) {
    mkdirSync(join(home, 'emulator'));
    writeFileSync(join(home, 'emulator', 'emulator'), `#!/bin/sh
if [ "$1" = -list-avds ]; then echo pixel; exit 0; fi
echo $$ > '${home}/emulator.pid'
printf 'List of devices attached\\nemulator-5554\\tdevice\\n' > '${home}/devices'
printf '1\\n' > '${home}/emulator-5554.qemu'
printf 'package:android\\n' > '${home}/emulator-5554.packages'
exec sleep 300
`, { mode: 0o755 });
  }
  const before = { home: process.env['ANDROID_HOME'], allow: process.env[ALLOW_DEVICE] };
  process.env['ANDROID_HOME'] = home;
  delete process.env[ALLOW_DEVICE];
  const calls = () => (existsSync(join(home, 'calls')) ? readFileSync(join(home, 'calls'), 'utf8').trim().split('\n') : []);
  return {
    home, calls,
    did: (what: string) => calls().filter((call) => call.includes(what)),
    restore: () => {
      for (const [name, value] of [['ANDROID_HOME', before.home], [ALLOW_DEVICE, before.allow]] as const) {
        if (value === undefined) delete process.env[name]; else process.env[name] = value;
      }
    },
  };
}

/** Everything that changes a device or shows what is on it. */
const TOUCHES = /install|pm clear|pm grant|am start|screenrecord|reverse|resolve-activity|logcat|pm list/;

test('a phone is never touched because a manifest or a cable says so', SCRIPTS, async () => {
  for (const [name, doc] of [
    ['named by the manifest', { id: PROBE, app: apk(PROBE), device: 'R5CT123' }],
    ['the only device attached', { id: PROBE, app: apk(PROBE) }],
    ['with an application that is already on it', { id: 'com.whatsapp' }],
  ] as const) {
    const m = machine({ R5CT123: { emulator: false, packages: ['com.whatsapp'] } });
    try {
      await assert.rejects(prepareAndroid(doc), (err: Error) =>
        err.message.includes('is a phone and not an emulator') && err.message.includes('AF_ALLOW_DEVICE=R5CT123'), name);
      assert.deepEqual(m.calls().filter((call) => TOUCHES.test(call)), [], name);
    } finally {
      m.restore();
    }
  }
});

test('a device called an emulator is asked whether it is one', SCRIPTS, async () => {
  const m = machine({ 'emulator-5554': { emulator: false } });
  try {
    await assert.rejects(prepareAndroid({ id: PROBE, app: apk(PROBE), device: 'emulator-5554' }), /is a phone/);
    assert.deepEqual(m.did('install'), []);
  } finally {
    m.restore();
  }
});

test('an emulator is chosen past a phone, whichever is listed first', SCRIPTS, async () => {
  const m = machine({ R5CT123: { emulator: false }, 'emulator-5554': { emulator: true } });
  try {
    const platform = await prepareAndroid({ id: PROBE, app: apk(PROBE) });
    await platform.release!();
    assert.deepEqual(m.did('install').map((call) => call.split(' ')[0]), ['emulator-5554', 'emulator-5554']);
    assert.deepEqual(m.calls().filter((call) => call.startsWith('R5CT123') && TOUCHES.test(call)), []);
  } finally {
    m.restore();
  }
});

test('a phone its owner allowed is given no permission, and loses only what the run put there', SCRIPTS, async () => {
  const m = machine({ R5CT123: { emulator: false, packages: ['com.whatsapp', 'io.appium.settings'] } });
  try {
    process.env[ALLOW_DEVICE] = 'another-phone';
    await assert.rejects(prepareAndroid({ id: PROBE, app: apk(PROBE), device: 'R5CT123' }), /is a phone/);
    process.env[ALLOW_DEVICE] = 'R5CT123';
    const file = apk(PROBE);
    const platform = await prepareAndroid({ id: PROBE, app: file });
    assert.equal(platform.alone, true, 'a screen of another application would be read and pressed');
    assert.deepEqual(m.did(' install '), [`R5CT123 install -R -t ${file}`]);
    await platform.release!();
    assert.deepEqual(m.did('uninstall').map((call) => call.split(' ').at(-1)).sort(),
      [PROBE, 'io.appium.uiautomator2.server', 'io.appium.uiautomator2.server.test'].sort());
  } finally {
    m.restore();
  }
});

test('on an allowed phone nothing is opened that was there before', SCRIPTS, async () => {
  const m = machine({ R5CT123: { emulator: false, packages: ['com.whatsapp'] } });
  try {
    process.env[ALLOW_DEVICE] = 'R5CT123';
    await assert.rejects(prepareAndroid({ id: 'com.whatsapp' }), /only an application this run installs/);
    await assert.rejects(prepareAndroid({ id: 'com.whatsapp', app: apk('com.whatsapp') }), /already on the phone/);
    assert.deepEqual(m.did('install'), []);
  } finally {
    m.restore();
  }
});

test('a file that is another application than the manifest says is not installed', SCRIPTS, async () => {
  const m = machine({ 'emulator-5554': { emulator: true, packages: ['com.example.ledger'] } });
  try {
    await assert.rejects(prepareAndroid({ id: 'com.example.ledger', app: apk('com.other.thing') }),
      /mobile\.app is com\.other\.thing, and mobile\.id says com\.example\.ledger/);
    assert.deepEqual(m.calls().filter((call) => TOUCHES.test(call)), []);
  } finally {
    m.restore();
  }
});

test('what the device has under the name has to be the file that was installed', SCRIPTS, async () => {
  // The file says one thing to this program and another to Android.
  const m = machine({ 'emulator-5554': { emulator: true, packages: ['com.example.ledger'] } }, { becomes: 'com.other.thing' });
  writeFileSync(join(m.home, 'emulator-5554.apk'), 'the ledger that was there');
  const adb = join(m.home, 'platform-tools', 'adb');
  writeFileSync(adb, readFileSync(adb, 'utf8').replace('cp "$last" "$d/$s.apk"', 'true'));
  try {
    await assert.rejects(prepareAndroid({ id: 'com.example.ledger', app: apk('com.example.ledger') }), /is not that file/);
    assert.deepEqual(m.did('pm clear'), []);
    assert.deepEqual(m.did('uninstall'), ['emulator-5554 uninstall com.other.thing'],
      'an application that was there before was removed');
    assert.equal(readFileSync(join(m.home, 'emulator-5554.packages'), 'utf8'), 'package:android\npackage:com.example.ledger\n');
  } finally {
    m.restore();
  }
});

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

test('an application that was on the emulator before stays, and one that was not goes', SCRIPTS, async () => {
  for (const [packages, removed] of [[[PROBE], 0], [[], 1]] as const) {
    const m = machine({ 'emulator-5554': { emulator: true, packages } });
    try {
      await (await prepareAndroid({ id: PROBE, app: apk(PROBE) })).release!();
      assert.equal(m.did(`uninstall ${PROBE}`).length, removed, JSON.stringify(packages));
    } finally {
      m.restore();
    }
  }
});

test('a port somebody had already forwarded is left, or put back, as it was', SCRIPTS, async () => {
  for (const [reverse, undone] of [
    ['', ['emulator-5554 reverse --remove tcp:39000']],
    ['host-12 tcp:39000 tcp:39000\n', []],
    ['host-12 tcp:39000 tcp:8081\n', ['emulator-5554 reverse tcp:39000 tcp:8081']],
  ] as const) {
    const m = machine({ 'emulator-5554': { emulator: true } }, { reverse });
    try {
      const platform = await prepareAndroid({ id: PROBE, activity: '.Main' }, 'http://127.0.0.1:39000');
      await platform.release!();
      assert.deepEqual(m.did('reverse').filter((call) => !call.endsWith('--list')), undone, reverse);
    } finally {
      m.restore();
    }
  }
  assert.equal(mappedTo('host-1 tcp:390 tcp:1\nhost-1 tcp:39000 tcp:2\n', 39000), 'tcp:2');
});

test('an emulator the run started is stopped, and one that was running is not', SCRIPTS, async () => {
  const m = machine({}, { images: true });
  try {
    const platform = await prepareAndroid({ id: PROBE, app: apk(PROBE) });
    const pid = Number(readFileSync(join(m.home, 'emulator.pid'), 'utf8'));
    process.kill(pid, 0);
    await platform.release!();
    assert.throws(() => process.kill(pid, 0), 'the emulator is still running');
    assert.equal(m.did(`uninstall ${PROBE}`).length, 1, 'the application stays on the image for the next run');
  } finally {
    m.restore();
  }
});

test('a setup that fails takes back what it had done', SCRIPTS, async () => {
  const m = machine({}, { images: true, becomes: 'com.other.thing' });
  try {
    await assert.rejects(prepareAndroid({ id: PROBE, app: apk(PROBE) }), /is not that file/);
    const pid = Number(readFileSync(join(m.home, 'emulator.pid'), 'utf8'));
    assert.throws(() => process.kill(pid, 0), 'the emulator is still running');
  } finally {
    m.restore();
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

test('only a simulator of this machine is used for iOS, never a connected iPhone', SCRIPTS, async () => {
  const at = mkdtempSync(join(tmpdir(), 'af-xcrun-'));
  const list = (state: string) => JSON.stringify({ devices: { 'com.apple.CoreSimulator.SimRuntime.iOS-26-5': [{ udid: 'SIM-1', name: 'iPhone 17', state }] } });
  const tools = (state: string, there: boolean, really: string) => {
    writeFileSync(join(at, 'calls'), '');
    writeFileSync(join(at, 'xcrun'), `#!/bin/sh
printf '%s\\n' "$*" >> '${at}/calls'
case "$*" in
  *'list devices'*) echo '${list(state)}';;
  *get_app_container*) ${there ? 'echo /there' : 'exit 2'};;
esac
`, { mode: 0o755 });
    writeFileSync(join(at, 'plutil'), `#!/bin/sh\necho ${really}\n`, { mode: 0o755 });
  };
  const calls = () => readFileSync(join(at, 'calls'), 'utf8').trim().split('\n').filter((c) => c && !/list devices|listapps/.test(c));
  const before = process.env['PATH'];
  process.env['PATH'] = `${at}:${before}`;
  try {
    tools('Shutdown', false, PROBE);
    await assert.rejects(prepareIOS({ id: PROBE, app: '/b/Probe.app', device: '00008130-PHONE' }), /is not a simulator on this machine.*A connected iPhone is never used/s);
    assert.deepEqual(calls(), []);
    tools('Shutdown', false, 'com.other.thing');
    await assert.rejects(prepareIOS({ id: PROBE, app: '/b/Probe.app' }), /mobile\.app is com\.other\.thing/);
    assert.deepEqual(calls(), []);
    // Started and installed by the run: both undone, newest first.
    tools('Shutdown', false, PROBE);
    await (await prepareIOS({ id: PROBE, app: '/b/Probe.app' })).release!();
    assert.deepEqual(calls().slice(-2), [`simctl uninstall SIM-1 ${PROBE}`, 'simctl shutdown SIM-1']);
    // Running, with the application on it: left like that.
    tools('Booted', true, PROBE);
    const platform = await prepareIOS({ id: PROBE, app: '/b/Probe.app' }, 'http://127.0.0.1:39000');
    const sent: unknown[] = [];
    await platform.restart({ execute: async (...what: unknown[]) => { sent.push(what); return null; } } as unknown as WebDriverSession);
    assert.ok(JSON.stringify(sent).includes('"AF_BASE_URL":"http://127.0.0.1:39000"'), JSON.stringify(sent));
    await platform.release!();
    assert.ok(!calls().some((c) => /uninstall|shutdown/.test(c)), calls().join('\n'));
  } finally {
    process.env['PATH'] = before;
  }
});

// What a crash log that could not be read is worth.

const say = (text: string) => text;
const CRASH = `FATAL EXCEPTION: main\nProcess: ${PROBE}, PID: 1\njava.lang.Error: boom\n\tat ${PROBE}.Main.go(Main.java:1)\n`;

test('a crash log answers yes, no, or that it cannot say', () => {
  const answer = (log: string) => crashAnswer(log, PROBE, say).answer;
  assert.equal(answer(''), 'no');
  assert.equal(answer('--------- beginning of crash\n'), 'no');
  assert.equal(answer(CRASH), 'crashed');
  assert.equal(answer(CRASH.replaceAll(PROBE, 'com.other')), 'no');
  assert.equal(answer("logcat: Unable to open log device 'crash': Permission denied"), 'unknown');
  assert.equal(answer('x'.repeat(100) + '\n' + 'noise\n'.repeat(20_000)), 'unknown', 'a crash could have been pushed out');
  assert.equal(answer('noise\n'.repeat(500_000) + CRASH), 'crashed');
});

/** crashedWith asks a platform whose device answers logcat and date like this. */
async function crashedWith(logcat: string, date = 'echo 1766500000'): Promise<CrashAnswer> {
  const m = machine({ 'emulator-5554': { emulator: true } });
  const adb = join(m.home, 'platform-tools', 'adb');
  writeFileSync(adb, readFileSync(adb, 'utf8').replace('case "$*" in', `case "$*" in\n  *logcat*) ${logcat};;\n  *date*) ${date};;`));
  try {
    const platform = androidPlatform({ serial: 'emulator-5554', appPackage: PROBE, appActivity: '.Main' });
    await platform.restart({ execute: async () => null } as unknown as WebDriverSession);
    return await platform.crashed!(say);
  } finally {
    m.restore();
  }
}

test('a log that cannot be read, and a clock that cannot, are not an application that did not crash', SCRIPTS, async () => {
  assert.deepEqual(await crashedWith('true'), { answer: 'no' });
  const failed = await crashedWith('echo "the device went away" >&2; exit 1');
  assert.ok(failed.answer === 'unknown' && failed.why.includes('the device went away'), JSON.stringify(failed));
  assert.equal((await crashedWith('true', 'echo date: not found')).answer, 'unknown');
  // Past the 1 MiB at which Node ends a command unless it is told otherwise.
  const file = join(mkdtempSync(join(tmpdir(), 'af-log-')), 'log');
  writeFileSync(file, 'noise\n'.repeat(500_000) + CRASH);
  assert.equal((await crashedWith(`cat '${file}'`)).answer, 'crashed', 'an application hid its crash behind a long log');
});

// The loop, against a server that answers for Appium.

async function drive(
  source: () => string, extra: Partial<MobilePlatform>, workflow: Partial<Workflow> = {}, missing = 0,
) {
  const asked: string[] = [];
  const server = createServer((req, res) => {
    if (missing > 0 && req.url!.endsWith('/element')) {
      missing -= 1;
      asked.push(req.url!);
      res.writeHead(404, { 'content-type': 'application/json' }).end('{"value":{"error":"no such element","message":"none"}}');
      return;
    }
    req.resume();
    req.on('end', () => {
      asked.push(req.url!);
      const value = req.url === '/status' ? { ready: true }
        : req.url === '/session' ? { sessionId: 'fixture' }
          : req.url!.endsWith('/source') ? source()
            : req.url!.endsWith('/element') ? { ELEMENT: 'e' } : null;
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ value }));
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  const began = Date.now();
  try {
    const [result] = await runMobile({
      platform: {
        surface: 'android', capabilities: () => ({}), parse: fromAndroid, record: async () => undefined,
        locator: (name) => ({ using: 'xpath', value: name }), context: () => ({ url: 'android://x', title: 'x' }),
        restart: async () => undefined, ...extra,
      },
      serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')), settle: { budgetMs: 100, quietMs: 5 },
      workflows: [{ name: 'w', description: 'Read the list.', expect: ['"Opening balance"'], ...workflow }],
    });
    return { result: result!, asked, tookMs: Date.now() - began };
  } finally {
    server.close();
    server.closeAllConnections();
  }
}
const screen = (text: string, more = '') =>
  `<hierarchy><r class="android.widget.TextView" text="${text}" enabled="true"/>${more}</hierarchy>`;

test('a pass is only a pass when the application is known not to have crashed', async () => {
  const unknown = { crashed: async (): Promise<CrashAnswer> => ({ answer: 'unknown', why: 'the log was gone' }) };
  const met = await drive(() => screen('Opening balance'), unknown);
  assert.equal(met.result.outcome.verdict, 'unverified', met.result.outcome.detail);
  assert.match(met.result.outcome.detail, /whether the application crashed .* because the log was gone/);
  const threw = await drive(() => screen('Opening balance'), { crashed: async () => { throw new Error('no device'); } });
  assert.equal(threw.result.outcome.verdict, 'unverified', threw.result.outcome.detail);
  // It takes nothing away from a failure.
  assert.equal((await drive(() => screen('Something went wrong'), unknown)).result.outcome.verdict, 'fail');
  assert.equal((await drive(() => screen('Opening balance'), { crashed: async () => ({ answer: 'no' }) })).result.outcome.verdict, 'pass');
});

test('on a phone a screen of another application is not read and not pressed', async () => {
  const button = '<b class="android.widget.Button" text="Continue" clickable="true" enabled="true"/>';
  const { result, asked } = await drive(() => screen('Opening balance', button), { away: () => 'other', alone: true });
  assert.equal(result.outcome.verdict, 'blocked', result.outcome.detail);
  assert.match(result.outcome.detail, /only the application under test is used/);
  assert.ok(!asked.some((url) => url.includes('/element')), asked.join('\n'));
});

test('an application a phone would give everything to is removed and not opened', SCRIPTS, async () => {
  const perms = (granted: boolean) => `    install permissions:
      android.permission.INTERNET: granted=true
    User 0: ceDataInode=1 installed=true
      runtime permissions:
        android.permission.CAMERA: granted=${granted}, flags=[ ]
`;
  for (const [dumpsys, refusal] of [
    [`    targetSdk=22\n${perms(false)}`, /built for Android API 22/],
    [`    targetSdk=23\n${perms(false)}`, undefined],
    [perms(false), /did not say which Android/],
    [`    targetSdk=36\n${perms(true)}`, /already has android\.permission\.CAMERA/],
  ] as const) {
    const m = machine({ R5CT123: { emulator: false } }, { dumpsys });
    try {
      process.env[ALLOW_DEVICE] = 'R5CT123';
      const ready = prepareAndroid({ id: PROBE, app: apk(PROBE) });
      if (refusal) await assert.rejects(ready, refusal); else await (await ready).release!();
      assert.deepEqual(m.did('am start'), []);
      assert.equal(readFileSync(join(m.home, 'R5CT123.packages'), 'utf8'), 'package:android\n', dumpsys);
    } finally {
      m.restore();
    }
  }
  // An emulator is there to be given everything.
  const m = machine({ 'emulator-5554': { emulator: true } }, { dumpsys: 'targetSdk=22' });
  try { await (await prepareAndroid({ id: PROBE, app: apk(PROBE) })).release!(); } finally { m.restore(); }
});

test('a phone is allowed by the serial it gives itself, and asked again before the install', SCRIPTS, async () => {
  const address = '192.168.1.5:5555';
  const m = machine({ [address]: { emulator: false } });
  const own = (serial: string) => writeFileSync(join(m.home, `${address}.serialno`), `${serial}\n`);
  try {
    own('R5CT123');
    process.env[ALLOW_DEVICE] = address;
    await assert.rejects(prepareAndroid({ id: PROBE, app: apk(PROBE), device: address }), /AF_ALLOW_DEVICE=R5CT123/);
    process.env[ALLOW_DEVICE] = 'R5CT123';
    await (await prepareAndroid({ id: PROBE, app: apk(PROBE), device: address })).release!();
    assert.equal(m.did(' install ').length, 1);
    // Another phone answers at that address after the choice.
    const adb = join(m.home, 'platform-tools', 'adb');
    writeFileSync(adb, readFileSync(adb, 'utf8').replace("  *'pm list '*) ", `  *'pm list users'*) echo OTHER > "$d/$s.serialno"; cat "$d/$s.packages";;\n  *'pm list '*) `));
    await assert.rejects(prepareAndroid({ id: PROBE, app: apk(PROBE) }), /not the device it was a moment ago/);
    assert.equal(m.did(' install ').length, 1);
  } finally {
    m.restore();
  }
});

test('what could not be undone is named beside the verdict', SCRIPTS, async () => {
  const m = machine({ 'emulator-5554': { emulator: true } });
  const adb = join(m.home, 'platform-tools', 'adb');
  try {
    assert.deepEqual(await (await prepareAndroid({ id: PROBE, app: apk(PROBE) })).release!(), []);
    writeFileSync(adb, readFileSync(adb, 'utf8').replace(/  uninstall\*\).*\n/, '  uninstall*) exit 1;;\n'));
    assert.deepEqual(await (await prepareAndroid({ id: PROBE, app: apk(PROBE) })).release!(), [`the application ${PROBE} on emulator-5554`]);
  } finally {
    m.restore();
  }
  const { result } = await drive(() => screen('Opening balance'), { release: async () => ['the application x on y'] });
  assert.equal(result.outcome.verdict, 'pass');
  assert.match(result.outcome.detail, /could not undo everything it did\. Still there: the application x on y\./);
});

test('a recording is left when the device still has the file, whatever the command said', SCRIPTS, async () => {
  for (const stays of [true, false]) {
    const m = machine({ 'emulator-5554': { emulator: true } });
    const adb = join(m.home, 'platform-tools', 'adb');
    try {
      writeFileSync(adb, readFileSync(adb, 'utf8').replace('case "$*" in\n',
        `case "$*" in\n  *'shell screenrecord'*) echo "$last" > "$d/film"; exec sleep 1;;\n  *'; rm -f'*) ${stays ? 'exit 0' : 'rm "$d/film"; exit 1'};;\n  'shell ls /sdcard/') [ -f "$d/film" ] && basename "$(cat "$d/film")";;\n`));
      const keeper = await Keeper.start();
      await androidPlatform({ serial: 'emulator-5554', appPackage: PROBE, keeper }).record(join(m.home, 'video'));
      const left = await keeper.settle();
      assert.equal(left.length, stays ? 1 : 0, left.join());
      if (stays) assert.match(left[0]!, /^the screen recording af-\d+\.mp4 on emulator-5554$/);
    } finally {
      m.restore();
    }
  }
});

test('on a screen of two applications only the one under test is read', () => {
  const mixed = `<h><a package="${PROBE}" class="android.widget.TextView" text="Ours"/>
    <b package="com.whatsapp" class="android.widget.FrameLayout"><c package="com.whatsapp" class="android.widget.Button" text="Theirs" clickable="true"/>
    <d package="${PROBE}" class="android.widget.Button" text="Inside" clickable="true"/></b></h>`;
  const words = (source: string) => [...walk(androidPlatform({ serial: 's', appPackage: PROBE }).parse(source))].map(({ node }) => node.name).filter(Boolean);
  assert.deepEqual(words(mixed), ['Ours', 'Inside']);
  // A page the application opened somewhere else is still read.
  assert.deepEqual(words(mixed.replaceAll(PROBE, 'com.android.chrome')), ['Ours', 'Theirs', 'Inside']);
});

test('an install that stops half way leaves nothing it had put there', SCRIPTS, async () => {
  const m = machine({ 'emulator-5554': { emulator: true } }, { becomes: 'com.other.thing' });
  const adb = join(m.home, 'platform-tools', 'adb');
  writeFileSync(adb, readFileSync(adb, 'utf8').replace('"$d/$s.packages";;\n  "shell pm path', '"$d/$s.packages"; exit 1;;\n  "shell pm path'));
  try {
    await assert.rejects(prepareAndroid({ id: PROBE, app: apk(PROBE) }), /could not install/);
    assert.equal(m.did('uninstall com.other.thing').length, 1);
  } finally {
    m.restore();
  }
});

test('another application that comes to the front is not pressed and not typed into', async () => {
  const node = (what: string, owner: string) => `<hierarchy><b package="${owner}" ${what} enabled="true"/></hierarchy>`;
  const button = 'class="android.widget.Button" text="Continue" clickable="true"';
  const field = 'class="android.widget.EditText" hint="Email" text="Email" showing-hint="true"';
  const away = (source: string) => (source.includes(`"${PROBE}"`) ? undefined : 'other' as const);
  for (const what of [button, field]) {
    // In front once the element was found. The third is between clear and typing.
    for (const turns of what === field ? [0, 1] : [0]) {
      let asked = 0;
      const seen = await drive(() => node(what, PROBE), { away, ownerOf: async () => (asked++ < turns ? PROBE : 'com.whatsapp') });
      assert.equal(seen.result.outcome.verdict, 'blocked', seen.result.outcome.detail);
      assert.match(seen.result.outcome.detail, /^Another application came to the front/);
      assert.equal(seen.asked.filter((url) => /\/(click|clear|value)$/.test(url)).length, turns, seen.asked.join('\n'));
    }
  }
  // In front before it was found, with a button of the same name. The second look
  // has to refuse it by itself, so nothing here is asked whose it is.
  let reads = 0;
  const before = await drive(() => node(button, reads++ < 2 ? PROBE : 'com.whatsapp'), { away }, {}, 1);
  assert.match(before.result.outcome.detail, /^Another application came to the front/);
  assert.ok(!before.asked.some((url) => /\/(click|clear|value)$/.test(url)), before.asked.join('\n'));
});

test('a dialog of the phone itself is not a failure of the application', async () => {
  const dialog = '<hierarchy><t package="android" class="android.widget.TextView" text="Pixel Launcher isn\'t responding" enabled="true"/></hierarchy>';
  const { result } = await drive(() => dialog, { away: () => 'other' });
  assert.equal(result.outcome.verdict, 'blocked', result.outcome.detail);
  assert.match(result.outcome.detail, /says nothing about the application.*Pixel Launcher/s);
  assert.equal((await drive(() => dialog, { away: () => undefined })).result.outcome.verdict, 'fail');
  // What was expected can be on a page the application opened.
  assert.equal((await drive(() => screen('Opening balance'), { away: () => 'other' })).result.outcome.verdict, 'pass');
});

test('an emulator keeps its own error dialogs to itself for the run, and a phone is not changed', SCRIPTS, async () => {
  for (const [had, back] of [['null', 'delete global hide_error_dialogs'], ['0', 'put global hide_error_dialogs 0']] as const) {
    const m = machine({ 'emulator-5554': { emulator: true } });
    const adb = join(m.home, 'platform-tools', 'adb');
    writeFileSync(adb, readFileSync(adb, 'utf8').replace('case "$*" in', `case "$*" in\n  *'settings get'*) echo ${had};;`));
    try {
      await (await prepareAndroid({ id: PROBE, app: apk(PROBE) })).release!();
      const did = m.did('hide_error_dialogs').map((call) => call.split('settings ')[1]);
      assert.deepEqual(did, ['get global hide_error_dialogs', 'put global hide_error_dialogs 1', back]);
    } finally {
      m.restore();
    }
  }
  const m = machine({ R5CT123: { emulator: false } });
  try {
    process.env[ALLOW_DEVICE] = 'R5CT123';
    await (await prepareAndroid({ id: PROBE, app: apk(PROBE) })).release!();
    assert.deepEqual(m.did('shell settings'), []);
  } finally {
    m.restore();
  }
});

test('an element is looked for in the application it was read in', () => {
  const [, node] = [...walk(fromAndroid(`<hierarchy><b package="${PROBE}" class="android.widget.Button" text="Continue"/></hierarchy>`))];
  assert.match(node!.node.ref!, new RegExp(`@package='${PROBE}'`));
  assert.match(androidPlatform({ serial: 's', appPackage: PROBE }).locator('Continue').value, new RegExp(`^//\\*\\[@package='${PROBE}' and`));
});

test('the time budget ends a workflow, whatever it is waiting for', async () => {
  let page = 0;
  const forever = new Promise<never>(() => undefined);
  for (const [name, extra] of [
    ['a feed that never ends', { further: async () => { page += 1; await new Promise((r) => setTimeout(r, 60)); return true; } }],
    ['a scroll that never answers', { further: () => forever }],
    ['an application that never opens', { restart: () => forever }],
  ] as const) {
    const { result, tookMs } = await drive(() => screen(`Post ${page}`), extra, { maxMs: 500 });
    assert.equal(result.outcome.verdict, 'blocked', name);
    assert.match(result.outcome.detail, /^Stopped at its time budget of/, name);
    assert.ok(tookMs < 5_000, `${name}: ${tookMs} ms`);
  }
  // Time enough changes nothing.
  assert.equal((await drive(() => screen('Opening balance'), {}, { maxMs: 60_000 })).result.outcome.verdict, 'pass');
});

test('nothing is pressed after the time is over', async () => {
  const button = '<b class="android.widget.Button" text="Continue" clickable="true" enabled="true"/>';
  let release: () => void = () => undefined;
  const late = new Promise<void>((resolve) => { release = resolve; });
  // The recording takes a while to finish, and the application opens in the meantime.
  const { asked } = await drive(() => screen('x', button), {
    restart: () => late,
    record: async () => ({ stop: async () => { release(); await new Promise((r) => setTimeout(r, 400)); return undefined; } }),
  }, { maxMs: 200 });
  assert.ok(!asked.some((url) => /element|source/.test(url)), asked.join('\n'));
});

test('a recording with nothing in it yet is given something to record', SCRIPTS, async () => {
  for (const [size, pressed] of [['0', 1], ['4096', 0]] as const) {
    const m = machine({ 'emulator-5554': { emulator: true } });
    const adb = join(m.home, 'platform-tools', 'adb');
    writeFileSync(adb, readFileSync(adb, 'utf8').replace('case "$*" in',
      `case "$*" in\n  *'shell screenrecord'*) exec sleep 4;;\n  *'stat -c'*) echo ${size};;`));
    try {
      const recorder = await androidPlatform({ serial: 'emulator-5554', appPackage: PROBE }).record(join(m.home, 'video'));
      await recorder!.stop();
      assert.equal(m.did('KEYCODE_HOME').length, pressed, `${size} bytes`);
    } finally {
      m.restore();
    }
  }
});

test('one scroll tries only the largest few areas', async () => {
  const tried: unknown[] = [];
  const area = (i: number) => `<a class="android.view.View" scrollable="true" bounds="[0,0][${100 + i},${100 + i}]"/>`;
  const session = { execute: async (_: string, args: unknown[]) => { tried.push(args[0]); throw new Error('no'); } } as unknown as WebDriverSession;
  const platform = androidPlatform({ serial: 's', appPackage: PROBE });
  assert.equal(await platform.further!(session, `<h>${Array.from({ length: 500 }, (_, i) => area(i)).join('')}</h>`), false);
  assert.equal(tried.length, 3);
});

// The desktop says what it shows through the same place.

test('a password a desktop application shows is in no part of the result or the live view', async () => {
  const password = 'correct-horse-battery-staple';
  const leaked = (what: unknown) => Array.from({ length: password.length - 4 }, (_, i) => password.slice(i, i + 5))
    .filter((piece) => JSON.stringify(what).toLowerCase().includes(piece));
  const personas = [{ name: 'ada', email: 'ada@ledger.example', password, login: 'password' as const }];
  const workflows = [{ name: 'w', description: 'Read it.', expect: ['"Opening balance"'] }];
  const run = async (text: string, open?: () => Promise<AxSurface>) => {
    const watched: unknown[] = [];
    const surface = {
      snapshot: async () => ({ url: `app://ledger/${password}`, title: `Ledger ${password}`, fields: [], controls: [], submits: [], unnamed: 0, text }),
      close: async () => undefined,
    } as unknown as AxSurface;
    const [result] = await runDesktop({
      app: { kind: 'electron', executablePath: '/none' }, workflows, personas, open: open ?? (async () => surface),
      settle: { budgetMs: 20, quietMs: 5 },
      live: { hello() {}, agent() {}, step: (...sent: unknown[]) => { watched.push(sent); }, frame() {}, done() {}, async close() {} },
    });
    return { result: result!, watched };
  };
  // Every place the 160 quoted characters can end in it.
  for (let at = 157 - password.length; at <= 157; at += 1) {
    const { result, watched } = await run('z'.repeat(at) + password);
    assert.equal(result.outcome.verdict, 'fail');
    assert.deepEqual(leaked([result, watched]), [], `at ${at}: ${result.outcome.detail}`);
  }
  const broken = await run('', async () => { throw new Error(`could not open: ${password}`); });
  assert.deepEqual(leaked(broken.result), []);
});
