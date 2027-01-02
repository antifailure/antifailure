// The macOS desktop driver.
//
// It drives native applications and Electron applications through their
// accessibility trees, which is the direct analogue of the browser's, and it
// reaches the SAME planner, the same three way expectation check, the same
// verdict and the same live stream a browser run reaches. That is the design
// and not an implementation detail: a second surface should cost a tree reader
// and not a second agent.
//
// The shape of it, top to bottom:
//
//   runner/src/drivers/ax.ts          an accessibility tree -> Snapshot
//   runner/src/drivers/surface.ts     what a driven surface is: look, type,
//                                     choose, press
//   runner/src/drivers/electron.ts    Chromium's tree, over Chrome DevTools
//                                     Protocol, for VS Code, Slack, Discord
//   runner/src/drivers/macax.ts       AXUIElement, over an automation host,
//                                     for anything native
//   this file                         the loop, the verdict, the live cast
//
// Nothing below the planner knows which of the two it is reading, and nothing
// above the driver knows the run was not a browser: runDesktop returns
// WorkflowResult, byte for byte the shape run() and runTerminal() produce, so
// the counting, the exit code and the report do not care which surface ran.
//
// WHAT IS NOT HERE, said plainly rather than left to be discovered. There is
// no live video frame. The browser driver pumps screenshots into the live
// stream and this does not, because the capture path on macOS is
// ScreenCaptureKit and its stop path is a known trap in this repository: a
// stop that loses the moov atom writes a file that will not play, and shipping
// a recorder that sometimes produces an unplayable artifact is worse than
// shipping none. The steps ARE the live cast here, exactly as they are for the
// terminal surface, and a watcher sees every one of them as it happens.

import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { exploreControls, type ApprovedChoice } from '../decisions.ts';
import {
  DeterministicPlanner, freshIdentity, anchored, newPlatformError,
  goalChoice, nextPlatformChoice, uniqueControl, withheld, type Action, type Planner, type Snapshot, type Workflow,
} from '../workflow.ts';
import { finalJudgement, interruptedSequence, stepsExhausted, unlessLost, type WorkflowResult } from '../execute.ts';
import { classify, failingAttempt, type Attempt, type Cause } from '../verdict.ts';
import { forTask, ModelPlanner, guarded } from '../model.ts';
import { ExpectationReader } from '../expect.ts';
import { UsageMeter } from '../usage.ts';
import { nullSink, type LiveSink } from '../live.ts';
import { childEnvironment } from './childenv.ts';
import { NotImplementedError, type SurfaceDriver } from './driver.ts';
import { openElectron, ElectronError, type ElectronTarget } from './electron.ts';
import { openMac, AxError, type MacTarget } from './macax.ts';
import type { AxSurface } from './surface.ts';
import { fingerprint, Patience, SETTLE_BUDGET_MS, withSettling, type SettleOptions } from './settle.ts';

export { NotImplementedError };
export type { AxSurface };

/** Which application to drive, and how to reach it. */
export type DesktopApp =
  | ({ readonly kind: 'electron' } & ElectronTarget)
  | ({ readonly kind: 'macos' } & MacTarget);

/** Everything one desktop run needs.
 *
 * No personas. A desktop application is not signed into over HTTP by a cookie
 * the runner can set, so the sign-in a workflow needs is a workflow: it types
 * into the fields the application shows and presses what it says. Pretending
 * otherwise, by carrying a persona field nothing reads, would be exactly the
 * dead wiring this repository keeps finding in itself.
 *
 * But an ADDRESS, yes. The reasoning above is about signing in and says
 * nothing about where the application's own backend is, and those are two
 * different questions. A desktop client of a service has to be told which
 * service to talk to, and until it was told, an Electron application under a
 * rehearsal could only reach whatever its own configuration pointed at, which
 * is either nothing or production. That is the same hazard the terminal
 * workflows were given AF_BASE_URL for, and the answer here is the same one.
 */
export interface DesktopJob {
  readonly path?: import('../decisions.ts').DecisionPath;
  readonly app: DesktopApp;
  readonly workflows: readonly Workflow[];
  /** baseURL is the address of the environment this run is rehearsing. An
   *  Electron application is launched with it as AF_BASE_URL, exactly as a
   *  terminal workflow is. Absent leaves the application's environment as it
   *  was, which is what a run with no environment behind it should do. */
  readonly baseURL?: string;
  /** planner overrides the decision maker, as it does for a browser run. */
  readonly planner?: Planner;
  readonly model?: import('../model.ts').ModelConfig;
  readonly complete?: import('../model.ts').Complete;
  /** Hide secrets before taking an excerpt for the model or report. */
  readonly hide?: (text: string) => string;
  /** learned is told the password an attempt makes up, as Job.learned is. */
  readonly learned?: (secrets: readonly string[]) => void;
  readonly live?: LiveSink;
  /** attempts is how many times a workflow is retried before it is called
   *  flaky or failed, the same two as a browser run. */
  readonly attempts?: number;
  /** open replaces how a surface is opened.
   *
   *  Present so the loop below is the loop a test drives rather than a copy of
   *  it. A test that drove its own reimplementation of these forty lines would
   *  prove the reimplementation correct and say nothing about what ships,
   *  which is the failure runner/src/explore.ts documents on its own Surface
   *  interface for the same reason. */
  readonly open?: (app: DesktopApp) => Promise<AxSurface>;
  /** settle tunes how long a screen is watched before it is judged. A run
   *  leaves it out and gets SETTLE_BUDGET_MS; a test shortens it, because a
   *  failing case otherwise spends the whole budget proving the screen is
   *  finished. See runner/src/drivers/settle.ts. */
  readonly settle?: SettleOptions;
}

/** The most actions one attempt may take, matching the browser's own default. */
const MAX_STEPS = 40;

export const desktop: SurfaceDriver = {
  surface: 'desktop',
  available: true,
  summary:
    'Drives native macOS applications through AXUIElement and Electron applications through ' +
    "Chromium's accessibility tree, with the same planner, expectations and verdict a browser " +
    'run uses. Native needs the macOS Accessibility permission, which a person grants.',
};

/** drive is the entry a job reaches. It is runDesktop under the name the
 *  registry has always used for it. */
export async function drive(job: DesktopJob): Promise<WorkflowResult[]> {
  return runDesktop(job);
}

/** withEnvironmentAddress gives an Electron application the address of the
 *  environment it is being rehearsed against, as AF_BASE_URL.
 *
 *  Merged over the runner's own environment rather than replacing it, the way
 *  the terminal driver does it, because Playwright replaces the child's whole
 *  environment when it is handed one, and an Electron process with no PATH or
 *  HOME fails in ways that read as the application's fault. The address is
 *  written LAST so it wins over anything the developer's shell happened to
 *  export under the same name: the run's own environment is the only address
 *  a rehearsal may send an application to.
 *
 *  Native macOS applications are returned untouched. They are opened through
 *  Launch Services, which starts them with the user session's environment and
 *  not with one a caller supplies, so a variable set here would be silently
 *  dropped. Saying nothing is better than appearing to pass it. */
export function withEnvironmentAddress(app: DesktopApp, baseURL: string | undefined): DesktopApp {
  if (app.kind !== 'electron') return app;
  // The runner's environment passes through the same allowlist a terminal
  // program gets, with the window names added, so the application under test
  // never inherits a credential the runner holds. That holds with no address
  // too: an environment with no web service sends an empty one, and an
  // application handed no environment at all is started by Playwright with
  // the runner's whole process environment, model key and database address
  // included.
  return {
    ...app,
    env: childEnvironment(
      process.env, { ...(app.env ?? {}), ...(baseURL ? { AF_BASE_URL: baseURL } : {}) }, [], { gui: true },
    ),
  };
}

/** openFor launches the application a job named. */
async function openFor(app: DesktopApp): Promise<AxSurface> {
  if (app.kind === 'electron') return openElectron(app);
  return openMac(app);
}

/** runDesktop drives every workflow and returns a result for each, in the
 *  shape the web and terminal drivers produce. */
export async function runDesktop(job: DesktopJob): Promise<WorkflowResult[]> {
  const sink = job.live ?? nullSink();
  // The whole cast is announced first, each pending, so a watcher sees every
  // agent that is going to run before any of them starts.
  for (const workflow of job.workflows) {
    sink.agent({ id: workflow.name, workflow: workflow.name, surface: 'desktop' }, 'pending');
  }
  const results: WorkflowResult[] = [];
  for (const workflow of job.workflows) {
    if (job.path?.different) break;
    results.push(await runOneDesktop(job, workflow, sink));
  }
  return results;
}

async function driveChoice(
  job: DesktopJob, workflow: Workflow, choice: ApprovedChoice, deadline: number,
  labels: readonly string[], steps: string[], sink: LiveSink, reader: ExpectationReader | undefined,
) {
  const blocked = (detail: string, cause: Cause = 'environment-incomplete') => ({ cause, detail, output: '' });
  const expired = () => blocked('The shared time budget ran out.', 'budget-exhausted');
  const app = withEnvironmentAddress(job.app, job.baseURL);
  if (app.kind !== 'electron') return blocked('Opening choices require an Electron application.');
  const args = app.args ?? [];
  if (args.some(arg => /^(?:--?|\/)user-data-dir(?:=|$)/i.test(arg))) {
    return blocked('Remove the user-data-dir argument so each choice can use a fresh profile.');
  }
  let profile: string | undefined;
  let surface: AxSurface | undefined;
  try {
    profile = await mkdtemp(join(tmpdir(), 'af-electron-'));
    const remaining = deadline - Date.now();
    if (remaining <= 0) return expired();
    const opened = await (job.open ?? openFor)({
      ...app, args: [`--user-data-dir=${profile}`, ...args],
      timeoutMs: Math.min(remaining, app.timeoutMs ?? 15_000),
    });
    surface = opened;
    const read = () => opened.snapshot();
    const patience = new Patience({
      ...job.settle, budgetMs: Math.min(job.settle?.budgetMs ?? SETTLE_BUDGET_MS, deadline - Date.now()),
    });
    const first = await patience.first(read);
    if (Date.now() >= deadline) return expired();
    if (!first.still) return blocked('The opening screen never settled.');
    const opening = first.snapshot;
    const visible = opening.controls.map(label => ({ label }));
    const selected = choice.resolve(visible);
    if (!selected || !labels.every(label => uniqueControl(opening, anchored(label)))) {
      job.path?.platform('desktop', 'missing-control', opening.controls, opening.ambiguous);
      return blocked('Each approved choice must appear exactly once on the opening screen.');
    }
    const action = goalChoice(selected.label, opening, []);
    if (action?.kind !== 'click') return blocked('The opening choice is unavailable.');
    const refused = withheld(workflow, opening, action, true);
    if (refused) return blocked(refused.why);
    if (job.path && !job.path.platformStep('desktop', opening, action)) {
      return blocked('The screen or choice changed before the next action.', 'runner-failure');
    }
    if (Date.now() >= deadline) return expired();
    await opened.click(action.control);
    const text = `Press ${choice.label} (${choice.ordinal} of ${choice.count})`;
    steps.push(text);
    sink.step(workflow.name, { text, action: 'click' });
    const settled = await patience.beforeVerdict(read, opening);
    if (Date.now() >= deadline) return expired();
    if (!settled.still) return blocked('The screen never settled after the choice.');
    if (!settled.changed) return blocked('The choice left the opening screen unchanged.');
    const receipt = settled.snapshot;
    if (newPlatformError(workflow, receipt, opening)) {
      return { cause: 'expectation-not-met' as const, detail: 'A new error appeared after input.', output: fingerprint(receipt) };
    }
    const reading = await (job.planner?.read?.(workflow, receipt) ?? reader?.read(workflow.expect, receipt.text));
    const { cause, detail } = finalJudgement(workflow, receipt, 'Observed the result of the approved choice.', steps, reading, job.hide);
    return { cause, detail, output: fingerprint(receipt) };
  } catch (err) {
    const ended = await surface?.ended?.().catch(() => undefined);
    return blocked(ended ?? detailOf(err), ended ? 'application-error' : causeOf(err));
  } finally {
    await surface?.close().catch(() => undefined);
    if (profile) await rm(profile, { recursive: true, force: true, maxRetries: 3 });
  }
}

async function runOneDesktop(
  job: DesktopJob, workflow: Workflow, sink: LiveSink,
): Promise<WorkflowResult> {
  const started = Date.now();
  const desc = { id: workflow.name, workflow: workflow.name, surface: 'desktop' as const };
  const attempts: Attempt[] = [];
  const steps: string[] = [];
  // The steps of the attempt a flaky result reports, by the rule classify
  // uses to pick its detail, so the two describe the same attempt.
  let failingSteps: string[] | undefined;
  const tries = workflow.alternativeControls ? 0 : Math.max(1, job.attempts ?? 1);
  const meter = new UsageMeter();
  const deadline = workflow.maxMs === undefined ? undefined : started + workflow.maxMs;
  const reader = job.model && !job.planner
    ? new ExpectationReader({ ...forTask(job.model, workflow), deadline }, guarded(job.complete), meter, job.hide)
    : undefined;

  let controlVerdicts: WorkflowResult['controlVerdicts'];
  if (workflow.alternativeControls) {
    const labels = [workflow.control ?? '', ...workflow.alternativeControls];
    const end = deadline ?? Number.POSITIVE_INFINITY;
    sink.agent(desc, 'connecting');
    if (!workflow.expect.length || job.path && !job.path.platform('desktop', 'goal', workflow.name, labels, workflow.expect)) {
      attempts.push({ cause: 'runner-failure', detail: 'The goal changed or lacks an expectation.', durationMs: 0 });
    } else {
      sink.agent(desc, 'live');
      const result = await exploreControls('desktop', labels, end, job.path,
        choice => driveChoice(job, workflow, choice, end, labels, steps, sink, reader));
      controlVerdicts = result.controlVerdicts;
      attempts.push({ cause: result.outcome.cause, detail: result.outcome.detail, durationMs: Date.now() - started });
    }
  }

  for (let attempt = 1; attempt <= tries; attempt++) {
    const at = Date.now();
    const taken: string[] = [];
    let surface: AxSurface | undefined;
    try {
      sink.agent(desc, 'connecting');
      if (job.path && !job.path.platform('desktop', 'goal', workflow.name, attempt, workflow.control, workflow.expect)) {
        attempts.push({ cause: 'runner-failure', detail: 'The recorded task changed before launch.', durationMs: 0 });
        break;
      }
      surface = await (job.open ?? openFor)(withEnvironmentAddress(job.app, job.baseURL));
      sink.agent(desc, 'live');
      const result = await attemptOnce(job, workflow, surface, attempt, taken, (text, url, action) =>
        sink.step(desc.id, { text, ...(url ? { url } : {}), ...(action ? { action } : {}) }), meter, reader);
      attempts.push({ cause: result.cause, detail: result.detail, durationMs: Date.now() - at });
      steps.length = 0;
      steps.push(...taken);
      if (failingSteps === undefined && failingAttempt(attempts) === attempts.length - 1) failingSteps = [...taken];
      if (workflow.control || job.path || result.cause === 'succeeded') break;
    } catch (err) {
      // What reaches here is the runner's own failure or the environment's,
      // unless the application is what went away. A change that crashed it was
      // reported as blocked. The other two are told apart because they need
      // different remedies: a missing Accessibility grant is a person ticking
      // a box, and a crashed reader is a bug here.
      const ended = await surface?.ended?.().catch(() => undefined);
      attempts.push({
        cause: ended ? 'application-error' : causeOf(err), detail: ended ?? detailOf(err), durationMs: Date.now() - at,
      });
      steps.length = 0;
      steps.push(...taken);
      if (failingSteps === undefined && failingAttempt(attempts) === attempts.length - 1) failingSteps = [...taken];
    } finally {
      await surface?.close().catch(() => undefined);
    }
  }

  const outcome = classify(attempts);
  const replay = job.app.kind === 'electron' && (outcome.verdict === 'fail' || outcome.verdict === 'flaky');
  const reportedSteps = replay || outcome.verdict === 'flaky' ? failingSteps ?? steps : steps;
  const needsServer = job.app.kind === 'electron' && (job.baseURL || job.app.env?.['AF_BASE_URL']);
  sink.agent(desc, 'ended', outcome.verdict);
  const usage = meter.snapshot();
  return {
    workflow: workflow.name,
    ...(controlVerdicts ? { controlVerdicts } : {}),
    outcome: replay ? {
      ...outcome,
      reproduction: [
        ...(needsServer ? ['Start the test server and set AF_BASE_URL to its address.'] : []),
        'Open the Electron app.',
        // Each choice ran in its own copy of the app, and the detail is about
        // the last one that failed. Pressing the others first would not repeat it.
        ...(controlVerdicts
          ? reportedSteps.filter(step => step.includes(` (${controlVerdicts.lastIndexOf('fail') + 1} of `))
          : reportedSteps),
        outcome.detail,
      ],
    } : outcome,
    steps: reportedSteps,
    evidence: { console: [], failed: [] },
    durationMs: Date.now() - started,
    startedAt: new Date(started).toISOString(),
    finishedAt: new Date().toISOString(),
    ...(usage ? { usage } : {}),
  };
}

/** causeOf charges a thrown failure to the right party.
 *
 * An AxError raised with blocked set, and every ElectronError, is the
 * environment: no Accessibility grant, no window, no such application, a
 * binary that will not start. None of those is evidence about the application
 * under test, and reporting one as a failure is how people learn to ignore
 * these results. An AxError raised with blocked clear is a control the screen
 * does not offer, which is the runner not knowing what to press, and is also
 * not the application's fault. */
function causeOf(err: unknown): Cause {
  if (err instanceof AxError) return err.blocked ? 'environment-incomplete' : 'runner-failure';
  if (err instanceof ElectronError) return 'environment-incomplete';
  return 'runner-failure';
}

function detailOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

interface AttemptResult {
  readonly cause: Cause;
  readonly detail: string;
}

type EmitStep = (text: string, url?: string, action?: string) => void;

async function attemptOnce(
  job: DesktopJob, workflow: Workflow, surface: AxSurface,
  attempt: number, taken: string[], emit: EmitStep, meter: UsageMeter, reader: ExpectationReader | undefined,
): Promise<AttemptResult> {
  // The first read is watched until it stops moving, and every verdict that
  // is not a pass is preceded by watching for a change. Both draw on one
  // budget per attempt. settle.ts has the failure this answers: an Electron
  // client judged on its loading screen, 3.7 seconds after launch.
  const patience = new Patience(job.settle);
  const read = () => surface.snapshot();
  let snapshot: Snapshot = (await patience.first(read)).snapshot;
  const opening = snapshot;
  const record = (text: string, action?: string) => {
    taken.push(text);
    emit(text, snapshot.url, action);
  };
  record(`Open ${snapshot.title || snapshot.url}`, 'open');

  // A fresh identity per attempt, so a retry of a sign up is a sign up rather
  // than a duplicate the application rightly refuses.
  const identity = freshIdentity(`${workflow.name}-${attempt}-${Date.now()}`);
  job.learned?.([identity.password]);
  const deterministic = new DeterministicPlanner(identity);
  const planner: Planner = job.planner
    ?? (job.model
      ? new ModelPlanner(forTask(job.model, workflow), guarded(job.complete), deterministic, undefined, meter, reader)
      : deterministic);

  const history: Action[] = [];
  const limit = workflow.maxSteps ?? MAX_STEPS;
  for (let step = 0; step < limit; step++) {
    if (workflow.control && !history.length && snapshot.controls.length > 1 && snapshot.controls.includes(workflow.control)) {
      record(`Other visible controls outside this goal: ${snapshot.controls.length - 1}.`, 'note');
    }
    if (workflow.control && history.length) snapshot = (await patience.beforeVerdict(read, snapshot)).snapshot;
    const chosen = workflow.control
      ? goalChoice(workflow.control, snapshot, history)
      : await nextPlatformChoice(workflow, snapshot, history, planner, opening) ?? await planner.next(workflow, snapshot, history);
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
    if (!action || (action.kind === 'click' && !uniqueControl(snapshot, action.control))) {
      job.path?.platform('desktop', 'choice', snapshot.controls, 'unavailable');
      return { cause: 'environment-incomplete', detail: 'No unique approved control on the opening screen.' };
    }
    if (job.path && !job.path.platformStep('desktop', snapshot, action) && action.kind !== 'done' && action.kind !== 'stuck') {
      return { cause: 'runner-failure', detail: 'The screen or choice changed before the next action.' };
    }
    if (action.kind === 'click' && action.recovery) record('A named recovery action followed a new application error.', 'note');
    history.push(action);

    switch (action.kind) {
      case 'done': {
        const interrupted = interruptedSequence(workflow, snapshot, history, taken, opening);
        if (interrupted) return interrupted;
        if (!workflow.control && !planner.read) return { cause: 'succeeded', detail: action.why };
        return unlessLost(planner, snapshot, finalJudgement(workflow, snapshot, action.why, taken, await planner.read?.(workflow, snapshot), job.hide));
      }
      case 'stuck': {
        if (action.missingControl) return { cause: 'runner-failure', detail: action.why };
        // Not yet a verdict. A planner that finds nothing to press may be
        // looking at a screen that has not finished drawing, and that looks
        // exactly like a screen that offers nothing. Given what patience is
        // left, a screen that becomes something else is decided about afresh,
        // and one that holds still is judged as it is.
        const settled = await patience.beforeVerdict(read, snapshot);
        if (settled.changed && settled.still) {
          snapshot = settled.snapshot;
          continue;
        }
        return withSettling(interruptedSequence(workflow, settled.snapshot, history, taken, opening)
          ?? unlessLost(planner, settled.snapshot, finalJudgement(
          workflow, settled.snapshot, action.why, taken,
          await planner.read?.(workflow, settled.snapshot), job.hide)), settled);
      }
      case 'fill':
        job.complete?.typed?.(action.value);
        await surface.fill(action.field, action.value);
        record(`Fill ${action.field.source.replace(/[\^$]/g, '')}: ${action.why}`, 'fill');
        break;
      case 'check':
        await surface.check(action.field);
        record(`Choose ${action.field.source.replace(/[\^$]/g, '')}: ${action.why}`, 'check');
        break;
      case 'click':
        await surface.click(action.control);
        record(`Press ${action.control.source.replace(/[\^$]/g, '')}: ${action.why}`, 'click');
        break;
      case 'goto':
        // A desktop application has no address bar. Only a model planner can
        // produce this, and answering it with a refusal rather than with a
        // silent no-op is what stops the model spending every remaining step
        // navigating to a url that will never be opened.
        return {
          cause: 'runner-failure',
          detail:
            `The plan asked to open ${action.url}. A desktop application has no address bar, ` +
            `so there is nowhere to open it. Write the workflow in terms of what is on the ` +
            `screen: the controls a screen reader announces.`,
        };
    }
    snapshot = await surface.snapshot();
  }

  // The same patience before the budget's verdict: the last press is the one
  // whose effect has had the least time to draw.
  const settled = await patience.beforeVerdict(read, snapshot);
  return withSettling(interruptedSequence(workflow, settled.snapshot, history, taken, opening, limit)
      ?? stepsExhausted(
    workflow, settled.snapshot, limit, taken,
    await planner.read?.(workflow, settled.snapshot), job.hide), settled);
}
