#!/usr/bin/env node
// af-runner reads a job on standard input and writes results to standard
// output, as JSON.
//
// A subprocess with a JSON boundary rather than a library, because the engine
// is Go and the browser automation that works is TypeScript, and pretending
// otherwise would mean either a worse browser driver or a foreign function
// interface. The boundary is one document in and one document out, which is
// also the boundary a person can drive by hand when they want to.

import { readFileSync } from 'node:fs';
import { mkdirSync } from 'node:fs';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { DecisionPath } from './decisions.ts';
import { verifiedCopies, withChoiceService } from './choice-service.ts';
import { run, type Job, type WorkflowResult } from './execute.ts';
import { addUsage, type Usage } from './usage.ts';
import { explore, type Exploration } from './explore.ts';
import { accessProbe } from './access.ts';
import { inspectUI } from './ui/inspect.ts';
import { readPages, type PagesRead } from './pages/read.ts';
import type { UIReport } from './ui/types.ts';
import { engineInbox } from './inbox.ts';
import { EXIT, exitCodeFor } from './verdict.ts';
import { callModel, fromEnvironment, type Complete, type ModelConfig } from './model.ts';
import { PromptGuard } from './promptguard.ts';
import { cassetteFromEnvironment } from './cassette.ts';
import { emit } from './emit.ts';
import { finish, hideSecrets, quiet, type Finished, type Known } from './finish.ts';
import { nullSink, socketSink, type LiveSink } from './live.ts';
import { assertAvailable, type Surface } from './drivers/driver.ts';
import { runTerminal } from './drivers/terminal.ts';
import { runTestMenu } from './drivers/test-menu.ts';
import { runDesktop } from './drivers/desktop.ts';
import { blockedMobile, runMobile, type MobilePlatform } from './drivers/mobile.ts';
import { iosPlatform, listSimulators, prepareSimulator, iosTargetFor } from './drivers/ios.ts';
import {
  avds, devices, disposableAndroidPlatform, emulatorSerial, prepareAndroid, toolsPresent,
} from './drivers/android.ts';
import { gateAnswer, useGate } from './gate.ts';
import { openAsOthers, type OthersReport } from './others.ts';
import { parseJobDocument, type JobDocument, type MobileDoc } from './jobdoc.ts';

const exec = promisify(execFile);

// Register a surface only when its driver enforces every opening choice.
// Terminal workflows are dispatched separately, even in mixed jobs.
const supportedControlAlternatives = new Set<Surface>(['desktop', 'web', 'android']);


/** Where an Appium server listens unless a job says otherwise. The port is
 *  Appium's own default, so a server started with no arguments is found. */
const DEFAULT_APPIUM_SERVER = 'http://127.0.0.1:4723';

/** mobilePlatformFor prepares the device and returns the platform the shared
 *  mobile loop drives.
 *
 *  Preparation happens HERE rather than inside the loop because it is per run
 *  rather than per workflow: booting a simulator and installing an app is slow
 *  and shared, and doing it once keeps it out of every workflow's time budget.
 *
 *  A missing tool returns instructions for the blocked workflows. Invalid
 *  jobs and errors during boot or installation still throw.
 */
async function mobilePlatformFor(
  surface: 'ios' | 'android', doc: MobileDoc | undefined, baseURL?: string, alternatives = false,
): Promise<MobilePlatform | string> {
  if (!doc?.id) {
    throw new Error(
      `a ${surface} run needs a mobile.id naming the ` +
      `${surface === 'ios' ? 'bundle identifier' : 'package name'} of the application to drive`,
    );
  }

  if (surface === 'ios') {
    try {
      await exec('xcrun', ['--find', 'simctl']);
    } catch {
      return 'Install Xcode on a Mac and select it so xcrun can find simctl.';
    }
    const udid = doc.device ?? (await listSimulators())[0]?.udid;
    if (!udid) {
      throw new Error(
        'no iOS simulator is available on this machine. Install one with Xcode, or name a ' +
        'device with mobile.device. "xcrun simctl list devices available" lists them.',
      );
    }
    // Where the environment is travels in the target, for an application that
    // talks to one. The terminal and desktop branches send the same address.
    const target = iosTargetFor(udid, doc, baseURL);
    await prepareSimulator(target);
    return iosPlatform(target);
  }

  // Whether the SDK is here at all, asked before anything is driven, so a
  // missing toolchain is reported as a missing toolchain rather than as a
  // device that would not answer.
  if (!await toolsPresent()) {
    return 'Install Android SDK platform-tools and set ANDROID_HOME to the SDK folder.';
  }

  const prepare = async (device: { serial: string } | { avd: string }): Promise<MobilePlatform | string> => {
    if (!alternatives) return prepareAndroid(doc, device, baseURL);
    try {
      return await disposableAndroidPlatform({
        ...device, appPackage: doc.id,
        ...(doc.activity ? { appActivity: doc.activity } : {}),
        ...(doc.app ? { app: doc.app } : {}),
      }, baseURL);
    } catch {
      return 'Android choices need a matching test APK and a clean emulator without the app installed.';
    }
  };

  const serial = emulatorSerial(await devices(), doc.device);
  if (!serial) {
    // Nothing attached, so boot one. Named by the job, or the only one
    // installed: a machine with a single emulator image does not need to be
    // told which to use, and a machine with several cannot be guessed at.
    let available: readonly string[];
    try {
      available = await avds();
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== 'ENOENT') throw err;
      return 'Install the Android Emulator in the SDK or start a test emulator.';
    }
    const avd = doc.avd ?? (available.length === 1 ? available[0] : undefined);
    if (!avd) {
      throw new Error(
        'no Android emulator is running' +
        (available.length === 0
          ? ', and this machine has no emulator images to boot. Create one with avdmanager.'
          : `, and this machine has several images to choose from (${available.join(', ')}). ` +
            'Start the emulator you want to use.'),
      );
    }
    return prepare({ avd });
  }
  return prepare({ serial });
}

/** The document the engine reads back. */
interface ResultDocument {
  readonly verifiedCopies?: number;
  readonly observedBrowser?: readonly string[];
  readonly pathEvents?: readonly string[];
  /** Finished, so that a driver whose results were not cleaned does not compile. */
  readonly results: readonly Finished[];
  readonly explorations: readonly Exploration[];
  /** ui is the inspection of the interface, absent when none was asked for. Its
   *  verdict is never in the counts or the exit code: the engine's policy says
   *  what a finding does to a merge. */
  readonly ui?: UIReport;
  /** pages is what the pages of this copy say, when the engine compares two copies. */
  readonly pages?: PagesRead;
  readonly passed: number;
  readonly failed: number;
  readonly flaky: number;
  readonly blocked: number;
  readonly unverified: number;
  /** What this run's model calls cost, summed across every workflow result.
   *  Omitted when no result carried usage: a run with no model calls has no
   *  usage field, not a free run. */
  readonly usage?: Usage;
  /** gate says that every browser of this run used the engine's gate, and what each
   *  session was refused. Absent when the engine sent none. */
  readonly gate?: ReturnType<typeof gateAnswer>['gate'];
  readonly others?: OthersReport;
}

async function main(): Promise<number> {
  const raw = readFileSync(0, 'utf8');
  if (!raw.trim()) {
    process.stderr.write('af-runner: expected a job document on standard input\n');
    return 2;
  }
  const menuMode = process.argv[2] === '--terminal-menu';
  const doc: JobDocument = menuMode
    ? { surface: 'terminal', base_url: '', artifacts: '.' }
    : parseJobDocument(raw);
  if ('results' in doc || 'explorations' in doc) {
    process.stderr.write('af-runner: received a saved report, not a job. Send the original job to run the checks again.\n');
    return 2;
  }
  if (doc.decisions && !doc.gate && (!doc.surface || doc.surface === 'web')) {
    process.stderr.write('Decision runs need the local network gate.\n');
    return 2;
  }
  if (doc.workflows?.some(w => w.alternativeControls !== undefined) &&
      !supportedControlAlternatives.has(doc.surface ?? 'web')) {
    process.stderr.write('This driver does not support alternative_controls. No tasks started.\n');
    return 2;
  }
  return withChoiceService(doc, () => runJob(doc, menuMode ? raw : undefined));
}

async function runJob(doc: JobDocument, menuInput?: string): Promise<number> {
  useGate(doc.gate);
  mkdirSync(doc.artifacts, { recursive: true });

  // The live channel, if the engine gave us a socket to reach a watcher on.
  // Best effort throughout: a socket that will not connect degrades to the
  // no-op sink and the run is exactly what it would have been.
  const known: Known = {
    secrets: doc.secrets ?? [],
    short: doc.short_secrets ?? [],
    personal: (doc.personas ?? []).flatMap((p) => [p.password, p.totpSecret]).filter((v): v is string => !!v),
  };
  const hide = (text: string) => hideSecrets(text, known);
  const live: LiveSink = doc.live ? quiet(socketSink(doc.live), known) : nullSink();
  live.hello(doc.work_dir ?? doc.artifacts);

  // A cassette, if one is configured, and the model configuration that goes
  // with it. The two interact in one way worth spelling out: in replay mode
  // there does not have to be a key at all. That is the whole point. A
  // scheduled run reads answers off disk, reaches no network, and costs
  // nothing, and it must not silently become a deterministic run just because
  // nobody set ANTHROPIC_API_KEY on the schedule.
  const path = doc.decisions ? new DecisionPath(doc.decisions.expected) : undefined;
  const cassette = path ? undefined : cassetteFromEnvironment(process.env);
  let model = path ? undefined : fromEnvironment(process.env);
  if (!model && cassette?.mode === 'replay') {
    model = replayOnlyConfig(process.env);
  }

  // In replay the network is not merely unused, it is unreachable: a miss
  // throws rather than falling through to this, and this exists so that a
  // future edit which removes that guard fails loudly instead of spending.
  const answers: Complete = cassette
    ? cassette.wrap(
        cassette.mode === 'record'
          ? callModel
          : () => {
              throw new Error(
                'a replaying cassette tried to call the model, which it must never do',
              );
            },
      )
    : callModel;

  // The guard is the outermost layer and it is always there, so no prompt of
  // any driver reaches the network or a recording without passing it. The
  // drivers also tell the guard what they type before the next model call.
  const guard = new PromptGuard();
  guard.learn((doc.personas ?? []).flatMap((p) => [p.password, p.totpSecret]));
  guard.learn(doc.secrets ?? []);
  const complete = guard.wrap(answers);

  if (model && doc.workflows?.length) {
    const how = cassette
      ? `${cassette.mode === 'record' ? 'recording' : 'replaying'} ${cassette.size()} answers in ${cassette.dir}`
      : 'live';
    process.stderr.write(
      `af-runner: reading pages with ${model.provider}/${model.model}, ${how}\n`,
    );
  }

  // Normalised once, here, rather than at each of the four places these are
  // read. Three of the four were already safe and the fourth was not, which is
  // what a per-site guard buys: three correct lines and one outage.
  const workflows = doc.workflows ?? [];
  const personas = doc.personas ?? [];

  const job: Job = {
    ...(path ? { path } : {}),
    ...(path && process.env.AF_DECISION_LINKS !== undefined ? {
      advice: {
        approvals: process.env.AF_DECISION_LINKS,
        model: doc.decisions?.expected === undefined && !process.env.AF_MODEL_CASSETTE
          ? fromEnvironment(process.env) : undefined,
      },
    } : {}),
    baseURL: doc.base_url,
    artifacts: doc.artifacts,
    workflows,
    personas,
    ...(doc.attempts === undefined ? {} : { attempts: doc.attempts }),
    ...(doc.concurrency === undefined ? {} : { concurrency: doc.concurrency }),
    // Read from this process's environment rather than sent in the job, so a
    // key never passes through a file the engine wrote or a document anybody
    // logged.
    ...(model ? { model } : {}),
    complete, hide,
    learned: (values) => guard.learn(values),
    ...(doc.diversity ? { diversity: doc.diversity } : {}),
    live,
    ...(doc.headless === undefined ? {} : { headless: doc.headless }),
    ...(doc.af
      ? { inbox: engineInbox(doc.af, doc, (file, args, options) => exec(file, [...args], options)) }
      : {}),
  };

  // Tolerant about both lists, because this is a boundary and one bad or
  // absent field must not take out the whole run. It used to read
  // doc.workflows.length directly, and the engine sends null for that field on
  // every exploration, so af explore died here with a TypeError before it
  // reached the goals it was given. A caller that sends no workflows means no
  // workflows, which is a legal document and not a fault.
  // Which surface this run drives, meaning WHAT IS OPENED. Web is the default;
  // the engine sends `terminal` when the manifest's terminal workflows are all
  // there is to run, and `ios` or `android` when the workflows drive an
  // application on a device. In each of the three non web cases no browser is
  // started, no goal is explored and no access object is probed, because none
  // of the three means anything without a page. Desktop is declared and not
  // built, and a run that asks for it is refused here rather than returning an
  // empty, misleadingly green result.
  const surface: Surface = doc.surface ?? 'web';
  const menu = menuInput === undefined ? undefined : await runTestMenu(menuInput);
  let results: WorkflowResult[] = menu?.results ?? [];
  let missingTools = false;
  let explorations: Exploration[] = [];
  let ui: UIReport | undefined;
  let pages: PagesRead | undefined;
  let others: OthersReport | undefined;
  // Whether anything in this file actually DRIVES this surface.
  //
  // Tracked rather than assumed, and this variable is the whole reason the
  // desktop surface did not ship as a silent green nothing. assertAvailable
  // was the only thing failing a run that named an unbuilt surface. The day a
  // driver becomes available that line stops throwing, and if nothing takes
  // its place `results` stays the empty array it is initialised to and the run
  // exits zero having driven nothing: a loud, correct refusal converted into a
  // quiet pass. web and terminal are driven below, so they start true; every
  // other surface has to say it was driven, and the check after the dispatch
  // is what stops the driver registry's flag from lying about work nobody
  // does. Adding a member to Surface and marking it available, without adding
  // a branch below, now fails the run instead of passing it.
  let driven = surface === 'web' || surface === 'terminal';
  if (!driven) {
    // ios: throws NotImplementedError, which main's catch reports as the
    // runner's own failure with a clear reason.
    assertAvailable(surface);
  }
  // The terminal workflows run whenever the engine sent any, whatever the
  // surface says. The surface decides whether a BROWSER is opened, and those
  // are two different questions: a manifest with a checkout workflow and a
  // deploy command declares both, and one run has to answer for both of them.
  const terminalWorkflows = doc.terminal ?? [];
  if (terminalWorkflows.length > 0) {
    results = await runTerminal({
      ...(path ? { path } : {}),
      workflows: terminalWorkflows,
      live,
      hide: (text) => hideSecrets(text, known),
      ...(doc.work_dir ? { cwd: doc.work_dir } : {}),
      // Where the environment this run is rehearsing actually is. Without it a
      // command line tool under test would talk to whatever the developer's
      // shell points at, which is either nothing or, far worse, production.
      env: { AF_BASE_URL: doc.base_url },
    });
  }
  if (surface === 'desktop') {
    // The refusal and the dispatch are the same branch on purpose: there is no
    // state in which the registry says desktop is available and nothing runs.
    if (!doc.desktop) {
      throw new Error(
        'this run asks for the desktop surface and names no application to drive. ' +
        'Send a `desktop` block saying which application: an Electron binary and its ' +
        'arguments, or a macOS application by name. There is no default the way there ' +
        'is a default base_url.',
      );
    }
    // Accumulated rather than assigned, exactly as the web branch below does
    // it, so a manifest that declares both desktop workflows and a deploy
    // command keeps both sets of results instead of the later one erasing the
    // earlier.
    results = [...results, ...await runDesktop({
      ...(path ? { path } : {}),
      app: doc.desktop,
      // Where the environment is, for an application that talks to one. The
      // terminal branch above sends the same address for the same reason.
      baseURL: doc.base_url,
      workflows,
      live,
      ...(doc.attempts === undefined ? {} : { attempts: doc.attempts }),
      ...(model ? { model } : {}),
      complete, hide,
      learned: (values) => guard.learn(values),
    })];
    driven = true;
  }
  if (surface === 'ios' || surface === 'android') {
    // The refusal and the dispatch are the same branch, for the reason the
    // desktop one gives just above: there is no state in which the registry
    // says a mobile surface is available and nothing runs.
    //
    // Refused BEFORE a device is touched, because mobilePlatformFor boots a
    // simulator and installs an application, and spending a minute of
    // somebody's machine on a run that is about to be refused is its own small
    // failure. runMobile refuses an empty run too, which is the guarantee
    // every other caller gets.
    if (workflows.length === 0) {
      throw new Error(
        `the ${surface} surface was given no workflows to drive, so there is nothing to judge. ` +
        `A run that drives nothing is refused rather than reported as passing, because zero ` +
        `failures out of zero workflows is not evidence about the application.`,
      );
    }
    // Accumulated rather than assigned, the same way the desktop branch does
    // it, so a run that also declared a deploy command keeps both sets of
    // results instead of the later one erasing the earlier.
    const alternatives = workflows.some(w => w.alternativeControls !== undefined);
    const platform = alternatives && doc.choiceService !== 'none' && doc.choiceService !== 'local-v1'
      ? 'Mobile choices require a verified service selection.'
      : await mobilePlatformFor(surface, doc.mobile, doc.base_url, alternatives);
    if (typeof platform === 'string') {
      missingTools = true;
      process.stderr.write(`af-runner: ${platform}\n`);
      for (const workflow of workflows) {
        live.agent({ id: workflow.name, workflow: workflow.name, surface }, 'pending');
        path?.platform(surface, 'goal', workflow.name, 'unavailable');
        results.push(blockedMobile(surface, workflow, live, {
          cause: 'environment-incomplete', detail: platform, durationMs: 0,
        }));
      }
    } else {
      results.push(...await runMobile({
        ...(path ? { path } : {}),
        platform, workflows,
        serverURL: doc.mobile?.server ?? DEFAULT_APPIUM_SERVER,
        artifacts: doc.artifacts,
        live,
      }));
    }
    driven = true;
  }
  if (surface === 'web') {
    const offset = results.length;
    for (const result of workflows.length > 0 ? await run(job) : []) {
      const slot = result.scheduling;
      results.push(slot && offset
        ? { ...result, scheduling: { start: slot.start + offset, rank: slot.rank } }
        : result);
    }
    explorations = doc.goals?.length
      ? await explore({
          baseURL: doc.base_url,
          artifacts: doc.artifacts,
          goals: doc.goals,
          ...(path ? { path } : {}),
          personas,
          live,
          ...(job.inbox ? { inbox: job.inbox } : {}),
          ...(doc.headless === undefined ? {} : { headless: doc.headless }),
        })
      : [];
    if (doc.pages) {
      pages = await readPages({ baseURL: doc.base_url, artifacts: doc.artifacts, doc: doc.pages, personas, ...(job.inbox ? { inbox: job.inbox } : {}), ...(doc.headless === undefined ? {} : { headless: doc.headless }) });
    }
    if (doc.ui) {
      ui = await inspectUI({ baseURL: doc.base_url, artifacts: doc.artifacts, doc: doc.ui, personas, ...(job.inbox ? { inbox: job.inbox } : {}), ...(doc.headless === undefined ? {} : { headless: doc.headless }) });
    }
    // The access-probe pass runs when the engine declared access fixtures,
    // independent of goals: it reaches each declared object as every persona so
    // the authenticated authorization differential has observations to assess.
    // Its result rides the same explorations channel, carrying observations
    // rather than a goal's findings.
    if (doc.accessProbes?.length) {
      explorations = [
        ...explorations,
        await accessProbe({
          baseURL: doc.base_url,
          artifacts: doc.artifacts,
          objects: doc.accessProbes,
          personas,
          ...(job.inbox ? { inbox: job.inbox } : {}),
          ...(doc.headless === undefined ? {} : { headless: doc.headless }),
        }),
      ];
    }
    if (doc.others) {
      others = await openAsOthers({
        baseURL: doc.base_url, artifacts: doc.artifacts, personas, doc: doc.others,
        ...(job.inbox ? { inbox: job.inbox } : {}),
        ...(doc.headless === undefined ? {} : { headless: doc.headless }),
      });
    }
  }


  if (cassette) {
    process.stderr.write(
      `af-runner: cassette ${cassette.mode}: ${cassette.read} replayed, ${cassette.written} recorded\n`,
    );
  }
  const counted = { passed: 0, failed: 0, flaky: 0, blocked: 0, unverified: 0 };
  for (const verdict of [
    ...results.map((r) => r.outcome.verdict),
    ...explorations.map((e) => e.outcome.verdict),
  ]) {
    switch (verdict) {
      case 'pass': counted.passed++; break;
      case 'fail': counted.failed++; break;
      case 'flaky': counted.flaky++; break;
      case 'blocked': counted.blocked++; break;
      case 'unverified': counted.unverified++; break;
    }
  }
  // The usage every workflow result reported, summed across the whole run.
  // addUsage skips undefined, so workflows that never called the model
  // contribute nothing, and when nothing called the model the field is
  // omitted altogether rather than shipped as zero.
  let totalUsage: Usage | undefined;
  for (const result of results) {
    totalUsage = addUsage(totalUsage, result.usage);
  }
  // The driver registry said this surface was available and nothing above
  // drove it. That combination is the exact defect the surface abstraction
  // exists to prevent, and it is INVISIBLE without this line: the run would
  // emit an empty result list, count zero of everything, exit zero, and read
  // as a clean rehearsal that tested the change against nothing at all.
  // Refused here rather than reported, because a verdict nobody produced is
  // worse than a run that failed.
  if (!driven) {
    throw new Error(
      `the ${surface} surface is marked available in the driver registry and nothing in ` +
      `main.ts drives it. An available driver with no call site returns an empty result ` +
      `and exits zero, which reads as a clean run that tested nothing. Add the dispatch ` +
      `beside the others above, or mark the surface unavailable until it has one.`,
    );
  }

  // The run is over. Tell any watcher the final tally and drain the socket
  // before the process exits, so the last frames and the done event make it
  // out rather than being lost with the connection.
  live.done(counted);
  await live.close();

  const copies = verifiedCopies();
  const out: ResultDocument = { ...(copies ? { verifiedCopies: copies } : {}), ...(path ? { pathEvents: path.events, observedBrowser: path.observed } : {}), results: results.map((r) => finish(r, known)), explorations, ...(ui ? { ui } : {}), ...(pages ? { pages } : {}), ...(others ? { others } : {}), ...counted, ...(totalUsage ? { usage: totalUsage } : {}), ...gateAnswer() };
  // Awaited, not fired and forgotten: the document must reach the operating
  // system before this function returns, because its caller exits the process
  // the moment it does, and process.exit truncates a document still draining.
  await emit(menu ? { ...out, replay: menu.replay } : out);
  if (missingTools) return EXIT.failure;
  return exitCodeFor([
    ...results.map((r) => r.outcome),
    ...explorations.map((e) => e.outcome),
  ]);
}

/** The model to replay as, when there is no key to read one from.
 *
 * A replaying run never sends a request, so the key is not merely unused, it
 * is not needed. The provider and the model name still are: they are part of
 * the key a recording is filed under, so replaying as the wrong model finds
 * nothing rather than finding the wrong thing.
 */
function replayOnlyConfig(env: Record<string, string | undefined>): ModelConfig {
  const provider = env.AF_MODEL_PROVIDER === 'openai' ? 'openai' : 'anthropic';
  return {
    provider,
    // Deliberately empty. Nothing reads it in replay, and a placeholder that
    // looked like a key would be the kind of string that ends up in a log.
    apiKey: '',
    model: env.AF_MODEL ?? (provider === 'anthropic' ? 'claude-sonnet-5' : 'gpt-4.1'),
  };
}

main().then(
  (code) => process.exit(code),
  (err: unknown) => {
    // A crash here is the runner's own, and it says so. The engine reports it
    // as blocked rather than as a failing test, because a runner that could
    // not start is not evidence about the application.
    process.stderr.write(
      `af-runner: ${err instanceof Error ? (err.stack ?? err.message) : String(err)}\n`,
    );
    process.exit(1);
  },
);
