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

import { accessibleText } from './axsource.ts';
import { exploreControls, type ApprovedChoice } from '../decisions.ts';
import { judgeAll, meetsAll, failureSentence, DeterministicPlanner, freshIdentity, anchored, namedControls,
  goalChoice, nextPlatformChoice, pendingPlatformLabel, uniqueControl, withheld, type Action, type Planner, type Snapshot, type Workflow } from '../workflow.ts';
import { classify, verdictFor, type Attempt, type Cause } from '../verdict.ts';
import { stays, finalJudgement, interruptedSequence, stepsExhausted, type WorkflowResult } from '../execute.ts';
import { open } from 'node:fs/promises';
import { once } from 'node:events';
import type { ChildProcess } from 'node:child_process';
import { createHash } from 'node:crypto';
import { nullSink, type LiveSink } from '../live.ts';
import { locate, snapshotFrom, walk, type AxLocation, type AxNode } from './ax.ts';
import { fingerprint, Patience, withSettling, type SettleOptions } from './settle.ts';
import {
  WebDriverSession, ping,
  type Locator,
} from './webdriver.ts';

/** What a platform has to provide for the shared loop to drive it. */
export interface MobilePlatform {
  readonly surface: 'ios' | 'android';
  /** The capabilities that open a session against this device and app. */
  capabilities(choice?: ApprovedChoice): Record<string, unknown>;
  /** Turn a page source into a normalized accessibility tree. */
  parse(source: string): AxNode;
  /** How to find the element whose accessible name is exactly this. */
  locator(name: string, action?: 'click' | 'fill' | 'check', node?: AxNode): Locator;
  further?(session: WebDriverSession, source: string): Promise<boolean | 'more'>;
  typed?(session: WebDriverSession): Promise<void>;
  release?(): Promise<readonly string[]>;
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
  restart(session: WebDriverSession, choice?: ApprovedChoice): Promise<void>;
  /** Positive crash evidence since launch, even if the app is already back. */
  crashed?(session: WebDriverSession): Promise<boolean>;
  /** ended is whether the application is no longer running. Throws when the driver
   *  cannot say. Absent means nobody can. */
  ended?(session: WebDriverSession): Promise<boolean>;
}

/** A screen recording in progress. */
export interface Recorder {
  /** Stop and finalize, returning the finished file, or undefined when the
   *  recording did not survive. Must never throw, for the reason above. */
  stop(): Promise<string | undefined>;
}

export interface MobileJob {
  readonly path?: import('../decisions.ts').DecisionPath;
  readonly platform: MobilePlatform;
  readonly workflows: readonly Workflow[];
  /** Where the Appium server is listening. */
  readonly serverURL: string;
  /** Where evidence is written. */
  readonly artifacts: string;
  readonly live?: LiveSink;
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

export function localEndpoint(address: string): URL {
  const url = new URL(address);
  if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password ||
      !['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname) || url.port === '0') {
    throw new Error('Use a local Android test endpoint.');
  }
  return url;
}

const DEFAULT_MAX_STEPS = 40;
const DEFAULT_SESSION_TIMEOUT_MS = 600_000;

/** runMobile drives every workflow and returns a result for each, in the same
 *  shape the web and terminal drivers produce. */
export async function runMobile(job: MobileJob): Promise<WorkflowResult[]> {
  let results: WorkflowResult[];
  let left: readonly string[] | undefined;
  try {
    results = await driveMobile(job);
  } finally {
    left = await job.platform.release?.();
  }
  if (left?.length) {
    const warning = ' Android cleanup incomplete: ' + left.join(', ') + '.';
    return results.map(result => ({
      ...result, outcome: { ...result.outcome, detail: result.outcome.detail + warning },
    }));
  }
  return results;
}

async function driveMobile(job: MobileJob): Promise<WorkflowResult[]> {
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
  if (job.workflows.length === 0) {
    throw new Error(
      `the ${job.platform.surface} surface was given no workflows to drive, so there is ` +
      `nothing to judge. A run that drives nothing is refused rather than reported as passing, ` +
      `because zero failures out of zero workflows is not evidence about the application.`,
    );
  }

  const sink = job.live ?? nullSink();
  const surface = job.platform.surface;
  for (const workflow of job.workflows) {
    sink.agent({ id: workflow.name, workflow: workflow.name, surface }, 'pending');
  }

  // Whether the tool is there at all, asked once, before anything is driven.
  // A missing Appium server is the runner's own problem and every workflow
  // must be BLOCKED by it, never failed: reporting an application broken
  // because our own tooling was not started is the precise mistake that makes
  // a report worthless.
  if (surface === 'android') localEndpoint(job.serverURL);
  const reachable = await ping(job.serverURL);

  const results: WorkflowResult[] = [];
  for (const workflow of job.workflows) {
    const alternatives = workflow.alternativeControls;
    const matched = job.path?.platform(surface, reachable ? 'goal' : 'appium-unavailable', workflow.name, workflow.control, workflow.expect, reachable,
      ...(alternatives ? [{ alternatives }] : []));
    if (matched === false && reachable) {
      results.push(blockedMobile(surface, workflow, sink, {
        cause: 'runner-failure', detail: 'The recorded task or Appium availability changed before launch.', durationMs: 0,
      }));
      break;
    }
    results.push(reachable
      ? alternatives ? await runMobileChoices(job, workflow, alternatives, sink) : await runOneMobile(job, workflow, sink)
      : unreachable(job, workflow, sink));
    if (job.path?.different) break;
  }
  return results;
}

function unreachable(job: MobileJob, workflow: Workflow, sink: LiveSink): WorkflowResult {
  return blockedMobile(job.platform.surface, workflow, sink, {
    cause: 'runner-failure',
    detail:
      `No Appium server is listening at ${job.platform.surface === 'android' ? new URL(job.serverURL).origin : job.serverURL}, so the ${job.platform.surface} ` +
      `surface could not be driven at all. This is the runner's own tooling missing, not ` +
      `evidence about the application, so it is blocked rather than failed. Start one with ` +
      `"appium server --port 4723".`,
    durationMs: 0,
  });
}

export function blockedMobile(
  surface: MobilePlatform['surface'], workflow: Workflow, sink: LiveSink, attempt: Attempt,
): WorkflowResult {
  const started = Date.now();
  const desc = { id: workflow.name, workflow: workflow.name, surface };
  sink.agent(desc, 'connecting');
  const outcome = classify([attempt]);
  sink.agent(desc, 'error', outcome.verdict);
  return {
    workflow: workflow.name,
    outcome,
    steps: [],
    evidence: { console: [], failed: [] },
    durationMs: Date.now() - started,
    startedAt: new Date(started).toISOString(),
    finishedAt: new Date().toISOString(),
  };
}

async function runMobileChoices(
  job: MobileJob, workflow: Workflow, alternatives: readonly string[], sink: LiveSink,
): Promise<WorkflowResult> {
  const started = Date.now();
  const surface = job.platform.surface;
  if (!workflow.control || !workflow.expect.length) {
    return blockedMobile(surface, workflow, sink, {
      cause: 'environment-incomplete', detail: 'Opening choices require a control and an expectation.', durationMs: 0,
    });
  }
  const labels = [workflow.control, ...alternatives].map(accessibleText);
  const attempts: WorkflowResult[] = [];
  const { outcome, controlVerdicts } = await exploreControls(surface, labels,
    started + (workflow.maxMs ?? DEFAULT_SESSION_TIMEOUT_MS), job.path, async (choice, maxMs) => {
      const attempt = await runOneMobile(job, { ...workflow, control: choice.label, maxMs }, sink, choice);
      attempts.push(attempt);
      return { cause: attempt.outcome.cause, detail: attempt.outcome.detail, output: '' };
    });
  const durationMs = Date.now() - started;
  const classified = classify([{ cause: outcome.cause, detail: outcome.detail, durationMs }]);
  sink.agent({ id: workflow.name, workflow: workflow.name, surface }, 'ended', classified.verdict);
  return {
    workflow: workflow.name, controlVerdicts, outcome: classified,
    steps: attempts.flatMap(a => a.steps),
    evidence: attempts.findLast(a => a.outcome.cause === outcome.cause)?.evidence ?? { console: [], failed: [] },
    durationMs, startedAt: new Date(started).toISOString(), finishedAt: new Date().toISOString(),
  };
}

async function runOneMobile(
  job: MobileJob, workflow: Workflow, sink: LiveSink, choice?: ApprovedChoice,
): Promise<WorkflowResult> {
  const started = Date.now();
  const platform = job.platform;
  const desc = { id: workflow.name, workflow: workflow.name, surface: platform.surface };
  const android = platform.surface === 'android';
  const steps: string[] = [];
  const record = (text: string, action?: string) => {
    steps.push(text);
    sink.step(desc.id, { text, ...(action ? { action } : {}) });
  };

  sink.agent(desc, 'connecting');
  const planner = job.planner ?? new DeterministicPlanner(freshIdentity(workflow.name));
  const budget = android || choice ? workflow.maxMs : undefined;
  const expired = () => budget !== undefined && Date.now() - started >= budget;
  const checkTime = () => {
    if (expired()) throw new Error('Mobile workflow exceeded budget.duration.');
  };
  const limit = workflow.maxSteps ?? job.maxSteps ?? DEFAULT_MAX_STEPS;

  let session: WebDriverSession | undefined;
  let launched = false;
  let pressed = '';
  let recorder: Recorder | undefined;
  let video: string | undefined;
  let outcome: { cause: Cause; detail: string };

  try {
    session = await WebDriverSession.create(
      { serverURL: job.serverURL, ...(budget === undefined ? {} : { timeoutMs: budget }) },
      platform.capabilities(choice),
      Math.min(job.sessionTimeoutMs ?? DEFAULT_SESSION_TIMEOUT_MS, budget ?? Infinity),
    );
    checkTime();
    sink.agent(desc, 'live');
    // Every workflow starts from the application's launch state. See the
    // restart docstring on MobilePlatform for what happens without this.
    const recording = `${job.artifacts}/${recordingName(choice ? workflow.name + '-choice-' + choice.ordinal : workflow.name)}`;
    if (android) recorder = await platform.record(recording);
    await platform.restart(session, choice);
    launched = true;
    record(`Launch the ${platform.surface} application`, 'launch');

    // Started after the session exists, so the recording covers the run rather
    // than the session's own startup, and so a session that never opened does
    // not leave a recorder behind.
    if (!android) recorder = await platform.record(recording);

    const history: Action[] = [];
    let stopped: { cause: Cause; detail: string } | undefined;

    // The same patience the desktop loop has, for the same reason: an app
    // with a loading state was judged on it. On iOS the first end to end run
    // passed only because the app happened to finish before the first read.
    // See runner/src/drivers/settle.ts.
    const opened = session;
    let tree: AxNode | undefined;
    let source = '';
    const read = async () => {
      checkTime();
      source = await opened.source();
      tree = platform.parse(source);
      return mobileSnapshot(tree, platform.context());
    };
    // scrolled is the next part of a longer Android screen, if there is one.
    const scrolled = async (from: Snapshot): Promise<Snapshot | undefined> => {
      if (!platform.further) return undefined;
      checkTime();
      const scroll = await platform.further(opened, source);
      if (!scroll) return undefined;
      const next = await read();
      // Rows that look alike are not the end of a list that says it goes on.
      if (scroll !== 'more' && fingerprint(next) === fingerprint(from)) return undefined;
      record('Scroll down', 'scroll');
      return next;
    };
    const patience = new Patience(job.settle);
    const approved = accessibleText(workflow.control);
    let snapshot = (await patience.first(read)).snapshot;
    const opening = snapshot;

    for (let step = 0; step < limit; step += 1) {
      checkTime();
      // Android can still show the old buttons while a press takes effect.
      // Prefer the requested action to a generic one like Place order, and
      // let the screen settle instead of submitting the same action twice.
      let choices = snapshot;
      if (platform.surface === 'android' && !job.planner) {
        const named = namedControls(workflow, snapshot);
        if (named.length || namedControls(workflow, { controls: [pressed] }).length) {
          const controls = named.filter(label => !history.some(
            a => a.kind === 'click' && a.control.test(label)));
          choices = { ...snapshot, controls: controls.slice(0, 1) };
        }
      }
      const outside = snapshot.controls.length - (choice?.count ?? 1);
      if (workflow.control && !history.length && outside > 0 && snapshot.controls.includes(approved)) {
        record(`Other visible controls outside this goal: ${outside}.`, 'note');
      }
      if (workflow.control && history.length) snapshot = (await patience.beforeVerdict(read, snapshot)).snapshot;
      const unavailable = choice && !history.length && (meetsAll(workflow.expect, snapshot.text) ||
        !choice.resolve(snapshot.controls.filter(label => uniqueControl(snapshot, anchored(label))).map(label => ({ label }))));
      const chosen = unavailable ? undefined : workflow.control ? goalChoice(approved, snapshot, history)
        : await nextPlatformChoice(workflow, snapshot, history, planner, opening) ?? (choices !== snapshot && choices.controls.length && planner instanceof DeterministicPlanner
        ? await planner.next(workflow, choices, history, true)
        : await planner.next(workflow, choices, history));
      const action = (chosen && withheld(workflow, snapshot, chosen, !!workflow.control)) || chosen;
      // The opening screen can load before its controls. Wait before
      // recording an unavailable choice so replay observes the settled screen.
      if (!action || (action.kind === 'stuck' && action.missingControl)) {
        const settled = await patience.beforeVerdict(read, snapshot);
        if (settled.changed && settled.still) {
          snapshot = settled.snapshot;
          continue;
        }
      }
      if (!action || (action.kind === 'stuck' && action.missingControl)) {
        // The named control can sit below the fold. Never scroll past two
        // controls with the same name, because one of them would then look unique.
        const label = workflow.control ? approved : pendingPlatformLabel(workflow, snapshot, history);
        const shown = label ? snapshot.controls.some(name => anchored(label).test(name)) : !!snapshot.ambiguous?.length;
        // Opening choices must all be on the first screen, so those never scroll.
        const next = shown || choice ? undefined : await scrolled(snapshot);
        if (next) {
          snapshot = next;
          continue;
        }
      }
      if (!action || (action.kind === 'click' && !uniqueControl(snapshot, action.control))) {
        job.path?.platform(platform.surface, 'choice', snapshot.controls, 'unavailable');
        stopped = { cause: 'environment-incomplete', detail: 'No unique approved control on the opening screen.' };
        break;
      }
      if (job.path && !job.path.platformStep(platform.surface, snapshot, action) && action.kind !== 'done' && action.kind !== 'stuck') {
        stopped = { cause: 'runner-failure', detail: 'The screen or choice changed before the next action.' };
        break;
      }
      if (action.kind === 'click' && action.recovery) record('A named recovery action followed a new application error.', 'note');
      history.push(action);

      if (action.kind === 'done') {
        // Judged rather than trusted. The planner says done when the words it
        // was looking for are on the screen, and finalJudgement is what
        // decides whether that is a pass, so both surfaces reach a verdict
        // through exactly one function.
        stopped = interruptedSequence(workflow, snapshot, history, steps, opening)
          ?? finalJudgement(workflow, snapshot, action.why, steps);
        break;
      }
      if (action.kind === 'stuck' && action.missingControl) {
        stopped = { cause: 'runner-failure', detail: action.why };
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
        stopped = withSettling(interruptedSequence(workflow, settled.snapshot, history, steps, opening)
          ?? finalJudgement(workflow, settled.snapshot, action.why, steps), settled);
        if (platform.further && !failureSentence(settled.snapshot.text) && stopped.cause !== 'application-error' && stopped.cause !== 'succeeded'
            && !interruptedSequence(workflow, settled.snapshot, history, steps, opening)) {
          const next = await scrolled(settled.snapshot);
          if (next) {
            stopped = undefined;
            snapshot = next;
            continue;
          }
          if (tree && [...walk(tree)].some(({ node }) =>
            node.role === 'webview' && !node.children?.length && !node.name)) {
            stopped = { cause: 'page-unreadable', detail: 'Android could not read the embedded page.' };
          }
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

      checkTime();
      const node = android && tree ? locate(tree, anchored(target), action.kind === 'click' ? 'control' : 'field') : undefined;
      const element = await session.findElement(platform.locator(target, action.kind, node));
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

      const checkTarget = async () => {
        checkTime();
        if (node?.owner && await opened.elementPackage(element) !== node.owner) {
          throw new Error('The Android control changed applications.');
        }
        checkTime();
      };
      await checkTarget();
      if (action.kind === 'fill') {
        // Cleared first: sendKeys appends, so filling a field twice without
        // clearing produces a value nobody typed and a validation error that
        // looks like the application rejecting a correct answer.
        await session.clear(element);
        await checkTarget();
        await session.sendKeys(element, action.value);
        await platform.typed?.(session);
        record(android ? 'Fill a field' : `Type ${JSON.stringify(action.value)} into ${target}`, 'fill');
      } else {
        pressed = target;
        await session.click(element);
        record(android ? 'Press a control' : `Press ${target}`, action.kind === 'check' ? 'check' : 'click');
      }
      snapshot = await read();
    }

    if (stopped) {
      outcome = stopped;
    } else {
      // Read once more rather than reusing the snapshot the last action was
      // decided from: the last thing the agent did is exactly the thing whose
      // effect has not been looked at yet, and judging without looking would
      // miss a workflow that succeeded on its final press. The loop's last
      // read is that read, and it gets the same patience as any verdict.
      const settled = await patience.beforeVerdict(read, snapshot);
      outcome = withSettling(interruptedSequence(workflow, settled.snapshot, history, steps, opening, limit)
      ?? stepsExhausted(workflow, settled.snapshot, limit, steps), settled);
    }
  } catch (err) {
    outcome = { cause: 'runner-failure', detail: err instanceof Error ? err.message : String(err) };
  }
  // Labels, screen text and Appium errors can contain personal information.
  if (android) {
    const messages: Partial<Record<Cause, string>> = {
      succeeded: 'The Android app showed the expected result.',
      'expectation-not-met': 'The Android app did not show the expected result.',
      'application-error': 'The Android app showed an error.',
      'runner-failure': 'The runner could not complete the Android check. Check Appium and the emulator.',
      'budget-exhausted': 'The Android check reached its step limit.',
    };
    outcome.detail = messages[outcome.cause] ?? 'The Android result could not be verified.';
  }
  const decidedInTime = !expired() && ['pass', 'fail'].includes(verdictFor(outcome.cause));
  try {
    // A phone whose application crashed shows its home screen, so what comes of it is
    // nothing to press or an error of the driver's, and neither says crash. The driver
    // knows. One that is gone too cannot answer, and then nothing is said of the app.
    const crash = !expired() && (launched || android) && session && await platform.crashed?.(session).catch(() => 'unknown');
    if (crash === 'unknown' && verdictFor(outcome.cause) === 'pass' && !expired()) {
      outcome = { cause: 'runner-failure', detail: 'Could not check the Android crash log.' };
    } else if (crash === true && !expired()) {
      outcome = { cause: 'application-error', detail: 'The device recorded an application crash during this workflow.' };
    } else if (!expired() && launched && session && verdictFor(outcome.cause) !== 'pass' && outcome.cause !== 'application-error'
      && !MAY_END.test(pressed) && platform.ended && await stays(async () => !expired() && platform.ended!(session!).catch(() => false), [0, 1_000, 2_000, 3_000]) && !expired()) {
      outcome = {
        cause: 'application-error',
        detail: 'The application is no longer running. It was started for this workflow and nothing asked it to end, ' +
          'which is what an app that crashed looks like.',
      };
    }
    if (!decidedInTime && expired()) {
      outcome = { cause: 'budget-exhausted', detail: `${android ? 'Android' : 'iOS'} reached its budget.duration of ${budget} ms.` };
    }
  } finally {
    // Stopped before the session is quit: on both platforms the recorder is a
    // child process writing a file, and quitting the session can take the
    // screen away underneath it.
    if (recorder) video = await recorder.stop();
    if (session) await session.quit();
  }

  const attempt: Attempt = {
    cause: outcome.cause,
    detail: outcome.detail,
    durationMs: Date.now() - started,
  };
  const classified = classify([attempt]);
  if (!choice) sink.agent(desc, 'ended', classified.verdict);
  return {
    workflow: workflow.name,
    outcome: classified,
    steps,
    evidence: { console: [], failed: [], ...(video ? { video } : {}) },
    durationMs: Date.now() - started,
    startedAt: new Date(started).toISOString(),
    finishedAt: new Date().toISOString(),
  };
}

/** MAY_END are the names of controls after which an app may end or start again as it
 *  should. Nobody can tell that from a crash, so nothing is said of the app then. */
const MAY_END = /\b(?:quit|exit|close|leave|finish|done|re-?start|re-?launch|re-?load|re-?boot|reset|update|upgrade|install|(?:log|sign) ?out)\b/i;

/** NOT_RUNNING is what both drivers answer to `mobile: queryAppState` for an app that
 *  is installed and has no process. One in the background has another number. */
export const NOT_RUNNING = 1;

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

export { xpathLiteral } from './axsource.ts';

/* Both recorders must finish writing the index before the video can be used. */
export async function recorderExited(child: ChildProcess): Promise<boolean> {
  if (child.exitCode !== null) return true;
  const exited = once(child, 'exit');
  let timer: NodeJS.Timeout | undefined;
  try {
    const graced = await Promise.race([
      exited.then(() => true),
      new Promise<boolean>((resolve) => {
        timer = setTimeout(() => resolve(false), 20_000);
        timer.unref?.();
      }),
    ]);
    if (!graced) child.kill('SIGKILL');
    return graced;
  } finally {
    clearTimeout(timer);
  }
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
  const file = await open(path, 'r').catch(() => undefined);
  if (!file) return false;
  try {
    const header = Buffer.alloc(16);
    let at = 0;
    while (true) {
      const { bytesRead } = await file.read(header, 0, header.length, at);
      if (bytesRead < 8) return false;
      if (header.toString('latin1', 4, 8) === 'moov') return true;
      let size = header.readUInt32BE(0);
      if (size === 1) {
        if (bytesRead < 16) return false;
        size = Number(header.readBigUInt64BE(8));
        if (size < 16) return false;
      }
      // A zero size extends to EOF, so no index follows it.
      if (size < 8 || !Number.isSafeInteger(at + size)) return false;
      at += size;
    }
  } catch {
    return false;
  } finally {
    await file.close();
  }
}

export { judgeAll, anchored };
