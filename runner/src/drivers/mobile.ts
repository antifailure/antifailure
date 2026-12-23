// The run loop both mobile surfaces share.
//
// iOS and Android differ in three things and nothing else that matters: the
// capabilities that open a session, how an element is located, and how the
// page source spells a role. Everything after that, look at the screen, decide
// one thing, do it, look again, is the same loop the browser runs, and it is
// the same loop because it is driven by the same planner reading the same
// Snapshot.
//
// That is the point of the whole approach rather than an implementation
// detail. The planner in runner/src/workflow.ts has never heard of a phone: it
// reads a Snapshot and returns fill, check, click, done or stuck. Give it a
// Snapshot built from an accessibility tree and it drives a native app with no
// change at all, and the verdict is decided by finalJudgement, the same
// function that decides a web verdict. So a workflow sentence means the same
// thing on a web page and in an app, and the report does not have to explain
// which surface produced which kind of verdict.

import { judgeAll, DeterministicPlanner, freshIdentity, anchored, failureSentence,
  type Action, type Planner, type Snapshot, type Workflow } from '../workflow.ts';
import type { Cause } from '../verdict.ts';
import { BUDGET_SPENT, budgetDetail, finalJudgement, stepsExhausted, withinBudget, type WorkflowResult } from '../execute.ts';
import { readFile } from 'node:fs/promises';
import { createHash } from 'node:crypto';
import { nullSink, type LiveSink } from '../live.ts';
import type { Persona } from '../login.ts';
import { judged, nativeResult, sayer, type Say } from './say.ts';
import { locate, snapshotFrom, type AxLocation, type AxNode } from './ax.ts';
import { xpathLiteral } from './axsource.ts';
import { fingerprint, Patience, SETTLE_QUIET_MS, withSettling, type SettleOptions } from './settle.ts';
import {
  WebDriverSession, ping,
  type Locator,
} from './webdriver.ts';

/** What a platform has to provide for the shared loop to drive it. */
export interface MobilePlatform {
  readonly surface: 'ios' | 'android';
  /** The capabilities that open a session against this device and app. */
  capabilities(): Record<string, unknown>;
  /** Turn a page source into a normalized accessibility tree. */
  parse(source: string): AxNode;
  /** How to find the element whose accessible name is exactly this. */
  locator(name: string): Locator;
  /** What a snapshot's url and title say on this surface. */
  context(): AxLocation;
  /** Begin recording the screen, or return undefined when this platform
   *  cannot. Never throws: a recording is evidence, and failing a run because
   *  the camera broke would be reporting our own problem as the app's. */
  record(into: string): Promise<Recorder | undefined>;
  /** Put the application back to its launch state, so a workflow starts from
   *  a known screen rather than from wherever the previous one finished.
   *
   *  This is what a fresh browser context is for the web driver, and leaving
   *  it out is not a smaller version of the same thing: without it the second
   *  workflow in a run starts already signed in, its fields already filled,
   *  and the planner correctly decides there is nothing to do. The run then
   *  reports a verdict about a screen the workflow never described. Measured,
   *  not theorised: it is exactly what the first end to end run of this
   *  driver did. */
  restart(session: WebDriverSession): Promise<void>;
  /** Tidy away what typing left over the screen, a keyboard that would take
   *  the next press meant for the button under it. */
  typed?(session: WebDriverSession): Promise<void>;
  /** Scroll the largest thing on this screen that scrolls down, by most of a
   *  page. False when nothing on it does. For a platform whose tree holds only
   *  what is showing; one that holds the whole page leaves this out. */
  further?(session: WebDriverSession, source: string): Promise<boolean>;
  /** Why part of this screen could not be read, or undefined when all of it
   *  was. Words missing from a screen like that are not known to be missing. */
  unreadable?(source: string): string | undefined;
  /** Whose screen this is when it is not the application's: the device's home
   *  screen, or something else, such as a system dialog or a browser the
   *  application opened. Undefined while the application is showing. */
  away?(source: string): 'home' | 'other' | undefined;
  /** Whether the application crashed since restart, from what the device recorded.
   *  Anything it shortens has to go through `say` first, which takes out what must
   *  not be reported. */
  crashed?(say: Say): Promise<CrashAnswer>;
  /** The application an element belongs to at this moment, for a platform where
   *  another one can come to the front between reading a screen and acting on it. */
  ownerOf?(session: WebDriverSession, element: string): Promise<string | undefined>;
  /** Set when only the application may be used, and a screen of any other one ends
   *  the workflow instead of being read and pressed. */
  readonly alone?: boolean;
  /** Undo whatever this run did to the device, once, after the last workflow. Must
   *  never throw: it runs in a finally, and a run that produced verdicts must not
   *  fail while tidying up. Answers with the names of what it could not undo. */
  release?(): Promise<readonly string[]>;
}

/** Whether the application crashed. Three answers, because a device that could not
 *  be asked has not said no. */
export type CrashAnswer =
  | { readonly answer: 'crashed'; readonly detail: string }
  | { readonly answer: 'no' }
  | { readonly answer: 'unknown'; readonly why: string };

/** A screen recording in progress. */
export interface Recorder {
  /** Stop and finalize, returning the finished file, or undefined when the
   *  recording did not survive. Must never throw, for the reason above. */
  stop(): Promise<string | undefined>;
}

export interface MobileJob {
  readonly platform: MobilePlatform;
  readonly workflows: readonly Workflow[];
  /** Where the Appium server is listening. */
  readonly serverURL: string;
  /** Where evidence is written. */
  readonly artifacts: string;
  readonly live?: LiveSink;
  /** The run's people. A phone run signs in as nobody by itself, but what an
   *  application shows, throws or logs can hold their passwords. */
  readonly personas?: readonly Persona[];
  readonly planner?: Planner;
  /** How long session creation may take. The first iOS session on a machine
   *  builds WebDriverAgent with xcodebuild, which is minutes, not seconds. */
  readonly sessionTimeoutMs?: number;
  readonly maxSteps?: number;
  /** settle tunes how long a screen is watched before it is judged, exactly
   *  as DesktopJob.settle does. A run leaves it out. */
  readonly settle?: SettleOptions;
}

/** The name cap for a mobile accessibility tree.
 *
 *  ax.ts defaults to 60, which mirrors the browser and is right there. A
 *  VoiceOver or TalkBack label is a sentence by design, because it is read
 *  aloud, so 60 silently drops ordinary controls on a phone: measured against
 *  a real iOS tree, a 65 character button label produced controls 0 and
 *  unnamed 0. 120 is long enough for a spoken sentence and still short enough
 *  that a paragraph which happened to carry a role does not become a control.
 */
const MOBILE_AX = { maxNameLength: 120 } as const;

/** mobileSnapshot is how a mobile tree becomes a Snapshot, and the only way.
 *
 *  A named function rather than a call spelled out at each of the two places
 *  the loop reads the screen, because the cap above is CONFIGURATION and
 *  configuration nothing exercises is configuration that can be wrong forever.
 *  With the call inlined, a test can only reach snapshotFrom directly, passing
 *  its own cap, and then the constant is never the thing under test: changing
 *  it to the browser's 60 broke nothing and no test noticed. This gives the
 *  wiring one call site a test can aim at. */
export function mobileSnapshot(root: AxNode, at: AxLocation): Snapshot {
  return snapshotFrom(root, at, MOBILE_AX);
}

const DEFAULT_MAX_STEPS = 40;

/** The most one screen is scrolled. A feed that never ends has to be given up
 *  on, and that is said as not finished rather than as not there. */
const MAX_SCROLLS = 20;
const DEFAULT_SESSION_TIMEOUT_MS = 600_000;

/** runMobile drives every workflow and returns a result for each, in the same
 *  shape the web and terminal drivers produce. */
export async function runMobile(job: MobileJob): Promise<WorkflowResult[]> {
  // A RUN WITH NOTHING TO DRIVE IS REFUSED, LOUDLY, BEFORE ANY DEVICE IS
  // TOUCHED. This is the single most dangerous line in the file and it is one
  // `if`, so it is worth saying exactly what it prevents.
  //
  // While a surface is scaffolded, main.ts sends it through assertAvailable()
  // and that THROWS, which is a correct refusal. The moment `available`
  // becomes true the throw stops, and if nothing takes its place the run falls
  // through with `results` still the empty array it was initialised to: no
  // results, no failures, and EXIT CODE ZERO, because exitCodeFor only fails a
  // run when some verdict counts against the application. A customer asks for
  // a mobile run and is told it passed, by a run that opened a simulator,
  // drove nothing, and judged nothing.
  //
  // That is strictly worse than the scaffold it replaced. A loud "not built"
  // is a true statement; a silent green is a false one, and it is the exact
  // shape of check this repository keeps finding in its own instruments: one
  // that cannot say no, wearing the costume of a test that passed.
  //
  // Thrown rather than returned as a blocked result, because there is no
  // workflow to attach a verdict to. main() reports a throw as the runner's
  // own failure and exits non zero, so it can never be read as a pass.
  if (job.workflows.length === 0) throw nothingToDrive(job.platform.surface);

  const sink = job.live ?? nullSink();
  const surface = job.platform.surface;
  for (const workflow of job.workflows) {
    sink.agent({ id: workflow.name, workflow: workflow.name, surface }, 'pending');
  }

  // Whether the tool is there at all, asked once, before anything is driven.
  // A missing Appium server is the runner's own problem and every workflow
  // must be BLOCKED by it, never failed: reporting an application broken
  // because our own tooling was not started is the precise mistake that makes
  // a report worthless. The same helper blocks a run whose device or SDK could
  // not be prepared, which main.ts reports with its own detail.
  const results: WorkflowResult[] = [];
  let left: readonly string[] = [];
  try {
    const reachable = await ping(job.serverURL);
    if (!reachable) {
      results.push(...blockedResults({
        surface,
        workflows: job.workflows,
        ...(job.personas ? { personas: job.personas } : {}),
        sink,
        detail:
          `No Appium server is listening at ${job.serverURL}, so the ${surface} ` +
          `surface could not be driven at all. This is the runner's own tooling missing, not ` +
          `evidence about the application, so it is blocked rather than failed. Start one with ` +
          `"appium server --port 4723".`,
      }));
    }
    for (const workflow of reachable ? job.workflows : []) {
      results.push(await runOneMobile(job, workflow, sink));
    }
  } finally {
    // Once, after the last workflow, and on the way out of a failure too: what
    // was installed and started belongs to this run, not to a workflow.
    left = await job.platform.release?.() ?? [];
  }
  return leftOnDevice(results, left);
}

/** leftOnDevice says beside the last verdict what is still on the device. It
 *  changes no verdict: it is about the run and not about the application. */
function leftOnDevice(results: WorkflowResult[], left: readonly string[]): WorkflowResult[] {
  const last = results.at(-1);
  if (!last || left.length === 0) return results;
  return [...results.slice(0, -1), {
    ...last,
    outcome: { ...last.outcome, detail: `${last.outcome.detail} The run could not undo everything it did. Still there: ${left.join(', ')}.` },
  }];
}

/** nothingToDrive is the refusal of a run with no workflows.
 *
 *  Shared so the loop and the blocked-result helper cannot disagree about it,
 *  and thrown rather than returned because there is no workflow to attach a
 *  verdict to. */
function nothingToDrive(surface: 'ios' | 'android'): Error {
  return new Error(
    `the ${surface} surface was given no workflows to drive, so there is ` +
    `nothing to judge. A run that drives nothing is refused rather than reported as passing, ` +
    `because zero failures out of zero workflows is not evidence about the application.`,
  );
}

/** A run that could not be driven at all, and why. */
export interface BlockedRun {
  readonly surface: 'ios' | 'android';
  readonly workflows: readonly Workflow[];
  /** What went wrong, in a sentence a person can act on. */
  readonly detail: string;
  readonly personas?: readonly Persona[];
  readonly sink?: LiveSink;
}

/** blockedResults answers every workflow with a BLOCKED result carrying one
 *  detail, for a run that never reached a device.
 *
 *  The alternative is a throw with no result document. A missing emulator, a
 *  missing SDK or a failed install is the environment's debt, and every
 *  workflow has to come back blocked with the reason rather than the run
 *  producing nothing the engine can report. An empty list is still refused by
 *  throwing, because zero blocked results out of zero workflows is the silent
 *  green this module already guards against. */
export function blockedResults(run: BlockedRun): WorkflowResult[] {
  if (run.workflows.length === 0) throw nothingToDrive(run.surface);
  const sink = run.sink ?? nullSink();
  return run.workflows.map((workflow) => {
    const started = Date.now();
    const desc = { id: workflow.name, workflow: workflow.name, surface: run.surface };
    sink.agent(desc, 'connecting');
    const result = nativeResult({
      workflow, steps: [], started,
      attempts: [{ cause: 'runner-failure', detail: run.detail, durationMs: 0 }],
    }, sayer(workflow, run.personas));
    sink.agent(desc, 'error', result.outcome.verdict);
    return result;
  });
}

async function runOneMobile(
  job: MobileJob, workflow: Workflow, sink: LiveSink,
): Promise<WorkflowResult> {
  const started = Date.now();
  const platform = job.platform;
  const desc = { id: workflow.name, workflow: workflow.name, surface: platform.surface };
  const steps: string[] = [];
  const say = sayer(workflow, job.personas);
  // Before it is kept or streamed, because somebody may be watching.
  const record = (raw: string, action?: string) => {
    const text = say(raw);
    steps.push(text);
    sink.step(desc.id, { text, ...(action ? { action } : {}) });
  };

  sink.agent(desc, 'connecting');
  const planner = job.planner ?? new DeterministicPlanner(freshIdentity(workflow.name));
  const limit = workflow.maxSteps ?? job.maxSteps ?? DEFAULT_MAX_STEPS;

  let session: WebDriverSession | undefined;
  let opened = false;
  let recorder: Recorder | undefined;
  let video: string | undefined;
  let outcome: { cause: Cause; detail: string };

  try {
    session = await WebDriverSession.create(
      { serverURL: job.serverURL },
      platform.capabilities(),
      job.sessionTimeoutMs ?? DEFAULT_SESSION_TIMEOUT_MS,
    );
    sink.agent(desc, 'live');
    // Started after the session exists, so a session that never opened does not
    // leave a recorder behind, and before the application opens. Android's
    // recorder writes a frame only when the screen changes, so a workflow that
    // was satisfied by the first screen could end with nothing recorded, on
    // some runs and not on others. Opening the application is a change. It also
    // puts an application that crashes as it opens on the recording.
    recorder = await platform.record(`${job.artifacts}/${recordingName(workflow.name)}`);

    opened = true;
    // The time budget starts here. Before it is the phone's own start, which on a
    // machine that has never driven one takes minutes and is not the workflow's.
    const at = Date.now();
    let over = false;
    const driving = drive({ job, workflow, session, planner, limit, say, record, steps, going: () => {
      if (over) throw new Error('the time budget was spent');
    } });
    const settled = workflow.maxMs === undefined
      ? await driving
      : await withinBudget(driving, workflow.maxMs);
    if (settled === BUDGET_SPENT) {
      // Whatever it was in the middle of ends with the session, below.
      over = true;
      driving.catch(() => undefined);
      outcome = { cause: 'budget-exhausted', detail: budgetDetail(workflow.maxMs!, Date.now() - at, 1, steps) };
    } else {
      outcome = settled;
    }
  } catch (err) {
    outcome = err instanceof ApplicationGone
      ? { cause: err.cause, detail: err.message }
      : { cause: 'runner-failure', detail: err instanceof Error ? err.message : String(err) };
  } finally {
    // Stopped before the session is quit: on both platforms the recorder is a
    // child process writing a file, and quitting the session can take the
    // screen away underneath it.
    if (recorder) video = await recorder.stop();
    if (session) await session.quit();
  }

  // Asked whatever the verdict was going to be. An application that crashed and
  // was started again by the system can still be showing the right words, and a
  // person watching saw it close.
  if (opened && outcome.cause !== 'application-error') {
    const crash = await crashOf(platform, say);
    if (crash.answer === 'crashed') outcome = { cause: 'application-error', detail: crash.detail };
    // Not looking is not finding nothing. What was expected was on the screen, and
    // whether the application stopped on the way there is not known.
    if (crash.answer === 'unknown' && outcome.cause === 'succeeded') {
      outcome = {
        cause: 'page-unreadable',
        detail: `What was expected was on the screen, and whether the application crashed on the way ` +
          `is not known, because ${crash.why}.`,
      };
    }
  }

  const result = nativeResult({
    workflow, steps, started, video, attempts: [{ ...outcome, durationMs: Date.now() - started }],
  }, say);
  sink.agent(desc, 'ended', result.outcome.verdict);
  return result;
}

/** drive works one workflow through an open session to a verdict. `going` throws
 *  once the time for it is over, so nothing more is pressed after that. */
async function drive({ job, workflow, session, planner, limit, say, record, steps, going }: {
  readonly job: MobileJob; readonly workflow: Workflow; readonly session: WebDriverSession;
  readonly planner: Planner; readonly limit: number; readonly say: Say;
  readonly record: (text: string, action?: string) => void; readonly steps: readonly string[];
  readonly going: () => void;
}): Promise<{ cause: Cause; detail: string }> {
  const platform = job.platform;
  // Every workflow starts from the application's launch state. See the
  // restart docstring on MobilePlatform for what happens without this.
  await platform.restart(session);
  record(`Launch the ${platform.surface} application`, 'launch');

  const history: Action[] = [];
  let stopped: { cause: Cause; detail: string } | undefined;

  // The same patience the desktop loop has, for the same reason: an app
  // with a loading state was judged on it. On iOS the first end to end run
  // passed only because the app happened to finish before the first read.
  // See runner/src/drivers/settle.ts.
  let tree: AxNode | undefined;
  let source = '';
  // What has been scrolled past on this screen. It was shown, so it counts
  // toward what is expected, until something is pressed.
  let above = '';
  let scrolls = 0;
  let showing = '';
  const read = async () => {
    going();
    source = await onScreen(platform, session, say);
    tree = platform.parse(source);
    const now = mobileSnapshot(tree, platform.context());
    showing = fingerprint(now);
    return above ? { ...now, text: `${above}\n${now.text}` } : now;
  };
  const patience = new Patience(job.settle);
  let snapshot = (await patience.first(read)).snapshot;

  for (let step = 0; step < limit; step += 1) {
    going();
    const action = await planner.next(workflow, snapshot, history);
    going();
    history.push(action);

    if (action.kind === 'done') {
      // Judged rather than trusted. The planner says done when the words it
      // was looking for are on the screen, and finalJudgement is what
      // decides whether that is a pass, so both surfaces reach a verdict
      // through exactly one function.
      stopped = judged((seen) => finalJudgement(workflow, seen, action.why, steps), snapshot, say);
      break;
    }
    if (action.kind === 'stuck') {
      // JUDGED, not reported as our own failure, which is what the web
      // driver does at exactly this point (see the `stuck` case in
      // execute.ts) and what this originally got wrong.
      //
      // The two readings are worlds apart on the screen that matters most.
      // "The planner ran out of ideas" and "the planner ran out of ideas in
      // front of a screen saying Something went wrong" are the same action
      // and different facts, and only finalJudgement can tell them apart,
      // because only it reads the words on the screen. Calling stuck a
      // runner-failure BLOCKS the workflow, and a blocked workflow counts
      // against nothing: an application that had just broken in front of the
      // agent would be reported as the agent's own confusion, and the run
      // would exit zero. finalJudgement returns a failure when the screen
      // shows one and unverified when it genuinely proved nothing.
      //
      // And not judged YET. Nothing to press is also what a screen that has
      // not finished drawing offers, so given what patience is left, a
      // screen that becomes something else is decided about afresh, and one
      // that holds still is judged as it is.
      const settled = await patience.beforeVerdict(read, snapshot);
      if (settled.changed && settled.still) {
        snapshot = settled.snapshot;
        continue;
      }
      // Nothing here moves it forward, and there may be more below. A list
      // or a long form on Android is only in the tree as far as it shows, so
      // calling a row missing before scrolling to it would be a false failure.
      const failing = failureSentence(settled.snapshot.text) !== undefined;
      if (!failing && scrolls < MAX_SCROLLS && await platform.further?.(session, source)) {
        await new Promise((resolve) => setTimeout(resolve, SETTLE_QUIET_MS));
        const was = showing;
        const seen = above;
        above = settled.snapshot.text;
        const next = await read();
        if (showing !== was) {
          scrolls += 1;
          if (scrolls === 1) record('Scroll down');
          snapshot = next;
          continue;
        }
        above = seen;
      }
      stopped = withSettling(judged((seen) => finalJudgement(workflow, seen, action.why, steps), settled.snapshot, say), settled);
      stopped = notTheirs(platform, source, stopped);
      const hidden = failing ? undefined : platform.unreadable?.(source);
      if (hidden && stopped.cause === 'expectation-not-met') {
        stopped = { cause: 'page-unreadable', detail: `${hidden} ${stopped.detail}` };
      }
      if (scrolls >= MAX_SCROLLS && !failing && stopped.cause !== 'succeeded') {
        stopped = {
          cause: 'budget-exhausted',
          detail: `The screen was scrolled ${MAX_SCROLLS} times and there may be more below, so what was ` +
            `expected was neither found nor shown to be missing. ${stopped.detail}`,
        };
      }
      break;
    }

    const target = action.kind === 'goto' ? undefined : nameFor(action, snapshot);
    if (action.kind === 'goto') {
      // The planner only emits goto for a surface with addresses. An app has
      // none, so this is unreachable with the deterministic planner and is
      // handled rather than crashed on, because a model planner could emit
      // one and a thrown TypeError would read as the app failing.
      stopped = {
        cause: 'runner-failure',
        detail:
          `The planner asked to navigate to ${action.url}, and a ${platform.surface} ` +
          `application has no addresses to navigate to. Rewrite the workflow to reach ` +
          `the screen by pressing what a person would press.`,
      };
      break;
    }
    if (!target) {
      // The planner named something the screen does not offer. That is the
      // runner's own confusion rather than an application fault.
      stopped = {
        cause: 'runner-failure',
        detail:
          `The planner asked for ${describeAction(action)}, and nothing on the screen ` +
          `carries that accessible name. The screen offers ${offered(snapshot)}.`,
      };
      break;
    }

    const kind = action.kind === 'click' ? 'control' : 'field';
    // Whose it was when it was read and decided about. A second look must not
    // settle for the same words in somebody else's application.
    const owner = tree && locate(tree, anchored(target), kind)?.owner;
    const find = async () => {
      const node = tree && locate(tree, anchored(target), kind);
      if (owner !== undefined && node?.owner !== owner) return undefined;
      return session.findElement(node?.ref ? { using: 'xpath', value: node.ref } : platform.locator(target));
    };
    // Asked of the element itself, right before each thing that is done to it.
    const stillTheirs = async (found: string) => {
      going();
      if (owner === undefined || !platform.ownerOf) return;
      if (await platform.ownerOf(session, found) !== owner) throw anotherInFront(target);
    };
    let element = await find();
    if (!element) {
      // A list that gained a row, or a keyboard that moved the screen, puts
      // the same control somewhere else. Looked for once more, on the screen
      // as it is now, before this is called a screen that changed.
      await read();
      element = await find();
    }
    if (!element && owner !== undefined && platform.away?.(source)) throw anotherInFront(target);
    if (!element) {
      // The name was in the snapshot a moment ago and the element is not
      // there now. That is a screen that changed under us, not a fault.
      stopped = {
        cause: 'runner-failure',
        detail:
          `"${target}" was on the screen when it was read and could not be found when it ` +
          `was acted on, so the screen changed underneath this step.`,
      };
      break;
    }

    if (action.kind === 'fill') {
      // Cleared first: sendKeys appends, so filling a field twice without
      // clearing produces a value nobody typed and a validation error that
      // looks like the application rejecting a correct answer.
      await stillTheirs(element);
      await session.clear(element);
      await stillTheirs(element);
      await session.sendKeys(element, action.value);
      await platform.typed?.(session);
      record(`Type ${JSON.stringify(action.value)} into ${target}`, 'fill');
    } else {
      await stillTheirs(element);
      await session.click(element);
      record(`Press ${target}`, action.kind === 'check' ? 'check' : 'click');
    }
    above = '';
    scrolls = 0;
    snapshot = await read();
  }

  if (stopped) {
    return stopped;
  } else {
    // Read once more rather than reusing the snapshot the last action was
    // decided from: the last thing the agent did is exactly the thing whose
    // effect has not been looked at yet, and judging without looking would
    // miss a workflow that succeeded on its final press. The loop's last
    // read is that read, and it gets the same patience as any verdict.
    const settled = await patience.beforeVerdict(read, snapshot);
    return withSettling(judged((seen) => stepsExhausted(workflow, seen, limit, steps), settled.snapshot, say), settled);
  }
}

/** The application is no longer what the screen shows, so nothing on it may be
 *  read as the application or pressed. */
class ApplicationGone extends Error {
  override readonly cause: Cause;
  constructor(cause: Cause, detail: string) {
    super(detail);
    this.name = 'ApplicationGone';
    this.cause = cause;
  }
}

/** anotherInFront is what a workflow ends with when the application it was working
 *  in is no longer the one that would receive the press. */
function anotherInFront(target: string): ApplicationGone {
  return new ApplicationGone('environment-incomplete',
    `Another application came to the front before "${target}" could be used, so nothing was pressed ` +
    'or typed. It is not the application under test, and what it would have done with it is not known.');
}

/** notTheirs keeps a failure from being charged to an application that is not on
 *  the screen. Seen on a slow emulator: "Pixel Launcher isn't responding" covered
 *  the application, and every workflow failed for not finding its words there.
 *  Words that were found still count, as on a page the application opened. */
function notTheirs(
  platform: MobilePlatform, source: string, outcome: { cause: Cause; detail: string },
): { cause: Cause; detail: string } {
  if (outcome.cause !== 'expectation-not-met' || !platform.away?.(source)) return outcome;
  return {
    cause: 'environment-incomplete',
    detail: `Something other than the application is in front of it, so this says nothing about the application. ${outcome.detail}`,
  };
}

/** crashOf asks, and takes a question that failed for an answer that is not known. */
async function crashOf(platform: MobilePlatform, say: Say): Promise<CrashAnswer> {
  if (!platform.crashed) return { answer: 'no' };
  return platform.crashed(say).catch((err: unknown): CrashAnswer =>
    ({ answer: 'unknown', why: say(err instanceof Error ? err.message : String(err)) }));
}

/** onScreen reads the screen, and refuses to hand over one the application has
 *  left behind.
 *
 *  Seen on a real device: an application that crashes leaves the home screen,
 *  whose icons are buttons called Messages and Phone. Read as the application
 *  it is a healthy screen that proves nothing, and the agent is offered
 *  somebody else's icons to press. */
async function onScreen(platform: MobilePlatform, session: WebDriverSession, say: Say): Promise<string> {
  let source = await session.source();
  let where = platform.away?.(source);
  if (!where) return source;
  const crash = await crashOf(platform, say);
  if (crash.answer === 'crashed') throw new ApplicationGone('application-error', crash.detail);
  if (where === 'home' || platform.alone) {
    // Once more, because one read can land between two screens.
    await new Promise((resolve) => setTimeout(resolve, 1_000));
    source = await session.source();
    where = platform.away?.(source);
    if (where === 'home') {
      throw new ApplicationGone('page-unreadable',
        'The application closed and the home screen is showing. ' + (crash.answer === 'unknown'
          ? `Whether it crashed is not known, because ${crash.why}.`
          : 'The device recorded no crash, so it closed itself, and there is nothing left to compare ' +
            'with what was expected.'));
    }
    if (where === 'other' && platform.alone) {
      throw new ApplicationGone('environment-incomplete',
        'Another application or a system question is on the screen. On a phone only the application ' +
        'under test is used, so it was not answered. Use an emulator for a workflow that needs it.');
    }
  }
  return source;
}

/** nameFor resolves the pattern the planner chose back to the exact accessible
 *  name on the screen.
 *
 *  The planner works in patterns because the browser's own locators do. A
 *  native driver locates by exact string, so the pattern is matched against
 *  the names this snapshot actually carries and the winner is what gets
 *  acted on. Doing it this way rather than translating the pattern into a
 *  platform query is what guarantees the element acted on is the element that
 *  was READ: anything else can act on a control that was never in the
 *  snapshot the decision was made from. */
function nameFor(action: Action, snapshot: Snapshot): string | undefined {
  if (action.kind === 'click') {
    return snapshot.controls.find((c) => action.control.test(c));
  }
  if (action.kind === 'fill' || action.kind === 'check') {
    return snapshot.fields.find((f) => action.field.test(f.name))?.name;
  }
  return undefined;
}

function describeAction(action: Action): string {
  if (action.kind === 'click') return `the control ${action.control.source}`;
  if (action.kind === 'fill' || action.kind === 'check') return `the field ${action.field.source}`;
  return action.kind;
}

function offered(snapshot: Snapshot): string {
  const parts: string[] = [];
  if (snapshot.fields.length > 0) {
    parts.push(`fields ${snapshot.fields.map((f) => f.name).join(', ')}`);
  }
  if (snapshot.controls.length > 0) parts.push(`controls ${snapshot.controls.join(', ')}`);
  if (snapshot.unnamed > 0) {
    parts.push(`${snapshot.unnamed} interactive element${snapshot.unnamed === 1 ? '' : 's'} with no accessible name`);
  }
  return parts.length > 0 ? parts.join(' and ') : 'nothing at all';
}

/** safe turns a workflow name into something that can be a filename. */
export function safe(name: string): string {
  return name.replace(/[^a-zA-Z0-9._-]+/g, '-').replace(/^-+|-+$/g, '') || 'workflow';
}

/** recordingName is the file a workflow's screen recording is written to,
 *  without its extension: the readable form of the name, and a short hash of
 *  the name exactly as written.
 *
 *  The readable form alone is not one file per workflow. "Sign in" and
 *  "Sign-in" both read as Sign-in, and every name with no Latin letters at
 *  all reads as workflow. Both recorders overwrite what is already there, so
 *  the later workflow's recording replaced the earlier one's, and the earlier
 *  result pointed at a video of something else, or at a broken file if the
 *  later recording was cut short, after its own check had said it was
 *  playable. Names are unique within a run, so their hashes are too. */
export function recordingName(name: string): string {
  const tag = createHash('sha256').update(name).digest('hex').slice(0, 8);
  return `${safe(name)}-${tag}`;
}

/** isPlayable answers whether a QuickTime or MP4 file carries its index.
 *
 *  A container this shape is a sequence of boxes, each a four byte big endian
 *  length and a four byte type. The sample data lives in `mdat` and the index
 *  lives in `moov`, and a file with `mdat` and no `moov` is exactly what an
 *  interrupted recording leaves: bytes, but nothing that says where anything
 *  is. Walking the boxes rather than searching the whole file for the four
 *  characters matters, because "moov" appears inside compressed video data by
 *  chance often enough to make a substring search answer yes about a file that
 *  cannot be played. */
export async function isPlayable(path: string): Promise<boolean> {
  let bytes: Buffer;
  try {
    bytes = await readFile(path);
  } catch {
    return false;
  }
  let at = 0;
  while (at + 8 <= bytes.length) {
    let size = bytes.readUInt32BE(at);
    const type = bytes.toString('latin1', at + 4, at + 8);
    if (type === 'moov') return true;
    if (size === 1) {
      // A 64 bit size, for a box larger than four gigabytes.
      if (at + 16 > bytes.length) return false;
      const large = bytes.readBigUInt64BE(at + 8);
      if (large < 16n) return false;
      size = Number(large);
    } else if (size === 0) {
      // Extends to end of file, so there is nothing after it to find.
      return false;
    }
    if (size < 8) return false;
    at += size;
  }
  return false;
}

export { judgeAll, anchored, xpathLiteral };
