// Running a workflow is a loop: look at the page, decide one thing, do it,
// look again. It stops when the expectations are met, when the planner has
// nothing left to try, or when it has taken more steps than any real workflow
// takes.
//
// Every way it can stop maps to a cause, and the causes are what keep a runner
// problem from reading as an application failure.

import { joinURL, MACHINE } from './navigate.ts';
import { ActionTree, approvedLinks, exploreControls, type ApprovedChoice, type DecisionPath } from './decisions.ts';
import { connect } from 'node:net';
import { availableParallelism } from 'node:os';
import { BrowserHost, Session, clipReported, type Asked } from './browser.ts';
import { signIn, credentialsOf, type Persona, type Page } from './login.ts';
import type { InboxSource } from './inbox.ts';
import { environmentGone, type RefusedRequest } from './gate.ts';
import {
  anchored, DeterministicPlanner, goalChoice, mustNotGuess, pendingPlatformLabel, newPlatformError, expectsFailure, failureSentence, freshIdentity, judgeAll, listExpectations, quotedParts, found, undecidedAdvice, unmatchable, withheld,
  type Action, type Identity, type Planner, type Snapshot, type Workflow,
} from './workflow.ts';
import { ExpectationReader, contradiction, openQuestions, proof, type Reading } from './expect.ts';
import { Observation, reduceURL, hideQuoted, scrubReported, type ObservedRequest } from './observe.ts';
import type { Observed } from './observe.ts';
import { classify, failingAttempt, type Attempt, type Cause, type Outcome } from './verdict.ts';
import { forTask, ModelPlanner, guarded, requestLink, type ModelConfig } from './model.ts';
import { UsageMeter, type Usage } from './usage.ts';
import { agentsFor, traits, type Assignment, type ResolvedDiversity } from './personality.ts';
import { nullSink, type LiveSink } from './live.ts';
import { concurrencyFor, schedule, type Task } from './pool.ts';
import { tell } from './others.ts';

/** The part of a browser session one attempt uses. Everything a run needs from
 *  Session and nothing more, so a test can hand in a fake browser that has these
 *  four members and nothing else. */
export type SessionLike = Pick<Session, 'page' | 'snapshot' | 'close' | 'reached' | 'markSignedIn'>
  & Partial<Pick<Session, 'filmed' | 'refused' | 'savePages' | 'opened' | 'fault' | 'errors' | 'ask' | 'watchDialogs' | 'onlyAsked'>>;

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
  /** Hide secrets before taking an excerpt for the model or report. */
  readonly hide?: (text: string) => string;
  /** learned is told every value a sign in mints and every password an attempt
   *  makes up, so whatever sends a page to a model can keep them back. */
  readonly learned?: (secrets: readonly string[]) => void;
  /** attempts is how many times a workflow is retried before being called
   *  flaky or failed. Two is the useful number: one retry distinguishes a
   *  genuine failure from a fluke, and more just makes a slow suite slower. */
  readonly path?: DecisionPath;
  readonly advice?: { approvals: string; model: ModelConfig | undefined };
  readonly attempts?: number;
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
  readonly scheduling?: { readonly start: number; readonly rank: number };
  readonly workflow: string;
  readonly controlLeaves?: readonly import('./decisions.ts').ControlLeaf[];
  readonly controlVerdicts?: readonly Outcome['verdict'][];
  readonly alternatives?: readonly string[];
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
    /** stepsAt is the second of the video each step was noted at, one for each
     *  of steps. Absent when the video is not of those steps. */
    readonly stepsAt?: readonly number[];
    /** failedAt is the second to open the video at: when the last step of a
     *  workflow that did not pass was noted. */
    readonly failedAt?: number;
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
  /** What the egress rules kept the page the workflow ended on from. The engine reads
   *  it beside its own log, and says whether the setup or the application is to blame. */
  readonly refused?: readonly RefusedRequest[];
  /** The pages that answered with an error of the server, HTTP 500 or above, also when
   *  the workflow went on and passed. The engine warns about them. */
  readonly serverErrors?: readonly ServerError[];
}

/** ServerError is a page the server failed to make. */
export interface ServerError {
  readonly page: string;
  readonly status: number;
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
 *  - whether the application was there: one flag for the run, shared on
 *    purpose. It only goes from no to yes, and see Seen for what it decides.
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
  const seen: Seen = { there: false };
  const tasks: Task<WorkflowResult>[] = [];
  let started = 0;
  for (const workflow of job.workflows) {
    for (const assignment of agentsFor(job.diversity, workflow.name)) {
      let rank: number | undefined;
      tasks.push({
        independent: workflow.independent === true,
        locks: locksFor(workflow, job.personas),
        rank: (previous) => {
          rank = taskRank(workflow, previous);
          return rank;
        },
        run: async () => {
          const start = ++started;
          return runOne(job, workflow, assignment, host, seen, rank === undefined ? undefined : { start, rank });
        },
      });
    }
  }
  try {
    return await schedule(
      tasks,
      job.path || job.workflows.some(w => w.alternativeControls !== undefined) ? 1 : concurrencyFor(job.concurrency, process.env, availableParallelism()),
    );
  } finally {
    // After every workflow, and on a thrown error too, so the browser never
    // outlives the run that started it.
    await host?.close();
  }
}

// Observations can only choose between tasks already in this job. Never
// open an address learned from a page or change the order of dependent tasks.
export function taskRank(
  task: Workflow,
  previous?: Pick<WorkflowResult, 'visited' | 'requests' | 'serverErrors'>,
): number {
  const path = (value: string): string => {
    try { return new URL(value, 'http://copy.invalid').pathname; }
    catch { return ''; }
  };
  const start = path(task.startPath ?? '/');
  if (previous && start && start !== '/') {
    if (previous.serverErrors?.some((e) => path(e.page) === start)) return 0;
    if (previous.requests?.some((r) => path(r.path) === start && /^(POST|PUT|PATCH|DELETE)$/.test(r.method))) return 1;
    if (previous.visited?.some((url) => path(url) === start)) return 2;
  }
  return task.changedPage ? 3 : 4;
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

/** Seen is what the whole run knows about the application. One that never took a
 *  request may never have been up, which is the environment's. One that did and then
 *  refuses every connection for a while has ended while it was being used. */
export interface Seen {
  there: boolean;
  /** gone is that nobody answered at the application's own address the whole time, and
   *  that it has not answered since. */
  gone?: boolean;
  /** by is the workflow in whose steps it went away, until it answers again. */
  by?: Who | undefined;
  /** taken is that a request of its was taken and never answered. */
  taken?: boolean | undefined;
}

/** Who is one workflow, or one exploration, while it runs. */
export interface Who {
  readonly name: string;
  /** there is that the application answered it in the attempt that is running. */
  there: boolean;
}

/** backAgain is that the application answered: it is there, whatever was found before. */
export function backAgain(seen: Seen, who: Who): void {
  who.there = seen.there = true;
  seen.gone = false;
  seen.by = seen.taken = undefined;
}

/** ASKED_AGAIN are the waits before each new try, 15 seconds in all. A server that
 *  restarts for a changed file, or that somebody starts again after a crash, is back
 *  by then. A change fails only for what is still so at the end. */
export const ASKED_AGAIN: readonly number[] = [0, 1_000, 2_000, 3_000, 4_000, 5_000];

/** stays is whether something is so at every try. */
export async function stays(is: () => Promise<boolean>, waits = ASKED_AGAIN): Promise<boolean> {
  for (const ms of waits) {
    if (ms > 0) await new Promise((ok) => setTimeout(ok, ms));
    if (!await is()) return false;
  }
  return true;
}

/** Asks opens an address the way the browser does. Absent where there is no browser. */
type Asks = Partial<Pick<Session, 'ask'>> | undefined;

/** asked is what came of opening an address once more. */
async function asked(url: string, session: Asks): Promise<Asked> {
  const said = await session?.ask?.(url).catch(() => undefined);
  if (said) return said;
  try {
    const r = await fetch(url, { headers: { accept: 'text/html' }, signal: AbortSignal.timeout(5_000) });
    await r.body?.cancel();
    return { url: r.url, status: r.status, later: r.headers.has('retry-after') };
  } catch (err) {
    const code = (err as { cause?: { code?: unknown } }).cause?.code;
    // The same closed connection has four names, by the moment at which it is noticed.
    return typeof code === 'string' && ['ECONNREFUSED', 'ECONNRESET', 'EPIPE', 'UND_ERR_SOCKET'].includes(code) ? { hungUp: true } : {};
  }
}

/** ended is whether nothing is there at url any more. A slow answer is not that, and
 *  neither is any other trouble.
 *
 *  A connection says enough, and the application never sees it. Only when a page went
 *  unanswered is a page asked for: what publishes a container's port can take a
 *  connection for a program that has gone. */
async function ended(url: string, unanswered: boolean, session: Asks): Promise<boolean> {
  const at = new URL(url);
  const refused = await new Promise<boolean>((resolve) => {
    const socket = connect({
      host: at.hostname.replace(/^\[|\]$/g, ''), port: Number(at.port) || (at.protocol === 'https:' ? 443 : 80), timeout: 2_000,
    });
    const over = (is: boolean) => { socket.destroy(); resolve(is); };
    socket.once('connect', () => over(false)).once('timeout', () => over(false));
    socket.once('error', (err: NodeJS.ErrnoException) => over(err.code === 'ECONNREFUSED'));
  });
  return refused || (unanswered && (await asked(url, session)).hungUp === true);
}

/** ONCE_GONE are the waits when the whole application was found gone already. */
const ONCE_GONE: readonly number[] = [0, 1_000];

/** applicationFault is the attempt's result when the application went away under it,
 *  and undefined otherwise.
 *
 *  A change that crashed the application was reported as blocked: the browser threw,
 *  and everything thrown was put down to the runner. One that is only starting again
 *  looks the same for a moment, so it is asked until that is ruled out. The run waits
 *  for that once, and again only when the application has answered since.
 *
 *  Only the workflow in whose steps it went away is failed for it. To one that comes
 *  later, or that ran beside it, the application was simply not there, so that one is
 *  blocked and says whose steps it was. */
export async function applicationFault(
  job: Pick<Job, 'baseURL'>, session: Partial<Pick<Session, 'fault' | 'ask'>> | undefined, seen: Seen, who: Who, came: Cause, secrets: readonly string[],
): Promise<{ cause: Cause; detail: string } | undefined> {
  if (!session || came === 'application-error') return undefined;
  const page = session.fault?.();
  if (page?.taken) seen.there = true;
  // Only a GET to the application itself can be tried again.
  const own = page?.method === 'GET' && new URL(page.url).origin === new URL(job.baseURL).origin;
  // A published port can reset every request without an application behind it.
  // Look for a change from a reset to a refused connection before the usual retries.
  const reset = !who.there && !seen.gone && !seen.by && own && page.why === 'ERR_CONNECTION_RESET'
    && await ended(page.url, false, session);
  if (reset) seen.there = true;
  if ((came === 'succeeded' && !page) || !seen.there) return undefined;
  // The first one it went away under. A request that was taken and never answered says
  // more than an address that nobody listened at any more.
  const under = page?.taken === true || who.there || reset;
  if (under && seen.by !== who && (!seen.by || (page?.taken === true && !seen.gone && !seen.taken))) {
    seen.by = who;
    seen.taken = page?.taken === true;
  }
  const known = seen.gone === true;
  const waits = known ? ONCE_GONE : ASKED_AGAIN;
  const from = Date.now();
  // When there is no gate, or only the application's own container was lost to the
  // machine, that still looks like a crash here: a refused connection does not say who
  // ended the program.
  if (!await stays(() => ended(own ? page.url : job.baseURL, page !== undefined, session), waits)) {
    seen.gone = false;
    seen.by = seen.taken = undefined;
    return undefined;
  }
  const seconds = Math.round((Date.now() - from) / 1_000);
  // One page that ends it says nothing about the others, once it is there again.
  if (!known && (!own || await stays(() => ended(job.baseURL, true, session), [0, 1_000, 2_000]))) seen.gone = true;
  const lost = await environmentLost();
  if (lost) return lost;
  if (seen.by ? seen.by !== who : !under) {
    // What it had to do is done, so nothing kept it from an answer.
    if (came === 'succeeded') return undefined;
    return {
      cause: 'environment-incomplete',
      detail: `The application did not answer, so this task could not be carried out. ${seen.by
        ? `It went away while the task ${seen.by.name} ran, and that one says more`
        : 'It answered earlier in this run, and nobody saw what ended it'}. This says nothing about this task.`,
    };
  }
  return {
    cause: 'application-error',
    detail: (reset
      ? `The application gave no answer for ${reduceURL(page.url, secrets)} (${page.why}). It refused the next connection`
      : page?.taken
        ? `The application gave no answer for ${reduceURL(page.url, secrets)} (${page.why}). It took the request and closed the connection`
        : `The application stopped answering${page ? ` at ${reduceURL(page.url, secrets)}` : ''}. It was there earlier in this run`)
      + (known ? ', was found gone since, and did not answer now either'
        : `, and did not answer when it was asked ${waits.length} more times in ${seconds} seconds`)
      + ', which is what a program that crashed does. Read af logs for the cause.',
  };
}

/** stillBroken is whether an address goes on answering with an error of the server.
 *  Asked like somebody who is not signed in, so only for what comes before a sign in.
 *  An answer that says when to come back is an application that is away on purpose. */
async function stillBroken(url: string, session: Asks): Promise<boolean> {
  return stays(async () => {
    const r = await asked(url, session);
    return (r.status ?? 0) >= 500 && !r.later && new URL(r.url ?? url).origin === new URL(url).origin;
  });
}

/** pagesFailed are the pages that answered with an error of the server, each one once. */
function pagesFailed(session: SessionLike | undefined, secrets: readonly string[]): ServerError[] {
  const all = new Map((session?.errors?.() ?? []).map((e) => [`${reduceURL(e.url, secrets)} ${e.status}`, { page: reduceURL(e.url, secrets), status: e.status! }]));
  return [...all.values()];
}

/** onTheWay names them before the last page. The workflow may have been written to meet
 *  one, so this decides nothing. */
function onTheWay(all: readonly ServerError[]): string {
  return all.length === 0 ? '' : ` On the way, ${all.slice(0, 3).map((e) => `${e.page} answered HTTP ${e.status}`).join(', ')}.`;
}

/** environmentLost is the result when the whole environment went away and not only the
 *  application, which looks the same from its address. */
async function environmentLost(): Promise<{ cause: Cause; detail: string } | undefined> {
  if (!await environmentGone()) return undefined;
  return {
    cause: 'environment-incomplete',
    detail: 'The app copy went away during the run: neither the application nor the container beside it answers any more. ' +
      'Docker stopped, or the app copy was taken down, so this says nothing about the change.',
  };
}

async function runOne(
  job: Job, workflow: Workflow, assignment: Assignment | undefined, host: BrowserHost | undefined, seen: Seen,
  scheduling: WorkflowResult['scheduling'],
): Promise<WorkflowResult> {
  const started = Date.now();
  const sink = job.live ?? nullSink();
  const desc = agentFor(job, workflow, assignment);
  const who: Who = { name: workflow.name, there: false };
  const attempts: Attempt[] = [];
  const tree = new ActionTree(workflow.alternatives ? job.baseURL : undefined);
  const steps: string[] = [];
  // Of the attempt the video is of, which is the last one. An attempt that threw
  // leaves the steps of the one before it, and those are not on its video.
  let stepsAt: readonly number[] = [];
  let evidence: WorkflowResult['evidence'] = { console: [], failed: [] };
  // The steps and evidence of the attempt classify reports a failure from, kept
  // beside the last attempt's. A flaky workflow failed and then passed, so the
  // last attempt is the one that worked, and its steps and trace show nothing
  // about what went wrong.
  let failing: { steps: string[]; stepsAt: readonly number[]; evidence?: WorkflowResult['evidence'] } | undefined;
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
  // The pages of every attempt that answered with an error of the server.
  const serverErrors = new Map<string, ServerError>();
  // What the egress rules kept the last attempt from, which is the one judged.
  let refused: readonly RefusedRequest[] = [];

  let publishPages: (() => void) | undefined;
  const total = job.attempts ?? 2;
  // The time budget covers the whole workflow, retries included, because it is
  // what the manifest says this workflow may cost somebody waiting on it. A
  // retry that started after the budget was spent would be spending time the
  // manifest never granted.
  const deadline = workflow.maxMs === undefined ? undefined : started + workflow.maxMs;
  const reader = job.model && !job.planner
    ? new ExpectationReader({ ...forTask(job.model, workflow), deadline }, guarded(job.complete), meter, job.hide)
    : undefined;
  const drive = async (attempt: number, approved?: ApprovedChoice) => {
    const artifact = artifactName(workflow, assignment, attempt) + (approved ? '-choice-' + approved.ordinal : '');
    publishPages = undefined;
    who.there = false;
    const at = Date.now();
    let session: SessionLike | undefined;
    let opening: Promise<SessionLike> | undefined;
    let interrupted = false;
    let submitted = false;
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
    const marks: SignInMarks = { at: [], forms: [] };
    stepsAt = [];
    // Whether this attempt is the one a failure is reported from, so its
    // evidence is kept once the session below has closed.
    let failedHere = false;
    try {
      const attemptRun = (async () => {
        if (job.path && !job.path.begin(workflow, attempt)) throw new Error('Saved decisions differ.');
        sink.agent(desc, 'connecting');
        const open = job.open ?? Session.open;
        opening = open({
          artifacts: job.artifacts,
          onWrite: () => { if (marks.signedIn) submitted = true; },
          ...(job.path ? { unrecorded: true, reply: job.path.reply, option: job.path.option } : {}),
          ...(deadline === undefined
            ? {}
            : { launchWithinMs: deadline - Date.now() + LAUNCH_GRACE_MS, stop: stopOpening.signal }),
          ...(job.headless === undefined ? {} : { headless: job.headless }),
          live: { sink, agent: desc.id },
          ...(host ? { host } : {}),
          answered: () => { backAgain(seen, who); },
        });
        session = await opening;
        sink.agent(desc, 'live');
        return attemptOnce(job, workflow, session, taken, assignment, (text, url, action) =>
          sink.step(desc.id, { text, ...(url ? { url } : {}), ...(action ? { action } : {}) }), meter,
        identity, observed, secrets, marks, reader, tree, approved);
      })();
      let came: { readonly cause: Cause; readonly detail: string };
      let threw = false;
      try {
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
          came = {
            cause: 'budget-exhausted',
            detail: budgetDetail(workflow.maxMs!, Date.now() - started, attempt, taken),
          };
        } else {
          came = settled;
        }
      } catch (err) {
        // What is thrown is the runner's own failure: the browser did not start, a
        // locator timed out. None of it is evidence about the application, unless
        // the application is what went away, which is asked next.
        threw = true;
        came = { cause: 'runner-failure', detail: err instanceof Error ? err.message : String(err) };
      }
      const fault = await applicationFault(job, session, seen, who, came.cause, secrets);
      const failed = marks.signedIn ? pagesFailed(session, secrets) : [];
      for (const e of failed) serverErrors.set(`${e.page} ${e.status}`, e);
      const { cause } = fault ?? came;
      const detail = fault?.detail ?? came.detail + (cause === 'application-error' || !marks.signedIn ? '' : onTheWay(failed));
      attempts.push({ cause, detail, durationMs: Date.now() - at });
      if (!threw || fault) {
        steps.length = 0;
        steps.push(...taken);
        stepsAt = [...marks.at];
      }
      if (failing === undefined && failingAttempt(attempts) === attempts.length - 1) {
        failing = { steps: [...taken], stepsAt: [...marks.at] };
        failedHere = true;
      }
      // Closed by the finally below, not here. Closing twice returned a
      // second, emptier evidence record that overwrote the good one, so a
      // passing run came back with no screenshot and no trace.
      if (job.path?.different || interrupted || cause === 'succeeded') return false;
      // A failed reply can arrive after the application accepted the write.
      // Only an explicit recovery action should submit it again. A page that the
      // network of this machine lost is the exception: it says nothing about the
      // application, so the workflow begins again from the start.
      if (cause === 'runner-failure' && MACHINE.test(detail)) return true;
      return !(submitted || (marks.signedIn && session?.reached().some(({ method, path }) =>
        /^(POST|PUT|PATCH|DELETE)$/.test(method) && !(method === 'POST' && session?.onlyAsked?.(path)))));
    } finally {
      if (session) {
        const denied = await session.refused?.().catch(() => []);
        if (denied) refused = approved ? [...refused, ...denied] : denied;
        // Collected before the close, while the session still holds what it reached.
        if (marks.signedIn && !interrupted) publishPages = await session.savePages?.(workflow.name, marks.forms).catch(() => undefined);
        observed.reached(marks.signedIn ? session.reached() : []);
        // With two people in one workflow nobody can say whose an address is.
        const people = sessionsFor(workflow, job.personas).personas;
        if (marks.signedIn && people.length === 1) tell(people[0]!.name, session.opened?.() ?? new Map());
        evidence = await session.close(artifact, { interrupted })
          .catch(() => {
            // What is left is an earlier attempt's video, and these steps are not on it.
            stepsAt = [];
            if (failedHere && failing) failing.stepsAt = [];
            return evidence;
          });
        if (failedHere && failing) failing.evidence = evidence;
      } else if (interrupted && opening) {
        // The budget ran out while the browser was still starting. The launch
        // goes on finishing after the race is over, and a browser nobody closes
        // keeps this process alive forever, so a workflow stopped at its budget
        // became a runner that never exited. Wait for the launch and close what
        // it produced.
        await opening
          .then((late) => {
            observed.reached(marks.signedIn ? late.reached() : []);
            return late.close(artifact, { interrupted: true });
          })
          .catch(() => undefined);
      }
      observedAll.merge(observed);
    }
  };

  let controlVerdicts: WorkflowResult['controlVerdicts'];
  if (workflow.alternativeControls) {
    const labels = [workflow.control ?? '', ...workflow.alternativeControls];
    const records = new Map<string, {
      evidence: WorkflowResult['evidence']; steps: string[]; stepsAt: readonly number[];
      publishPages: (() => void) | undefined;
    }>();
    job.path?.platform('web', 'goal', workflow.name, labels, workflow.expect);
    const checks = await exploreControls('web', labels, deadline ?? Infinity, job.path, async approved => {
      if (!workflow.expect.length) {
        return { cause: 'environment-incomplete', detail: 'Opening choices need a required outcome.', output: '' };
      }
      steps.length = 0;
      stepsAt = [];
      evidence = { console: [], failed: [] };
      await drive(1, approved);
      // Siblings are not retries. Keep the evidence of the choice that
      // determines the verdict, even when a later choice passes.
      const result = attempts.pop()!;
      records.set(approved.label, { evidence, steps: [...steps], stepsAt, publishPages });
      return { ...result, output: approved.label };
    });
    controlVerdicts = checks.controlVerdicts;
    const { cause, detail, output } = checks.outcome;
    const selected = records.get(output);
    steps.splice(0, steps.length, ...(selected?.steps ?? []));
    evidence = selected?.evidence ?? { console: [], failed: [] };
    stepsAt = selected?.stepsAt ?? [];
    publishPages = selected?.publishPages;
    attempts.push({ cause, detail, durationMs: Date.now() - started });
  } else {
    for (let attempt = 1; attempt <= total; attempt++) {
      if (deadline !== undefined && Date.now() >= deadline) break;
      if (!await drive(attempt)) break;
    }
  }

  publishPages?.();
  const outcome = classify(attempts);
  // The agent has a verdict now, so the watcher's pane can settle from live to
  // ended and show it. This is the last event an agent sends.
  sink.agent(desc, 'ended', outcome.verdict);
  const usage = meter.snapshot();
  // A flaky result reports the attempt that failed, so its reproduction, steps
  // and trace are that attempt's and agree with the detail classify wrote. The
  // files are already on disk under that attempt's own name.
  const shown = outcome.verdict === 'flaky' && failing
    ? { steps: failing.steps, stepsAt: failing.evidence ? failing.stepsAt : [], evidence: failing.evidence ?? evidence }
    : { steps, stepsAt, evidence };
  if (shown.evidence.video && shown.stepsAt.length > 0 && shown.stepsAt.length === shown.steps.length) {
    shown.evidence = {
      ...shown.evidence, stepsAt: shown.stepsAt,
      ...(outcome.verdict === 'pass' ? {} : { failedAt: shown.stepsAt.at(-1)! }),
    };
  }
  return finaliseWorkflowResult({
    ...(controlVerdicts ? { controlVerdicts } : {}),
    ...(outcome.verdict === 'pass' && tree.alternatives.size ? { alternatives: [...tree.alternatives] } : {}),
    workflow,
    ...(scheduling ? { scheduling } : {}),
    ...(assignment ? { personality: assignment.personality.id } : {}),
    outcome,
    steps: shown.steps,
    evidence: shown.evidence,
    durationMs: Date.now() - started,
    startedAt: new Date(started).toISOString(),
    finishedAt: new Date().toISOString(),
    ...(usage ? { usage } : {}),
    observed: observedAll.snapshot(),
    refused,
    serverErrors: [...serverErrors.values()].slice(0, 50),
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
  readonly forms: string[];
  /** Set once the sign in has ended, with the session's reached list cleared at
   *  that moment. Nothing the session reached before it is reported. */
  signedIn?: boolean;
  /** The second of the video each step was noted at. */
  readonly at: number[];
}

/** secretsFor lists the credentials of every persona a workflow signs in as,
 *  the values that must stay out of every address it reports. The identity the
 *  run typed is handled by the observation itself. */
function secretsFor(workflow: Pick<Workflow, 'persona' | 'personas'>, declared: readonly Persona[]): string[] {
  const { personas } = sessionsFor(workflow, declared);
  return personas.flatMap((persona) => credentialsOf(persona));
}

async function attemptOnce(
  job: Job, workflow: Workflow, session: SessionLike, taken: string[],
  assignment: Assignment | undefined,
  emit: EmitStep,
  meter: UsageMeter | undefined,
  identity: Identity,
  observed: Observation,
  secrets: string[],
  marks: SignInMarks,
  reader: ExpectationReader | undefined,
  tree: ActionTree,
  approved?: ApprovedChoice,
): Promise<AttemptResult> {
  const page = session.page();
  // Every step is pushed to the transcript and streamed to a watcher in one
  // place, so the two can never drift: a step a watcher saw is a step the
  // report has, and the reverse.
  // Every step is scrubbed here, before it is kept or streamed, because a step
  // carries the address a page stood on and a sign in can mint a secret that
  // the address holds. The live address is reduced for the same reason.
  const record = (text: string, action?: string) => {
    const reported = scrubReported(text, secrets);
    taken.push(reported);
    const second = session.filmed?.();
    if (second !== undefined) marks.at.push(second);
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
    if (persona.login !== 'none' && persona.login !== 'session') {
      for (const value of credentialsOf(persona)) job.complete?.typed?.(value);
    }
    const login = await signIn(page, persona, {
      onForm: (address) => marks.forms.push(address),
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
      // The first address tried is the one the persona or the workflow names. The others
      // are guesses, and what one of them answers says nothing about the application.
      const named = joinURL(job.baseURL, persona.signInPath ?? workflow.startPath ?? '/');
      const broken = login.formless ? session.errors?.().find((e) => e.asked === named) : undefined;
      session.markSignedIn();
      marks.signedIn = true;
      if (broken && await stillBroken(broken.asked, session)) {
        return {
          cause: 'application-error',
          detail: `The page at ${reduceURL(broken.url, secrets)} answered HTTP ${broken.status}, and no page showed a ` +
            `form to sign in as ${persona.name}. Read af logs for the cause.`,
          taken,
        };
      }
      return {
        cause: login.lost ? 'runner-failure' : login.blocked ? 'environment-incomplete' : 'application-error',
        detail: login.detail,
        taken,
      };
    }
  }
  session.markSignedIn();
  marks.signedIn = true;

  await page.goto(joinURL(job.baseURL, workflow.startPath ?? '/'));
  observed.visit(page.url());
  record(`Open ${joinURL(job.baseURL, workflow.startPath ?? '/')}`, 'goto');
  let finishAction: (() => string | undefined) | undefined;
  let priorError: string | undefined;
  function blocked(snapshot: Snapshot, dialog: string | undefined): AttemptResult | undefined {
    if (!dialog || (snapshot.status ?? 0) >= 400 || judgeAll(workflow.expect, snapshot.text) === 'met') return;
    if (priorError && priorError === failureSentence(snapshot.text)) return;
    return {
      cause: 'dialog-blocked',
      detail: `The last step opened a ${dialog} dialog. The runner dismissed it and could not verify the result.`,
      taken,
    };
  }
  const links = approvedLinks(job.advice?.approvals, workflow);
  if (job.path && (links || job.path.expectsAdvice)) {
    const unmatched = (): AttemptResult => {
      job.path!.choose({ kind: 'stuck', reason: 'no-control', why: 'No approved link.' });
      return { cause: 'runner-failure', detail: 'No unique approved link matched the decision.', taken };
    };
    if (!links?.length || workflow.openOnly || workflow.control) return unmatched();
    const opening = await session.snapshot(links);
    if ((opening.status ?? 0) >= 400) return finalJudgement(workflow, opening, '', taken);
    const origin = new URL(job.baseURL).origin;
    if (!opening.url.startsWith(origin + '/') || opening.url !== joinURL(job.baseURL, workflow.startPath ?? '/')) return unmatched();
    const required = await new DeterministicPlanner(identity).next(workflow, opening, []);
    if (required.kind === 'stuck' && required.missingControl) return unmatched();
    if (required.openingAction && required.kind !== 'click') return unmatched();
    const link = await job.path.advisedLink(workflow, opening, links, names =>
      requestLink(workflow, names, job.advice?.model, job.complete, meter),
      required.openingAction && required.kind === 'click' ? required.control : undefined);
    if (!link) return unmatched();
    priorError = failureSentence(opening.text);
    finishAction = session.watchDialogs?.();
    await page.click(anchored(link.name), true, link.path);
    record('Follow the approved link.', 'click');
    const result = await session.snapshot();
    observed.visit(result.url);
    const stopped = blocked(result, finishAction?.());
    if (stopped) {
      job.path.screen(result);
      return stopped;
    }
    if ((result.status ?? 0) < 400 && newPlatformError(workflow, result, opening)) {
      job.path.screen(result);
      return { cause: 'expectation-not-met', detail: 'The page shows an error that appeared after input.', taken };
    }
    return finalJudgement(workflow, result, '', taken);
  }
  // A selected alternative authorizes one button, not form completion,
  // a different control suggested by the planner, or a second click.
  if (approved) {
    const before = await session.snapshot(undefined, true);
    const visible = before.controls.filter(label => !before.ambiguous?.includes(label)).map(label => ({ label }));
    const choice = approved.resolve(visible) && goalChoice(approved.label, before, []);
    if (job.path && !job.path.screen(before)) {
      return { cause: 'runner-failure', detail: 'The opening screen changed.', taken };
    }
    if ((before.status ?? 0) >= 400) return finalJudgement(workflow, before, '', taken);
    if (judgeAll(workflow.expect, before.text) === 'met') {
      return { cause: 'environment-incomplete', detail: 'The opening page already shows the required result.', taken };
    }
    for (const label of [workflow.control ?? '', ...workflow.alternativeControls ?? []]) {
      const candidate = goalChoice(label, before, []);
      if (candidate?.kind !== 'click' || !await page.uniqueButton?.(candidate.control)) {
        return { cause: 'environment-incomplete', detail: 'Each approved choice needs one visible enabled button.', taken };
      }
    }
    if (choice?.kind !== 'click' || new URL(before.url).origin !== new URL(job.baseURL).origin) {
      job.path?.choose({ kind: 'stuck', reason: 'no-control', why: 'Missing approved button.' });
      return { cause: 'runner-failure', detail: 'Expected one approved button on the application page.', taken };
    }
    const refused = withheld(workflow, before, choice, true);
    if (refused) {
      job.path?.choose(refused);
      return { cause: 'environment-incomplete', detail: refused.why, taken };
    }
    if (job.path && !job.path.choose({ ...choice, reason: 'named-control' }, before)) {
      return { cause: 'runner-failure', detail: 'Stopped before a different action.', taken };
    }
    await page.click(choice.control, false, undefined, true);
    record(`Press ${approved.label}: ${choice.why}`, 'click');
    const after = await session.snapshot();
    observed.visit(after.url);
    job.path?.screen(after);
    if (new URL(after.url).origin !== new URL(job.baseURL).origin) {
      return { cause: 'runner-failure', detail: 'The result is outside the application.', taken };
    }
    if (newPlatformError(workflow, after, before)) {
      return { cause: 'expectation-not-met', detail: 'The page shows an error that appeared after input.', taken };
    }
    const reading = await (job.planner?.read?.(workflow, after) ?? reader?.read(workflow.expect, after.text));
    return finalJudgement(workflow, after, choice.why, taken, reading, job.hide);
  }
  // Opening the start page does not ask us to submit a form on it.
  if (workflow.openOnly && workflow.expect.length === 0) {
    return finalJudgement(workflow, await session.snapshot(), '', taken);
  }

  const deterministic = new DeterministicPlanner(identity);
  // A model can resolve an ambiguous step. The same rules govern retries.
  const planner: Planner = job.planner
    ?? (job.model
      ? new ModelPlanner(forTask(job.model, workflow), guarded(job.complete), deterministic, assignment, meter, reader)
      : deterministic);

  const history: Action[] = [];
  const limit = workflow.maxSteps ?? MAX_STEPS;
  let opening: Snapshot | undefined;
  const newError = (snapshot: Snapshot) => {
    if (!opening || (snapshot.status ?? 0) >= 400 || !history.some(step => step.kind === 'click') ||
        !newPlatformError(workflow, snapshot, opening)) return false;
    job.path?.screen(snapshot);
    return true;
  };
  const interrupted: AttemptResult = { cause: 'expectation-not-met', detail: 'The page shows an error that appeared after input.', taken };
  for (let step = 0; step < limit; step++) {
    const snapshot = await session.snapshot();
    observed.visit(snapshot.url);
    opening ??= snapshot;
    const dialog = finishAction?.();
    const chosen = job.planner
      ? await planner.next(workflow, snapshot, history)
      : await tree.next(workflow, snapshot, history, deterministic, job.model ? planner : undefined);
    const action = withheld(workflow, snapshot, chosen) ?? chosen;
    const recovery = newError(snapshot);
    if (recovery) {
      const label = pendingPlatformLabel(workflow, snapshot, history);
      if (!label || !/^(?:retry|try again|reconnect)\b/i.test(label)) return blocked(snapshot, dialog) ?? interrupted;
      const submits = action.kind === 'click' && action.control.test(label);
      const prepares = (action.kind === 'fill' || action.kind === 'check') && action.openingAction &&
        action.formIndex !== undefined && Object.entries(snapshot.submitForms ?? {}).some(([name, form]) =>
          name.toLowerCase() === label.toLowerCase() && form.index === action.formIndex);
      if (!submits && !prepares) return blocked(snapshot, dialog) ?? interrupted;
    }
    // Saved decisions are compared with a later run, so they never hold a press that two
    // controls could answer.
    if (action.kind === 'click' && (mustNotGuess(snapshot, action.control) ||
        (job.path && snapshot.ambiguous?.some(name => action.control.test(name) &&
          (action.openingAction || (snapshot.submissions && Object.hasOwn(snapshot.submissions, name))))))) {
      job.path?.choose({ kind: 'stuck', reason: 'no-control', why: 'Ambiguous submit control.' });
      return { cause: 'runner-failure', detail: 'More than one visible control has this label.', taken };
    }
    // A changed response vetoes further interactions. Still judge the
    // current screen when the next decision is already terminal.
    if (job.path && !job.path.choose(action, snapshot) && action.kind !== 'done' && action.kind !== 'stuck') {
      return { cause: 'runner-failure', detail: 'Stopped before a different action.', taken };
    }
    if (action.kind === 'done' || action.kind === 'stuck') {
      const stopped = blocked(snapshot, dialog);
      if (stopped) return stopped;
    } else {
      priorError = failureSentence(snapshot.text);
      finishAction = action.kind === 'goto' ? undefined : session.watchDialogs?.();
    }
    history.push(action);
    switch (action.kind) {
      case 'done':
        if (!planner.read && (snapshot.status ?? 0) < 400) return { cause: 'succeeded', detail: action.why, taken };
      case 'stuck':
        if (action.kind === 'stuck' && (snapshot.status ?? 0) < 400 &&
            (action.missingControl || (action.reason === 'unchanged-form' && pendingPlatformLabel(workflow, snapshot, history)))) {
          return { cause: 'runner-failure', detail: action.why, taken };
        }
        return unlessLost(planner, snapshot, finalJudgement(workflow, snapshot, action.why, taken, await planner.read?.(workflow, snapshot), job.hide));
      case 'fill':
        job.complete?.typed?.(action.value);
        await page.fill(action.field, action.value, action.formIndex);
        record(`Fill ${action.field.source.replace(/[\^$]/g, '')}${action.formIndex === undefined ? '' : ' in form ' + (action.formIndex + 1)}: ${action.why}`, 'fill');
        break;
      case 'check':
        await page.check(action.field, action.formIndex);
        record(`Choose ${action.field.source.replace(/[\^$]/g, '')}${action.formIndex === undefined ? '' : ' in form ' + (action.formIndex + 1)}: ${action.why}`, 'check');
        break;
      case 'click':
        if (recovery) record('A named recovery action followed a new application error.', 'note');
        await page.click(action.control, action.linkOnly);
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
  // The runner dismissed that dialog, so an error after it is not the application's.
  const failed = newError(snapshot);
  const stopped = blocked(snapshot, finishAction?.());
  if (stopped) return stopped;
  if (failed) return interrupted;
  if (!job.planner && history.some(action => action.kind === 'click') && (snapshot.status ?? 0) < 400 &&
      pendingPlatformLabel(workflow, snapshot, history)) {
    return { cause: 'budget-exhausted', detail: `The budget of ${limit} steps ended before the next named action.`, taken };
  }
  return stepsExhausted(workflow, snapshot, limit, taken, await planner.read?.(workflow, snapshot), job.hide);
}

/** unlessLost is the judgement, unless what was expected is missing only because the
 *  model stopped answering on the way there. A model that is down was a failure of
 *  the change, whenever an expectation was in quotes. A page that answered with an
 *  error of the server is one whoever was driving. */
export function unlessLost(planner: Planner, snapshot: Snapshot, judged: AttemptResult): AttemptResult {
  if (judged.cause !== 'expectation-not-met' || planner.lost === undefined || (snapshot.status ?? 0) >= 500) return judged;
  return {
    cause: 'runner-failure',
    detail: `The agent lost its model before the workflow was done, so this says nothing about the change. ${planner.lost}`,
    taken: judged.taken,
  };
}

/** A receipt can predate a required click. Judge the interruption first. */
export function interruptedSequence(
  workflow: Workflow, snapshot: Snapshot, history: readonly Action[], taken: readonly string[],
  opening: Snapshot, limit?: number,
): AttemptResult | undefined {
  const pending = pendingPlatformLabel(workflow, snapshot, history);
  if ((snapshot.status ?? 0) >= 400) return finalJudgement(workflow, snapshot, '', taken);
  if (history.some(a => a.kind === 'click')
      && (pending || judgeAll(workflow.expect, snapshot.text) === 'met')
      && newPlatformError(workflow, snapshot, opening)) {
    return { cause: 'expectation-not-met', detail: 'The page shows an error that appeared after input.', taken };
  }
  if (!pending) return undefined;
  if (limit !== undefined) {
    return { cause: 'budget-exhausted', detail: `The budget of ${limit} steps ended before the next named action.`, taken };
  }
  return { cause: 'runner-failure', detail: 'A named action remains unfinished.', taken };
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
  reading?: Reading, hide: (text: string) => string = (s) => s,
): AttemptResult {
  const why = `Stopped at its budget of ${limit} ${limit === 1 ? 'step' : 'steps'}: ` +
    'the page it reached does not show what was expected.';
  const judged = finalJudgement(workflow, snapshot, why, taken, reading, hide);
  if (judged.cause === 'succeeded' || judged.cause === 'application-error') return judged;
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
 *
 * `reading` is what a model decided about the same page. Without one the words
 * decide.
 */
export function finalJudgement(
  workflow: Workflow, snapshot: Snapshot, why: string, taken: readonly string[],
  reading?: Reading, hide: (text: string) => string = (s) => s,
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
  const local = judgeAll(workflow.expect, snapshot.text);
  // The words are there and an error is too. It may be an old one in a list, or
  // the answer to what the workflow just did. Only a quote says which counts.
  const beside = local === 'unclear' && failureSentence(snapshot.text) !== undefined
    && workflow.expect.some((e) => !quotedParts(e).length && !expectsFailure(e));
  const judged = local === 'unmet' ? local : beside && reading?.judgement === 'met' ? 'unclear' : reading?.judgement ?? local;
  switch (judged) {
    case 'met':
      return { cause: 'succeeded', detail: reading ? proof(reading) : found(workflow.expect), taken };
    case 'unmet': {
      const unmet = workflow.expect.filter((e) => judgeAll([e], snapshot.text) === 'unmet');
      const names = (unmet.length ? unmet : workflow.expect).map((e) => listExpectations([e]));
      const missing = names.length === 1 ? names[0] + ' was not found.'
        : names.slice(0, -1).join(', ') + ' and ' + names.at(-1) + ' were not found.';
      const error = failureSentence(snapshot.text) !== undefined;
      const detail = error ? 'The page shows an error rather than what was expected. ' +
        (unmet.some((e) => quotedParts(e).length) ? missing : '')
        : reading ? contradiction(reading) : missing + ' ' + why;
      return { cause: 'expectation-not-met', detail: hide(detail), taken };
    }
    default: {
      if (workflow.expect.length === 0) {
        return {
          cause: 'page-unreadable',
          detail: workflow.openOnly && failureSentence(snapshot.text) !== undefined
            ? 'The page opened and shows an error.'
            : workflow.openOnly
            ? 'The page opened. It still needs an inspection and a comparison with the version before this change.'
            : 'This workflow does not say what must be true at the end, so it can neither pass nor fail. Write that under expect.',
          taken,
        };
      }
      if (beside) {
        return { cause: 'page-unreadable', detail: 'The page also shows an error, so this was not decided. If the error does not matter here, put the words you expect in double quotes.', taken };
      }
      // An expectation nothing could ever match is named, rather than left for
      // the reader to infer from an unverified row. The advice below is true
      // when the page is the hard part and actively misleading when the
      // expectation is: it sends somebody to look at a page that may be showing
      // exactly what was asked for.
      if (reading?.answers.some((a) => a.why !== undefined)) {
        return { cause: 'page-unreadable', detail: openQuestions(reading), taken };
      }
      const blind = unmatchable(workflow.expect);
      const advice = undecidedAdvice(workflow.expect, snapshot.text, 'page');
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
          : advice !== undefined ? `${advice} ${why} ${unreadable}`
          : `${why} ${unreadable} To check this, add a model key, or put the exact words of the page in quotes.`,
        taken,
      };
    }
  }
}

/** reproduction turns what the agent did into steps a person can follow. */
/** RawWorkflowResult is one workflow's run before its free text is finalised. */
export interface RawWorkflowResult {
  readonly controlLeaves?: WorkflowResult['controlLeaves'];
  readonly controlVerdicts?: readonly Outcome['verdict'][];
  readonly scheduling?: NonNullable<WorkflowResult['scheduling']>;
  readonly alternatives?: readonly string[];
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
  readonly refused?: readonly RefusedRequest[];
  readonly serverErrors?: readonly ServerError[];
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
  const scrub = (text: string) => scrubReported(text, known);
  // The attempts carry each attempt's own detail, which is the text the sign in
  // and the page wrote, so they are scrubbed with the outcome that holds them.
  const scrubbed: Outcome = {
    ...raw.outcome,
    // A detail quotes what stood on the page, and a quote is cut somewhere.
    detail: hideQuoted(scrub(raw.outcome.detail), known),
    attempts: raw.outcome.attempts.map((a) => ({ ...a, detail: hideQuoted(scrub(a.detail), known) })),
  };
  const observed = raw.observed;
  return {
    workflow: raw.workflow.name,
    ...(raw.controlLeaves ? { controlLeaves: raw.controlLeaves.map(leaf => ({
      labels: leaf.labels.map(scrub), status: leaf.status,
    })) } : {}),
    ...(raw.controlVerdicts ? { controlVerdicts: raw.controlVerdicts } : {}),
    ...(raw.alternatives ? { alternatives: raw.alternatives.map(scrub) } : {}),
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
    ...(raw.refused?.length ? { refused: raw.refused } : {}),
    ...(raw.scheduling ? { scheduling: raw.scheduling } : {}),
    ...(raw.serverErrors?.length ? { serverErrors: raw.serverErrors } : {}),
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
    ...(workflow.expect.length > 0 ? [`Expected: ${listExpectations(workflow.expect)}`] : []),
    `Got: ${outcome.detail}`,
  ];
}

export type { Page };
