// The Android driver: drives an app on an emulator
// through its view hierarchy.
//
// An Android view hierarchy IS an accessibility tree: it is what TalkBack
// reads, and every attribute this driver reads, the content description, the
// text, whether a node is clickable or checkable, is an attribute TalkBack
// uses to decide what to announce. So the same workflow sentence that drives a
// web page and an iOS app drives an Android app, and only the spelling of the
// tree changes (see runner/src/drivers/axsource.ts).
//
// Appium's UiAutomator2 driver rather than raw `adb shell uiautomator dump`,
// for one reason that matters and one that follows from it. A dump gives the
// tree and no way to act on it: tapping by coordinate means reading a
// bounds attribute and computing a centre, which is exactly the selector
// coupling this runner exists to avoid, and it breaks on every animation. And
// once input goes through UiAutomator anyway, the session that provides it
// also provides the tree, so the dump adds a second source of truth that can
// disagree with the one being acted on.

import { spawn, execFile } from 'node:child_process';
import { once } from 'node:events';
import { access, constants, stat } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { Keeper } from './keeper.ts';
import { apkPackage, fileSha256 } from './apk.ts';
import type { MobileDoc } from '../jobdoc.ts';
import { androidRolePredicate, fromAndroid } from './axsource.ts';
import { recorderExited, isPlayable, localEndpoint, NOT_RUNNING, xpathLiteral, type MobilePlatform, type Recorder } from './mobile.ts';
import type { SurfaceDriver } from './driver.ts';
import type { AxLocation, AxNode } from './ax.ts';
import type { Locator, WebDriverSession } from './webdriver.ts';

const run = promisify(execFile);

export const android: SurfaceDriver = {
  surface: 'android',
  available: true,
  summary:
    'Drives an Android app on an emulator through its view hierarchy, ' +
    'with Appium\'s UiAutomator2 driver. Needs an Android SDK and an Appium server with the ' +
    'uiautomator2 driver installed.',
};

/** What an Android run needs to know about the device and the app. */
export interface AndroidTarget {
  /** The serial of the selected emulator. */
  readonly serial: string;
  readonly installedHash?: string;
  readonly keeper?: Keeper;
  readonly baseURL?: string;
  readonly appPackage: string;
  /** The launchable activity. Absent lets the driver resolve it from the
   *  package's manifest, which is what an apk installed out of band needs. */
  readonly appActivity?: string;
}

async function deviceOutput(serial: string, args: string[]): Promise<string> {
  const { stdout } = await run(adbPath(), ['-s', serial, ...args], { timeout: 3_000 });
  return stdout;
}

/** disposableAndroidPlatform prepares a device for checking several opening
 *  choices. An existing installation is never a disposable copy, even on an
 *  emulator, so this run must be the one that installed the test app. Its data
 *  is then erased before each choice, and the app removed at the end. */
export async function disposableAndroidPlatform(
  target: Pick<AndroidTarget, 'appPackage' | 'appActivity'> & { readonly app?: string } & ({ serial: string } | { avd: string }),
  baseURL?: string,
): Promise<MobilePlatform> {
  const { app, appPackage, appActivity } = target;
  if (!app || ('serial' in target && !EMULATOR.test(target.serial)) || appPackage !== 'dev.antifailure.probe') {
    throw new Error('Android choices require a test APK and an emulator.');
  }
  return prepareAndroid({ id: appPackage, app, ...(appActivity ? { activity: appActivity } : {}) },
    'serial' in target ? { serial: target.serial } : { avd: target.avd }, baseURL, true);
}

/** androidPlatform is everything the shared mobile loop needs for Android. */
export function androidPlatform(target: AndroidTarget, read = deviceOutput): MobilePlatform {
  const launches = new WeakMap<WebDriverSession, string>();
  return {
    surface: 'android',

    capabilities(choice): Record<string, unknown> {
      if (choice && !target.installedHash) throw new Error('Opening choices require a disposable installation.');
      return {
        platformName: 'Android',
        'appium:automationName': 'UiAutomator2',
        'appium:udid': target.serial,
        'appium:appPackage': target.appPackage,
        ...(target.appActivity ? { 'appium:appActivity': target.appActivity } : {}),
        'appium:autoLaunch': false,
        'appium:noReset': true,
        'appium:newCommandTimeout': 300,
        // UiAutomator2's own helper apks have to be installed on the device
        // before a session can start, and on a cold emulator that is slower
        // than the default allows.
        'appium:uiautomator2ServerInstallTimeout': 120_000,
        'appium:uiautomator2ServerLaunchTimeout': 120_000,
        'appium:adbExecTimeout': 120_000,
      };
    },

    parse(source: string): AxNode {
      const owners = [...source.matchAll(/\spackage="([^"]+)"/g)];
      if (owners.length && !owners.some(match => match[1] === target.appPackage)) {
        throw new Error('Another application is in front.');
      }
      return fromAndroid(source, target.appPackage);
    },

    locator(name: string, action: 'click' | 'fill' | 'check' = 'click', node?: AxNode): Locator {
      // The element that was read, as long as it can still be used.
      if (node?.ref && node.owner === target.appPackage) return { using: 'xpath', value: `${node.ref}[@enabled='true']` };
      // XPath, matching exactly the two attributes fromAndroid builds a name
      // out of and in the same order of preference, so the element acted on is
      // the element that was read. See the same note on the iOS locator.
      const literal = xpathLiteral(name);
      const named = `normalize-space(@content-desc)=${literal} or (not(normalize-space(@content-desc)) and normalize-space(@text)=${literal})`;
      const role = androidRolePredicate(action);
      // An empty field is named by its hint, which it also reports as its text.
      const hinted = action === 'fill' ? ` or (not(normalize-space(@content-desc)) and normalize-space(@hint)=${literal})` : '';
      return {
        using: 'xpath',
        value: `//*[@enabled='true' and @package=${xpathLiteral(target.appPackage)} and (${named}${hinted}) and (${role})]`,
      };
    },

    async typed(session) {
      await session.execute('mobile: hideKeyboard').catch(() => undefined);
    },

    async further(session, source) {
      for (const area of scrollAreas(source, target.appPackage).slice(0, 3)) {
        try {
          const more = await session.execute('mobile: scrollGesture', [{ ...area, direction: 'down', percent: 1 }]);
          return more === true ? 'more' : true;
        } catch { /* Try another scrollable area. */ }
      }
      return false;
    },

    async release() {
      return await target.keeper?.settle() ?? [];
    },

    context(): AxLocation {
      // An app has no URL; the package name is the honest nearest thing.
      return { url: `android://${target.appPackage}`, title: target.appPackage };
    },

    async record(into: string): Promise<Recorder | undefined> {
      return startRecording(target.serial, `${into}.mp4`, target.keeper);
    },

    async ended(session: WebDriverSession): Promise<boolean> {
      return await session.execute('mobile: queryAppState', [{ appId: target.appPackage }]) === NOT_RUNNING;
    },

    async crashed(session: WebDriverSession): Promise<boolean> {
      const since = launches.get(session);
      if (!since) {
        if (target.keeper) throw new Error('No device clock.');
        return false;
      }
      // Android 11 has no --uid filter. Require ActivityManager’s system UID here.
      // The third field identifies the process. Never report the payload.
      const events = await read(target.serial, [
        'logcat', '-b', 'events', '-d', '-T', since, '-v', 'epoch', '-v', 'uid', '-v', 'printable', 'am_crash:I', '*:S',
      ]);
      return events.split('\n').some((line) => {
        const process = /^\s*\d+\.\d+\s+1000\s+\d+\s+\d+\s+I\s+am_crash:\s*\[\d+,\d+,([^,]+),/.exec(line)?.[1];
        return process === target.appPackage || process?.startsWith(target.appPackage + ':');
      });
    },

    async restart(session: WebDriverSession): Promise<void> {
      await session.execute('mobile: terminateApp', [{ appId: target.appPackage }]);
      if (target.keeper) {
        await requireEmulator(target.serial);
        if (target.installedHash) {
          await assertInstalled(target.serial, target.appPackage, target.installedHash);
          const cleared = await adb(target.serial, ['shell', 'pm', 'clear', shellQuote(target.appPackage)]);
          if (cleared.trim() !== 'Success') throw new Error('Could not reset the test app.');
        }
      }
      // Use the device clock, not the host's. A crash during activation counts too.
      const since = (await read(target.serial, ['shell', 'date', '+%s.%N']).catch(() => '')).trim();
      if (/^\d+\.\d{9}$/.test(since)) launches.set(session, since);
      if (target.keeper) {
        const result = await adb(target.serial, launchArgs(await launcherOf(target), target.baseURL));
        if (/^\s*(Error|Exception|SecurityException)|Status: (?!ok)/m.test(result)) throw new Error('Android could not launch the app.');
        return;
      }
      await session.execute('mobile: activateApp', [{ appId: target.appPackage }]);
    },
  };
}

/** sdkRoot finds the Android SDK.
 *
 *  Found rather than assumed, and the environment is asked first: a machine
 *  with the SDK somewhere else is ordinary, and a hardcoded path would make
 *  this driver work on exactly one laptop. */
export function sdkRoot(): string {
  return process.env['ANDROID_HOME']
    ?? process.env['ANDROID_SDK_ROOT']
    ?? defaultSdkRoot(process.platform, homedir());
}

/** defaultSdkRoot is where the Android installer puts the SDK, per system.
 *
 *  It used to be the macOS path on every system, which is a path that does
 *  not exist on Linux or Windows, so a machine that had installed the SDK the
 *  normal way was told the SDK was missing. */
export function defaultSdkRoot(platform: NodeJS.Platform, home: string): string {
  if (platform === 'darwin') return join(home, 'Library', 'Android', 'sdk');
  if (platform === 'win32') return join(home, 'AppData', 'Local', 'Android', 'Sdk');
  return join(home, 'Android', 'Sdk');
}

/** adbPath is the adb binary, whether or not the SDK is on PATH.
 *
 *  A great many machines have the SDK installed and never put platform-tools
 *  on PATH, so resolving it here is the difference between this driver working
 *  out of the box and failing with "adb: command not found" at the first
 *  step. */
export function adbPath(): string {
  return join(sdkRoot(), 'platform-tools', 'adb');
}

/** toolsPresent answers whether the SDK pieces this driver needs are there,
 *  so a missing SDK is reported as a missing SDK rather than as a failing
 *  application. */
export async function toolsPresent(): Promise<boolean> {
  try {
    await access(adbPath(), constants.X_OK);
    return (await stat(adbPath())).isFile();
  } catch {
    return false;
  }
}

/** devices lists the attached devices adb can see, ready ones first. */
export async function devices(): Promise<readonly { serial: string; state: string }[]> {
  const { stdout } = await run(adbPath(), ['devices']);
  return stdout.split('\n')
    .slice(1)
    .map((line) => line.trim())
    .filter((line) => line.length > 0 && !line.startsWith('*'))
    .map((line) => {
      const [serial = '', state = ''] = line.split(/\s+/);
      return { serial, state };
    })
    .filter((d) => d.serial)
    .sort((a, b) => (a.state === 'device' ? -1 : 0) - (b.state === 'device' ? -1 : 0));
}

const EMULATOR = /^emulator-\d+$/;

export function emulatorSerial(
  attached: Awaited<ReturnType<typeof devices>>, requested?: string,
): string | undefined {
  // Never install a repository's APK on a phone plugged into the host.
  const ready = attached.filter(d => d.state === 'device' && EMULATOR.test(d.serial));
  if (requested && !ready.some(d => d.serial === requested)) {
    throw new Error('Start the Android emulator named by mobile.device. Check its serial with adb devices.');
  }
  if (!requested && ready.length > 1) {
    throw new Error('Several Android emulators are running. Choose one with mobile.device.');
  }
  return requested ?? ready[0]?.serial;
}

/** avds lists the emulator images this machine can boot. */
export async function avds(): Promise<readonly string[]> {
  const { stdout } = await run(join(sdkRoot(), 'emulator', 'emulator'), ['-list-avds']);
  return stdout.split('\n').map((l) => l.trim()).filter(Boolean);
}

/** bootEmulator starts an AVD headless and waits until it has finished
 *  booting, returning its adb serial.
 *
 *  READINESS IS THE PACKAGE MANAGER ANSWERING, not a property and not adb.
 *
 *  `adb wait-for-device` returns as soon as the daemon can see the device,
 *  which is long before the system is usable: the device reports `device`
 *  while `pm` still answers "Can't find service: package".
 *
 *  The traditional fix is to poll the `sys.boot_completed` property, and on
 *  this image THAT PROPERTY DOES NOT EXIST. Measured on an API 36 emulator
 *  (Android 16): `getprop sys.boot_completed` prints nothing and exits ZERO,
 *  and the name appears nowhere in a full `getprop` dump, while the device is
 *  running 313 processes and booting normally. A poll waiting for it to become
 *  "1" therefore waits forever and then reports a device that never booted,
 *  which is a false statement about a device that booted fine. An exit code of
 *  zero from a property that is absent is not a verdict.
 *
 *  So this waits for the capability it is about to use instead of for a proxy
 *  for it: the package manager listing packages. It cannot be absent on a
 *  ready device, it says no while the device is still coming up, and it is the
 *  exact service the very next step needs, because the next step installs an
 *  apk. */
export async function bootEmulator(
  avd: string,
  options: {
    readonly headless?: boolean;
    readonly timeoutMs?: number;
    /** Erase the device before booting. Off by default: see below. */
    readonly wipe?: boolean;
    /** Megabytes of guest RAM, overriding the AVD's own setting. */
    readonly memoryMb?: number;
    readonly keeper?: Keeper;
  } = {},
): Promise<string> {
  const before = new Set((await devices()).map((d) => d.serial));
  const child = spawn(
    join(sdkRoot(), 'emulator', 'emulator'),
    [
      '-avd', avd,
      ...(options.headless === false ? [] : ['-no-window']),
      '-no-audio', '-no-boot-anim', '-no-snapshot',
      // Wiping is OFF by default, which is the opposite of what it should
      // obviously be and is the right answer for a reason worth writing down.
      //
      // A fresh device sounds strictly better, and it costs a full first boot
      // every time: the system has to rebuild everything it would otherwise
      // have kept. On a machine that is short of memory that is the difference
      // between an emulator that boots and one that never reports
      // sys.boot_completed at all, which is exactly what happened here. And it
      // buys very little, because the state a rehearsal must not inherit is
      // the APPLICATION's, and that is handled per workflow by restart() and
      // by reinstalling the apk, neither of which needs the device erased.
      ...(options.wipe ? ['-wipe-data'] : []),
      ...(options.memoryMb ? ['-memory', String(options.memoryMb)] : []),
    ],
    { stdio: ['ignore', 'ignore', 'ignore'], detached: true },
  );
  await once(child, 'spawn');
  child.unref();
  if (child.pid !== undefined) await options.keeper?.owe({ name: 'the test emulator', end: child.pid });

  const deadline = Date.now() + (options.timeoutMs ?? 300_000);
  let serial: string | undefined;
  while (Date.now() < deadline) {
    if (!serial) {
      for (const device of await devices()) {
        if (before.has(device.serial) || device.state !== 'device' || !EMULATOR.test(device.serial)) continue;
        const name = await deviceOutput(device.serial, ['emu', 'avd', 'name']).catch(() => '');
        if (name.split(/\s*\r?\n/)[0] === avd) {
          serial = device.serial;
          break;
        }
      }
    }
    if (serial) {
      if (await packageManagerReady(serial)) return serial;
    }
    await new Promise((resolve) => setTimeout(resolve, 2_000));
  }
  throw new Error(
    `the emulator ${avd} did not finish booting within ` +
    `${Math.round((options.timeoutMs ?? 300_000) / 1000)}s` +
    (serial
      ? ` (it appeared as ${serial}, but its package manager never answered, so nothing ` +
        `could have been installed on it)`
      : ' (it never appeared in "adb devices" at all)'),
  );
}

/** packageManagerReady answers whether the device can serve `pm` yet.
 *
 *  Counting real package lines rather than trusting the exit code. `adb shell`
 *  reports the exit status of ADB, not of the command on the device, so a
 *  device answering "Can't find service: package" exits ZERO with that
 *  sentence on stdout. Reading the status alone calls a device ready while the
 *  package manager is still absent, and the install that follows then fails
 *  for a reason that looks nothing like the cause. */
export async function packageManagerReady(serial: string): Promise<boolean> {
  return run(adbPath(), ['-s', serial, 'shell', 'pm', 'list', 'packages'], { timeout: 30_000 })
    .then(({ stdout }) => stdout.split('\n').some((line) => line.startsWith('package:')))
    .catch(() => false);
}

/** A refusal that means "ask again shortly", not "this will never work".
 *
 *  Both sentences below come from a device whose system services are still
 *  settling, and BOTH are emitted by a device that reports `device` to adb and
 *  answers a shell command. A boot is not a moment, it is a period during which
 *  services appear, and on a loaded host the package manager can answer once
 *  and be gone again when its process is restarted. Treating either as a
 *  permanent failure turns a device that is nearly ready into a run that
 *  reports it could not install. */
// On an Android 11 cold boot the package list can be ready before the
// storage service can reserve space for the installation.
const STILL_SETTLING = /device is still booting|Can't find service: package|closed|PackageManagerInternal\.freeStorage/i;

/** installApk installs the test application without granting runtime permissions.
 *
 *  Retried, because the refusals above are timing rather than truth. The
 *  alternative is to wait longer before the first attempt, which cannot work:
 *  there is no instant at which a device becomes ready, only an interval over
 *  which it does, and the install itself is the only completely honest probe
 *  for whether the thing we need is possible yet. Anything else is a proxy that
 *  can disagree with it, and on this platform one already does: `pm
 *  install-create` answered Success while `adb install` was still refusing. */
export async function installApk(
  serial: string, apk: string, options: { readonly timeoutMs?: number; readonly keepExisting?: boolean } = {},
): Promise<void> {
  const deadline = Date.now() + (options.timeoutMs ?? 300_000);
  // -R refuses to replace an app another run installed since the check.
  const keep = options.keepExisting ? ['-R'] : [];
  let last = '';
  for (;;) {
    try {
      const { stdout } = await run(adbPath(), ['-s', serial, 'install', '--no-incremental', '-t', ...keep, apk], { timeout: 180_000 });
      if (!/^Success\s*$/m.test(stdout)) {
        if (STILL_SETTLING.test(stdout)) throw new Error('Android device is still booting.');
        throw new Error('Android refused the install.');
      }
      return;
    } catch (err) {
      last = err instanceof Error ? err.message : String(err);
      if (err instanceof Error && 'stdout' in err) last += String(err.stdout);
      if (!STILL_SETTLING.test(last) || Date.now() >= deadline) {
        throw new Error('Android could not install the test APK.');
      }
      await new Promise((resolve) => setTimeout(resolve, 5_000));
    }
  }
}

/** startRecording begins an on-device screen recording.
 *
 *  Returns undefined rather than throwing when recording will not start, for
 *  the same reason the iOS one does: a recording is evidence about a run, and
 *  a run that produced a verdict must not become a failure because the camera
 *  did not work. */
async function startRecording(
  serial: string, path: string, keeper: Keeper | undefined,
): Promise<Recorder | undefined> {
  const file = `af-${Date.now()}.mp4`;
  const remote = `/sdcard/${file}`;
  await keeper?.owe({
    name: `the screen recording ${file} on ${serial}`,
    run: [adbPath(), '-s', serial, 'shell', `${stopOnDevice(remote)}; rm -f ${remote}`],
    still: { run: [adbPath(), '-s', serial, 'shell', 'ls', '/sdcard/'], says: file },
  });
  let child;
  try {
    child = spawn(
      adbPath(),
      // screenrecord refuses to run without a time limit on some builds, and
      // three minutes is comfortably past any workflow's budget.
      ['-s', serial, 'shell', 'screenrecord', '--time-limit', '180', remote],
      { stdio: ['ignore', 'ignore', 'pipe'] },
    );
  } catch {
    return undefined;
  }
  let failed = false;
  child.on('error', () => { failed = true; });
  // screenrecord needs a moment on the device before it is capturing, the
  // same as the simulator recorder does. Measured there: stopping at one
  // second produced no file at all. The device side cannot be polled as
  // cheaply as a local path, so the guarantee is made at the other end, by
  // holding the stop until the minimum window has passed.
  await new Promise((resolve) => setTimeout(resolve, 1_000));
  if (failed || child.exitCode !== null) {
    if (child.exitCode === null) child.kill('SIGKILL');
    return undefined;
  }
  const startedAt = Date.now();
  return { stop: () => stopRecording(serial, child, remote, path, startedAt) };
}

/** stopOnDevice ends this recording and no other: a person can be recording their
 *  own screen. It asks the processes named screenrecord and never searches command
 *  lines, because Android's pkill then ends the shell it runs in, and whatever
 *  comes after it in the same command is not done. */
function stopOnDevice(remote: string): string {
  return `for p in $(pidof screenrecord); do grep -q ${remote} /proc/$p/cmdline && kill -INT $p; done`;
}

/** The shortest recording worth finalizing, for the reason above. */
const RECORDER_MINIMUM_MS = 2_500;

/** stopRecording finalizes the recording, pulls it, and proves it is playable.
 *
 *  THE STOP HAS TO REACH THE PROCESS ON THE DEVICE, which is the part that is
 *  easy to get wrong and impossible to see afterwards. Killing the local adb
 *  client does not stop `screenrecord`: the recorder is a separate process on
 *  the phone, and orphaning it leaves a file that is still being written while
 *  it is pulled. screenrecord also writes the mp4 index, the moov atom, only
 *  when it is interrupted CLEANLY, so a SIGKILL leaves a file of plausible
 *  size that no player will open.
 *
 *  So the signal is sent to the process ON THE DEVICE with pkill -INT, then
 *  the local client is waited on, then the file is pulled, and only then is it
 *  checked for its index. A file that fails that check is reported as no video
 *  rather than as a video, because a path to an unplayable file sends whoever
 *  is debugging a failure to their player instead of to the bug. */
async function stopRecording(
  serial: string, child: ReturnType<typeof spawn>, remote: string, path: string,
  startedAt: number,
): Promise<string | undefined> {
  try {
    const short = RECORDER_MINIMUM_MS - (Date.now() - startedAt);
    if (short > 0) await new Promise((resolve) => setTimeout(resolve, short));

    // Let a slow recorder write its first frame without opening the home screen.
    for (let retry = 0; retry < 3 && child.exitCode === null; retry++) {
      const size = await deviceOutput(serial, ['shell', 'stat', '-c', '%s', remote]).catch(() => '');
      if (size.trim() !== '0') break;
      await new Promise(resolve => setTimeout(resolve, 500));
    }

    await run(adbPath(), ['-s', serial, 'shell', stopOnDevice(remote)])
      .catch(() => undefined);

    if (!await recorderExited(child)) return undefined;
    // screenrecord finishes writing the index just after it is interrupted,
    // and pulling into that window is how a truncated file is produced.
    await new Promise((resolve) => setTimeout(resolve, 1_500));

    await run(adbPath(), ['-s', serial, 'pull', remote, path], { timeout: 120_000 });
    await run(adbPath(), ['-s', serial, 'shell', 'rm', '-f', remote]).catch(() => undefined);

    return (await isPlayable(path)) ? path : undefined;
  } catch {
    return undefined;
  }
}

export function shellQuote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`;
}

/** launchArgs is the adb arguments, after `-s serial`, that launch one activity.
 *
 *  Exported so a unit test can read the exact words the device will receive.
 *  `am start` rather than Appium's activateApp, because the extra that carries
 *  the environment address has to arrive with the launch: activating a running
 *  app would keep whatever it was started with.
 *
 *  The activity is always named with -n. Naming the package alone, with -p,
 *  looks like it would do and does not: Android only starts an unnamed activity
 *  that declares the DEFAULT category, and a launcher activity does not, so on
 *  a real device every launch was refused. */
export function launchArgs(component: string, baseURL?: string): string[] {
  return [
    'shell', 'am', 'start', '-W',
    '-a', shellQuote('android.intent.action.MAIN'),
    '-c', shellQuote('android.intent.category.LAUNCHER'),
    '-n', shellQuote(component),
    ...(baseURL ? ['--es', shellQuote('AF_BASE_URL'), shellQuote(baseURL)] : []),
  ];
}

/** launcherOf is the component a person's tap on the app's icon starts: the one
 *  the job named, or the one the device's package manager answers with. */
async function launcherOf(target: AndroidTarget): Promise<string> {
  if (target.appActivity) return `${target.appPackage}/${target.appActivity}`;
  const said = await adb(target.serial, [
    'shell', 'cmd', 'package', 'resolve-activity', '--brief',
    '-a', 'android.intent.action.MAIN', '-c', 'android.intent.category.LAUNCHER',
    shellQuote(target.appPackage),
  ]);
  const ours = (text: string) => text.split('\n').map((line) => line.trim())
    .filter((line) => line.startsWith(`${target.appPackage}/`));
  const [only] = ours(said);
  if (only) return only;
  // More than one icon, and the device answers with its own chooser. A debug
  // build with LeakCanary in it is the common case. The application's own
  // screens are preferred to one a library brought.
  const all = ours(await adb(target.serial, [
    'shell', 'cmd', 'package', 'query-activities', '--brief',
    '-a', 'android.intent.action.MAIN', '-c', 'android.intent.category.LAUNCHER',
    shellQuote(target.appPackage),
  ]));
  const first = all.find((line) => {
    const name = line.slice(target.appPackage.length + 1);
    return name.startsWith('.') || name.startsWith(`${target.appPackage}.`);
  }) ?? all[0];
  if (first) return first;
  throw new Error('No launcher activity for the Android app.');
}

async function adb(serial: string, args: string[]): Promise<string> {
  const { stdout } = await run(adbPath(), ['-s', serial, ...args], { timeout: 60_000 });
  return stdout;
}

export async function requireEmulator(serial: string): Promise<void> {
  if (!EMULATOR.test(serial) || !(await adb(serial, ['shell', 'getprop ro.boot.qemu; getprop ro.kernel.qemu'])).split(/\s+/).includes('1')) {
    throw new Error('Only an Android emulator can be used.');
  }
}

export function mappedTo(listed: string, port: number): string | undefined {
  for (const line of listed.split('\n')) {
    const at = /(\S+)\s+(\S+)\s*$/.exec(line);
    if (at && at[1] === `tcp:${port}`) return at[2];
  }
  return undefined;
}

async function assertInstalled(serial: string, id: string, hash: string): Promise<void> {
  const said = await adb(serial, ['shell', 'pm', 'path', shellQuote(id)]).catch(() => '');
  const path = said.split('\n').map((line) => line.trim())
    .find((line) => line.startsWith('package:'))?.slice('package:'.length);
  if (path) {
    const theirs = /^[0-9a-f]{64}/m.exec(await adb(serial, ['shell', 'sha256sum', shellQuote(path)]))?.[0];
    if (theirs === hash) return;
  }
  throw new Error('The installed Android app does not match the supplied APK.');
}

export function scrollAreas(source: string, owner?: string): readonly {
  left: number; top: number; width: number; height: number;
}[] {
  return [...source.matchAll(/<[^>]*\bscrollable="true"[^>]*>/g)]
    .map(([tag]) => tag)
    .filter(tag => !owner || tag.includes(` package="${owner}"`))
    .filter((tag) => !/\bclass="[^"]*(ViewPager|HorizontalScrollView)/.test(tag))
    .flatMap((tag) => {
      const at = /\bbounds="\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]"/.exec(tag);
      if (!at) return [];
      const [left, top, right, bottom] = at.slice(1).map(Number) as [number, number, number, number];
      return right > left && bottom > top
        ? [{
            left: Math.round(left + (right - left) * 0.1),
            top: Math.round(top + (bottom - top) * 0.15),
            width: Math.round((right - left) * 0.8),
            height: Math.round((bottom - top) * 0.7),
          }] : [];
    })
    .sort((a, b) => b.width * b.height - a.width * a.height);
}

export async function prepareAndroid(
  doc: MobileDoc, device: { serial: string } | { avd: string }, baseURL?: string, disposable = false,
): Promise<MobilePlatform> {
  if (!/^[A-Za-z]\w*(\.[A-Za-z]\w*)+$/.test(doc.id)) throw new Error('Invalid application ID.');
  if (doc.activity && !/^\.?[a-zA-Z_$][\w$]*(\.[a-zA-Z_$][\w$]*)*$/.test(doc.activity)) {
    throw new Error('Invalid Android activity.');
  }
  if (doc.server !== undefined) localEndpoint(doc.server);
  const endpoint = baseURL ? localEndpoint(baseURL) : undefined;
  if (endpoint?.hostname === 'localhost') endpoint.hostname = '127.0.0.1';
  if (doc.app && await apkPackage(doc.app) !== doc.id) throw new Error('APK and application ID differ.');

  let stage = 'start the emulator';
  const keeper = await Keeper.start();
  try {
    const serial = 'serial' in device ? device.serial : await bootEmulator(device.avd, { keeper });
    stage = 'verify the emulator';
    await requireEmulator(serial);
    const on = (...args: string[]): [string, ...string[]] => [adbPath(), '-s', serial, ...args];
    const list = ['shell', 'pm', 'list', 'packages', '-u'];
    stage = 'list installed apps';
    const packages = (await adb(serial, list)).split(/\s+/).filter(line => line.startsWith('package:'));
    if (!packages.length) throw new Error('Cannot check installed packages.');
    const missing = !packages.includes('package:' + doc.id);
    if (missing && !doc.app) throw new Error('The app is missing.');
    if (disposable) {
      stage = 'use a clean emulator without the test app installed';
      if (!missing || !doc.app) throw new Error('The test app is already installed.');
    }
    const hash = doc.app && await fileSha256(doc.app);
    if (doc.app && hash) {
      if (missing) {
        await requireEmulator(serial);
        await keeper.owe({
          name: 'test APK', run: on('shell',
            `path=$(pm path ${doc.id} | head -1); ` +
            `case "$path" in package:*) sum=$(sha256sum "\${path#package:}") || exit 1; ` +
            `[ "\${sum%% *}" = ${hash} ] && pm uninstall ${doc.id};; esac`),
          still: { run: on(...list), says: 'package:' + doc.id + '\n' },
        });
        stage = 'install the APK';
        await keeper.install(serial, doc.app, disposable);
      }
      stage = 'verify the installed APK';
      await assertInstalled(serial, doc.id, hash);
    }
    // A slow emulator can cover every app with a system error dialog.
    // Crash checks use the event log, not these dialogs.
    const dialogs = ['global', 'hide_error_dialogs'];
    const previous = (await adb(serial, ['shell', 'settings', 'get', ...dialogs]).catch(() => '')).trim();
    if (previous === 'null' || previous === '0') {
      const restore = previous === 'null' ? ['delete', ...dialogs] : ['put', ...dialogs, previous];
      await keeper.owe({
        name: 'emulator error dialogs',
        run: on('shell', 'settings', ...restore),
      });
      await adb(serial, ['shell', 'settings', 'put', ...dialogs, '1']).catch(() => undefined);
    }
    stage = 'connect the local test port';
    if (endpoint) {
      const port = Number(endpoint.port || (endpoint.protocol === 'https:' ? 443 : 80));
      const local = 'tcp:' + port;
      const existing = mappedTo(await adb(serial, ['reverse', '--list']), port);
      if (existing && existing !== local) throw new Error('Test port already in use.');
      if (!existing) {
        await keeper.owe({
          name: 'test port', run: on('reverse', '--remove', local),
          still: { run: on('reverse', '--list'), says: ' ' + local + ' ' },
        });
        await adb(serial, ['reverse', '--no-rebind', local, local]);
      }
    }
    const target = {
      serial, keeper, appPackage: doc.id,
      ...(missing && hash ? { installedHash: hash } : {}),
      ...(doc.activity ? { appActivity: doc.activity } : {}),
      ...(endpoint ? { baseURL: endpoint.href } : {}),
    };
    stage = 'find the launcher activity';
    const component = await launcherOf(target);
    return androidPlatform({ ...target, appActivity: component.slice(doc.id.length + 1) });
  } catch {
    const left = await keeper.settle();
    throw new Error(left.length ? 'Android setup failed and cleanup was incomplete.' :
      `Android setup failed: could not ${stage}.`);
  }
}
