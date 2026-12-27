// An exploration is a goal without a script.
//
// A workflow says what to do and what proves it happened, and the runner's job
// is to reach a declared outcome. An exploration says only "upgrade to the
// paid plan" and then wanders: it reads the page, chooses somewhere to go,
// goes there, and writes down every place the application cost it effort. It
// answers the question a declared workflow cannot ask, which is "nothing
// broke, so why would somebody give up here".
//
// Three rules shape everything below.
//
// It is reproducible. Every choice comes from a seeded generator and every
// duration from an injected clock, so the same seed against the same
// application takes the same path, step for step. An exploration that found
// something and cannot be replayed is a bug report nobody can act on, and an
// unseeded Math.random in the decision path is the whole difference.
//
// It never counts against the change. Nobody declared what this application
// was supposed to do on the pages it wandered onto, so a friction finding is
// an observation, not a defect in the pull request. The verdict is PASS and
// the exit code is zero, always. See VERDICT_FOR_CAUSE in verdict.ts.
//
// It does not break things. An exploration signs in as a real persona with
// real permissions on a real branch. It will not press a control that looks
// like it destroys state, and it says in `missing` which ones it refused, so
// an unexplored corner reads as unexplored rather than as clean.

import { DEFAULT_VIEWPORT, Session, clipReported } from './browser.ts';
// The surface an exploration reads and drives. A test passes a fake that
// implements these, so the scrub and the sign in leg are proven on the real
// exploration code rather than on a copy of it.
type ExploreSession = Pick<Session, 'page' | 'snapshot' | 'close' | 'reached' | 'markSignedIn'>
  & Partial<Pick<Session, 'sameAddressLink'>>;
import { signIn, credentialsOf, type Persona } from './login.ts';
import type { InboxSource } from './inbox.ts';
import { systemClock, type Clock } from './clock.ts';
import { Seeded } from './random.ts';
import {
  chosen, freshIdentity, identityValueFor, judge, keywords,
  type Identity, type Snapshot,
} from './workflow.ts';
import { classify, type Attempt, type Cause, type Outcome } from './verdict.ts';
import { nullSink, type LiveSink } from './live.ts';
import { identityValues, reduceURL, redactTyped, scrubReported } from './observe.ts';

/** What an exploration is asked to pursue. */
export interface Goal {
  readonly name: string;
  /** goal is the sentence, written the way somebody would say it out loud.
   *  "Upgrade from the free plan to the paid one." */
  readonly goal: string;
  readonly persona?: string;
  readonly startPath?: string;
  readonly maxSteps?: number;
  /** seed decides every choice. The same seed takes the same path. */
  readonly seed: string;
  /** slowMs is how long a step may take before it is reported as friction. */
  readonly slowMs?: number;
  /** maxMs is a time budget a call added beside the step budget. The run stops
   *  at whichever ends first. Absent means steps alone bound the run. */
  readonly maxMs?: number;
  /** viewport is the window a call asked for. Absent means the default. */
  readonly viewport?: Viewport;
  /** focus is a sentence whose words decide which controls are pressed first.
   *  It is never judged against: the goal is what the run is measured by, and
   *  a call that could move it could make any run pass. */
  readonly focus?: string;
  /** steered is the command line flags that point a replay the same way this
   *  run was pointed, rendered by the engine. Absent when nothing was steered. */
  readonly steered?: string;
}

/** Viewport is the window an exploration runs in. */
export interface Viewport {
  /** name is phone, tablet, desktop or custom, and empty for the default. */
  readonly name: string;
  readonly width: number;
  readonly height: number;
  /** mobile is a touch screen and a phone's user agent as well as the size. */
  readonly mobile: boolean;
}

/** Kind names one way an application costs somebody effort without failing.
 *
 * Seven of them, and every one is decided from something the runner actually
 * measured rather than from a judgement about what a user would feel. That
 * constraint is why there is no "confusion" and no "frustration" here: this
 * layer can see a control that did nothing and a page it came back to twice,
 * and it cannot see a person's patience. A taxonomy naming things it cannot
 * observe would produce findings nobody can check.
 */
export type Kind =
  /** A control was activated and nothing about the page changed. */
  | 'no_effect'
  /** A page offered nothing that had not already been tried. */
  | 'dead_end'
  /** The path came back to a page it had already left. */
  | 'revisit'
  /** The page carries interactive elements with no accessible name. */
  | 'unnamed_control'
  /** A step took longer than the goal allows. */
  | 'slow_response'
  /** A control could not be pressed because something covered it or the page
   *  would not let it be reached. */
  | 'unpressable_control'
  /** The whole exploration never found what it was looking for. */
  | 'goal_unreached';

/** AllKinds is every kind, in the order the documentation lists them.
 *
 * Kept so the docs page and the code cannot drift, the way
 * insights.AllRules() is. A test walks this list against the Go mirror and
 * against the published page. */
export function allKinds(): readonly Kind[] {
  return [
    'no_effect', 'dead_end', 'revisit', 'unnamed_control',
    'slow_response', 'unpressable_control', 'goal_unreached',
  ];
}

/** How sure the run is. Two values, because a third would be a guess.
 *
 * `high` means the runner measured it: the page did not change, the element
 * had no name, the step took this many milliseconds. `medium` means it
 * inferred it from the goal's words, which is a heuristic and says so. */
export type Confidence = 'high' | 'medium';

/** Finding is one thing an exploration ran into.
 *
 * Every field exists so that somebody can go and look. `url` and `control`
 * locate it the way a person would search for it, and `step` indexes the
 * journey, so the finding opens where it happened rather than somewhere in a
 * trace. A finding that says "users hesitate on this page" and names neither
 * is a complaint, not a report.
 */
export interface Finding {
  readonly kind: Kind;
  readonly url: string;
  /** control is the accessible name of the element, when one element is
   *  responsible. Absent for a finding about a whole page or a whole run. */
  readonly control?: string;
  readonly step: number;
  readonly confidence: Confidence;
  /** detail says what happened. fix says what to do about it. */
  readonly detail: string;
  readonly fix: string;
  /** measuredMs is the duration behind a slow_response, so the threshold and
   *  the reading can both be shown. Zero elsewhere. */
  readonly measuredMs: number;
}

/** Move is one concrete thing the exploration did.
 *
 * Accessible names as plain strings rather than the RegExp an Action carries,
 * because this is what crosses the boundary into Go and gets compiled into a
 * declared workflow. A pattern that serialises to its own source and has to be
 * parsed back is a shape nobody can hand-edit. */
export type Move =
  | { readonly kind: 'goto'; readonly url: string }
  | { readonly kind: 'fill'; readonly field: string; readonly value: string }
  | { readonly kind: 'click'; readonly control: string };

/** Exploration is what one goal produced. */
export interface Exploration {
  readonly name: string;
  readonly goal: string;
  readonly seed: string;
  /** persona, startPath and viewport are how the run was actually pointed,
   *  rather than how the manifest declared it. A call can steer all three, and
   *  a finding on a phone as a viewer is not the same finding on a desktop as
   *  the owner. persona is the account used, empty when nobody signed in. */
  readonly persona: string;
  readonly startPath: string;
  readonly viewport: Viewport;
  /** focus is the sentence the call steered with, absent when it did not. */
  readonly focus?: string;
  readonly outcome: Outcome;
  /** reached says whether the goal's own words ever appeared on a page. */
  readonly reached: boolean;
  /** steps is the prose account, the same shape a workflow's is. */
  readonly steps: readonly string[];
  /** journey is the same path in a form that can be replayed and compiled. */
  readonly journey: readonly Move[];
  readonly findings: readonly Finding[];
  readonly visited: readonly string[];
  /** missing names what was not explored, and why. An exploration that
   *  refused half the application must never read as a clean bill of health. */
  readonly missing: readonly string[];
  readonly evidence: {
    readonly video?: string;
    readonly trace?: string;
    readonly screenshot?: string;
    readonly console: readonly string[];
    readonly failed: readonly string[];
    /** dom is the rendered text of each page this exploration stood on, and
     *  responses is the bounded body of each same-origin text response it
     *  received. The engine's canary_leak family folds them into the streams it
     *  scans for a secret by shape, so a Stripe key or a private key that
     *  reached a response is caught from a real run. They stay inside the
     *  engine as evidence; a finding reports a location and a kind, never a
     *  captured byte. Empty when nothing was captured, which a family reads as
     *  "not handed evidence" rather than "found none". */
    readonly dom: readonly string[];
    readonly responses: readonly string[];
  };
  /** observations are the structured per-persona authorization readings this
   *  exploration made against the twin: which persona reached which object
   *  class at which route, what the twin answered, and whether the object's
   *  planted canary came back. The engine's authz family reads them to decide
   *  access control by content presence rather than by status code. Every field
   *  is a bounded location, an identity comparison or a flag, and none is a raw
   *  value: content presence is the golden canary's verdict, decided here inside
   *  the run and emitted as a flag, never the body. Absent until the run has the
   *  ownership and canary metadata to make a reading, which the engine fails
   *  closed on rather than reading as "no violation". The field name and shape
   *  mirror the engine's explore.Observation exactly; the boundary test holds
   *  the two in lockstep. */
  readonly observations?: readonly Observation[];
  /** requests are the ingress requests this exploration's browser actually
   *  reached, every method and location, deduped. The engine's observedRoutes
   *  folds them into the routes the injection family fuzzes, so a POST or fetch
   *  API route is exercised and not only a GET page navigation, which is where
   *  most real injection lives. A location, never a value: the runner strips
   *  anything it typed, and the engine reduces the query to parameter names
   *  before a route can leave it. Empty when the exploration reached nothing. */
  readonly requests: readonly Request[];
  readonly durationMs: number;
}

/** Request is one reached ingress request, the wire form the engine's injection
 *  family's observed-route source consumes. It is a method and a location, never
 *  a captured body: path carries the query for the engine to reduce to parameter
 *  names, and method is what lets a POST or fetch route be fuzzed and not only a
 *  GET navigation. The field names and shape mirror the engine's explore.Request
 *  exactly, so the shape cannot drift across the boundary. */
export interface Request {
  readonly method: string;
  readonly path: string;
}

/** Observation is one per-persona authorization reading the runner made against
 *  the twin, the wire form the engine's authz family consumes. It carries a
 *  bounded location, the acting and owning identities so a boundary crossing can
 *  be decided, the status the reach returned, and the two flags a sound reading
 *  needs: whether the object's planted canary was present, and whether the
 *  object was seeded before the reach so a refusal proves a boundary held rather
 *  than that the id was invented. No field is a raw value: route is a template,
 *  objectClass is a category label, and content presence is the golden canary's
 *  verdict, never the body. The field names mirror the engine's
 *  explore.Observation and security.RawObservation exactly. */
export interface Observation {
  readonly route: string;
  readonly method: string;
  readonly anonymous?: boolean;
  readonly actorTenant?: string;
  readonly actorUser?: string;
  readonly actorRole?: string;
  readonly objectClass?: string;
  readonly ownerTenant?: string;
  readonly ownerUser?: string;
  readonly ownerRole?: string;
  readonly status: number;
  readonly victimContentPresent?: boolean;
  readonly setupConfirmed?: boolean;
}

/** Controls an exploration will not press.
 *
 * It runs as a real persona against a real branch with real permissions, and
 * a wandering agent that presses "Delete workspace" on step three has removed
 * the thing every later step would have explored. Signing out is the same
 * defect in a quieter form: every page after it is the logged out one, and the
 * run reports an application with no features.
 *
 * Refusals are recorded rather than silent, so the report says which corners
 * were left alone.
 */
export const DESTRUCTIVE: readonly RegExp[] = [
  /^(sign out|log out|logout|sign off)$/i,
  /\b(delete|destroy|erase|wipe)\b/i,
  // What is ended may stand a few words further on: "Cancel your current plan". A
  // menu or a panel that is closed ends nothing.
  /\b(?:deactivate|disable|terminate|close|cancel)\s+(?:(?!(?:and|or|to)\b)\S+\s+){0,3}(?:account|subscription|plan|membership|trial|workspace|organi[sz]ation)s?\b(?!\s+(?:menu|switcher|picker|panel|sidebar|drawer|dialog|form|details|settings|preview|comparison|summary|banner|notice|message|changes)\b)/i,
  // "Leave plans" is a page where people work, so these two end fewer things.
  /^(?:end|leave)\s+(?:(?!(?:and|or|to)\b)\S+\s+){0,3}(?:subscription|membership|trial|workspace|organi[sz]ation)s?\b/i,
  /\bremove\b/i,
  /\brevoke\b/i,
];

const DEFAULT_STEPS = 40;
const DEFAULT_SLOW_MS = 3_000;

/** Explorer is the decision and detection half, with no browser in it.
 *
 * Separated so that the taxonomy can be tested against a scripted sequence of
 * pages in milliseconds rather than against a real browser, and so that the
 * reproducibility test can prove two runs of a seed agree without launching
 * chromium twice. The browser half is exploreOne below.
 */
export class Explorer {
  readonly #goal: Goal;
  readonly #identity: Identity;
  readonly #secrets: string[];
  readonly #rng: Seeded;
  readonly #slowMs: number;
  readonly #goalWords: readonly string[];
  readonly #focusWords: readonly string[];

  /** controlsAt is every control seen at a URL, unioned across visits. */
  readonly #controlsAt = new Map<string, string[]>();
  readonly #pressed = new Set<string>();
  readonly #filled = new Set<string>();
  readonly #exhausted = new Set<string>();
  /** signatures maps a page's shape to the step it was first seen at. */
  readonly #signatures = new Map<string, number>();
  readonly #reportedRevisit = new Set<string>();
  readonly #reportedUnnamed = new Set<string>();
  /** everSeen is the goal's words that appeared on some page, so a run that
   *  did not arrive can say which of them were nowhere at all. */
  readonly #everSeen = new Set<string>();
  readonly #visited: string[] = [];

  readonly #findings: Finding[] = [];
  readonly #missing: string[] = [];
  readonly #refused = new Set<string>();

  #reached = false;

  // No clock here on purpose. Durations are measured around the action by
  // pursue, which is the only place that knows when one started, and a clock
  // stored here as well would be a second time source nothing reads.
  constructor(goal: Goal, secrets: readonly string[] = []) {
    this.#goal = goal;
    this.#secrets = [...secrets];
    this.#rng = new Seeded(goal.seed);
    // Derived from the seed rather than from the wall clock, which is the
    // trade this design makes on purpose: the same seed types the same email
    // address, so replaying a sign up against a stateful application is the
    // second sign up of the same person and the application is right to refuse
    // it. Fresh data and a path that repeats cannot both be had from one seed,
    // and the path that repeats is the one an exploration exists for.
    this.#identity = freshIdentity(goal.seed);
    this.#slowMs = goal.slowMs ?? DEFAULT_SLOW_MS;
    this.#goalWords = keywords(goal.goal);
    this.#focusWords = keywords(goal.focus ?? '');
  }

  /** redact removes anything this exploration typed from a URL it reports.
   *
   * A form submitted with GET puts every field in the address bar, and that
   * address then travels into a finding, a compiled workflow description and a
   * pull request comment. Here the values are a reserved test address and
   * Stripe's test card, but the mechanism does not care what was typed, and
   * the engine's redactor cannot help because it never sees a runner URL. The
   * agent knows exactly what it typed, which makes this the one place the
   * removal is precise rather than a guess at what looks sensitive.
   */
  redact(url: string): string {
    return reduceURL(redactTyped(this.#identity, url), [...identityValues(this.#identity), ...this.#secrets]);
  }

  get findings(): readonly Finding[] { return this.#findings; }
  get missing(): readonly string[] { return this.#missing; }
  get visited(): readonly string[] { return this.#visited.map((u) => this.redact(u)); }
  get reached(): boolean { return this.#reached; }

  /** observe records what the page itself says, before anything is done to it.
   *
   * Returns true when the goal is visibly satisfied, which ends the run. */
  observe(snapshot: Snapshot, step: number): boolean {
    const url = snapshot.url;
    if (!this.#visited.includes(url)) this.#visited.push(url);

    const seen = this.#controlsAt.get(url) ?? [];
    for (const control of snapshot.controls) {
      if (!seen.includes(control)) seen.push(control);
    }
    this.#controlsAt.set(url, seen);

    // Every page the exploration stands on is registered here rather than in
    // settle, and the first step it was seen at wins. Registering only what an
    // action landed on left the starting page out of the map entirely, so a
    // path that went out and came straight back to where it began was the one
    // loop the revisit detector could not see.
    const sig = signature(snapshot);
    if (!this.#signatures.has(sig)) this.#signatures.set(sig, step);

    if (snapshot.unnamed > 0 && !this.#reportedUnnamed.has(url)) {
      this.#reportedUnnamed.add(url);
      this.#findings.push({
        kind: 'unnamed_control',
        url: this.redact(url),
        step,
        confidence: 'high',
        detail:
          `${snapshot.unnamed} interactive ${snapshot.unnamed === 1 ? 'element has' : 'elements have'} ` +
          `no accessible name on this page, so neither a screen reader nor an agent can say what ` +
          `${snapshot.unnamed === 1 ? 'it does' : 'they do'}.`,
        fix:
          'Give each one an aria-label, a title, or visible text. An icon on its own is a control ' +
          'only for somebody who can see it.',
        measuredMs: 0,
      });
    }

    const text = snapshot.text.toLowerCase();
    for (const word of this.#goalWords) {
      if (text.includes(word)) this.#everSeen.add(word);
    }

    if (judge(this.#goal.goal, snapshot.text, true) === 'met') {
      this.#reached = true;
      return true;
    }
    return false;
  }

  /** decide chooses the next move, or undefined when there is nothing left.
   *
   * Filling comes before pressing for the same reason it does in the declared
   * planner: a form submitted with a field still empty produces a validation
   * error that looks exactly like a broken application.
   */
  decide(snapshot: Snapshot, step: number): Move | undefined {
    const url = snapshot.url;

    for (const field of snapshot.fields) {
      if (field.filled) continue;
      // A checkbox named "Email me updates" matches the email rule, and typing
      // into a checkbox, a radio or a dropdown throws. The throw was reported
      // as a control the application did not let a person reach.
      if (chosen(field.type)) continue;
      const key = `${url}|${field.name}`;
      if (this.#filled.has(key)) continue;
      const value = identityValueFor(field.name, this.#identity);
      if (value === undefined) continue;
      this.#filled.add(key);
      return { kind: 'fill', field: field.name, value };
    }

    const candidates = this.#candidates(url);
    if (candidates.length > 0) {
      const control = this.#choose(candidates);
      this.#pressed.add(`${url}|${control}`);
      return { kind: 'click', control };
    }

    // A dead end is a page that offers no way onward at all, not a page whose
    // controls this run happens to have tried already.
    //
    // Reporting the second was the first thing running this against a real
    // application got wrong. Every exploration ends by exhausting the page it
    // started on, so every run produced a dead end on its own front page, and
    // a finding that fires on every run regardless of the application is a
    // finding people learn to skip. What is worth reporting is a page somebody
    // arrives at with a goal in mind and cannot advance from, which is the
    // shape of "nothing broke and I left".
    if (this.#offered(url).length === 0) {
      this.#findings.push({
        kind: 'dead_end',
        url: this.redact(url),
        step,
        confidence: 'high',
        detail: snapshot.controls.length === 0 && snapshot.fields.length === 0
          ? 'This page offers no control and no field, so there is no way onward from it and no ' +
            'way back that says where you are.'
          : `The only things this page offers are ${describe(snapshot)}, and none of them leads ` +
            `anywhere: they are controls an exploration must not press, such as signing out or ` +
            `deleting something.`,
        fix:
          'If somebody can reach this page while trying to ' +
          `${lowerFirst(this.#goal.goal)} then it needs a way onward from here, or a way back ` +
          'that says where they are.',
        measuredMs: 0,
      });
    }
    this.#exhausted.add(url);

    // Back to the earliest page that still has something unexplored, chosen by
    // visit order rather than at random so that the path stays readable and
    // the same seed produces the same backtrack. Navigation is by URL rather
    // than by the browser's history, because history depends on how the page
    // was reached and a replay would not reproduce it.
    for (const previous of this.#visited) {
      if (previous === url) continue;
      if (this.#candidates(previous).length === 0) continue;
      return { kind: 'goto', url: previous };
    }
    return undefined;
  }

  /** settle records what the move did.
   *
   * `elapsedMs` is measured by the caller from the injected clock, so a test
   * decides how slow a page was rather than having to make one genuinely slow.
   */
  settle(
    move: Move, before: Snapshot, after: Snapshot, elapsedMs: number, step: number,
    sameAddress = false,
  ): void {
    if (elapsedMs > this.#slowMs) {
      this.#findings.push({
        kind: 'slow_response',
        url: this.redact(before.url),
        ...(move.kind === 'click' ? { control: move.control } : {}),
        step,
        confidence: 'high',
        detail:
          `${describeMove(move)} took ${elapsedMs} ms, above the ${this.#slowMs} ms this goal ` +
          `allows a single step.`,
        fix:
          'Either make it answer faster, or show something while it works. A control that looks ' +
          'inert for three seconds gets pressed again.',
        measuredMs: elapsedMs,
      });
    }

    const beforeSig = signature(before);
    const afterSig = signature(after);

    if (move.kind === 'click' && beforeSig === afterSig && !sameAddress) {
      this.#findings.push({
        kind: 'no_effect',
        url: this.redact(before.url),
        control: move.control,
        step,
        confidence: 'high',
        detail:
          `Pressing "${move.control}" changed nothing: same address, same controls, same fields, ` +
          `same text.`,
        fix:
          'Either it should do something and does not, or it should say why it cannot. A control ' +
          'that silently does nothing is the one people press four times.',
        measuredMs: 0,
      });
    }

    const first = this.#signatures.get(afterSig);
    // Only when the page was left and came back. A page whose first sighting
    // is this same step is the one the move started from, which is a no_effect
    // and already reported above; counting it here as well would make one
    // problem read as two.
    if (
      first !== undefined && first < step && !this.#reportedRevisit.has(afterSig)
      && !(move.kind === 'click' && sameAddress && after.url === before.url)
    ) {
      this.#reportedRevisit.add(afterSig);
      this.#findings.push({
        kind: 'revisit',
        url: this.redact(after.url),
        ...(move.kind === 'click' ? { control: move.control } : {}),
        step,
        confidence: 'medium',
        detail:
          `${describeMove(move)} arrived back at the page from step ${first}, unchanged. The path ` +
          `to ${lowerFirst(this.#goal.goal)} loops through here.`,
        fix:
          'Somebody following this route ends up where they started with nothing to show for it. ' +
          'Check where this control is meant to lead.',
        measuredMs: 0,
      });
    }
  }

  /** unpressable records a control the page would not let the runner press.
   *
   * A control that is covered, hidden or otherwise not actionable is a fact
   * about the application, not a failed run. Recording it here lets the
   * exploration keep going and keeps every other finding it had already made.
   */
  unpressable(move: Move, err: unknown, url: string, step: number): void {
    const control = move.kind === 'click' ? move.control : move.kind === 'fill' ? move.field : url;
    this.#findings.push({
      kind: 'unpressable_control',
      url: this.redact(url),
      control,
      step,
      confidence: 'high',
      detail: `${describeMove(move)} could not be done: ${unpressableReason(err)}.`,
      fix:
        'Make sure the control is visible and not covered by another element, so a person ' +
        'can reach it as well as a screen reader or an agent.',
      measuredMs: 0,
    });
  }

  /** refuse records a control the exploration would not press. */
  refuse(control: string, url: string): void {
    if (this.#refused.has(control)) return;
    this.#refused.add(control);
    this.#missing.push(
      `Did not press "${control}" on ${url}: it looks like it destroys state, and an exploration ` +
      `must not remove the thing the rest of the run would have looked at.`,
    );
  }

  /** finish records what the run as a whole did not manage.
   *
   * The words that never appeared are named, and that detail is the whole
   * value of this finding. Whether the goal was reached is decided by matching
   * its words against the page, so a goal that describes where somebody
   * started, "upgrade from the free plan to the paid one", can be satisfied by
   * a page saying "your workspace is on the paid plan" and still read as
   * unreached, because free and upgrade are nowhere on it. Running this
   * against a real application produced exactly that, and a finding that only
   * said "never reached" sent the reader looking for a missing feature when
   * the answer was four words in the goal. Naming them makes the two cases
   * tell themselves apart in a second.
   */
  finish(step: number, lastURL: string): void {
    if (this.#reached) return;
    const never = this.#goalWords.filter((w) => !this.#everSeen.has(w));
    this.#findings.push({
      kind: 'goal_unreached',
      url: this.redact(lastURL),
      step,
      confidence: 'medium',
      detail:
        `${step} ${step === 1 ? 'step' : 'steps'} across ` +
        `${this.#visited.length} ${this.#visited.length === 1 ? 'page' : 'pages'} and no page ` +
        `carried enough of the goal's words to say it had happened. ` +
        (never.length > 0
          ? `These never appeared anywhere: ${never.join(', ')}.`
          : `Every word appeared somewhere, but never enough of them on one page.`),
      fix:
        'If those words describe where somebody started rather than where they end up, rewrite ' +
        'the goal to describe the finished state and run it again. Otherwise the path is longer ' +
        'than the budget or not discoverable from here: raise the budget or set start_path ' +
        'closer, and if neither helps, that is the finding.',
      measuredMs: 0,
    });
  }

  /** offered is every control at a URL an exploration is willing to press,
   *  whether or not it has pressed it yet. */
  #offered(url: string): string[] {
    return (this.#controlsAt.get(url) ?? []).filter((c) => !destructive(c));
  }

  #candidates(url: string): string[] {
    return this.#offered(url).filter((c) => !this.#pressed.has(`${url}|${c}`));
  }

  /** choose picks among the candidates, preferring the ones the goal names.
   *
   * A control whose name shares a word with the goal is where a person would
   * go, so it goes first. A word from the call's focus outranks any number of
   * the goal's, because a call that named a focus has said where to look
   * first, and the goal's words still order what the focus says nothing about. Among equals the seeded generator decides, and the
   * list is sorted before it does, because a set iterated in insertion order
   * would make the choice depend on the order the DOM happened to be in.
   */
  #choose(candidates: readonly string[]): string {
    let best = -1;
    let tied: string[] = [];
    for (const control of [...candidates].sort()) {
      const score = this.#relevance(control);
      if (score > best) {
        best = score;
        tied = [control];
      } else if (score === best) {
        tied.push(control);
      }
    }
    return this.#rng.pick(tied) ?? tied[0]!;
  }

  #relevance(control: string): number {
    const name = control.toLowerCase();
    const goal = this.#goalWords.filter((w) => name.includes(w)).length;
    const focus = this.#focusWords.filter((w) => name.includes(w)).length;
    return focus * (this.#goalWords.length + 1) + goal;
  }
}

/** destructive reports whether a control should be left alone. */
export function destructive(control: string): boolean {
  return DESTRUCTIVE.some((p) => p.test(control));
}

/** signature is a page's shape, for deciding whether anything changed.
 *
 * The visible text is included by its hash rather than in full, because a page
 * that differs only in a timestamp is a different page and the exploration
 * should say so, and because carrying whole documents in a set would make the
 * memory of a long run the size of the site.
 */
export function signature(s: Snapshot): string {
  return [
    s.url,
    s.title,
    [...s.controls].sort().join(''),
    s.fields.map((f) => `${f.name}:${f.filled}`).sort().join(''),
    String(s.unnamed),
    hash(s.text),
  ].join('');
}

/** hash is FNV-1a over the page text, in hex. Not a checksum anybody verifies:
 *  it exists so two identical pages compare equal cheaply. */
function hash(s: string): string {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h.toString(16);
}

function describe(snapshot: Snapshot): string {
  const parts: string[] = [];
  if (snapshot.fields.length > 0) {
    parts.push(`fields ${snapshot.fields.map((f) => f.name).join(', ')}`);
  }
  if (snapshot.controls.length > 0) {
    parts.push(`controls ${snapshot.controls.slice(0, 8).join(', ')}`);
  }
  return parts.length > 0 ? parts.join(' and ') : 'nothing at all';
}

/** describeMove is one move, in the words a person would use. */
export function describeMove(move: Move): string {
  switch (move.kind) {
    case 'goto': return `Opening ${move.url}`;
    case 'fill': return `Filling ${move.field}`;
    case 'click': return `Pressing "${move.control}"`;
  }
}

function surfaceGone(err: unknown): boolean {
  const message = err instanceof Error ? err.message : String(err);
  return /target page, context or browser has been closed|target closed|browser has been closed|page crashed|target crashed|frame was detached|protocol error/i.test(message);
}

/** unpressableReason turns a thrown action error into a short reason.
 *
 * Playwright wraps messages in ANSI codes and appends a long call log. Neither
 * belongs in a report. When Playwright names the element covering the control,
 * keep that name; otherwise keep only the first line before the call log. */
function unpressableReason(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  const clean = raw.replace(/\u001b\[[0-9;]*m/g, '');
  const cover = clean.match(/\n\s*-\s+(.+?)\s+(?:from\s+.+?\s+subtree\s+)?intercepts pointer events/);
  if (cover) return `${cover[1]} intercepts pointer events`;
  const head = clean.split('Call log:')[0]?.trim() ?? '';
  const first = head.split('\n')[0]?.trim() ?? '';
  return first.length > 0 ? first : 'the control could not be pressed';
}

function lowerFirst(s: string): string {
  const trimmed = s.trim().replace(/\.$/, '');
  return trimmed.charAt(0).toLowerCase() + trimmed.slice(1);
}

/** Surface is the page an exploration drives.
 *
 * An interface rather than the Session directly, so that the loop below is the
 * loop a test runs. A test that drove a copy of this logic against scripted
 * pages would prove the copy correct and nothing else, which is how a
 * taxonomy ends up tested and the thing that emits it does not.
 */
export interface Surface {
  snapshot(): Promise<Snapshot>;
  goto(url: string): Promise<void>;
  fill(field: string, value: string): Promise<void>;
  click(control: string): Promise<void>;
  /** sameAddress reports whether a control is a link to the current address.
   *  Absent means the surface cannot tell, and the move is treated as any
   *  other click. */
  sameAddress?(control: string): Promise<boolean>;
}

/** Pursuit is what driving one goal produced, before the verdict is decided. */
export interface Pursuit {
  readonly explorer: Explorer;
  readonly steps: readonly string[];
  readonly journey: readonly Move[];
  /** taken is how many steps were spent, which the goal_unreached finding
   *  reports and a budget is judged against. */
  readonly taken: number;
  readonly lastURL: string;
}

/** pursue drives one goal against one surface until it runs out of steps,
 *  reaches the goal, or has nothing left it has not tried. */
export async function pursue(
  goal: Goal, surface: Surface, clock: Clock = systemClock,
  onStep: (text: string, url: string) => void = () => {},
  secrets: readonly string[] = [],
): Promise<Pursuit> {
  const explorer = new Explorer(goal, secrets);
  const journey: Move[] = [];
  // Every step lands in the transcript and reaches a watcher in one place, so
  // the two cannot drift. The url is the best one known when the step happened.
  const steps: string[] = [];
  const record = (text: string, url: string) => { steps.push(text); onStep(text, url); };

  const start = goal.startPath ?? '/';
  // Measured from before the first page opens, because a time budget is what
  // the whole run may cost somebody waiting on it, and the first page counts.
  const begun = clock.monotonicMs();
  await surface.goto(start);
  journey.push({ kind: 'goto', url: start });
  record(`Open ${start}`, start);

  const limit = goal.maxSteps ?? DEFAULT_STEPS;
  let lastURL = start;
  let step = 0;
  for (; step < limit; step++) {
    if (goal.maxMs !== undefined && clock.monotonicMs() - begun >= goal.maxMs) {
      record(`The time budget of ${goal.maxMs} ms ran out.`, lastURL);
      break;
    }
    const before = await surface.snapshot();
    lastURL = before.url;
    // Refusals are recorded from what the page offers, not from what was
    // chosen, so the report names every destructive control the exploration
    // walked past rather than only the ones it happened to reach for.
    for (const control of before.controls) {
      if (destructive(control)) explorer.refuse(control, before.url);
    }
    if (explorer.observe(before, step)) {
      record(`The page now says the goal is met: ${before.url}`, before.url);
      break;
    }

    const move = explorer.decide(before, step);
    if (!move) {
      record('Nothing left to explore that had not already been tried.', before.url);
      break;
    }

    let sameAddress = false;
    if (move.kind === 'click' && surface.sameAddress) {
      sameAddress = await surface.sameAddress(move.control).catch(() => false);
    }

    const at = clock.monotonicMs();
    try {
      switch (move.kind) {
        case 'fill':
          await surface.fill(move.field, move.value);
          break;
        case 'click':
          await surface.click(move.control);
          break;
        case 'goto':
          await surface.goto(move.url);
          break;
      }
    } catch (err) {
      // A lost page or browser is the runner's failure and must still end the
      // run. A control the page would not let us press is a finding about the
      // application, so record it and keep exploring.
      if (move.kind === 'goto' || surfaceGone(err)) throw err;
      journey.push(move);
      record(describeMove(move), before.url);
      explorer.unpressable(move, err, before.url, step);
      continue;
    }
    journey.push(move);
    record(describeMove(move), before.url);

    const after = await surface.snapshot();
    explorer.settle(move, before, after, clock.monotonicMs() - at, step, sameAddress);
    lastURL = after.url;
  }

  explorer.finish(step, lastURL);
  return { explorer, steps, journey, taken: step, lastURL };
}

/** Everything an exploration run needs. */
export interface ExploreJob {
  readonly baseURL: string;
  readonly artifacts: string;
  readonly goals: readonly Goal[];
  readonly personas: readonly Persona[];
  readonly inbox?: InboxSource;
  readonly clock?: Clock;
  readonly headless?: boolean;
  /** live streams each goal's state, steps, and frames to a watcher. Defaults
   *  to a no-op sink, so an unwatched exploration is unchanged. */
  readonly live?: LiveSink;
  /** open starts one goal's browser session. Session.open by default. A test
   *  passes a fake here, so no browser is needed to prove what is reported. */
  readonly open?: (options: Parameters<typeof Session.open>[0]) => Promise<ExploreSession>;
}

/** The agent a goal shows up as in a live view: the goal name is the id, and
 *  the persona is who it explores as, empty when nobody signs in. */
function agentForGoal(job: ExploreJob, goal: Goal) {
  const persona = goal.persona ?? job.personas[0]?.name;
  return {
    id: goal.name,
    workflow: goal.goal,
    surface: 'web' as const,
    ...(persona ? { persona } : {}),
  };
}

/** explore pursues every goal and returns what each one found. */
export async function explore(job: ExploreJob): Promise<Exploration[]> {
  const sink = job.live ?? nullSink();
  for (const goal of job.goals) {
    sink.agent(agentForGoal(job, goal), 'pending');
  }
  const out: Exploration[] = [];
  for (const goal of job.goals) {
    out.push(await exploreOne(job, goal));
  }
  return out;
}

async function exploreOne(job: ExploreJob, goal: Goal): Promise<Exploration> {
  const clock = job.clock ?? systemClock;
  const started = clock.monotonicMs();
  const sink = job.live ?? nullSink();
  const desc = agentForGoal(job, goal);
  const signIns: string[] = [];
  let pursuit: Pursuit | undefined;
  let evidence: Exploration['evidence'] = { console: [], failed: [], dom: [], responses: [] };
  let attempt: Attempt;
  let session: ExploreSession | undefined;
  let signedInAs = '';
  // The values the sign in holds, which no address or free text the exploration
  // reports may carry. Every reported string is scrubbed by them at the end.
  const secrets: string[] = [];
  // The window actually opened, which is what the result reports. A viewport
  // the engine sent that is not a size is refused below rather than quietly
  // replaced with the default, because a run asked for a phone that walked a
  // desktop and said nothing would be a finding about the wrong device.
  const viewport: Viewport = goal.viewport ?? { name: '', ...DEFAULT_VIEWPORT, mobile: false };

  try {
    if (!readableViewport(viewport)) {
      throw new Error(
        `The viewport ${JSON.stringify(goal.viewport)} is not a size this runner can open.`,
      );
    }
    sink.agent(desc, 'connecting');
    const open = job.open ?? Session.open;
    session = await open({
      artifacts: job.artifacts,
      ...(job.headless === undefined ? {} : { headless: job.headless }),
      live: { sink, agent: desc.id },
      ...(goal.viewport
        ? { viewport: { width: viewport.width, height: viewport.height }, mobile: viewport.mobile }
        : {}),
    });
    sink.agent(desc, 'live');
    const page = session.page();

    const persona = job.personas.find((p) => p.name === goal.persona) ?? job.personas[0];
    if (goal.persona && !persona) {
      throw new Environment(
        `This exploration runs as ${goal.persona}, and no persona by that name is declared.`,
      );
    }
    if (persona) {
      secrets.push(...credentialsOf(persona));
      const login = await signIn(page, persona, {
        baseURL: job.baseURL,
        // The same reasoning as execute.ts: the goal's own start path is the
        // first candidate, because a protected route usually answers with the
        // sign-in screen rather than with a redirect to /login.
        ...(goal.startPath ? { signInPath: goal.startPath } : {}),
        ...(job.inbox ? { inbox: job.inbox } : {}),
      });
      secrets.push(...(login.secrets ?? []));
      signIns.push(`Sign in as ${persona.name}: ${scrubReported(login.detail, secrets)}`);
      signedInAs = persona.name;
      // Everything the session reached so far is the sign in leg, and it is
      // cleared here rather than skipped by position: a request the sign in made
      // and the page after it made again is deduplicated to its first hit, so a
      // position into the list would slice away a request made after signing in.
      session.markSignedIn();
      // A sign in that did not work is the environment's problem or the
      // application's, and either way the exploration has nothing to explore.
      // Reporting it as an exploration that found no friction would be the
      // worst of both answers.
      if (!login.ok) throw new Environment(login.detail);
    }

    const browser = session;
    pursuit = await pursue(
      { ...goal, startPath: join(job.baseURL, goal.startPath ?? '/') },
      {
        snapshot: () => browser.snapshot(),
        goto: (url) => page.goto(url),
        fill: (field, value) => page.fill(anchor(field), value),
        click: (control) => page.click(anchor(control)),
        sameAddress: async (control) =>
          browser.sameAddressLink ? await browser.sameAddressLink(anchor(control)).catch(() => false) : false,
      },
      clock,
      (text, url) => sink.step(desc.id, {
        text: scrubReported(text, secrets),
        url: reduceURL(url, secrets),
      }),
      secrets,
    );
    attempt = {
      cause: 'explored',
      detail: summarise(pursuit.explorer, pursuit.taken),
      durationMs: clock.monotonicMs() - started,
    };
  } catch (err) {
    // The same split the declared runner makes. A browser that would not open
    // is ours; a persona that could not sign in is the environment's; neither
    // is evidence about the application.
    attempt = {
      cause: err instanceof Environment ? 'environment-incomplete' : 'runner-failure',
      detail: err instanceof Error ? err.message : String(err),
      durationMs: clock.monotonicMs() - started,
    };
  } finally {
    if (session) {
      evidence = await session.close(`explore-${goal.name}`).catch(() => evidence);
    }
  }

  const outcome = classify([attempt]);
  sink.agent(desc, 'ended', outcome.verdict);
  // A goal's journey is kept for navigation with its raw addresses. What is
  // reported has each address reduced by the explorer that knows what it typed,
  // so a value the run put in a path never crosses the boundary.
  const journey: readonly Move[] = (pursuit?.journey ?? []).map((m) =>
    m.kind === 'goto' && pursuit ? { ...m, url: pursuit.explorer.redact(m.url) } : m,
  );
  return finaliseExploration({
    goal,
    persona: signedInAs,
    viewport,
    outcome,
    reached: pursuit?.explorer.reached ?? false,
    signIns,
    pursuitSteps: pursuit?.steps ?? [],
    journey,
    findings: pursuit?.explorer.findings ?? [],
    visited: pursuit?.explorer.visited ?? [],
    missing: pursuit
      ? pursuit.explorer.missing
      : [`Nothing was explored: ${attempt.detail}`],
    evidence,
    // The requests the session reached after the sign in, with the sign in leg
    // cleared by markSignedIn. Empty when nothing was explored, which
    // observedRoutes reads as simply no request source to add, never as a
    // block. redact is available only when an explorer ran, so a failed
    // exploration emits an empty list.
    requests: pursuit
      ? (session?.reached() ?? []).map(
        (r) => ({ method: r.method, path: pursuit.explorer.redact(r.path) }),
      )
      : [],
    durationMs: clock.monotonicMs() - started,
  }, secrets);
}

/** RawExploration is one goal's run before its free text is finalised. */
export interface RawExploration {
  readonly goal: Goal;
  readonly persona: string;
  readonly viewport: Viewport;
  readonly outcome: Outcome;
  readonly reached: boolean;
  readonly signIns: readonly string[];
  readonly pursuitSteps: readonly string[];
  readonly journey: readonly Move[];
  readonly findings: readonly Finding[];
  readonly visited: readonly string[];
  readonly missing: readonly string[];
  readonly evidence: Exploration['evidence'];
  readonly requests: readonly Request[];
  readonly durationMs: number;
}

/** finaliseExploration is the one place an exploration's free text is scrubbed,
 *  by everything the sign in held or minted. Pure: the secrets come in, so a
 *  test can drive every field through it.
 *
 *  Two things are passed through on purpose. The evidence's dom and responses
 *  are raw page text the engine scans for leaked keys (its canary family), so
 *  scrubbing them here would hide exactly what that scan is for; they never
 *  reach a person as text. The artifact paths are named by the runner. */
export function finaliseExploration(raw: RawExploration, secrets: readonly string[]): Exploration {
  const scrub = (text: string) => scrubReported(text, secrets);
  const outcome: Outcome = {
    ...raw.outcome,
    detail: scrub(raw.outcome.detail),
    attempts: raw.outcome.attempts.map((a) => ({ ...a, detail: scrub(a.detail) })),
  };
  const goal = raw.goal;
  const scrubMove = (m: Move): Move =>
    m.kind === 'goto' ? { ...m, url: scrub(m.url) }
      : m.kind === 'fill' ? { ...m, field: scrub(m.field), value: scrub(m.value) }
        : { ...m, control: scrub(m.control) };
  return {
    name: goal.name,
    goal: goal.goal,
    seed: goal.seed,
    // Only a persona that signed in is reported, so a run blocked at the sign
    // in does not read as one that explored as that account.
    persona: raw.persona,
    startPath: goal.startPath ?? '/',
    viewport: raw.viewport,
    ...(goal.focus ? { focus: goal.focus } : {}),
    outcome: {
      ...outcome,
      reproduction: reproduction(goal, raw.journey, outcome.cause).map(scrub),
    },
    reached: raw.reached,
    steps: [...raw.signIns, ...raw.pursuitSteps].map(scrub),
    journey: raw.journey.map(scrubMove),
    findings: raw.findings.map((f) => ({
      ...f,
      url: scrub(f.url),
      ...(f.control !== undefined ? { control: scrub(f.control) } : {}),
      detail: scrub(f.detail),
      fix: scrub(f.fix),
    })),
    visited: raw.visited.map(scrub),
    // An exploration that never started explored nothing, and saying so is the
    // difference between "no friction here" and "nobody looked".
    missing: raw.missing.map(scrub),
    evidence: {
      ...raw.evidence,
      console: raw.evidence.console.map(scrub).map(clipReported),
      failed: raw.evidence.failed.map(scrub).map(clipReported),
    },
    requests: raw.requests.map((r) => ({ ...r, path: scrub(r.path) })),
    durationMs: raw.durationMs,
  };
}

/** readableViewport reports whether a viewport is a size a browser can open. */
function readableViewport(v: Viewport): boolean {
  return Number.isInteger(v.width) && Number.isInteger(v.height) && v.width > 0 && v.height > 0;
}

/** Environment marks a failure the environment owes rather than the runner. */
class Environment extends Error {}

function summarise(explorer: Explorer, steps: number): string {
  const n = explorer.findings.length;
  const reached = explorer.reached ? 'reached the goal' : 'did not reach the goal';
  if (n === 0) {
    return `Explored ${explorer.visited.length} pages in ${steps} steps and ${reached}, ` +
      `with nothing to report.`;
  }
  return `Explored ${explorer.visited.length} pages in ${steps} steps, ${reached}, and found ` +
    `${n} ${n === 1 ? 'thing' : 'things'} worth looking at.`;
}

/** reproduction turns the journey into steps somebody can follow.
 *
 * Written for a person and for a rerun at once: the seed is on the first line
 * because `af explore --seed` replays the whole path, and the moves are listed
 * because somebody reading a pull request wants to know what happened without
 * running anything.
 */
export function reproduction(
  goal: Goal, journey: readonly Move[], cause: Cause,
): readonly string[] {
  // The steering goes on every line that runs something. A path found as the
  // owner on a phone and replayed on the manifest's defaults walks somewhere
  // else, and the original finding then reads as one nobody can reproduce.
  const steered = goal.steered ? ` ${goal.steered}` : '';
  if (cause !== 'explored') {
    return [
      `Bring the environment up with af up, then run:`,
      `af explore --only ${goal.name}${steered}`,
    ];
  }
  return [
    `Bring the environment up with af up, then replay this exact path:`,
    `af explore --only ${goal.name} --seed ${goal.seed}${steered}`,
    `Or follow it by hand:`,
    ...journey.map((m, i) => `${i + 1}. ${describeMove(m)}`),
  ];
}

/** anchor turns an accessible name into a pattern matching it exactly.
 *
 * The same shape as workflow.ts's anchored, and separate on purpose: a Move
 * carries a plain string across the JSON boundary and the pattern is built at
 * the point of use, so nothing has to serialise a RegExp. */
export function anchor(name: string): RegExp {
  return new RegExp('^' + name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$', 'i');
}

function join(base: string, path: string): string {
  if (/^https?:\/\//.test(path)) return path;
  return base.replace(/\/+$/, '') + '/' + path.replace(/^\/+/, '');
}
