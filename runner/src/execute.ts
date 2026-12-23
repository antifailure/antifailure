// Running a workflow is a loop: look at the page, decide one thing, do it,
// look again. It stops when the expectations are met, when the planner has
// nothing left to try, or when it has taken more steps than any real workflow
// takes.
//
// Every way it can stop maps to a cause, and the causes are what keep a runner
// problem from reading as an application failure.

import { availableParallelism } from 'node:os';
import { BrowserHost, Session, clipReported } from './browser.ts';
import { CannotUse, cannotUse, excused, needs, spoken, type Barrier } from './barriers.ts';
import { sameHouse } from './ui/inspect.ts';
import { answerDialog, columnsNamed, mayAccept } from './asked.ts';
import { acceptSaid, sampleFile, type Sample } from './samples.ts';
import type { WorkingPage } from './hands.ts';
import { signIn, credentialsOf, type Persona, type Page } from './login.ts';
import type { InboxSource } from './inbox.ts';
import {
  DeterministicPlanner, answerFor, failureSentence, freshIdentity, identityValueFor, judgeAll, notFound, observed, unmatchable,
  type Action, type Identity, type Planner, type Snapshot, type Workflow,
} from './workflow.ts';
import { Observation, reduceURL, scrubReported, type ObservedRequest } from './observe.ts';
import type { Observed } from './observe.ts';
import { classify, type Attempt, type Cause, type Outcome } from './verdict.ts';
import { ModelPlanner } from './model.ts';
import { UsageMeter, type Usage } from './usage.ts';
import { agentsFor, traits, type Assignment, type ResolvedDiversity } from './personality.ts';
import { nullSink, type LiveSink } from './live.ts';
import { concurrencyFor, schedule, type Task } from './pool.ts';

/** The part of a browser session one attempt uses. Everything a run needs from
 *  Session and nothing more, so a test can hand in a fake browser that has these
 *  four members and nothing else. */
export type SessionLike = Pick<Session, 'snapshot' | 'close' | 'reached' | 'markSignedIn'>
  & Partial<Pick<Session, 'workThrough' | 'uncover' | 'goBack' | 'scrubWith'>>
  & { page(): Page & Partial<WorkingPage> };

/** Everything one run needs. */
export interface Job {
  readonly baseURL: string;
  readonly artifacts: string;
  readonly workflows: readonly Workflow[];
  readonly personas: readonly Persona[];
  readonly inbox?: InboxSource;
  readonly planner?: Planner;
  /** model, when set, lets a model read the page and decide. The key is the
   *  user's: nothing here ships one and the engine never stores one. */
  readonly model?: import('./model.ts').ModelConfig;
  /** complete overrides how a model is asked. Set by a cassette, so a run can
   *  replay recorded answers and reach no network at all. */
  readonly complete?: import('./model.ts').Complete;
  /** learned is told every value a sign in mints and every password an attempt
   *  makes up, so whatever sends a page to a model can keep them back. */
  readonly learned?: (secrets: readonly string[]) => void;
  /** attempts is how many times a workflow is retried before being called
   *  flaky or failed. Two is the useful number: one retry distinguishes a
   *  genuine failure from a fluke, and more just makes a slow suite slower. */
  readonly attempts?: number;
  /** allowsOutside says whether the egress rules allow an address that is not the
   *  application's. Only what they allow is typed into. Absent, nothing outside is. */
  readonly allowsOutside?: (url: string) => boolean;
  readonly headless?: boolean;
  readonly stepTimeoutMs?: number;
  /** diversity is the resolved per-agent personality plan from the engine.
   *  Absent means one neutral agent per workflow, today's behavior. */
  readonly diversity?: ResolvedDiversity;
  /** live, when set, streams agent state, steps, and frames to a watcher while
   *  the run is going. Defaults to a no-op sink, so a run nobody is watching is
   *  byte for byte the run it was before this existed. */
  readonly live?: LiveSink;
  /** concurrency is how many `independent: true` workflows may run at once.
   *  Absent means AF_CONCURRENCY, then the smaller of four and the CPU count.
   *  See pool.ts for what a value that is not a positive whole number does. */
  readonly concurrency?: number;
  /** open starts one attempt's browser session. Session.open by default. A test
   *  passes a fake here, so no browser is needed to prove what the runner
   *  reports. Per job rather than module level, so two jobs in one process
   *  cannot change each other's browser. */
  readonly open?: (options: Parameters<typeof Session.open>[0]) => Promise<SessionLike>;
}

/** What one workflow produced. */
export interface WorkflowResult {
  readonly workflow: string;
  /** personality is the id of the personality that drove this run, absent for
   *  a neutral run. Present so a report shows which behavioral lens produced a
   *  verdict when several agents drive one workflow. */
  readonly personality?: string;
  readonly outcome: Outcome;
  readonly steps: readonly string[];
  readonly evidence: {
    readonly video?: string;
    readonly trace?: string;
    readonly screenshot?: string;
    readonly console: readonly string[];
    readonly failed: readonly string[];
  };
  readonly durationMs: number;
  /** When this workflow ran, as RFC 3339 in UTC.
   *
   *  Here so the engine can attribute an outbound request to the workflow
   *  that caused it. The runner drives a browser and never sees the calls the
   *  APPLICATION makes, so it cannot know that a workflow touched a response
   *  a model invented; the proxy knows, and the only thing that connects the
   *  two is a window. durationMs alone could not: it says how long, not when,
   *  and the engine's clock is not this process's. */
  readonly startedAt: string;
  readonly finishedAt: string;
  /** What this workflow's model calls cost, summed across every attempt.
   *  Absent when the workflow never called the model: no usage field is not
   *  a free call, it is no call at all. */
  readonly usage?: Usage;
  /** The document URLs the page stood on across every attempt, with every
   *  value the run typed removed, in first seen order. Absent when nothing was
   *  observed, which reads as no observation rather than an empty page. */
  readonly visited?: string[];
  /** The requests the application received across every attempt, by method and
   *  path, with every typed value removed. Absent when nothing was observed. */
  readonly requests?: ObservedRequest[];
}

const MAX_STEPS = 40;

/** The agent a workflow shows up as in a live view. Its id is unique within a
 *  run so a watcher can follow or switch to it: a diversity plan drives the
 *  same workflow once per personality, and those are different agents, so the
 *  personality's own index distinguishes them and its name labels the pane. */
function agentFor(job: Job, workflow: Workflow, assignment?: Assignment) {
  const persona = workflow.personas?.[0] ?? workflow.persona
    ?? job.personas[0]?.name;
  const id = assignment ? `${workflow.name}#${assignment.agentIndex}` : workflow.name;
  // The personality is its own field rather than parenthesised onto the
  // workflow name. A watcher heads each pane with it, and a name that has to be
  // parsed back out of another field is a name a view cannot lay out: the
  // workflow and the personality want different widths, different emphasis and,
  // when the pane is narrow, different survival.
  return {
    id,
    workflow: workflow.name,
    surface: 'web' as const,
    ...(persona ? { persona } : {}),
    ...(assignment
      ? { personality: assignment.personality.name, traits: traits(assignment.profile) }
      : {}),
  };
}

/** run drives every workflow and returns a result for each.
 *
 * When a diversity plan is present a workflow is driven once per assigned
 * personality, each its own result labelled with the personality, so behavior
 * coverage is visible. With no plan the inner list is a single neutral run,
 * which is exactly the one result per workflow this produced before.
 *
 * Workflows the manifest marks independent run through the pool, and the rest
 * keep their declared order. Results come back in the order they were declared,
 * whatever order they finished in.
 *
 * Concurrency is safe because nothing a run touches is shared between runs. The
 * list below is what was checked before this was allowed to overlap:
 *  - module level state in runner/src: the only mutable binding was the session
 *    opener, now a field of Job. Every other module level value is a constant,
 *    a frozen table, or a regular expression used only with test or replace,
 *    which carry no position between calls.
 *  - per workflow state: attempts, steps, evidence, the usage meter and the
 *    observation are created inside runOne, once per workflow and assignment.
 *  - the browser: each attempt opens its own session through job.open, so no
 *    cookie, page or download is reachable from another workflow.
 *  - the inbox: a sign-in code is found by the persona's address, so two
 *    workflows that sign in as the same persona must not overlap. The pool
 *    holds a lock per persona name and address for this.
 *  - artifacts: the file names carry the workflow, the assignment and the
 *    attempt, so no two runs write the same screenshot or trace.
 *  - the model cassette: concurrent identical prompts share one answer in
 *    flight, see cassette.ts.
 * Anything added later that keeps per run state at module level must be listed
 * here, or it will be shared between workflows that now run at the same time.
 */
export async function run(job: Job): Promise<WorkflowResult[]> {
  const sink = job.live ?? nullSink();
  // The whole cast is announced up front, each pending, so a watcher sees every
  // agent that is going to run and can switch to one before it starts rather
  // than watching them appear one at a time.
  for (const workflow of job.workflows) {
    for (const assignment of agentsFor(job.diversity, workflow.name)) {
      sink.agent(agentFor(job, workflow, assignment), 'pending');
    }
  }
  // One browser for the whole run, shared by every session it opens. Each
  // attempt still gets its own context, so no state carries between attempts or
  // workflows, but the run starts one Chromium instead of one per attempt. A fake
  // opener brings its own browser, so none is started for it.
  const launchWithinMs = launchLimitFor(job.workflows);
  const host = job.open
    ? undefined
    : new BrowserHost({
      headless: job.headless ?? true,
      ...(launchWithinMs === undefined ? {} : { launchWithinMs }),
    });
  const tasks: Task<WorkflowResult>[] = [];
  for (const workflow of job.workflows) {
    for (const assignment of agentsFor(job.diversity, workflow.name)) {
      tasks.push({
        independent: workflow.independent === true,
        locks: locksFor(workflow, job.personas),
        run: () => runOne(job, workflow, assignment, host),
      });
    }
  }
  try {
    return await schedule(
      tasks,
      concurrencyFor(job.concurrency, process.env, availableParallelism()),
    );
  } finally {
    // After every workflow, and on a thrown error too, so the browser never
    // outlives the run that started it.
    await host?.close();
  }
}

/** launchLimitFor is the limit the run's one shared browser starts under.
 *
 *  The launch is shared by every workflow of the run, so no single workflow's
 *  budget can be its limit: a 50 ms budget would fail the launch for a 60 s
 *  workflow waiting on it too. The limit is the longest budget plus the grace,
 *  so the launch is bounded by the run's own time budgets and still outlasts
 *  the budget of every workflow the run is waiting for. If any workflow has no
 *  budget, nothing bounds the launch but Playwright's own limit, so none is set. */
export function launchLimitFor(workflows: readonly Workflow[]): number | undefined {
  if (workflows.length === 0) return undefined;
  let longest = 0;
  for (const workflow of workflows) {
    if (workflow.maxMs === undefined) return undefined;
    longest = Math.max(longest, workflow.maxMs);
  }
  return longest + LAUNCH_GRACE_MS;
}

/** locksFor names what a workflow holds while it runs: the name and the address
 *  of every persona it signs in as. A workflow that signs in as nobody holds
 *  nothing and never waits. */
function locksFor(workflow: Workflow, personas: readonly Persona[]): string[] {
  return sessionsFor(workflow, personas).personas
    .flatMap((persona) => [persona.name, persona.email])
    .filter((key) => key !== '')
    .map((key) => key.toLowerCase());
}

/** artifactName is the stem of a workflow's evidence files. A diversity plan
 *  drives one workflow once per personality, and those runs must not overwrite
 *  one another's screenshot and trace, so the assignment's index is part of the
 *  name. With no plan the name is the one it has always been. */
function artifactName(workflow: Workflow, assignment: Assignment | undefined, attempt: number): string {
  return assignment
    ? `${workflow.name}-a${assignment.agentIndex}-${attempt}`
    : `${workflow.name}-${attempt}`;
}

async function runOne(
  job: Job, workflow: Workflow, assignment: Assignment | undefined, host: BrowserHost | undefined,
): Promise<WorkflowResult> {
  const started = Date.now();
  const sink = job.live ?? nullSink();
  const desc = agentFor(job, workflow, assignment);
  const attempts: Attempt[] = [];
  const steps: string[] = [];
  let evidence: WorkflowResult['evidence'] = { console: [], failed: [] };
  // One meter per workflow and assignment, shared by every attempt, so the
  // usage on the result is this workflow's total across its retries.
  const meter = new UsageMeter();
  // What the workflow observed, merged across its attempts. Local to this run,
  // never module level, so workflows driven at the same time share nothing.
  const observedAll = new Observation();
  // Every attempt's secrets, kept by reference, so the report of the whole run
  // is scrubbed by everything any attempt's sign in held or minted, including
  // values minted after the attempt's own steps were written.
  const attemptSecrets: string[][] = [];

  const total = job.attempts ?? 2;
  // The time budget covers the whole workflow, retries included, because it is
  // what the manifest says this workflow may cost somebody waiting on it. A
  // retry that started after the budget was spent would be spending time the
  // manifest never granted.
  const deadline = workflow.maxMs === undefined ? undefined : started + workflow.maxMs;
  for (let attempt = 1; attempt <= total; attempt++) {
    if (deadline !== undefined && Date.now() >= deadline) break;
    const at = Date.now();
    let session: SessionLike | undefined;
    let opening: Promise<SessionLike> | undefined;
    let interrupted = false;
    const stopOpening = new AbortController();
    const taken: string[] = [];
    // A fresh identity per attempt, so a retry of a sign up is a sign up rather
    // than a duplicate address the application rightly refuses. It is made here
    // so the observation of this attempt can redact what this attempt typed.
    const identity = freshIdentity(`${workflow.name}-${attempt}-${Date.now()}`);
    // Every credential the workflow signs in with, and every one-time value its
    // sign in mints, so no address this attempt reports can carry one. The
    // minted values are pushed in as the sign in produces them. The identity's
    // own values are added by the observation.
    const secrets = secretsFor(workflow, job.personas);
    attemptSecrets.push(secrets);
    job.learned?.([identity.password]);
    const observed = new Observation(identity, secrets);
    // Whether the sign in has ended in this attempt. Set by attemptOnce; until it
    // is, nothing the session reached is reported.
    const marks: SignInMarks = {};
    try {
      const attemptRun = (async () => {
        sink.agent(desc, 'connecting');
        const open = job.open ?? Session.open;
        opening = open({
          artifacts: job.artifacts,
          ...(deadline === undefined
            ? {}
            : { launchWithinMs: deadline - Date.now() + LAUNCH_GRACE_MS, stop: stopOpening.signal }),
          ...(job.headless === undefined ? {} : { headless: job.headless }),
          live: { sink, agent: desc.id },
          ...(host ? { host } : {}),
        });
        session = await opening;
        sink.agent(desc, 'live');
        return attemptOnce(job, workflow, session, attempt, taken, assignment, (text, url, action) =>
          sink.step(desc.id, { text, ...(url ? { url } : {}), ...(action ? { action } : {}) }), meter,
        identity, observed, secrets, marks);
      })();
      // Raced rather than checked between steps, because a check between
      // steps is not a cap: one page that never answers holds the workflow for
      // the browser's own thirty second timeout, and a sign in waiting on an
      // inbox holds it for longer. The losing attempt is left to fail when the
      // session closes under it below.
      const settled = deadline === undefined
        ? await attemptRun
        : await withinBudget(attemptRun, deadline - Date.now());
      if (settled === BUDGET_SPENT) {
        interrupted = true;
        stopOpening.abort();
        attemptRun.catch(() => undefined);
        attempts.push({
          cause: 'budget-exhausted',
          detail: budgetDetail(workflow.maxMs!, Date.now() - started, attempt, taken),
          durationMs: Date.now() - at,
        });
        steps.length = 0;
        steps.push(...taken);
        break;
      }
      const { cause, detail } = settled;
      attempts.push({ cause, detail, durationMs: Date.now() - at });
      steps.length = 0;
      steps.push(...taken);
      if (cause === 'succeeded') {
        // Closed by the finally below, not here. Closing twice returned a
        // second, emptier evidence record that overwrote the good one, so a
        // passing run came back with no screenshot and no trace.
        break;
      }
    } catch (err) {
      // Anything thrown out here is the runner's own failure: the browser did
      // not start, the page never loaded, a locator timed out. None of it is
      // evidence about the application.
      attempts.push({
        cause: err instanceof CannotUse ? 'control-not-usable' : 'runner-failure',
        detail: err instanceof Error ? err.message : String(err),
        durationMs: Date.now() - at,
      });
    } finally {
      if (session) {
        // Collected before the close, while the session still holds what it reached.
        observed.reached(marks.signedIn ? session.reached() : []);
        evidence = await session.close(artifactName(workflow, assignment, attempt), { interrupted })
          .catch(() => evidence);
      } else if (interrupted && opening) {
        // The budget ran out while the browser was still starting. The launch
        // goes on finishing after the race is over, and a browser nobody closes
        // keeps this process alive forever, so a workflow stopped at its budget
        // became a runner that never exited. Wait for the launch and close what
        // it produced.
        await opening
          .then((late) => {
            observed.reached(marks.signedIn ? late.reached() : []);
            return late.close(artifactName(workflow, assignment, attempt), { interrupted: true });
          })
          .catch(() => undefined);
      }
      observedAll.merge(observed);
    }
  }

  const outcome = classify(attempts);
  // The agent has a verdict now, so the watcher's pane can settle from live to
  // ended and show it. This is the last event an agent sends.
  sink.agent(desc, 'ended', outcome.verdict);
  const usage = meter.snapshot();
  return finaliseWorkflowResult({
    workflow,
    ...(assignment ? { personality: assignment.personality.id } : {}),
    outcome,
    steps,
    evidence,
    durationMs: Date.now() - started,
    startedAt: new Date(started).toISOString(),
    finishedAt: new Date().toISOString(),
    ...(usage ? { usage } : {}),
    observed: observedAll.snapshot(),
  }, attemptSecrets.flat());
}

interface AttemptResult {
  readonly cause: Cause;
  readonly detail: string;
  readonly taken: readonly string[];
}

/** How a step reaches a live watcher: the human sentence, and optionally the
 *  url it happened on and the kind of action it was. A no-op by default, so the
 *  loop below reads the same whether or not anybody is watching. */
type EmitStep = (text: string, url?: string, action?: string) => void;

/** SignInMarks records where one attempt's sign in ended in the session's
 *  request list, so everything before it is the sign in leg and is never
 *  reported. Unset until the sign in is over, and an unset mark reports nothing:
 *  a sign in that threw never reports the requests it made. */
interface SignInMarks {
  /** Set once the sign in has ended, with the session's reached list cleared at
   *  that moment. Nothing the session reached before it is reported. */
  signedIn?: boolean;
}

/** secretsFor lists the credentials of every persona a workflow signs in as,
 *  the values that must stay out of every address it reports. The identity the
 *  run typed is handled by the observation itself. */
function secretsFor(workflow: Pick<Workflow, 'persona' | 'personas'>, declared: readonly Persona[]): string[] {
  const { personas } = sessionsFor(workflow, declared);
  return personas.flatMap((persona) => credentialsOf(persona));
}

async function attemptOnce(
  job: Job, workflow: Workflow, session: SessionLike, attempt: number, taken: string[],
  assignment: Assignment | undefined,
  emit: EmitStep,
  meter: UsageMeter | undefined,
  identity: Identity,
  observed: Observation,
  secrets: string[],
  marks: SignInMarks,
): Promise<AttemptResult> {
  const page = session.page();
  session.scrubWith?.((text) => scrubWhole(text, [...secrets, identity.password]));
  // Every step is pushed to the transcript and streamed to a watcher in one
  // place, so the two can never drift: a step a watcher saw is a step the
  // report has, and the reverse.
  // Every step is scrubbed here, before it is kept or streamed, because a step
  // carries the address a page stood on and a sign in can mint a secret that
  // the address holds. The live address is reduced for the same reason.
  const record = (text: string, action?: string) => {
    const reported = scrubReported(text, secrets);
    taken.push(reported);
    const url = page.url();
    emit(reported, url ? reduceURL(url, secrets) : url, action);
  };

  const chosen = sessionsFor(workflow, job.personas);
  if (chosen.missing) {
    return {
      cause: 'environment-incomplete',
      detail: `This workflow runs as ${chosen.missing}, and no persona by that name is declared.`,
      taken,
    };
  }
  // Every session, in the order named, into ONE browser. A second sign-in
  // does not replace the first: each strategy sets its own cookie and the
  // browser keeps both, which is exactly the state a person in two roles is
  // in and the state a single sign-in could never reproduce.
  for (const persona of chosen.personas) {
    const login = await signIn(page, persona, {
      baseURL: job.baseURL,
      // Where this workflow was going anyway is the first place to look for
      // the form. An application that answers every protected route with its
      // sign-in screen, which is what this repository's own control plane
      // does, is signed into without guessing at a path it does not have.
      // A persona with a sign-in path of its own outranks this inside signIn.
      ...(workflow.startPath ? { signInPath: workflow.startPath } : {}),
      ...(job.inbox ? { inbox: job.inbox } : {}),
    });
    // The sign in's own values join the secrets before its detail is written,
    // because the detail can carry the address the sign in landed on.
    secrets.push(...(login.secrets ?? []));
    job.learned?.(login.secrets ?? []);
    record(`Sign in as ${persona.name}: ${scrubReported(login.detail, secrets)}`, 'signin');
    // Not observed: the page a sign in ends on can hold the link it followed,
    // and the sign in leg is not part of what the workflow did. The first page
    // opened after it is the first one reported.
    if (!login.ok) {
      session.markSignedIn();
      marks.signedIn = true;
      return {
        cause: login.blocked ? 'environment-incomplete' : 'application-error',
        detail: login.detail,
        taken,
      };
    }
  }
  session.markSignedIn();
  marks.signedIn = true;

  await page.goto(join(job.baseURL, workflow.startPath ?? '/'));
  observed.visit(page.url());
  record(`Open ${join(job.baseURL, workflow.startPath ?? '/')}`, 'goto');

  const deterministic = new DeterministicPlanner(identity);
  // A model reads the page when a key is available, and the deterministic
  // planner is its fallback rather than its replacement: a model that is
  // unreachable mid run should not end the workflow, and the shapes every
  // application shares do not need one.
  // A personality reaches the model planner as a prompt preamble; the
  // deterministic fallback stays neutral, which is honest, because without a
  // model key there is nothing a behavioral lens could act on. So a
  // personality with no key runs exactly as a neutral run does today.
  const planner: Planner = job.planner
    ?? (job.model
      ? new ModelPlanner(job.model, job.complete, deterministic, assignment, meter)
      : deterministic);

  const house = sameHouse(job.baseURL);
  const ours = (url: string) => { try { return house(new URL(url)); } catch { return false; } };
  session.workThrough?.({
    ask: async (question) => {
      const reply = await planner.answer?.(workflow, question);
      // A model says how to answer, and never yes to something the task does not say.
      return reply && (!reply.accept || mayAccept(workflow.description, question.message)) ? reply
        : answerDialog(workflow.description, question, workflow.answers, identity);
    },
    note: (step) => record(step, 'page'),
    person: () => [...secrets, identity.email, identity.password, identity.phone],
    own: (url) => ours(url),
    allowed: (url) => job.allowsOutside?.(url) ?? false,
  });

  // A file whose columns only the application knows. A run that ends without what was
  // expected after one of these says nothing about the application.
  let guessed: { readonly what: string; readonly at: number } | undefined;
  // What the workflow saw in a tab it came back from, for when nothing more happens.
  let left: { readonly snapshot: Snapshot; readonly why: string; readonly at: number } | undefined;
  // The error the page showed when the last step began. One that was there already is not
  // the page's answer to that step.
  let before: string | undefined;
  const history: Action[] = [];
  const limit = workflow.maxSteps ?? MAX_STEPS;
  for (let step = 0; step < limit; step++) {
    const snapshot = await session.snapshot();
    observed.visit(snapshot.url);
    const action = await planner.next(workflow, snapshot, history);
    if (action.kind === 'stuck' && (snapshot.status ?? 200) < 400 && failureSentence(snapshot.text) === undefined) {
      // Looking further is a step, however far it went, so that a page that always has
      // more ends at the budget. Going back is not: there are only as many tabs as were
      // opened by steps.
      if (await lookFurther(session, workflow, snapshot, (step) => {
        if (!taken.at(-1)?.startsWith(step)) record(step, 'page');
      })) continue;
      if (session.goBack?.()) {
        left = { snapshot, why: action.why, at: history.length };
        step--;
        continue;
      }
    }
    history.push(action);
    if (action.kind !== 'done' && action.kind !== 'stuck') before = failureSentence(snapshot.text);

    switch (action.kind) {
      case 'done':
        return finished(workflow, snapshot, action.why, taken);
      case 'stuck':
        return blameTheGuess(guessed, history, left?.at === history.length - 1
          ? finalJudgement(workflow, left.snapshot, left.why, taken, before, history)
          : finalJudgement(workflow, snapshot, action.why, taken, before, history));
      case 'fill':
        await page.fill(action.field, action.value);
        record(`Fill ${action.field.source.replace(/[\^$]/g, '')}: ${action.why}`, 'fill');
        break;
      case 'check':
        await page.check(action.field);
        record(`Choose ${action.field.source.replace(/[\^$]/g, '')}: ${action.why}`, 'check');
        break;
      case 'untick':
        await can(page.untick)(action.field);
        record(`Untick ${spoken(action.field)}: ${action.why}`, 'check');
        break;
      case 'choose':
        await can(page.choose)(action.field, action.option);
        record(`Choose ${action.option} in ${spoken(action.field)}: ${action.why}`, 'choose');
        break;
      case 'attach': {
        const field = snapshot.fields.find((f) => action.field.test(f.name));
        const [sample, guess] = fileFor(workflow, action.field, field?.accept ?? '', identity);
        await can(page.attach)(action.field, sample);
        guessed = guess === undefined ? undefined : { what: guess, at: history.length };
        record(`Attach ${sample.name} to ${spoken(action.field)}: ${action.why}`, 'attach');
        break;
      }
      case 'press':
        await can(page.press)(action.key);
        record(`Press the ${action.key} key: ${action.why}`, 'press');
        break;
      case 'hover':
        await can(page.hover)(action.control);
        record(`Point at ${spoken(action.control)}: ${action.why}`, 'hover');
        break;
      case 'click':
        await page.click(action.control);
        record(`Press ${action.control.source.replace(/[\^$]/g, '')}: ${action.why}`, 'click');
        break;
      case 'goto':
        await page.goto(action.url);
        observed.visit(page.url());
        record(`Open ${action.url}: ${action.why}`, 'goto');
        break;
    }
  }

  const snapshot = await session.snapshot();
  observed.visit(snapshot.url);
  return stepsExhausted(workflow, snapshot, limit, taken, before);
}

/** saidElsewhere names a frame of another site that shows what the application does not.
 *  That is not the application saying it. */
function saidElsewhere(workflow: Workflow, snapshot: Snapshot): string {
  const where = snapshot.elsewhere?.find((e) => judgeAll(workflow.expect, e.text) === 'met');
  return where === undefined ? '' : ` Only the frame "${where.frame}" of another site shows it.`;
}

/** finished is the verdict when the planner says the workflow is done. With nothing
 *  expected there is nothing that could show it, so that is never a pass. */
export function finished(
  workflow: Workflow, snapshot: Snapshot, why: string, taken: readonly string[],
): AttemptResult {
  return workflow.expect.length === 0 ? finalJudgement(workflow, snapshot, why, taken) : { cause: 'succeeded', detail: why, taken };
}

/** lookFurther points at menus and scrolls until there is something new to decide about,
 *  and says whether there was. A model is paid for each decision, so a long list is
 *  walked a few screens at a time unless one shows what the task or its end names. */
async function lookFurther(
  session: SessionLike, workflow: Workflow, before: Snapshot, note: (step: string) => void,
): Promise<boolean> {
  const names = wordsAfterVerbs(workflow.description);
  const wanted = new Set(names.map((n) => n.toLowerCase()));
  for (let n = 0; n < 5; n++) {
    const did = await session.uncover?.(names);
    if (did === undefined) return n > 0;
    note(did);
    const now = await session.snapshot();
    if (now.fields.length !== before.fields.length || judgeAll(workflow.expect, now.text) === 'met'
      || now.controls.some((c) => !before.controls.includes(c) && wanted.has(c.toLowerCase()))) return true;
  }
  return true;
}

/** can says that a page has a method, for a surface or a fake that lacks it. */
function can<T>(method: T | undefined): T {
  if (method === undefined) throw new Error('This page has no way to do that.');
  return method;
}

/** fileFor makes the file an upload field accepts. What is in it comes from the
 *  workflow's own answer, or from the columns its description names. The second value is
 *  what the runner had to guess, when the application may refuse the file for it. */
function fileFor(workflow: Workflow, field: RegExp, said: string, identity: Identity): readonly [Sample, string | undefined] {
  const name = spoken(field);
  const accept = said.trim() || acceptSaid(`${name} ${workflow.description}`);
  const columns = columnsNamed(workflow.description);
  const content = answerFor(workflow, name) ?? (columns.length === 0 ? undefined
    : `${columns.join(',')}\n${columns.map((c) => identityValueFor(c, identity) ?? 'Antifailure sample').join(',')}\n`);
  const sample = sampleFile(accept, content);
  if (!sample) throw new CannotUse(`the file upload "${name}", which only takes ${accept}`);
  if (accept === '' && content === undefined) return [sample, `the file upload "${name}", because it does not say what kind of file it takes`];
  return [sample, sample.generic ? undefined
    : `the file upload "${name}", because it does not know what ${sample.name} has to contain`];
}

/** blameTheGuess keeps a refused import from counting against the application when the
 *  runner made up what was in the file. Only until the file was sent: a workflow that went
 *  on after that was not stopped by it. */
function blameTheGuess(
  guessed: { readonly what: string; readonly at: number } | undefined, history: readonly Action[], judged: AttemptResult,
): AttemptResult {
  if (guessed === undefined || !['expectation-not-met', 'page-unreadable'].includes(judged.cause)) return judged;
  const since = new Set(history.slice(guessed.at).flatMap((a) => (a.kind === 'click' ? [a.control.source] : [])));
  if (since.size > 1) return judged;
  return {
    ...judged, cause: 'control-not-usable',
    detail: `${cannotUse([guessed.what])} Name the kind of file or its columns in the description, as in "a CSV with the columns email and name". ${judged.detail}`,
  };
}

/** wordsAfterVerbs is each run of words a task could mean as the name of a control:
 *  "Under More, press Archive project" gives "Archive" and "Archive project". */
function wordsAfterVerbs(task: string): string[] {
  const found: string[] = [...task.matchAll(/"([^"]+)"/g)].map((m) => m[1]!);
  for (const m of task.matchAll(/\b(?:press|open|click|choose|select|pick|use|under|then|and)\s+((?:[^\s.,;!?]+\s*){1,4})/gi)) {
    const words = m[1]!.trim().split(/\s+/);
    for (let n = words.length; n > 0; n--) found.push(words.slice(0, n).join(' '));
  }
  return found;
}

/** unusable names what the page has for this workflow and no program can use. None of them
 *  outranks an error the page shows. */
function unusable(snapshot: Snapshot, history: readonly Action[]): Barrier[] {
  const found: string[] = [];
  if (snapshot.unread) found.push('the rest of a list that kept growing as it was scrolled');
  if (snapshot.stranger !== undefined) found.push(snapshot.stranger);
  if (snapshot.unnamedRequired) found.push('a required field that has no name');
  for (const name of snapshot.drawn ?? []) found.push(`the drawing ${name ? `"${name}" ` : ''}on a canvas, which has no control to press`);
  // A page whose buttons were pressed and did nothing has failed. A page with nothing
  // to press but a button without a name was never tried.
  if (snapshot.unnamed > 0 && !history.some((a) => a.kind === 'click')) {
    found.push(snapshot.unnamed === 1 ? 'a control that has no name' : `${snapshot.unnamed} controls that have no name`);
  }
  return found.map((what) => ({ what, asked: false }));
}

/** stepsExhausted is the verdict when a workflow has used every step.
 *
 * The page it reached is still judged, because a workflow whose page shows
 * everything it expected did reach it, and that is a pass however many steps
 * it took. A page that answered with an HTTP error is still the application
 * failing. Anything else is the budget running out before a verdict, which is
 * blocked with the budget named: reporting it as an unmet expectation made a
 * workflow that simply ran out of steps read as a failure of the change. */
export function stepsExhausted(
  workflow: Workflow, snapshot: Snapshot, limit: number, taken: readonly string[],
  before?: string,
): AttemptResult {
  const why = `Stopped at its budget of ${limit} ${limit === 1 ? 'step' : 'steps'}: ` +
    'the page it reached does not show what was expected.';
  const judged = finalJudgement(workflow, snapshot, why, taken, before);
  if (judged.cause === 'succeeded' || judged.cause === 'application-error' || judged.cause === 'control-not-usable') return judged;
  return { cause: 'budget-exhausted', detail: judged.detail, taken };
}

/** LAUNCH_GRACE_MS is how long past the time budget a browser may go on
 *  starting.
 *
 *  The launch limit and the budget are two timers, and with no gap between
 *  them the launch could reject first. The attempt then read as the runner's
 *  own failure rather than a spent budget, measured once in six on a 50 ms
 *  budget. The budget's timer has to settle the race, so the launch limit sits
 *  after it. A quarter second is long against Windows' coarse timers and short
 *  against what the budget used to overrun by. */
const LAUNCH_GRACE_MS = 250;

/** BUDGET_SPENT is what withinBudget settles to when the time ran out first. */
const BUDGET_SPENT = Symbol('budget spent');

/** withinBudget settles to the work's result, or to BUDGET_SPENT when the
 *  remaining time runs out first. The timer is always cleared, so a workflow
 *  that finished in time leaves nothing holding the process open. */
export async function withinBudget<T>(
  work: Promise<T>, remainingMs: number,
): Promise<T | typeof BUDGET_SPENT> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const spent = new Promise<typeof BUDGET_SPENT>((resolve) => {
    timer = setTimeout(() => resolve(BUDGET_SPENT), Math.max(0, remainingMs));
  });
  try {
    return await Promise.race([work, spent]);
  } finally {
    clearTimeout(timer);
  }
}

export { BUDGET_SPENT };

/** budgetDetail says which budget stopped a workflow and when.
 *
 *  The budget, how far in the workflow was, which attempt, and the last thing
 *  it did, because the next question about a workflow that ran out of time is
 *  always whether it was stuck or merely slow, and the last step answers it. */
export function budgetDetail(
  maxMs: number, elapsedMs: number, attempt: number, taken: readonly string[],
): string {
  const last = taken[taken.length - 1];
  return `Stopped at its time budget of ${duration(maxMs)}, ${duration(elapsedMs)} into the ` +
    `workflow on attempt ${attempt}, ` +
    (last ? `after: ${last}.` : 'before it took a single step.') +
    ' A workflow that runs out of time is blocked rather than judged, because an unfinished run ' +
    'is evidence about neither the change nor the application. Raise budget.duration if the ' +
    'flow is genuinely this long, or read the trace to see where it waited.';
}

/** duration renders milliseconds the way the manifest writes a budget. */
export function duration(ms: number): string {
  if (ms < 1_000) return `${Math.round(ms)}ms`;
  const seconds = ms / 1_000;
  if (seconds < 60) return `${Number.isInteger(seconds) ? seconds : seconds.toFixed(1)}s`;
  const minutes = Math.floor(seconds / 60);
  const rest = Math.round(seconds - minutes * 60);
  return rest === 0 ? `${minutes}m` : `${minutes}m${rest}s`;
}

/** sessionsFor resolves which personas a workflow signs in as, in order.
 *
 * The list form wins when it is present, because a workflow that names
 * several sessions is about holding all of them. The single form keeps its
 * old fallback to the first declared persona, which a manifest with one
 * persona and no `persona:` lines relies on. A name that matches nothing is
 * returned rather than skipped: silently signing in as fewer personas than the
 * workflow named would run the workflow in a state it was not written for and
 * report against the application whatever that state produced.
 */
export function sessionsFor(
  workflow: Pick<Workflow, 'persona' | 'personas'>,
  declared: readonly Persona[],
): { readonly personas: readonly Persona[]; readonly missing?: string } {
  const names = workflow.personas?.length ? workflow.personas : null;
  if (names) {
    const personas: Persona[] = [];
    for (const name of names) {
      const persona = declared.find((p) => p.name === name);
      if (!persona) return { personas: [], missing: name };
      personas.push(persona);
    }
    return { personas };
  }
  const persona = declared.find((p) => p.name === workflow.persona) ?? declared[0];
  if (workflow.persona && !persona) return { personas: [], missing: workflow.persona };
  return { personas: persona ? [persona] : [] };
}

/** finalJudgement decides what a run that did not obviously finish means.
 *
 * This is where the three way expectation check earns itself. A page that says
 * the opposite of what was expected is a failure; a page that says something
 * the checker cannot read is unverified, not a pass and not a fail. Guessing
 * either way would be worse than saying so.
 */
export function finalJudgement(
  workflow: Workflow, snapshot: Snapshot, why: string, taken: readonly string[],
  before?: string,
  history: readonly Action[] = [],
): AttemptResult {
  // A server error outranks the expectation check entirely, and has to be
  // decided before judgeAll ever runs. The control plane's own launch day
  // readiness review found the failure this guards against: a page erroring
  // with "relation customers does not exist" was judged only on whether its
  // words matched three different rewrites of an expectation, none of which
  // could ever match, because the page never rendered anything to match
  // against. Every one of those runs came back UNVERIFIED with a note about
  // wording, and nothing the runner already knew, the response status it had
  // right here, ever reached the report. An application that answered is not
  // an unread expectation; it is a failed one, and the reader should not have
  // to go to af logs to learn that.
  if (snapshot.status !== undefined && snapshot.status >= 400) {
    return {
      cause: 'application-error',
      detail:
        `The page at ${snapshot.url} answered HTTP ${snapshot.status} instead of rendering. ` +
        `A page that errors cannot show what ${workflow.name} expected, so this is a failure of ` +
        `the application, not an unread expectation. Read the response body or af logs for the cause.`,
      taken,
    };
  }
  const judged = judgeAll(workflow.expect, snapshot.text);
  // The runner's own limit is blocked and names the control, but only for the step that
  // met it. See barriers.ts.
  const said = [workflow.description, ...workflow.expect, ...Object.keys(workflow.answers ?? {})].join('. ');
  const page = { fields: snapshot.fields.map((f) => f.name), controls: snapshot.controls };
  const met = (snapshot.barriers ?? []).filter((b) => b.holds === undefined || needs(said, page, b.holds));
  const excuse = judged === 'met' ? undefined : excused([...met, ...unusable(snapshot, history)], failureSentence(snapshot.text), before);
  if (excuse !== undefined) return { cause: 'control-not-usable', detail: excuse, taken };
  switch (judged) {
    case 'met':
      return { cause: 'succeeded', detail: 'Every expectation is visible on the page.', taken };
    case 'unmet': {
      // Quoted, not summarised. "The page shows an error rather than what was
      // expected" was the whole of this sentence, and it is the same sentence
      // for a route that does not exist, a hostname the control plane refuses,
      // a database that is down and a card that was declined. The words on the
      // screen are the only thing that tells those apart, and they were being
      // thrown away one line before the report was written.
      //
      // And only said when it is true. `unmet` also means a quoted expectation
      // is simply absent from a healthy page, and calling that an error sent
      // the reader hunting for one that did not exist. Without a failure
      // sentence the detail names what was missing and what was there
      // instead, and leads with them, because the planner's `why` is 183
      // characters on its own and the report's cell keeps 120.
      const said = failureSentence(snapshot.text);
      const missing = notFound(workflow.expect, snapshot.text) + saidElsewhere(workflow, snapshot);
      return {
        cause: 'expectation-not-met',
        detail: said
          ? `${why} The page shows an error rather than what was expected. It says: "${said}" ${missing}`
          : `${missing} ${observed(snapshot.text, 'start')} ${why}`,
        taken,
      };
    }
    default: {
      if (workflow.expect.length === 0) {
        return {
          cause: 'page-unreadable',
          detail: 'This workflow does not say what must be true at the end, so it can neither pass nor fail. Write that under expect.',
          taken,
        };
      }
      // An expectation nothing could ever match is named, rather than left for
      // the reader to infer from an unverified row. The advice below is true
      // when the page is the hard part and actively misleading when the
      // expectation is: it sends somebody to look at a page that may be showing
      // exactly what was asked for.
      const blind = unmatchable(workflow.expect);
      const unreadable =
        `Nothing on the page contradicts what was expected, and nothing confirms it either, so ` +
        `this run proved nothing.`;
      return {
        // page-unreadable, not synthesized-response. This branch is about a
        // page nobody could read; the other name belongs to a response a
        // model invented, which the proxy knows about and the runner cannot
        // see. Wearing it here left the real case with a mapping and no
        // producer for as long as synth has existed.
        cause: 'page-unreadable',
        // AN EXPECTATION THAT COULD NEVER MATCH GOES FIRST, AND THE QUOTED
        // NAME GOES FIRST WITHIN IT.
        //
        // Two reasons, and the second is the one that decides it. The report's
        // table cell is capped at 120 characters by oneLine in the engine's
        // report package, and `why` alone is 183, so anything after it reaches
        // no one: it survives only on the `Got:` line inside a collapsed
        // details block, which is where somebody looks once they already
        // suspect something. That is the ergonomic half.
        //
        // The half that decides it is that `why` is WRONG here. It says
        // nothing on this page moves the workflow forward, about a page that
        // may be showing exactly what was asked for, so leading with it points
        // the reader at their application when the fault is in their
        // expectation. A diagnostic that is merely incomplete costs a click; a
        // diagnostic that points the wrong way costs the hour.
        //
        // The name leads the sentence rather than closing it for the same
        // reason: a sentence that leads and then truncates before naming which
        // expectation tells somebody there is a problem and not what it is,
        // which is worse than the folded version it replaces. Quoted names
        // first, mechanism second, what to do third.
        //
        // Only when there is such an expectation. One that was not met is a
        // different fact from one that could never be met, and only the second
        // earns the front of the cell.
        detail: blind.length > 0
          ? `${blind.map((e) => JSON.stringify(e)).join(', ')} could never match any page, so ` +
            `this workflow can neither pass nor fail. ` +
            `${blind.length === 1 ? 'It carries' : 'They carry'} no word this can look for. ` +
            `Quote a string to require it exactly, or write words of three letters or more. ` +
            `${why} ${unreadable}`
          : `${why} ${unreadable} Set a model key so the runner can read the page, or write an ` +
            `expectation whose words appear on it.`,
        taken,
      };
    }
  }
}

/** reproduction turns what the agent did into steps a person can follow. */
/** RawWorkflowResult is one workflow's run before its free text is finalised. */
export interface RawWorkflowResult {
  readonly workflow: Workflow;
  readonly personality?: string;
  readonly outcome: Outcome;
  readonly steps: readonly string[];
  readonly evidence: WorkflowResult['evidence'];
  readonly durationMs: number;
  readonly startedAt: string;
  readonly finishedAt: string;
  readonly usage?: Usage;
  readonly observed: Observed;
}

/** scrubWhole takes out each secret, also one whose spaces were made one, and then the
 *  beginning of one that was cut short before it came here. Only where a text ends or was
 *  cut: a password that starts with "test" must not take that word out of every line. */
function scrubWhole(text: string, known: readonly string[]): string {
  const all = [...new Set(known.flatMap((s) => [s, s.replace(/\s+/g, ' ').trim()]))].filter((s) => s !== '');
  let out = scrubReported(text, all);
  for (const s of all) {
    for (let n = s.length - 1; n >= 4; n--) {
      for (const end of ['...', '"']) out = out.replaceAll(s.slice(0, n) + end, `[redacted]${end}`);
      if (out.endsWith(s.slice(0, n))) out = `${out.slice(0, -n)}[redacted]`;
    }
  }
  return out;
}

/** finaliseWorkflowResult is the one place a workflow result's free text is
 *  scrubbed. Every string here is text a page or a sign in produced, so every
 *  field goes through the same scrub, and no field is scrubbed by one caller and
 *  missed by another. It is pure: the run's secrets come in as `known`, so a
 *  test can drive every field through it.
 *
 *  Artifact file paths are the one thing not scrubbed: the runner names them
 *  from the workflow and attempt, never from page text. */
export function finaliseWorkflowResult(raw: RawWorkflowResult, known: readonly string[]): WorkflowResult {
  const scrub = (text: string) => scrubWhole(text, known);
  // The attempts carry each attempt's own detail, which is the text the sign in
  // and the page wrote, so they are scrubbed with the outcome that holds them.
  const scrubbed: Outcome = {
    ...raw.outcome,
    detail: scrub(raw.outcome.detail),
    attempts: raw.outcome.attempts.map((a) => ({ ...a, detail: scrub(a.detail) })),
  };
  const observed = raw.observed;
  return {
    workflow: raw.workflow.name,
    ...(raw.personality !== undefined ? { personality: raw.personality } : {}),
    outcome: {
      ...scrubbed,
      reproduction: reproduction(raw.workflow, raw.steps, scrubbed).map(scrub),
    },
    steps: raw.steps.map(scrub),
    evidence: {
      ...raw.evidence,
      console: raw.evidence.console.map(scrub).map(clipReported),
      failed: raw.evidence.failed.map(scrub).map(clipReported),
    },
    durationMs: raw.durationMs,
    startedAt: raw.startedAt,
    finishedAt: raw.finishedAt,
    ...(raw.usage ? { usage: raw.usage } : {}),
    // The observer reduces these addresses already; scrubbing them again is
    // what keeps a value the sign in held out of the report if a reduction ever
    // misses it. The method is a token, not text, so it is left alone.
    ...(observed.visited ? { visited: observed.visited.map(scrub) } : {}),
    ...(observed.requests
      ? { requests: observed.requests.map((r) => ({ ...r, path: scrub(r.path) })) }
      : {}),
  };
}

function reproduction(
  workflow: Workflow, steps: readonly string[], outcome: Outcome,
): readonly string[] {
  if (outcome.verdict === 'pass') return [];
  return [
    `Bring the environment up with af up, then follow these:`,
    ...steps.map((s, i) => `${i + 1}. ${s}`),
    ...(workflow.expect.length > 0 ? [`Expected: ${workflow.expect.join(' ')}`] : []),
    `Got: ${outcome.detail}`,
  ];
}

function join(base: string, path: string): string {
  if (/^https?:\/\//.test(path)) return path;
  return base.replace(/\/+$/, '') + '/' + path.replace(/^\/+/, '');
}

export type { Page };
