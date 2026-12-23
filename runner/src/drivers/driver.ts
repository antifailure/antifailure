// The surface driver abstraction: what "run this against a surface" means, so a
// workflow can target a browser, a terminal, a desktop app, an iOS app or an
// Android app, and the machinery around it, sign in, the planner, the live
// stream and the verdict, reads the same across all five.
//
// The design carries across every surface: drive the accessibility
// representation, not selectors (see runner/src/browser.ts). A browser exposes
// an accessibility tree; a terminal's rendered cells are its tree; a macOS app
// exposes AXUIElement; an iOS app exposes its own accessibility tree; an
// Android view hierarchy is the tree TalkBack reads. So a workflow that reads
// as a sentence, "press Continue", "expect Welcome", ports from surface to
// surface, and only the driver underneath changes.
//
// THE REGISTRY BELOW IS THE SOURCE OF TRUTH FOR WHAT THIS BUILD CAN DRIVE, and
// the engine reads it rather than keeping a second opinion. A surface is
// reachable from a manifest the moment it appears here, and the engine refuses
// one whose `available` is false by name; schema.DriveableSurfaces on the Go
// side must list exactly the available ones, and a test compares the two so a
// driver that is finished in one place and not the other fails the build
// instead of shipping a surface a manifest can ask for and nothing drives.
//
// Every surface is available today. The terminal one drives a full screen
// program through a real pseudo terminal, which is where that design stops being
// a claim: a curses program's rendered grid of cells IS the tree, and matching
// against the bytes it wrote would be matching against the HTML.
//
// `available` IS A CLAIM THAT A DRIVER HAS DRIVEN A REAL APPLICATION, never that
// its code exists. A surface whose driver has not is refused, with a summary
// saying so. Both phones are the reason. Their code passed every unit test, and
// the first run on a device still found faults in it: on iOS a field reporting
// its placeholder as its value, the keyboard read as application controls, and
// a recording with no file; on Android a launch the system refused, a press the
// server refused, a hint read as an answer, a home screen read as the
// application after a crash, and a scroll that left the application. Android
// was first driven end to end in GitHub Actions run 51206183665, and
// .github/workflows/android.yml repeats that run every night.
//
// A surface also needs an external Appium server, and the honest place to say
// no about THAT is the run itself: runMobile asks whether the server is
// listening before it drives anything and BLOCKS every workflow when it is
// not, so a missing tool is reported as a missing tool rather than as a broken
// application.

import type { Surface } from '../live.ts';

export type { Surface };

/** NotImplementedError is thrown by a surface whose driver is not built yet. It
 *  is deliberately loud: a run that asked for a surface we cannot drive must
 *  fail, never pass. The message names the surface and what it will take. */
export class NotImplementedError extends Error {
  readonly surface: Surface;
  constructor(surface: Surface, detail: string) {
    super(`the ${surface} surface driver is not implemented yet: ${detail}`);
    this.name = 'NotImplementedError';
    this.surface = surface;
  }
}

/** SurfaceDriver describes one surface: which it is, whether it can drive a run
 *  today, and a one line summary of what it does or what it is waiting on. The
 *  run behavior itself lives in each driver's own module (web.ts, terminal.ts),
 *  because a browser run and a terminal run share nothing but this description.
 */
export interface SurfaceDriver {
  readonly surface: Surface;
  /** available is false for a scaffolded driver. A caller checks this and
   *  refuses the run loudly rather than pretending it ran. */
  readonly available: boolean;
  /** summary is shown to a person: what the driver does, or for a scaffolded
   *  one, what building it requires. */
  readonly summary: string;
}

// The registry. Every surface appears here exactly once, so the set of surfaces
// is one list rather than a switch repeated in five places.
//
// `available` is a claim about runner/src/main.ts as much as about this file.
// Marking a surface available removes the only thing that was failing a run
// which named it, so main.ts tracks whether anything actually drove the
// surface and refuses the run when nothing did. Flip a flag here without
// adding a dispatch there and the run fails loudly rather than returning an
// empty result with a zero exit code.
const drivers: Record<Surface, SurfaceDriver> = {
  web: {
    surface: 'web',
    available: true,
    summary: 'Drives a browser through its accessibility tree with Playwright.',
  },
  terminal: {
    surface: 'terminal',
    available: true,
    summary: 'Drives a command line program, through a pipe or, for one that draws a screen, a real pseudo terminal: sends keystrokes, reads the rendered screen, asserts on it.',
  },
  desktop: {
    surface: 'desktop',
    available: true,
    summary: 'Drives native macOS apps through AXUIElement and Electron apps through Chromium\'s accessibility tree, with the same planner, expectations and verdict a browser run uses. Native needs the macOS Accessibility permission, which a person grants.',
  },
  ios: {
    surface: 'ios',
    available: true,
    summary: 'Drives an iOS app on the simulator through its accessibility tree, with Appium\'s XCUITest driver. Needs Xcode and an Appium server with the xcuitest driver installed.',
  },
  android: {
    surface: 'android',
    available: true,
    summary: 'Drives an Android app on an emulator or a connected phone through its view hierarchy, with Appium\'s UiAutomator2 driver. Needs the Android SDK and an Appium server with the uiautomator2 driver installed.',
  },
};

/** driverFor returns the driver description for a surface. */
export function driverFor(surface: Surface): SurfaceDriver {
  return drivers[surface];
}

/** surfaces lists every surface the abstraction knows, available or not, so a
 *  command can print the roadmap and a test can walk all of them. */
export function surfaces(): readonly Surface[] {
  return ['web', 'terminal', 'desktop', 'ios', 'android'];
}

/** assertAvailable throws NotImplementedError for a scaffolded surface. This is
 *  the single gate a job goes through before a surface is driven, so a desktop
 *  job fails loudly here rather than reaching a driver that would return an
 *  empty, misleadingly green result. */
export function assertAvailable(
  surface: Surface, driver: SurfaceDriver | undefined = driverFor(surface),
): void {
  if (!driver || !driver.available) {
    throw new NotImplementedError(surface, driver ? driver.summary : 'unknown surface');
  }
}
