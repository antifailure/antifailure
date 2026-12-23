// The Android driver: drives an app on an emulator, or on a phone its owner
// allowed by name, through its view hierarchy.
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
import { access, stat } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { apkPackage, fileSha256 } from './apk.ts';
import { fromAndroid, xpathLiteral } from './axsource.ts';
import { Keeper } from './keeper.ts';
import { isPlayable, type CrashAnswer, type MobilePlatform, type Recorder } from './mobile.ts';
import type { Say } from './say.ts';
import type { MobileDoc } from '../jobdoc.ts';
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
  /** The adb serial, "emulator-5554" or a device's own. */
  readonly serial: string;
  /** A person's own phone, which they allowed by name. Absent is an emulator. */
  readonly phone?: boolean;
  /** This run installed the application, and the file it installed is the one
   *  appPackage names. Absent for an application that was already there. */
  readonly installed?: boolean;
  /** Holds what the run owes the device. Absent only in a test. */
  readonly keeper?: Keeper;
  readonly appPackage: string;
  /** The launchable activity. Absent lets the driver resolve it from the
   *  package's manifest, which is what an apk installed out of band needs. */
  readonly appActivity?: string;
  /** The address of the environment this run rehearses.
   *
   *  An app has no way to be told an address from outside it, so it is handed
   *  one as the intent extra AF_BASE_URL, the same name the terminal, desktop
   *  and iOS drivers use. Absent launches the app as it was, which is what a
   *  run with no environment behind it should do. */
  readonly baseURL?: string;
}

/** shellQuote quotes one argument value for the shell that runs ON THE DEVICE.
 *
 *  adb joins its arguments and hands the result to a shell on the device, so
 *  a value with a space, a semicolon or an ampersand in it would be split or
 *  read as a command. Single quotes make the value literal, and the one
 *  character single quotes cannot contain is closed, escaped and reopened the
 *  way every POSIX shell spells it. */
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
  throw new Error(
    `${target.appPackage} has no application to open on ${target.serial}. Either it is not ` +
    `installed, and mobile.app names the apk to install, or mobile.id is not its package ` +
    `name. The device said: ${said.trim() || 'nothing'}`,
  );
}

/** adb runs one adb command against one device and returns everything it said.
 *  A command that fails throws with what the DEVICE said: Node's own message is
 *  the command line, which names everything except the reason. */
async function adb(serial: string, args: readonly string[]): Promise<string> {
  try {
    // Past the default of 1 MiB Node ends the command, and a long log would then be
    // no log at all.
    const { stdout, stderr } = await run(adbPath(), ['-s', serial, ...args], {
      timeout: 60_000, maxBuffer: 32 * 1024 * 1024,
    });
    return `${stdout}\n${stderr}`;
  } catch (err) {
    const { stdout = '', stderr = '', message = String(err) } =
      err as { stdout?: string; stderr?: string; message?: string };
    const said = `${stdout}\n${stderr}`.trim();
    throw new Error(said || message);
  }
}

/** loopbackPort is the port an address means ON THE HOST, or undefined when
 *  the address is not the host's own loopback.
 *
 *  On an emulator 127.0.0.1 is the emulator, not this machine, so an address
 *  the runner hands an app would otherwise point at the phone itself. adb
 *  reverse maps that port back to the host, so the one address works on both
 *  sides and the app needs no special case. Only a loopback address has a
 *  port worth mapping: a host name or a LAN address reaches this machine by
 *  itself. */
export function loopbackPort(baseURL: string | undefined): number | undefined {
  if (!baseURL) return undefined;
  let url: URL;
  try {
    url = new URL(baseURL);
  } catch {
    return undefined;
  }
  if (!['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname)) return undefined;
  if (url.port) return Number(url.port);
  // No port written, so the protocol's default is the one being spoken to.
  return url.protocol === 'https:' ? 443 : 80;
}

/** androidPlatform is everything the shared mobile loop needs for Android. */
export function androidPlatform(target: AndroidTarget): MobilePlatform {
  // Set by restart. The device's own clock, because its log is dated by it.
  let launchedAt: string | undefined;
  let home: string | undefined;
  return {
    surface: 'android',

    capabilities(): Record<string, unknown> {
      return {
        platformName: 'Android',
        'appium:automationName': 'UiAutomator2',
        'appium:udid': target.serial,
        'appium:appPackage': target.appPackage,
        ...(target.appActivity ? { 'appium:appActivity': target.appActivity } : {}),
        // Not started by Appium, which would open it before the run has given it
        // an address, and not installed by Appium, because by now it is.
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
      return fromAndroid(source, target.appPackage);
    },

    locator(name: string): Locator {
      // By name alone. The loop acts on the exact node it read, by its ref, and
      // this is what is left for a caller that holds only a name.
      const literal = xpathLiteral(name);
      return {
        using: 'xpath',
        value: `//*[@package=${xpathLiteral(target.appPackage)} and ` +
          `(@content-desc=${literal} or @text=${literal} or @hint=${literal})]`,
      };
    },

    context(): AxLocation {
      // An app has no URL; the package name is the honest nearest thing.
      return { url: `android://${target.appPackage}`, title: target.appPackage };
    },

    async record(into: string): Promise<Recorder | undefined> {
      return startRecording(target.serial, `${into}.mp4`, target.keeper);
    },

    async restart(session: WebDriverSession): Promise<void> {
      // Same reason as the iOS driver: a session attaches to a running app,
      // so without this the second workflow starts on the first one's screen.
      // UiAutomator2 spells the argument `appId`, not `bundleId`.
      await session.execute('mobile: terminateApp', [{ appId: target.appPackage }]);
      await forget(target);
      // Mapped before the launch, because the launch is what carries the
      // address and an app that dials it at startup finds nothing otherwise.
      const port = loopbackPort(target.baseURL);
      if (port !== undefined) {
        await adb(target.serial, ['reverse', `tcp:${port}`, `tcp:${port}`]);
      }
      home = (await adb(target.serial, [
        'shell', 'cmd', 'package', 'resolve-activity', '--brief',
        '-a', 'android.intent.action.MAIN', '-c', 'android.intent.category.HOME',
      ])).split('\n').map((line) => line.trim()).find((line) => /^[\w.]+\//.test(line))?.split('/')[0];
      launchedAt = /\d{9,}/.exec(await adb(target.serial, ['shell', 'date', '+%s']))?.[0];
      await launch(target);
    },

    async ownerOf(session: WebDriverSession, element: string): Promise<string | undefined> {
      return session.attribute(element, 'package');
    },

    async typed(session: WebDriverSession): Promise<void> {
      // Android's keyboard is not in the tree and is on the screen, so a press
      // aimed at a button under it lands on a key. A device that has none
      // showing, or will not hide it, is left as it is.
      await session.execute('mobile: hideKeyboard').catch(() => undefined);
    },

    async further(session: WebDriverSession, source: string): Promise<boolean> {
      // The largest few. A screen can declare any number of areas that scroll, and
      // trying each of them would be the whole of the workflow's time.
      for (const area of scrollAreas(source).slice(0, MAX_SCROLL_AREAS)) {
        // It answers whether there is more after this, not whether it moved, so
        // the answer is left to the caller, who reads the screen again.
        const went = await session.execute('mobile: scrollGesture', [
          { ...area, direction: 'down', percent: 1 },
        ]).then(() => true, () => false);
        if (went) return true;
      }
      return false;
    },

    // A web page is empty in the first read of it and filled in by a later one,
    // seen on a real device. This is for one that never is.
    unreadable(source: string): string | undefined {
      return /\bclass="android\.webkit\.WebView"[^>]*\/>/.test(source)
        ? 'Part of this screen is a web page, and the device handed over none of what is in it, so ' +
          'what was expected may be there.'
        : undefined;
    },

    away(source: string): 'home' | 'other' | undefined {
      const owners = new Set([...source.matchAll(/ package="([^"]*)"/g)].map((m) => m[1]));
      if (owners.size === 0 || owners.has(target.appPackage)) return undefined;
      return home !== undefined && owners.has(home) ? 'home' : 'other';
    },

    // On a phone nothing but the application this run installed is used, and that
    // includes a screen of another one that it opened.
    ...(target.phone ? { alone: true } : {}),

    async crashed(say: Say): Promise<CrashAnswer> {
      if (launchedAt === undefined) {
        return { answer: 'unknown', why: 'the device did not say what time it was when the application opened' };
      }
      let log: string;
      try {
        log = await adb(target.serial, ['logcat', '-b', 'crash', '-d', '-v', 'raw', '-T', `${launchedAt}.000`]);
      } catch (err) {
        return { answer: 'unknown', why: `the device's crash log could not be read: ${say(messageOf(err)).slice(0, 300)}` };
      }
      return crashAnswer(log, target.appPackage, say);
    },

    async release(): Promise<readonly string[]> {
      return await target.keeper?.settle() ?? [];
    },
  };
}

/** scrollAreas is where on this screen a finger can scroll something up and
 *  down, largest first.
 *
 *  Kept away from the edges of whatever scrolls. A list usually runs to the
 *  bottom of the screen, and a swipe that starts there is Android's own gesture
 *  for leaving the application: the first scroll on a real device went to the
 *  list of recent applications. */
export function scrollAreas(source: string): readonly {
  left: number; top: number; width: number; height: number;
}[] {
  return [...source.matchAll(/<[^>]*\bscrollable="true"[^>]*>/g)]
    .map(([tag]) => tag)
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

/** forget erases what the application saved, so a workflow does not start
 *  signed in as the one before it, the way each web workflow has its own
 *  browser context.
 *
 *  Only on an emulator, and only for an application this run installed from a
 *  file that says it is that application. On somebody's own phone, or for an
 *  application that was already there, what it saved is not ours to erase. Erasing
 *  also takes back the permissions the install granted, so they are granted
 *  again. */
async function forget(target: AndroidTarget): Promise<void> {
  if (!target.installed || target.phone) return;
  const name = shellQuote(target.appPackage);
  await adb(target.serial, ['shell', 'pm', 'clear', name]);
  await adb(target.serial, ['shell',
    `for p in $(dumpsys package ${name} | grep -oE 'android\\.permission\\.[A-Z_]+' | sort -u); ` +
    `do pm grant ${name} $p; done >/dev/null 2>&1; true`]);
}

/** The most areas one scroll tries. */
const MAX_SCROLL_AREAS = 3;

/** The device keeps its crash log in a ring, and what is oldest falls out. This
 *  much written since the application opened is far more than a crash is, and
 *  enough to have pushed one out of the smallest ring Android makes. */
const CRASH_LOG_FLOODED = 48 * 1024;

/** crashAnswer is what a crash log that was read has to say. A log that is full of
 *  something else is not an answer: an application can write to it. */
export function crashAnswer(log: string, appPackage: string, say: Say): CrashAnswer {
  const detail = crashIn(log, appPackage, say);
  if (detail) return { answer: 'crashed', detail };
  const refused = /^(?:logcat: |read: unexpected EOF|Logcat read failure).*/m.exec(log);
  if (refused) {
    return { answer: 'unknown', why: `the device's crash log could not be read: ${say(refused[0]).slice(0, 300)}` };
  }
  if (log.length > CRASH_LOG_FLOODED) {
    return { answer: 'unknown', why: 'so much was written to the device\'s crash log that a crash could have been pushed out of it' };
  }
  return { answer: 'no' };
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/** crashIn reads the device's crash log for one application, and says what
 *  stopped it. Undefined when that application is not in it.
 *
 *  The message is whatever the application put in it, which can be what somebody
 *  typed, so it goes through `say` whole and is shortened after that.
 *
 *  Only its main process counts. A helper process of the same application has
 *  its own name, "com.example:sync", and stopping does not close the screen. */
export function crashIn(log: string, appPackage: string, say: Say): string | undefined {
  const lines = log.split('\n').map((line) => line.trimEnd());
  const at = lines.findIndex((line) => line.startsWith(`Process: ${appPackage}, PID: `));
  if (at >= 0) {
    const next = lines.findIndex((line, i) => i > at && line.startsWith('FATAL EXCEPTION'));
    const trace = lines.slice(at + 1, next < 0 ? undefined : next);
    // The last cause is the one that started it.
    const start = Math.max(0, trace.findLastIndex((line) => line.startsWith('Caused by: ')));
    const why = (trace[start] ?? '').replace('Caused by: ', '').trim();
    const frames = trace.slice(start + 1).map((line) => line.trim()).filter((line) => line.startsWith('at '));
    const frame = frames.find((line) => line.startsWith(`at ${appPackage}.`)) ?? frames[0];
    return `The application crashed${why ? `: ${say(why).slice(0, 300)}` : ''}${frame ? `, ${frame}` : ''}. ` +
      'The recording shows the moment it closed.';
  }
  const native = lines.findIndex((line) => line.includes(`>>> ${appPackage} <<<`));
  if (native < 0) return undefined;
  const signal = lines.slice(native, native + 6).find((line) => line.startsWith('signal '));
  return `The application crashed in native code${signal ? `: ${signal}` : ''}. ` +
    'The recording shows the moment it closed.';
}

/** launch starts the package on the device, through adb.
 *
 *  `am start` can exit zero when it fails, so the exit status is not a verdict:
 *  it prints a line beginning with "Error" and returns success. Reading only
 *  the status turns a missing activity into a workflow that starts on whatever
 *  screen was already there. */
async function launch(target: AndroidTarget): Promise<void> {
  const component = await launcherOf(target);
  const said = await adb(target.serial, launchArgs(component, target.baseURL))
    .catch((err: unknown) => {
      throw new Error(`the app on ${target.serial} did not launch: ` +
        (err instanceof Error ? err.message : String(err)));
    });
  const failure = said.split('\n').map((line) => line.trim())
    .find((line) => line.startsWith('Error'));
  if (failure) {
    throw new Error(`the app on ${target.serial} did not launch: ${failure}`);
  }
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
    await access(adbPath());
    return true;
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

/** avds lists the emulator images this machine can boot. None when the SDK has
 *  no emulator in it, which is an ordinary install for building only. */
export async function avds(): Promise<readonly string[]> {
  const emulator = join(sdkRoot(), 'emulator', 'emulator');
  if (!await access(emulator).then(() => true, () => false)) return [];
  const { stdout } = await run(emulator, ['-list-avds']);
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
    /** Ends the emulator when the run is over, however it is over. */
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
  child.unref();
  if (child.pid !== undefined) await options.keeper?.owe({ name: `the emulator ${avd}`, end: child.pid });

  const deadline = Date.now() + (options.timeoutMs ?? 300_000);
  let serial: string | undefined;
  while (Date.now() < deadline) {
    if (!serial) {
      // A phone can be plugged in while an emulator boots.
      for (const d of await devices()) {
        if (!before.has(d.serial) && d.state === 'device'
          && await isEmulator(d.serial).catch(() => false)) serial = d.serial;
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

/** The variable a person sets to let a run use their own phone. */
export const ALLOW_DEVICE = 'AF_ALLOW_DEVICE';

/** isEmulator asks the device itself. Its name says nothing: a phone can be
 *  reached over the network under any name, and so can an emulator. Android sets
 *  this property from what started it, and an application cannot. */
export async function isEmulator(serial: string): Promise<boolean> {
  const said = await adb(serial, ['shell', 'getprop ro.boot.qemu; getprop ro.kernel.qemu']);
  return said.split(/\s+/).includes('1');
}

/** isAllowedPhone compares the serial the phone itself gives. What adb calls it can
 *  be an address, and an address is whichever device answers there. */
async function isAllowedPhone(serial: string, allowed = process.env[ALLOW_DEVICE]?.trim()): Promise<boolean> {
  if (!allowed) return false;
  return (await adb(serial, ['shell', 'getprop', 'ro.serialno'])).trim() === allowed;
}

/** chooseDevice is which attached device a run may use, or undefined when an
 *  emulator has to be started.
 *
 *  A MANIFEST NEVER CHOOSES A PHONE. It comes with the branch, and the branch can
 *  be a stranger's: it says what to install, what to open and what to press. On an
 *  emulator that is what a rehearsal is. On the phone somebody left plugged in it
 *  is their messages, their photographs and their accounts. So a phone is used
 *  only when the person at the machine named that exact one, in a variable of
 *  their own, and is otherwise passed over, whatever the manifest asks for. */
export async function chooseDevice(
  named: string | undefined,
): Promise<{ readonly serial: string; readonly phone: boolean } | undefined> {
  const ready = (await devices()).filter((d) => d.state === 'device').map((d) => d.serial);
  const refusal = async (serial: string) =>
    `${serial} is a phone and not an emulator, so nothing was installed on it or opened. What runs ` +
    `there is decided by the branch, and somebody else can have written that. To allow this ` +
    `phone, set ${ALLOW_DEVICE}=${(await adb(serial, ['shell', 'getprop', 'ro.serialno'])).trim() || 'its own serial'} ` +
    'where you run af. A manifest cannot do it.';
  if (named !== undefined) {
    if (!ready.includes(named)) {
      throw new Error(`the manifest names the device ${named}, and no such device is ready. ` +
        `"adb devices" lists ${ready.length > 0 ? ready.join(', ') : 'none'}.`);
    }
    if (await isEmulator(named)) return { serial: named, phone: false };
    if (await isAllowedPhone(named)) return { serial: named, phone: true };
    throw new Error(await refusal(named));
  }
  // The one the person named first: they did it on purpose, for this.
  if (process.env[ALLOW_DEVICE]?.trim()) {
    for (const serial of ready) {
      if (!await isEmulator(serial) && await isAllowedPhone(serial)) return { serial, phone: true };
    }
  }
  const phones: string[] = [];
  for (const serial of ready) {
    if (await isEmulator(serial)) return { serial, phone: false };
    phones.push(serial);
  }
  if (phones.length > 0 && (await avds()).length === 0) {
    throw new Error(`${await refusal(phones[0]!)} There is no emulator running either, and this ` +
      'machine has no emulator images to boot. Create one with avdmanager.');
  }
  return undefined;
}

/** Android's own setting for keeping its error dialogs off the screen. */
const QUIET_ERRORS = 'hide_error_dialogs';

/** Every user of the device. A work profile is one, and an install reaches all. */
const PACKAGES_OF_ALL_USERS =
  "for u in $(pm list users | grep -o '{[0-9]*' | tr -d '{'); do pm list packages --user $u; done";

/** Appium's own helpers, which it installs on a device to drive it. */
const APPIUM_HELPERS = [
  'io.appium.settings', 'io.appium.uiautomator2.server', 'io.appium.uiautomator2.server.test',
];

/** prepareAndroid chooses the device, starts an emulator when there is none, and
 *  installs the application. Everything it does is on the keeper's list first. */
export async function prepareAndroid(doc: MobileDoc, baseURL?: string): Promise<MobilePlatform> {
  // Asked before anything is driven, so a missing toolchain is reported as one
  // rather than as a device that would not answer.
  if (!await toolsPresent()) {
    throw new Error(
      `no Android SDK platform-tools found under ${sdkRoot()}. Install the SDK, or set ` +
      'ANDROID_HOME to where it lives.',
    );
  }
  // Read before a device is chosen, because a file that is not what the manifest
  // says it is has no business on any device.
  if (doc.app) {
    const really = await apkPackage(doc.app);
    if (really !== doc.id) {
      throw new Error(
        `mobile.app is ${really}, and mobile.id says ${doc.id}. Nothing was installed or erased. ` +
        'Name the package of the application under test in both.',
      );
    }
  }
  const chosen = await chooseDevice(doc.device);
  const avd = chosen ? undefined : await emulatorToBoot(doc.avd);
  const keeper = await Keeper.start();
  try {
    const serial = chosen?.serial ?? await bootEmulator(avd!, { keeper });
    const phone = chosen?.phone ?? false;
    const on = (...args: string[]): readonly [string, ...string[]] => [adbPath(), '-s', serial, ...args];
    const oweRemoval = (name: string) => keeper.owe({
      name: `the application ${name} on ${serial}`,
      run: on('uninstall', name),
      still: { run: on('shell', PACKAGES_OF_ALL_USERS), says: `package:${name}\n` },
    });
    const oweSetting = (...args: string[]) => keeper.owe({
      name: `the setting ${QUIET_ERRORS} on ${serial}`, run: on('shell', 'settings', ...args),
    });

    // A device adb can see may still be starting, and one that cannot say what is on
    // it yet must not be taken for one with nothing on it.
    for (const until = Date.now() + 120_000; !await packageManagerReady(serial);) {
      if (Date.now() > until) throw new Error(`${serial} did not say what is installed on it`);
      await new Promise((resolve) => setTimeout(resolve, 2_000));
    }
    const listed = async () => {
      const names = (await adb(serial, ['shell', PACKAGES_OF_ALL_USERS])).split('\n')
        .map((line) => line.trim()).filter((line) => line.startsWith('package:'))
        .map((line) => line.slice('package:'.length));
      // Android itself is one, so an empty list is a question that failed.
      if (names.length === 0) throw new Error(`${serial} did not say what is installed on it`);
      return new Set(names);
    };
    const there = await listed();
    if (phone) {
      if (!doc.app) {
        throw new Error(`${serial} is a phone, and only an application this run installs is opened on ` +
          'one. Name the file to install with mobile.app.');
      }
      if (there.has(doc.id)) {
        throw new Error(`${doc.id} is already on the phone ${serial}, with whatever it holds. ` +
          'Nothing was changed. Remove it yourself first, or use an emulator.');
      }
      for (const helper of APPIUM_HELPERS) if (!there.has(helper)) await oweRemoval(helper);
    }
    if (doc.app) {
      if (!there.has(doc.id)) await oweRemoval(doc.id);
      // Asked again, because an address can lead to another device by now.
      await assertSameKind(serial, phone);
      try {
        await installApk(serial, doc.app, { phone });
      } finally {
        // Whatever the file turned out to be on the device goes again, under the name
        // the device has for it, and also when the install stopped half way.
        for (const name of await listed()) {
          if (!there.has(name) && name !== doc.id) await oweRemoval(name);
        }
      }
      await assertInstalled(serial, doc.id, doc.app);
      if (phone) assertAsksFirst(doc.id, await adb(serial, ['shell', 'dumpsys', 'package', shellQuote(doc.id)]));
    }

    if (!phone) {
      // A slow emulator puts up "Pixel Launcher isn't responding" over whatever is
      // under test. A crash is read from the log, so no dialog is needed for one.
      const had = (await adb(serial, ['shell', 'settings', 'get', 'global', QUIET_ERRORS])).trim();
      if (/^\d+$/.test(had)) await oweSetting('put', 'global', QUIET_ERRORS, had);
      else await oweSetting('delete', 'global', QUIET_ERRORS);
      await adb(serial, ['shell', 'settings', 'put', 'global', QUIET_ERRORS, '1']);
      await adb(serial, ['shell', 'am', 'broadcast', '-a', 'android.intent.action.CLOSE_SYSTEM_DIALOGS']).catch(() => '');
    }

    const port = loopbackPort(baseURL);
    if (port !== undefined) {
      const had = mappedTo(await adb(serial, ['reverse', '--list']), port);
      // One that was there already is somebody's, and is put back as it was.
      const name = `the forwarding of port ${port} on ${serial}`;
      if (had === undefined) {
        await keeper.owe({
          name, run: on('reverse', '--remove', `tcp:${port}`),
          still: { run: on('reverse', '--list'), says: ` tcp:${port} ` },
        });
      } else if (had !== `tcp:${port}`) {
        await keeper.owe({ name, run: on('reverse', `tcp:${port}`, had) });
      }
    }
    return androidPlatform({
      serial, phone, keeper, appPackage: doc.id, installed: doc.app !== undefined,
      ...(doc.activity ? { appActivity: doc.activity } : {}),
      // Where the environment is, sent as the AF_BASE_URL intent extra on every
      // launch, as iOS, the terminal and the desktop are sent it.
      ...(baseURL ? { baseURL } : {}),
    });
  } catch (err) {
    const left = await keeper.settle();
    if (left.length === 0) throw err;
    throw new Error(`${messageOf(err)} The run could not undo everything it did. Still there: ${left.join(', ')}.`);
  }
}

/** assertSameKind is that the device is what it was when it was chosen. */
async function assertSameKind(serial: string, phone: boolean): Promise<void> {
  if (phone ? await isAllowedPhone(serial) : await isEmulator(serial)) return;
  throw new Error(`${serial} is not the device it was a moment ago, so nothing was installed on it.`);
}

/** assertAsksFirst is that an application can be given nothing on a phone without a
 *  question. Leaving out -g is not enough: Android gives one built for a version
 *  before 6, which had no such questions, everything it asks for as it installs. */
export function assertAsksFirst(id: string, dumped: string): void {
  const built = [...dumped.matchAll(/\btargetSdk=(\d+)/g)].map((found) => Number(found[1]));
  if (built.length === 0) {
    throw new Error(`the phone did not say which Android ${id} was built for, so it was removed and not opened.`);
  }
  if (Math.min(...built) < 23) {
    throw new Error(`${id} is built for Android API ${Math.min(...built)}, and a phone gives an application ` +
      'built for less than 23 every permission it asks for without a question. It was removed and not opened.');
  }
  let runtime = false;
  const given: string[] = [];
  for (const line of dumped.split('\n')) {
    if (/^\s*[\w ]+:\s*$/.test(line)) runtime = /runtime permissions:/.test(line);
    const granted = /^\s*([\w.]+): granted=true/.exec(line);
    if (runtime && granted) given.push(granted[1]!);
  }
  if (given.length > 0) {
    throw new Error(`${id} already has ${given.join(', ')} on the phone, which nobody was asked about. ` +
      'It was removed and not opened.');
  }
}

/** mappedTo is where a port of the device is already forwarded, or undefined. */
export function mappedTo(listed: string, port: number): string | undefined {
  for (const line of listed.split('\n')) {
    const at = /(\S+)\s+(\S+)\s*$/.exec(line);
    if (at && at[1] === `tcp:${port}`) return at[2];
  }
  return undefined;
}

/** emulatorToBoot is the image to start: the one the job names, or the only one. */
async function emulatorToBoot(named: string | undefined): Promise<string> {
  const available = await avds();
  const avd = named ?? (available.length === 1 ? available[0] : undefined);
  if (avd) return avd;
  throw new Error(
    'no Android emulator is running' +
    (available.length === 0
      ? ', and this machine has no emulator images to boot. Create one with avdmanager. ' +
        'If you already did, set ANDROID_AVD_HOME to the folder it was created in.'
      : `, and this machine has several images to choose from (${available.join(', ')}). ` +
        'Start the one to use.'),
  );
}

/** assertInstalled is the second look, on the device: what is there under that
 *  name is byte for byte the file that was installed. The first look read the file
 *  the way this program does, and Android reads it its own way. */
async function assertInstalled(serial: string, id: string, apk: string): Promise<void> {
  const said = await adb(serial, ['shell', 'pm', 'path', shellQuote(id)]).catch(() => '');
  const path = said.split('\n').map((line) => line.trim())
    .find((line) => line.startsWith('package:'))?.slice('package:'.length);
  if (path) {
    const theirs = /^[0-9a-f]{64}/m.exec(await adb(serial, ['shell', 'sha256sum', shellQuote(path)]))?.[0];
    if (theirs === await fileSha256(apk)) return;
  }
  throw new Error(`${apk} was installed on ${serial}, and what the device has under ${id} is not that ` +
    'file. Nothing was opened or erased.');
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
const STILL_SETTLING = /device is still booting|Can't find service: package|closed/i;

/** installApk installs, replacing any previous copy on an emulator and never on a
 *  phone.
 *
 *  Retried, because the refusals above are timing rather than truth. The
 *  alternative is to wait longer before the first attempt, which cannot work:
 *  there is no instant at which a device becomes ready, only an interval over
 *  which it does, and the install itself is the only completely honest probe
 *  for whether the thing we need is possible yet. Anything else is a proxy that
 *  can disagree with it, and on this platform one already does: `pm
 *  install-create` answered Success while `adb install` was still refusing. */
export async function installApk(
  serial: string, apk: string, options: { readonly timeoutMs?: number; readonly phone?: boolean } = {},
): Promise<void> {
  const deadline = Date.now() + (options.timeoutMs ?? 300_000);
  let last = '';
  for (;;) {
    try {
      // -t allows a test-only build. On an emulator -r replaces, and -g grants the
      // manifest's runtime permissions so a run is not stopped by a permission
      // dialog nobody wrote a workflow step for. On a phone -R refuses to replace
      // what is there, and no permission is granted: what an application asks to
      // reach on somebody's phone is theirs to answer.
      await run(adbPath(), [
        '-s', serial, 'install', ...(options.phone ? ['-R', '-t'] : ['-r', '-t', '-g']), apk,
      ], { timeout: 180_000 });
      return;
    } catch (err) {
      last = err instanceof Error ? err.message : String(err);
      if (!STILL_SETTLING.test(last) || Date.now() >= deadline) {
        throw new Error(`could not install ${apk} on ${serial}: ${last}`);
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

    // The recorder writes a frame only when the screen changes, and on a slow
    // machine it can still be starting when the application opens. A workflow the
    // first screen was enough for then has a file with nothing in it. Leaving the
    // application is a change, and the verdict has been reached by now.
    const written = await adb(serial, ['shell', 'stat', '-c', '%s', remote]).catch(() => '');
    if (!/[1-9]/.test(written)) {
      await adb(serial, ['shell', 'input', 'keyevent', 'KEYCODE_HOME']).catch(() => '');
      await new Promise((resolve) => setTimeout(resolve, 1_500));
    }

    await run(adbPath(), ['-s', serial, 'shell', stopOnDevice(remote)])
      .catch(() => undefined);

    if (child.exitCode === null) {
      const exited = once(child, 'exit');
      const graced = await Promise.race([
        exited.then(() => true),
        new Promise<boolean>((resolve) => {
          const timer = setTimeout(() => resolve(false), 20_000);
          timer.unref?.();
        }),
      ]);
      if (!graced) {
        child.kill('SIGKILL');
        return undefined;
      }
    }
    // screenrecord finishes writing the index just after it is interrupted,
    // and pulling into that window is how a truncated file is produced.
    await new Promise((resolve) => setTimeout(resolve, 1_500));

    await run(adbPath(), ['-s', serial, 'pull', remote, path], { timeout: 120_000 });
    await run(adbPath(), ['-s', serial, 'shell', 'rm', '-f', remote]).catch(() => undefined);

    const info = await stat(path).catch(() => undefined);
    if (!info || info.size === 0) return undefined;
    return (await isPlayable(path)) ? path : undefined;
  } catch {
    return undefined;
  }
}
