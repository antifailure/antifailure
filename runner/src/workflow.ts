// A workflow is a sentence, not a script.
//
// "Sign up for a new account with a fresh email address, complete every
// required field, and confirm that you land on a signed in page." That is what
// somebody writes, and it is what somebody would tell a colleague. Turning it
// into clicks is the runner's job, and doing it from the accessibility tree
// rather than from selectors is what keeps it working when the markup changes
// and failing when the labels disappear, which is the right way round.
//
// The planner is an interface because there are two of them. With a model key
// the plan comes from a model reading the page. Without one, a deterministic
// planner handles the shapes that are the same in every application: fill the
// form, press the obvious button, follow the link. The second is not a toy: it
// covers sign up, sign in, and checkout in most applications, and it runs with
// no key, no network, and no cost.

import { forbidden, unasked } from './consent.ts';
import { leadsOut, saysOf, SIGN_OUT } from './names.ts';
import type { Reading } from './expect.ts';
import { CONTROL } from './login.ts';
import type { Page } from './login.ts';

/** What a workflow asks for. */
export interface Workflow {
  readonly control?: string;
  readonly alternativeControls?: readonly string[];
  readonly name: string;
  readonly description: string;
  readonly persona?: string;
  /** personas are the sessions this workflow signs in as, in order, in one
   *  browser, for a person who holds more than one at once. Each is signed in
   *  through its own strategy and the cookies accumulate; the last one is who
   *  the workflow acts as. Empty or absent means the single `persona`. */
  readonly personas?: readonly string[];
  /** expect are the sentences that have to be true at the end. */
  readonly expect: readonly string[];
  readonly openOnly?: boolean;
  /** startPath is where to begin. Empty starts at the root. */
  readonly startPath?: string;
  /** maxSteps is the most actions one attempt may take. Absent means the
   *  runner's default. */
  readonly maxSteps?: number;
  /** maxMs is the time the whole workflow may take, retries included, from
   *  the manifest's budget.duration. Absent means no time cap. A workflow that
   *  reaches it is blocked with the budget named, never judged. */
  readonly maxMs?: number;
  /** independent says this workflow may run at the same time as its neighbours
   *  in the same run. Absent or false means it runs alone, in its declared
   *  position. See pool.ts for the ordering and the persona locks. */
  readonly independent?: boolean;
  /** The change touches the page where this task starts. */
  readonly changedPage?: boolean;
  readonly alternatives?: boolean;
  readonly discoverViews?: boolean;
  /** answers are what to type into fields this workflow names, keyed by any
   *  part of a field's accessible name and matched case insensitively.
   *
   *  A table, not a script. It says what an answer IS, never what order to do
   *  things in or which control to press, so a workflow with answers is still
   *  a sentence with some of its nouns pinned down rather than a sequence of
   *  clicks. The planner still decides everything else.
   *
   *  It exists for two things the shared shapes cannot cover. A field whose
   *  label nothing recognises, "How many seats" or "VAT number", is otherwise
   *  filled with a sentence saying an agent typed it, which is right for free
   *  text and wrong for a number. And a run against a DEPLOYED application
   *  sometimes has to submit an answer the application will refuse: proving
   *  that a form reaches its server must not mean filing a real job
   *  application in a queue a person reads. See tools/sitesmoke, which is the
   *  caller this was added for.
   */
  readonly answers?: Readonly<Record<string, string>>;
}

/** One thing to do next. */
export type Action = { readonly reason?: string; readonly openingAction?: boolean } & (
  | { readonly kind: 'fill'; readonly field: RegExp; readonly formIndex?: number; readonly value: string; readonly why: string }
  /** check chooses a checkbox or a radio. Separate from `fill` because the
   *  browser refuses to type into either, and because the two are different
   *  decisions: typing an answer and agreeing to a term are not the same act
   *  even when they are the same element to a selector. */
  | { readonly kind: 'check'; readonly field: RegExp; readonly formIndex?: number; readonly why: string }
  | { readonly kind: 'click'; readonly recovery?: boolean; readonly control: RegExp; readonly linkOnly?: boolean; readonly why: string }
  | { readonly kind: 'goto'; readonly url: string; readonly why: string }
  | { readonly kind: 'done'; readonly why: string }
  /** absent is the label that nothing on the page has, unlike one two controls share.
   *  refused is a press that the task does not allow, so a model may find another. */
  | { readonly kind: 'stuck'; readonly why: string; readonly missingControl?: boolean; readonly absent?: string; readonly refused?: 'forbidden' | 'unasked' });

/** What the page looks like right now, in the terms a decision is made in. */
export interface Snapshot {
  readonly url: string;
  readonly title: string;
  /** fields are the form fields, by accessible name.
   *
   *  `filled` means answered rather than non-empty: a ticked checkbox and a
   *  radio group with a chosen option are filled, an untouched one is not.
   *  `required` is the browser's own `required`, which is what decides
   *  whether a field nothing here recognises still has to be answered before
   *  the form will submit at all. */
  readonly fields: readonly {
    readonly name: string; readonly type: string;
    readonly filled: boolean; readonly required: boolean;
    readonly formIndex?: number;
  }[];
  /** controls are the buttons and links, by accessible name. */
  readonly controls: readonly string[];
  /** Names shared by multiple visible controls in a deduplicated menu. */
  readonly recoveryLinks?: readonly string[];
  /** Keep the owner even when the application handles validation. */
  readonly formOwners?: readonly string[];
  readonly submitForms?: Readonly<Record<string, { index: number; owner?: string; skipsValidation: boolean }>>;
  readonly ambiguous?: readonly string[];
  /** apart are the ambiguous names whose controls do not all do the same thing. Only a
   *  browser can tell. */
  readonly apart?: readonly string[];
  /** Fingerprints of the declared method and destination of visible submitters. */
  readonly submissions?: Readonly<Record<string, string>>;
  readonly navigation?: readonly { name: string; path: string }[];
  /** submits are the controls that submit a form, by accessible name.
   *
   *  A subset of `controls`, kept apart so a planner has an answer on a form
   *  whose button says something no list of words could have predicted. */
  readonly submits: readonly string[];
  /** also is what else a control is called, by its name in `controls`: a title, the
   *  words of its picture, and the path a press on it leads to. An exploration reads
   *  it to know what to leave alone. Absent where the platform tells only one name. */
  readonly also?: Readonly<Record<string, readonly string[]>>;
  /** unnamed counts the interactive elements that have no accessible name at
   *  all, so they appear in neither `controls` nor `fields`.
   *
   *  Counted rather than dropped silently because the count is the only
   *  evidence that a page offers something an agent, and a screen reader,
   *  cannot reach. An exploration reports it; the planners ignore it, because
   *  there is nothing they could press. */
  readonly unnamed: number;
  /** text is the visible text, which the expectations are checked against. */
  readonly text: string;
  /** status is the HTTP status of the document itself, from the last
   *  navigation. Undefined when nothing has navigated yet, which a Playwright
   *  response can genuinely fail to produce.
   *
   *  This exists because a health check answering SELECT 1 and the page it
   *  fronts answering with a stack trace used to be indistinguishable to
   *  everything downstream of the browser: judgement ran on `text` alone, and
   *  a page that never rendered because the server threw read exactly like a
   *  page that rendered something the checker's words did not happen to
   *  match. Both came back UNVERIFIED, with a note about the expectation's
   *  wording, on an application that was never given a chance to show
   *  anything at all. */
  readonly status?: number | undefined;
  /** answered is the request that status is of. The page can show another address by
   *  itself since. Absent where the surface does not know. */
  readonly answered?: { readonly url: string; readonly method: string };
  /** busy is true when the platform itself says the screen is still working:
   *  aria-busy in Chromium's accessibility tree, AXElementBusy on macOS.
   *  Absent means the platform said nothing, which is what most screens and
   *  every mobile tree say. runner/src/drivers/settle.ts refuses to call a
   *  busy screen settled, however still it looks. */
  readonly busy?: boolean;
}

/** Decides what to do next. */
export interface Planner {
  /** lost is why the model gave no decision when it was last asked, and undefined
   *  when it gave one. What was behind it then drove the page by common words, so
   *  where that ended says nothing about the application. */
  readonly lost?: string | undefined;
  read?(workflow: Workflow, snapshot: Snapshot): Promise<Reading>;
  next(workflow: Workflow, snapshot: Snapshot, history: readonly Action[]): Promise<Action>;
}

/** Values a deterministic planner types into fields.
 *
 * Chosen so that a human reading the database afterwards can tell at a glance
 * that a row came from an agent rather than from a person, and so that nothing
 * here could ever be mistaken for a real address, card, or phone number.
 */
export interface Identity {
  readonly email: string;
  readonly password: string;
  readonly name: string;
  readonly phone: string;
  readonly card: string;
  readonly postcode: string;
  /** statement is what goes into a required field nothing here recognises.
   *
   *  A form does not submit while a required field is empty, and the browser
   *  refuses it without a round trip, so a planner that only fills the shapes
   *  it knows presses the button and watches nothing happen. It then reports a
   *  page that proved nothing, on a form it never actually sent. The value
   *  says what wrote it, so a row that reaches a person is obviously an
   *  agent's rather than somebody's real answer. */
  readonly statement: string;
}

/** freshIdentity makes one that is unique per run. */
export function freshIdentity(seed: string): Identity {
  const tag = seed.replace(/[^a-z0-9]/gi, '').toLowerCase().slice(0, 12) || 'agent';
  return {
    // A reserved domain, so a message to it cannot reach anybody even if the
    // capture rule is ever removed.
    email: `af.${tag}@example.test`,
    password: `Antifailure-${tag}-1!`,
    name: `Agent ${tag}`,
    // The reserved test range, which no telephone network routes.
    phone: '+1 555 0100',
    // Stripe's own test card, which every sandbox and mock accepts and no
    // real processor will charge.
    card: '4242424242424242',
    postcode: 'SW1A 1AA',
    statement:
      'This text was typed by an Antifailure agent driving this form, not by a person. ' +
      'Nothing here is a real answer.',
  };
}

/** Field shapes a deterministic planner recognises.
 *
 * The order is the priority: a more specific name is tried first, so
 * "confirm password" is filled with the password rather than treated as an
 * unknown field and skipped.
 */
const FIELD_VALUES: readonly { readonly match: RegExp; readonly pick: (id: Identity) => string }[] = [
  { match: /confirm.*(password)|password.*confirm|repeat password/i, pick: (i) => i.password },
  { match: /password/i, pick: (i) => i.password },
  { match: /e-?mail/i, pick: (i) => i.email },
  { match: /card number|credit card|^card$/i, pick: (i) => i.card },
  { match: /(post|zip).?code/i, pick: (i) => i.postcode },
  { match: /phone|mobile|telephone/i, pick: (i) => i.phone },
  { match: /full name|your name|^name$|first name|last name|company/i, pick: (i) => i.name },
];

/** identityValueFor returns what to type into a field with this name, or
 *  undefined when nothing here recognises it.
 *
 *  Exported so that the exploratory planner types the same values the declared
 *  one does. Two tables that agree today are two tables that disagree later,
 *  and the symptom would be a form an exploration can fill and a workflow
 *  compiled from it cannot. */
export function identityValueFor(field: string, identity: Identity): string | undefined {
  return FIELD_VALUES.find((r) => r.match.test(field))?.pick(identity);
}

/** Field types that are chosen rather than typed into.
 *
 * A dropdown is one of them. Typing into a `<select>` throws ("Element is not
 * an <input>, <textarea> or [contenteditable] element"), so a form with a
 * required country, role or plan dropdown blocked every attempt of every
 * workflow that reached it, and an exploration that met one reported it as a
 * control nobody could reach. */
const CHOSEN_TYPES = new Set(['checkbox', 'radio', 'select-one', 'select-multiple']);

/** chosen answers whether a field of this type is chosen rather than typed
 *  into. Exported so the exploratory planner skips the same fields the
 *  declared one does: typing into any of them throws. */
export function chosen(type: string): boolean {
  return CHOSEN_TYPES.has(type);
}

/** Controls a deterministic planner will press, most likely first. */
const PROGRESS_CONTROLS: readonly RegExp[] = [
  /^(sign up|create account|get started|register)$/i,
  // With or without the plan's name after it. "Subscribe to team" and
  // "Upgrade to Pro" are how a page with more than one plan labels the
  // button, and the bare verb matched neither, so the planner stood in front
  // of this repository's own Plan page with a checkout button on it and
  // reported that nothing moved the workflow forward.
  /^(subscribe|upgrade|choose plan|select plan)( to \S+)?$/i,
  /^(pay|pay now|complete|place order|confirm|checkout)$/i,
  /^(continue|next|submit|save)$/i,
  /^(sign in|log in|login)$/i,
];

/** DeterministicPlanner drives the shapes every application shares.
 *
 * It fills what it recognises, presses the control that moves forward, and
 * stops when the expectations are met or when it has nothing left to try. It
 * is not clever and does not pretend to be: when it gets stuck it says so, and
 * a stuck run is BLOCKED rather than a failure, because the runner not knowing
 * what to click is not evidence about the application.
 */
export class DeterministicPlanner implements Planner {
  readonly #identity: Identity;

  constructor(identity: Identity) {
    this.#identity = identity;
  }

  async next(
    workflow: Workflow, snapshot: Snapshot, history: readonly Action[],
    pendingPress = false,
  ): Promise<Action> {
    const action = this.#choose(workflow, snapshot, history, pendingPress);
    return withheld(workflow, snapshot, action) ?? action;
  }

  #choose(
    workflow: Workflow, snapshot: Snapshot, history: readonly Action[], pendingPress: boolean,
  ): Action {
    // An opening imperative names the first action. Never substitute a
    // different form or let a receipt on the opening page stand in for it.
    const instruction = OPENING.exec(workflow.description.trim())?.[1]?.trim();
    const quoted = instruction?.match(QUOTED_LABEL);
    // Browser snapshots carry form ownership. A later named action needs
    // the same owner checks as the first, even if a receipt is visible.
    const lastClick = history.findLastIndex(action => action.kind === 'click');
    const step = snapshot.submitForms && lastClick >= 0 ? pendingStep(workflow, snapshot, history) : undefined;
    const pending = step?.label;
    const fieldName = pending && fieldInstruction.exec(pending)?.[1];
    if (pending && fieldName && !snapshot.controls.some(name => anchored(pending).test(name))) {
      const fields = snapshot.fields.filter(field => anchored(fieldName).test(field.name) && !field.filled);
      if (fields.length === 1) {
        const field = fields[0]!;
        const answer = answerFor(workflow, field.name);
        const value = field.type.startsWith('select') ? answer
          : CHOSEN_TYPES.has(field.type) ? undefined
          : answer ?? FIELD_VALUES.find(rule => rule.match.test(field.name))?.pick(this.#identity);
        if (value !== undefined) {
          return { kind: 'fill', openingAction: true, field: anchored(field.name), value,
            ...(field.formIndex === undefined ? {} : { formIndex: field.formIndex }),
            reason: answer === undefined ? 'known-field' : 'workflow-answer',
            why: 'Fill the field named in the task.' };
        }
      }
      const missing = { kind: 'stuck', missingControl: true, reason: 'no-control', why: 'The named field is missing or ambiguous.' } as const;
      // "fill in the form and submit" names no field. It is about the form that is there.
      if (fields.length || snapshot.fields.length === 0) return missing;
      // A press that is named after the form stays open.
      return this.#withoutNamed(workflow, snapshot, history, pendingPress || step!.later, pending, missing, true);
    }
    const target = pending ?? quoted?.[2] ?? instruction;
    const all = history;
    let opening: Action | undefined;
    if (target && (pending || history.every(action => action.kind === 'fill' || action.kind === 'check'))) {
      // A field with the same name on the previous form is not this answer.
      if (pending) history = history.slice(lastClick + 1);
      // Keep "to" in labels like Send to review. Only strip an explicit
      // purpose clause after trying the entire unquoted label.
      const first = target.split(/\s+(?:and see|then)\s+/i, 1)[0]!;
      const purpose = target.replace(/\s+to\s+(?:(?:start|begin|finish)\s+\w+ing\b|(?:confirm|view)\s+(?:your|the|a|an)\s+\S+).*$/i, '');
      const submitters = Object.keys(snapshot.submitForms ?? {});
      const candidates = pending ? [purpose, target] : [target, first, purpose].sort((a, b) => b.length - a.length);
      const names = [...snapshot.controls, ...submitters];
      const spoken = !pending && quoted ? target : candidates.find(candidate =>
        names.some(name => anchored(candidate).test(name))) ?? controlIn(target, names);
      const label = spoken ?? (first.length < purpose.length ? first : purpose);
      const matches = anchored(label);
      const buttons = snapshot.controls.filter(name => matches.test(name));
      const forms = submitters.filter(name => matches.test(name));
      const choice = goalChoice(label, snapshot, []) ?? (snapshot.submitForms && buttons.length && !mustNotGuess(snapshot, matches)
        ? { kind: 'click', control: matches, why: 'The first control with the label is the one pressed.' } as const : undefined);
      opening = choice ? {
        ...choice, openingAction: true, reason: 'named-control',
        why: pending ? 'Follow the next control named in the task.' : choice.why,
      } : {
        kind: 'stuck', reason: 'no-control', missingControl: true,
        why: pending ? 'The next named control is missing or ambiguous.'
          : 'The requested opening control is missing or ambiguous. Check the label and availability.',
      };
      if (!buttons.length && !forms.length) {
        // "then press the red button" is open until something is pressed for it. With a label
        // that is not there, a page that shows the end already is left as it is.
        const described = pending !== undefined && describes(label);
        return this.#withoutNamed(workflow, snapshot, all, pendingPress || described, label, opening,
          described || (pending === undefined && !quoted && isProse(label)));
      }
      const submit = buttons[0] ?? forms[0];
      if (!submit || (!choice && (buttons.length || forms.length !== 1))) return opening;
      const form = snapshot.submitForms?.[submit];
      if (form && typeof form.index === 'number') {
        const formIndex = form.index;
        // For a draft, supply only explicit answers. Guessing would change
        // the unfinished work the user asked to save.
        const draft = /\bdraft\b/i.test(submit);
        const fields = snapshot.fields.filter(field => {
          if (field.formIndex !== formIndex) return false;
          if (!form.skipsValidation) return true;
          return field.type !== 'file' && (!draft || answerFor(workflow, field.name) !== undefined);
        });
        snapshot = { ...snapshot, fields };
      } else if (!snapshot.submits.includes(submit)) {
        return opening;
      }
    }
    return this.#step(workflow, snapshot, history, pendingPress, opening);
  }

  /** withoutNamed decides when nothing on the page has the label the task opens with.
   *
   * "Press the checkout button" is a sentence and not a label, so the page is read as it
   * is for any other task. "Press Choose pickup" is a label, and so is anything in quotes
   * and every later step that the task says to press. Another control may lead to
   * it or carry a longer form of it, but neither a shorter one nor one that commits
   * something is what was asked for. */
  #withoutNamed(
    workflow: Workflow, snapshot: Snapshot, history: readonly Action[], pendingPress: boolean,
    label: string, missing: Action, sentence: boolean,
  ): Action {
    const other = this.#step(workflow, snapshot, history, pendingPress);
    const pressed = other.kind === 'click' ? snapshot.controls.filter(name => other.control.test(name)) : [];
    if (sentence) return pendingPress && other.kind === 'stuck' && missing.kind === 'stuck' ? { ...missing, absent: label } : other;
    if ((snapshot.status ?? 0) >= 500) return missing;
    if (other.kind === 'fill' || other.kind === 'check') return other;
    if (pressed.length && pressed.every(name => mayLeadTo(name, label))) return other;
    return missing.kind === 'stuck' ? { ...missing, absent: label } : missing;
  }

  #step(
    workflow: Workflow, snapshot: Snapshot, history: readonly Action[], pendingPress: boolean, opening?: Action,
  ): Action {
    if (!pendingPress && !opening && meetsAll(workflow.expect, snapshot.text)) {
      return { kind: 'done', reason: 'expectation-met', why: found(workflow.expect) };
    }

    // What this workflow said to type, before anything this planner guesses.
    // An answer the caller wrote down beats a shape this file recognises,
    // always: the caller can see the application and this table cannot.
    // A dropdown is answered here too: its answer names the option to choose,
    // by value or by label, so a workflow that said France is never sent with
    // the first option in its place.
    for (const field of snapshot.fields) {
      if (field.filled) continue;
      if (CHOSEN_TYPES.has(field.type) && !field.type.startsWith('select')) continue;
      const answer = answerFor(workflow, field.name);
      if (answer === undefined) continue;
      if (history.some(
        (a) => a.kind === 'fill' && a.field.source === anchored(field.name).source)) continue;
      return {
        kind: 'fill',
        ...(opening ? { openingAction: true } : {}),
        field: anchored(field.name), ...(field.formIndex === undefined ? {} : { formIndex: field.formIndex }),
        value: answer, reason: 'workflow-answer',
        why: `${field.name} is answered by this workflow.`,
      };
    }

    // Fill before pressing, always. A form submitted with a field still empty
    // produces a validation error that looks exactly like a broken
    // application, and the agent then reports a failure it caused itself.
    for (const field of snapshot.fields) {
      if (field.filled) continue;
      // A checkbox named "Email me about releases" matches the email rule, and
      // typing into a checkbox throws. Chosen fields are handled below.
      if (CHOSEN_TYPES.has(field.type)) continue;
      const rule = FIELD_VALUES.find((r) => r.match.test(field.name));
      if (!rule) continue;
      const already = history.some(
        (a) => a.kind === 'fill' && a.field.source === anchored(field.name).source,
      );
      if (already) continue;
      return {
        kind: 'fill',
        ...(opening ? { openingAction: true } : {}),
        field: anchored(field.name), ...(field.formIndex === undefined ? {} : { formIndex: field.formIndex }),
        value: rule.pick(this.#identity), reason: 'known-field',
        why: `${field.name} is empty and this workflow needs it filled.`,
      };
    }

    // Then the fields nothing above recognised but the browser will not let
    // the form be submitted without. Before the choices below rather than
    // after, because typing is the cheaper action to redo if a page rerenders.
    for (const field of snapshot.fields) {
      if (field.filled || !field.required) continue;
      if (CHOSEN_TYPES.has(field.type)) continue;
      if (FIELD_VALUES.some((r) => r.match.test(field.name))) continue;
      if (answerFor(workflow, field.name) !== undefined) continue;
      if (history.some(
        (a) => a.kind === 'fill' && a.field.source === anchored(field.name).source)) continue;
      return {
        kind: 'fill',
        ...(opening ? { openingAction: true } : {}),
        field: anchored(field.name), ...(field.formIndex === undefined ? {} : { formIndex: field.formIndex }),
        value: this.#identity.statement, reason: 'required-field',
        why:
          `${field.name} is required and empty, and nothing here recognises what it wants. ` +
          `A required field left empty is a form the browser refuses to send.`,
      };
    }

    // Then the acknowledgments and the option groups.
    //
    // Required only, deliberately. A checkbox that is not required is a
    // preference, and an agent that ticks every optional box on a page is
    // subscribing somebody to a newsletter to see what happens. A radio group
    // is always answered when it is required and left alone when it is not,
    // for the same reason: choosing an option nobody asked for is a decision,
    // not progress.
    for (const field of snapshot.fields) {
      if (field.filled || !field.required || !CHOSEN_TYPES.has(field.type)) continue;
      if (history.some(
        (a) => a.kind === 'check' && a.field.source === anchored(field.name).source)) continue;
      return {
        kind: 'check',
        ...(opening ? { openingAction: true } : {}),
        field: anchored(field.name), ...(field.formIndex === undefined ? {} : { formIndex: field.formIndex }),
        reason: field.type === 'radio' ? 'required-radio' : field.type.startsWith('select') ? 'required-option' : 'required-box',
        why: field.type === 'radio'
          ? `${field.name} is one option of a required choice that has not been made.`
          : field.type.startsWith('select')
            ? `${field.name} is a required choice and nothing is chosen.`
            : `${field.name} is a required acknowledgment and it is not ticked.`,
      };
    }

    if (opening) return opening;

    // Pressing the same control twice is how an agent loops forever on a page
    // that did not change. Twice is allowed, because one retry is often
    // exactly right after a field was filled.
    const pressedBefore = (control: string) => history.filter(
      (a) => a.kind === 'click' && a.control.source === anchored(control).source,
    ).length;
    // Many applications keep "Logout" in a form at the top of every page. It is not
    // what sends anybody's work, and pressing it ends the task. One that is about
    // signing out says so.
    const about = /\b(?:sign|log)(?:s|ging|ing|ged|ed)?[ -]?(?:out|off)\b/i.test(workflow.description);
    const submits = snapshot.submits.filter((c) => about || !saysOf(snapshot, c).some((said) => SIGN_OUT.test(said) || leadsOut(said)));
    const submit = submits.find((c) => pressedBefore(c) < 2);
    const known = snapshot.controls.find(
      (c) => PROGRESS_CONTROLS.some((p) => p.test(c)) && pressedBefore(c) < 2);

    // A form that has been filled in is finished by pressing what SENDS it,
    // and by nothing else on the page.
    //
    // Two failures, one ordering. PROGRESS_CONTROLS is a list of the words
    // that move the shapes every application shares, and it can never be
    // finished: "Send application" is the button on this repository's own
    // careers form and matches none of them, so the agent filled the form in
    // completely and then declared itself stuck in front of the only control
    // that mattered. Adding the document's own submit controls fixed that and
    // exposed the second half, which is worse: this site's header carries a
    // "Sign in" link, `^(sign in|log in|login)$` matches it, and the word list
    // is consulted first. So the agent filled in every field of the careers
    // form, ignored "Send application", followed the header link to the sign
    // in page, and reported that the careers page offered nothing. It had
    // filled in a form and then navigated away from it.
    //
    // So: once anything has been typed or chosen, the submit control wins.
    // Before that, the words win, because a page with a search box and a
    // "Choose Pro" button offers a submit control that sends nobody anywhere.
    //
    // AND ONCE A FORM HAS BEEN SENT AS OFTEN AS IT IS GOING TO BE, THE ANSWER
    // IS STUCK RATHER THAN SOMEWHERE ELSE. That is not a refinement of the
    // rule above, it is the half that makes the report usable. Wandering off
    // to the header link left the run's LAST page as the sign-in screen, so
    // the failure was reported against a page that had nothing to do with the
    // workflow and the error banner the form had just shown was gone from the
    // evidence, the screenshot and the quoted sentence. A page offering a
    // submit control that has already been pressed twice offers this workflow
    // nothing, and saying so is the honest end. A flow whose next step is not
    // a submit control at all, a wizard with a "Continue" link, still falls
    // through to the word list.
    const answeredSomething = history.some((a) => a.kind === 'fill' || a.kind === 'check');
    // Then a control the DESCRIPTION names, by its visible label. Below the
    // shared words and above giving up, and only by the whole label: a page
    // this planner has no shape for, an operator's review queue say, still has
    // a description written for a person, and that description says which
    // button the person presses. Refusing information the workflow handed
    // over, and reporting that nothing moved it forward while "Mark reviewed"
    // sat on the page, is the failure this closes. It is not a script: no
    // order is given, only the presence of the control decides when, and a
    // model reading the page decides for itself.
    // Once each, not twice like a shared word. A named control that was
    // pressed did its job; the description's next name is the next step. The
    // twice rule exists for a submit after a field was filled, and pressing
    // an applicant's name again while the drawer it opened is still up is a
    // click that a modal dialog intercepts, and the whole workflow blocks on
    // the ten second timeout it takes to say so.
    const named = namedControls(workflow, snapshot).find((c) => pressedBefore(c) < 1);
    const control = answeredSomething
      ? (submit ?? (submits.length > 0 ? undefined : (known ?? named)))
      : (known ?? named ?? submit);
    if (control) {
      return {
        kind: 'click',
        control: anchored(control),
        reason: control === submit && answeredSomething ? 'submit-form'
          : control === named && control !== known ? 'named-control' : 'progress-control',
        why: control === submit && answeredSomething
          ? `${control} sends the form this workflow has just filled in.`
          : control === named && control !== known
            ? `${control} is named by this workflow's description.`
            : `${control} is the control that moves this workflow forward.`,
      };
    }

    // Deliberately does not name a verdict. This said "reported as blocked"
    // while finalJudgement decides between blocked and unverified from whether
    // the page contradicted the expectation, so a run that came back
    // unverified printed a row saying unverified, a summary saying unverified,
    // and this sentence saying blocked. The planner cannot know which it will
    // be, and a verdict named in two places is one that will disagree with
    // itself.
    return {
      kind: 'stuck', reason: 'no-control',
      why:
        `Nothing on this page moves the workflow forward. ` +
        `The runner not knowing what to press is not evidence about the application, so it is ` +
        `not counted against it.`,
    };
  }
}

/** What a task opens with, when that is a press. */
const OPENING = /^(?:press|click|tap)\s+([^.!?\n]+)(?:[.!?]|$)/i;

/** A label in quotes that the words after "press" begin with. */
const QUOTED_LABEL = /^(?:on\s+)?(?:(?:the|your|a|an)\s+)?(["'])(.+?)\1(?=$|[\s,;:])/i;

const words = (text: string): string[] => text.toLowerCase().match(/[\p{L}\p{N}]+/gu) ?? [];

/** What takes effect when it is pressed. Never a stand-in for a label that is missing. */
const COMMITS = /\b(?:pay|buy|order|purchase|delete|remove|send|cancel|confirm|transfer|withdraw|refund|publish)\b/i;

/** What a longer label must not add: "Cancel checkout" and "Checkout and pay" are not "Checkout". */
const ADDS = /^(?:delete|remove|cancel|refund|transfer|withdraw|pay|buy|purchase|send|publish)$/;

/** withheld is the end of a task in place of a press that it does not allow. Only the task
 *  and the page decide, so a press that a model proposes is judged like any other. A control
 *  from the settings needs no word in the task, but a ban in the task still holds for it. */
export function withheld(
  workflow: Workflow, page: Snapshot, action: Action, configured = false,
): (Action & { kind: 'stuck' }) | undefined {
  if (action.kind !== 'click') return undefined;
  const offered = page.controls.filter(name => action.control.test(name));
  for (const control of offered.length ? offered : [nameOf(action.control)]) {
    const refused = forbidden(workflow, page, control) ? 'forbidden'
      : !configured && unasked(workflow, page, control) ? 'unasked' : undefined;
    if (refused) return { kind: 'stuck', reason: 'no-control', missingControl: true, refused,
      why: refused === 'forbidden' ? `"${control}" was not pressed, because the task says not to do that.`
        : `"${control}" was not pressed, because it deletes or takes back something and the task does not say so. Name it in the task if it is meant.` };
  }
  return undefined;
}

/** What moves money. Which of two is meant is never a guess. */
const MOVES_MONEY = /\b(?:pay|refund|transfer|withdraw)\b/i;

/** mustNotGuess says whether a press by this name could move the wrong money. Any other
 *  name that several controls share is pressed at its first place on the page. */
export function mustNotGuess(page: Snapshot, control: RegExp): boolean {
  return page.apart?.some(name => control.test(name) && MOVES_MONEY.test(name)) ?? false;
}

/** isProse says whether the words after "press" describe a control and do not quote its
 *  label: "the checkout button" and not "Choose pickup". */
function isProse(text: string): boolean {
  return /^(?:\p{Ll}|(?:on|the|your|a|an)\s)/u.test(text);
}

const letters = (text: string): string => words(text).join('');

/** nameOf is the label that an anchored expression was made from. */
const nameOf = (control: RegExp): string => control.source.replace(/^\^|\$$/g, '').replace(/\\(.)/g, '$1');

const ABOUT = /^(?:on|the|your|an?|button|link|tab|icon|menu|option|control)$/;
const LOOK_OR_PLACE = /^(?:at|in|of|big|large|small|red|green|blue|orange|yellow|gr[ae]y|black|white|main|primary|only|first|last|top|bottom|left|right|corner|side|page|screen|form|dialog)$/;

/** labelWords are the words that can be in the label itself. "the confirm button" has one,
 *  and "the red button at the bottom" has none: it only says how the control looks. */
const labelWords = (label: string): string[] =>
  words(label).filter(word => !ABOUT.test(word) && !(isProse(label) && LOOK_OR_PLACE.test(word)));

/** describes says whether a step names no label: "the red button" or "fill in the form and
 *  submit". "Menu" is a label, although it is also a word for a control. */
const describes = (label: string): boolean =>
  fieldInstruction.test(label) || (isProse(label) && labelWords(label).length === 0);

/** carries says whether a control has every word that the task asks for. "Check out" is
 *  "Checkout". */
function carries(control: string, label: string): boolean {
  const joined = letters(control);
  if (joined && joined === letters(label)) return true;
  const asked = labelWords(label);
  if (!asked.length) return !COMMITS.test(control);
  const has = words(control);
  if (has.some(word => ADDS.test(word) && !asked.includes(word))) return false;
  return asked.every(word => has.includes(word));
}

/** answers says whether a press of this control is the step the task describes. */
const answers = (control: string, label: string): boolean =>
  describes(label) || carries(control, label) || controlIn(label, [control]) !== undefined;

/** mayLeadTo says whether this control can be pressed when none has the label: it is a
 *  longer form of it, or something on the way there that commits nothing. */
export function mayLeadTo(control: string, label: string): boolean {
  // A step that names no label can be any control that the task allows.
  if (describes(label)) return true;
  if (carries(control, label)) return true;
  const asked = words(label);
  return !COMMITS.test(control) && !words(control).every(word => asked.includes(word));
}

/** What a press is for, as in "Confirm to place the order". In "Continue to complete your
 *  order" and "Send to review" the words belong to the label. */
const PURPOSE = /(?<!^(?:continue|proceed|go|back|return|send|add|move))\s+to\s+(?:place|close|finish|complete|dismiss)\s+(?:the|your|my|an?|it|this|that)\b.*$/i;

/** controlIn finds the control a sentence begins with, as in "the Sign up button and
 *  create an account". What follows the label has to end it, so that "Send to review"
 *  is never read as "Send". */
function controlIn(text: string, names: readonly string[]): string | undefined {
  const said = text.replace(PURPOSE, '').replace(/^on\s+/i, '').replace(/^(?:the|your|a|an)\s+/i, '').replace(/["']/g, '').toLowerCase();
  const end = /^(?:$|[,;:]|\s+(?:and|with|until|in|on|at|from|for|under|below|above|next|button|link|tab|icon|menu|option|control)\b)/;
  return names
    .filter(name => name.trim() && said.startsWith(name.trim().toLowerCase()) && end.test(said.slice(name.trim().length)))
    .sort((a, b) => b.length - a.length)[0];
}

/** namedControls returns the page's controls whose whole visible label appears
 *  in the workflow's description, in the order the description mentions them.
 *
 * Whole label, case insensitively, bounded by non-word characters, so
 * "reviewed" in prose does not press "Mark reviewed" and "out" does not press
 * "Sign out". The sign-in vocabulary is excluded outright: nearly every
 * description says "sign in" somewhere, and a header's "Sign in" link would
 * otherwise be pressed on every page that has one. Labels under four
 * characters are excluded for the same reason, "OK" and "Go" being words.
 */
export function namedControls(
  workflow: Pick<Workflow, 'description'>, snapshot: Pick<Snapshot, 'controls'>, recovery = false,
): string[] {
  const text = workflow.description.toLowerCase();
  const found: { readonly control: string; readonly at: number }[] = [];
  for (const control of snapshot.controls) {
    const label = control.trim();
    const generic = label.length < 4 || CONTROL.signIn.test(label) || CONTROL.sendLink.test(label);
    if (generic && !recovery) continue;
    const escaped = label.toLowerCase().replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const at = text.search(new RegExp(`(^|[^a-z0-9])${escaped}([^a-z0-9]|$)`));
    if (generic && !/\b(?:press|click|tap|open|follow)\s*["']?$/i.test(text.slice(0, at + 1))) continue;
    if (at >= 0) found.push({ control, at });
  }
  return found.sort((a, b) => a.at - b.at).map((f) => f.control);
}

/** answerFor returns what this workflow said to type into a field, if it said.
 *
 * Matched as a case insensitive substring of the accessible name rather than
 * as an exact string, because an accessible name is computed from everything
 * inside a wrapping label and carries hint text nobody would think to repeat:
 * "Link to your work (optional)" is the name of a field somebody would key as
 * "Link to your work". The longest key that matches wins, so a page with both
 * "Email" and "Email me a copy" can be answered separately.
 */
export function answerFor(workflow: Workflow, field: string): string | undefined {
  if (!workflow.answers) return undefined;
  const name = field.toLowerCase();
  let best: string | undefined;
  let bestKey = '';
  for (const [key, value] of Object.entries(workflow.answers)) {
    if (!key || !name.includes(key.toLowerCase())) continue;
    if (key.length <= bestKey.length) continue;
    bestKey = key;
    best = value;
  }
  return best;
}

const fieldInstruction = /^(?:enter|fill(?: in)?|type)\s+(?:your|the|a|an)\s+(.+)$/i;

/** Steps that only look at the page. Nothing is pressed for them. */
const LOOKS = /^(?:see|check|expect|verify|wait for|make sure)\b/i;

/** Keep a written sequence of platform labels ahead of a stale receipt.
 * Only enter the sequence after matching its first label. A step the task says to press
 * stays open until its control was pressed, so the task cannot pass without it. */
export function pendingPlatformLabel(
  workflow: Workflow, page: Snapshot, history: readonly Action[],
): string | undefined {
  return pendingStep(workflow, page, history)?.label;
}

/** later says that a control is still to be pressed after this step. */
function pendingStep(
  workflow: Workflow, page: Snapshot, history: readonly Action[],
): { readonly label: string; readonly later: boolean } | undefined {
  if (workflow.control) return undefined;
  const { description } = workflow;
  const actions = description.split(/\s+and see\s+/i, 1)[0]!;
  const parts = actions.trim().replace(/\.$/, '').split(/[.,;]?\s+(?:and\s+)?then\s+/i).map((part, place, all) => {
    const press = /^(?:press|click|tap)\s+/i.exec(part)?.[0] ?? '';
    const written = part.slice(press.length).trim();
    // A label in quotes keeps its own punctuation, as "Version 2.0" does. Only the last step
    // has sentences after it.
    const quoted = (place === all.length - 1 ? /^(["'])(.+?)\1(?:$|[.!?]?\s)/ : /^(["'])(.+)\1$/).exec(written)?.[2];
    return { label: quoted ?? written, quoted: quoted !== undefined,
      // "wait for the receipt" describes what follows. "press the confirm button" is a step.
      step: press !== '' || quoted !== undefined || !(isProse(written) || LOOKS.test(written) || fieldInstruction.test(written)) };
  });
  // What follows the last step in another sentence is not a part of its label.
  const last = parts.at(-1)!;
  if (!last.quoted) last.label = last.label.split(/[.!?]\s|\n/, 1)[0]!.trim();
  // A point inside a word, as in Version 2.0, ends no sentence.
  if (parts.length < 2 || parts.some(({ label, quoted }) => !label || (!quoted && /[.!?](?:\s|$)|\n/.test(label)))) return undefined;
  let index = 0;
  for (const action of history) {
    if (index >= parts.length) return undefined;
    if (action.kind === 'click') {
      const name = nameOf(action.control);
      // A press completes what was only described before it, as "fill in the form and submit".
      for (let at = index; at < parts.length; at++) {
        const whole = parts.findLastIndex((_, end) => end >= at &&
          parts.slice(at, end + 1).map(part => part.label).join(' then ').toLowerCase() === name.toLowerCase());
        if (whole >= 0) { index = whole + 1; break; }
        if (answers(name, parts[at]!.label)) { index = at + 1; break; }
        if (parts[at]!.step) { index = at; break; }
        if (at === parts.length - 1) return undefined;
      }
    } else if (page.submitForms && action.kind === 'fill') {
      const field = fieldInstruction.exec(parts[index]!.label)?.[1];
      if (field && action.field.test(field)) index++;
    }
  }
  const first = parts[0]!.label;
  if (!index && !page.controls.some(name => anchored(first).test(name)) && controlIn(first, page.controls) === undefined) return undefined;
  const names = [...page.controls, ...Object.keys(page.submitForms ?? {})];
  // "fill in the form" asks for nothing on a page that has no fields.
  const fillable = (label: string) => fieldInstruction.test(label) && (page.fields.length > 0 || !/\bform\b/i.test(label));
  const at = parts.findIndex(({ label, step }, place) => place >= index && (step || fillable(label) ||
    controlIn(label.replace(/\s+to\s+.*$/i, ''), names) !== undefined));
  const next = parts[at];
  if (!next) return undefined;
  const { label } = next;
  const later = parts.slice(at + 1).some(part => part.step);
  if (fieldInstruction.test(label) || names.some(name => anchored(label).test(name))) return { label, later };
  const longer = [...new Set(names)].filter(name => next.step && !describes(label) && carries(name, label));
  return { label: controlIn(label, names) ?? (longer.length === 1 ? longer[0]! : label), later };
}

/** What makes a sentence speak about failures in general: "What to do if something went
 *  wrong", "How to fix a network error", "No unexpected error today". */
const IN_GENERAL = /\b(?:if|when|whenever|in case|what to do|how to|how we|why|unless|until|no|without|never|avoid|prevent|about|help with|questions? about)\b/i;
/** What makes the words of a failure the name of something else: "Network error rate". */
const NAMES_SOMETHING = /^\s*(?:rates?|counts?|handling|codes?|logs?|reports?|pages?|guides?|e-?mails?|notifications?|alerts?|settings|policy|policies|s\b|:\s*0\b)/i;

/** statesFailure says whether a line reports that something failed here. A line of help,
 *  the name of a report and the label of a link use the same words and report nothing. */
function statesFailure(line: string, controls: readonly string[]): boolean {
  if (!failureSentence(line)) return false;
  const said = line.trim().toLowerCase();
  if (controls.some(name => name.trim().toLowerCase() === said)) return false;
  return FAILURE_SIGNALS.some(signal => {
    const found = signal.exec(line);
    if (!found) return false;
    return !IN_GENERAL.test(line.slice(0, found.index)) && !NAMES_SOMETHING.test(line.slice(found.index + found[0].length));
  });
}

export function newPlatformError(workflow: Workflow, page: Snapshot, opening: Snapshot): boolean {
  const split = /\n+|(?<=[.!?])\s+/;
  const original = new Set(opening.text.split(split).map(line => line.trim()));
  return page.text.split(split).some(line => {
    if (original.has(line.trim()) || !statesFailure(line, page.controls)) return false;
    // A dated payment can change status on Retry. Only allow past entries
    // when opening history to read a heading or a completed transaction.
    if (/\bpayment (failed|declined)\b/i.test(line) && !/\b(?:retry|try again)\b/i.test(workflow.description)
        && !/^\s*payment history\s*$/im.test(opening.text) && /^\s*payment history\s*$/im.test(page.text)) {
      const pastEntry = /^(?:yesterday|last (?:week|month|year)|\d+ days? ago):\s*payment (failed|declined)\.?$/i.test(line.trim());
      const readingHistory = workflow.expect.some(e => /\bpayment (history|completed|succeeded)\b/i.test(e));
      if (pastEntry && readingHistory && judgeAll(workflow.expect, page.text) === 'met') return false;
    }
    return !workflow.expect.some(e => {
      if (!expectsFailure(e)) return false;
      if (judge(e, line) === 'met') return true;
      // The rest of an expected message can be elsewhere, such as a Retry button.
      // Require the failure itself on this line so another outage still counts.
      const parts = e.split(QUOTED).filter(Boolean).map(part => part.trim());
      const errors = parts.filter(part => failureSentence(part));
      return judge(e, page.text) === 'met' && errors.some(part => shows(line, part));
    });
  });
}

export async function nextPlatformChoice(
  workflow: Workflow, page: Snapshot, history: readonly Action[], planner: Planner, opening: Snapshot,
): Promise<Action | undefined> {
  const label = pendingPlatformLabel(workflow, page, history);
  if (!label) return undefined;
  // Do not let a later click erase an unexpected failure. A retry must
  // itself be named in this sequence, even when a generic button is visible.
  const recovery = history.some(action => action.kind === 'click') && newPlatformError(workflow, page, opening);
  if (recovery && !/^(?:retry|try again|reconnect)\b/i.test(label)) {
    return { kind: 'stuck', reason: 'no-control', why: 'An error interrupted the named actions.' };
  }
  // Run the usual field rules before an enabled submitter. The sequence
  // owns the click, even when a receipt is already visible.
  if (page.fields.some(field => !field.filled)) {
    const answer = planner instanceof DeterministicPlanner
      ? await planner.next(workflow, page, history, true)
      : await planner.next(workflow, page, history);
    if (answer.kind === 'fill' || answer.kind === 'check') return answer;
  }
  const control = anchored(label);
  if (!uniqueControl(page, control)) {
    if (history.some(action => action.kind === 'click') && (failureSentence(page.text) !== undefined || (page.status ?? 0) >= 400)) {
      // Let the driver judge the settled error screen against the expectation.
      return { kind: 'stuck', reason: 'no-control', why: 'An error appeared before the next named control.' };
    }
    return { kind: 'stuck', reason: 'no-control', missingControl: true,
      why: 'The next named control is missing or ambiguous.' };
  }
  return { kind: 'click', control, recovery, reason: 'named-control', why: 'Follow the next control named in the task.' };
}


/** Resolve a declared alternative on this launch. Never fall back to a
 *  generic submit action when the requested control is missing or ambiguous. */
export function goalChoice(label: string, page: Snapshot, history: readonly Action[]): Action | undefined {
  if (history.length) return { kind: 'done', why: 'Observed the result of the approved choice.' };
  const control = anchored(label);
  if (!uniqueControl(page, control)) return undefined;
  return { kind: 'click', control, why: 'The opening screen offers the approved choice.' };
}

export function uniqueControl(page: Snapshot, control: RegExp): boolean {
  return !page.ambiguous?.some(name => control.test(name))
    && page.controls.filter(name => control.test(name)).length === 1;
}

/** Turn an accessible name into a pattern that matches it exactly. */
export function anchored(name: string): RegExp {
  return new RegExp('^' + name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$', 'i');
}

/** What a checker concluded about an expectation.
 *
 * Three answers rather than two, and the third is the honest one. An
 * expectation is a sentence written for a person: "The account shows the paid
 * plan after checkout completes" is satisfied by a page saying "Pro plan,
 * active", and no amount of word matching decides that reliably.
 *
 * So without a model the checker says met when it is sure, unmet when the page
 * is actively saying the opposite, and unclear the rest of the time. Unclear
 * becomes UNVERIFIED, which is exactly right: the workflow ran, nothing broke,
 * and nobody should claim it proved anything.
 */
export type Judgement = 'met' | 'unmet' | 'unclear';

/** Signals that a page is showing a failure rather than a result.
 *
 * THE ONE THAT WAS MISSING, and it is the sentence this repository's own site
 * shows when its forms cannot reach their control plane. Somebody filled in
 * the careers form on antifailure.dev and read "Could not reach the server."
 * Nothing here matched it, so `judge` returned `unclear`, the attempt came
 * back `page-unreadable`, the verdict was UNVERIFIED, and the runner exited
 * zero over a form that did not work. An agent that drives a page and cannot
 * recognise the page telling it the request never arrived is an agent that
 * cannot say no about the failure it is most likely to meet.
 *
 * Written as the shapes a front end actually renders rather than as the one
 * sentence: "could not reach", "unable to reach", "network error", "check your
 * connection", "try again" alongside a refusal. Each is a sentence a page
 * shows INSTEAD of a result, which is the whole membership rule here. A page
 * that merely mentions an error somewhere in its help text does not match,
 * because every pattern requires the wording a failure banner uses.
 */
const FAILURE_SIGNALS: readonly RegExp[] = [
  /\bsomething went wrong\b/i,
  /\bunexpected error\b/i,
  /\binternal server error\b/i,
  /\bpayment (failed|declined)\b/i,
  /\bcould not (complete|process|record|confirm|reach|connect)\b/i,
  /\b(could|can)(\s+not|not|n?['’]t) reach\b/i,
  /\b(unable|failed) to (reach|connect|load|send|submit)\b/i,
  /\bnetwork error\b/i,
  /\bcheck your connection\b/i,
  /\b(500|502|503)\b.*\berror\b/i,
];

/** failureSentence returns the sentence a failure signal matched, or nothing.
 *
 * The point of it is the report. `expectation-not-met` used to be reported as
 * "The page shows an error rather than what was expected", which tells a
 * reader that something is wrong and not one word about what. The sentence the
 * page actually showed is the difference between a red mark somebody has to
 * reproduce and a red mark somebody can act on, and between two failures that
 * look identical in a summary: a control plane that has no such route and a
 * control plane that refused this hostname both break the same form, and the
 * page says something different about each.
 */
export function failureSentence(text: string): string | undefined {
  // Split on sentence ends and on line breaks, because a banner is usually its
  // own block and often carries no full stop at all.
  const pieces = text.split(/\n+|(?<=[.!?])\s+/).map((p) => p.trim()).filter(Boolean);
  for (const piece of pieces) {
    if (FAILURE_SIGNALS.some((p) => p.test(piece))) {
      return piece.length > 300 ? clipWords(piece, 297) + '...' : piece;
    }
  }
  // A signal that spans the pieces this split produced still has to be
  // reportable, so fall back to saying which pattern matched the whole page
  // rather than returning nothing and losing the only evidence there is.
  const whole = FAILURE_SIGNALS.find((p) => p.test(text));
  return whole ? clipWords(text, 297) : undefined;
}

/** clipWords cuts between two words and never inside one, because half a secret
 *  is one that nobody finds. One word that is longer than that is left out. */
function clipWords(text: string, cap: number): string {
  return text.length <= cap ? text : text.slice(0, cap + 1).replace(/\S*$/, '').trimEnd();
}

/** notFound names the expectations that were not met, as one sentence.
 *
 * THE FAILURE THIS REPLACES. Every `expectation-not-met` was explained as the
 * page, the screen or the output showing an error rather than what was
 * expected, whether or not anything on it was an error. `judge` answers
 * `unmet` for two different reasons: a failure banner, and a quoted string
 * that is simply absent. The second is the common one, and it is exactly what
 * a deliberately impossible expectation produces: an iOS journal showing every
 * entry it should, and a terminal program drawing its whole healthy menu, were
 * both reported as showing an error. A reader debugging a real failure went
 * looking for an error that did not exist, when the useful facts were which
 * expectation was missing and what was there instead.
 *
 * Only the expectations `judge` answered `unmet` for are named, because an
 * unclear one is a different fact and a met one is not missing at all.
 */
export function notFound(expectations: readonly string[], text: string): string {
  const missing = expectations.filter((e) => judge(e, text) === 'unmet');
  const names = (missing.length > 0 ? missing : expectations).map(quoteExpectation);
  const said = names.length === 1 ? `${names[0]} was not found.`
    : `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]} were not found.`;
  // The wrong amount is the useful fact, and it stands where the right one was
  // expected.
  const near = missing.flatMap((e) => quotedParts(e).filter((q) => !shows(text, q))).map((q) => standsInstead(q, text)).find(Boolean);
  return near ? `${said} It says "${near}" instead.` : said;
}

/** observed says what was showing, for a miss where nothing was an error.
 *
 * The start of a page is its heading and the end of what a terminal program
 * printed is where its answer is, so the caller says which end is the
 * evidence. The sentence deliberately claims no error, because the caller only
 * reaches it when `failureSentence` found none. */
export function observed(text: string, from: 'start' | 'end'): string {
  const flat = text.replace(/\s+/g, ' ').trim();
  if (!flat) return 'No error was showing, and nothing else was either.';
  const cap = 160;
  // Between two words and never inside one. The result is scrubbed of secrets
  // when it is finished, and half a secret is one the scrub does not know.
  const room = cap - 3;
  const cut = flat.length <= cap
    ? flat
    : from === 'start'
      ? flat.slice(0, room + 1).replace(/\S*$/, '').trimEnd() + '...'
      : '...' + flat.slice(flat.length - room - 1).replace(/^\S*/, '').trimStart();
  return `No error was showing. Instead it showed: "${cut}"`;
}

export function found(expectations: readonly string[]): string {
  return 'Every expectation is visible on the page. Found ' + listExpectations(expectations) + '.';
}

/** listExpectations names each expectation on its own, quoted, for a line a
 *  person reads: `"Repository", "Branch", "State", "Created"`. Expectations are
 *  judged one by one, and joined with a bare space four of them read as one
 *  phrase nobody wrote and no page shows, so a reader following the steps went
 *  looking for `Repository Branch State Created`. */
export function listExpectations(expectations: readonly string[]): string {
  return expectations.map(quoteExpectation).join(', ');
}

/** quoteExpectation renders an expectation the way its author wrote it, so a
 *  quoted one keeps its own quotes rather than gaining escaped ones. */
function quoteExpectation(expectation: string): string {
  return verbatim(expectation) === undefined ? JSON.stringify(expectation) : expectation.trim();
}

/** An expectation asking for a string exactly, rather than for its sense.
 *
 * `"It is written down."`, quotes included. Anything between a leading and a
 * trailing double quote is required on the page character for character, up to
 * case and run of whitespace.
 *
 * WHY THIS EXISTS. An expectation once passed on scattered words. Two thirds of the meaningful words is a low bar on
 * a page with four thousand characters of prose on it: "Use a public http or
 * https link without credentials", the control plane's own refusal, scores six
 * of seven against the UNSUBMITTED careers page, because `public`, `link`,
 * `use`, `credentials` and an install command containing `https` are all
 * already there. The expectation was met before the agent touched the form.
 *
 * A page that renders a specific sentence when something works and a different
 * one when it does not is the ordinary case for a form, and for that case
 * there is nothing to infer. Quoting it says so, and turns a miss into `unmet`
 * rather than `unclear`: a string is present or absent, and there is no third
 * answer to hedge towards.
 */
function verbatim(expectation: string): string | undefined {
  const quoted = /^\s*"([\s\S]+)"\s*$/.exec(expectation);
  return quoted?.[1];
}

const QUOTED = /"([^"]*[^"\s][^"]*)"|\u201c([^\u201d]*[^\u201d\s][^\u201d]*)\u201d/g;

/** quotedParts are the strings an expectation asks for exactly: all of it when
 *  it is one quoted sentence, otherwise every part of it that stands in quotes.
 *
 * WHY PARTS COUNT. `The basket shows "Total 12.00"` is how a person writes it,
 * and only a sentence quoted from its first to its last character was taken
 * exactly. This one was met by two thirds of its words, `basket` and `total`,
 * on a page that said 15.00, and the report said that every expectation was
 * visible. The word that may be missing was the amount.
 */
export function quotedParts(expectation: string): string[] {
  const whole = verbatim(expectation);
  if (whole !== undefined && !whole.includes('"')) return [whole];
  return [...expectation.matchAll(QUOTED)].map((m) => (m[1] ?? m[2])!);
}

/** shows finds a string on the page as it was written, up to case and runs of
 *  whitespace, and not inside a longer word or number: 12.00 is not in 112.00,
 *  paid is not in unpaid, and $5 is not in $5.99.
 *
 * Only scripts that put spaces between words have such borders. A sentence in
 * Japanese goes on without one, so a letter beside it says nothing there. */
function shows(text: string, exact: string): boolean {
  const haystack = normalize(text);
  const needle = normalize(exact).trim();
  if (needle === '') return true;
  const letter = /[\p{Script=Latin}\p{Script=Greek}\p{Script=Cyrillic}\p{M}]/u;
  const word = (c: string) => letter.test(c) || /[\d_]/.test(c);
  const joined = (a: string, b: string) => word(a) && word(b);
  for (let at = haystack.indexOf(needle); at >= 0; at = haystack.indexOf(needle, at + 1)) {
    const end = at + needle.length;
    if (joined(haystack[at - 1] ?? '', needle[0]!) || joined(needle[needle.length - 1]!, haystack[end] ?? '')) continue;
    // A whole amount goes on behind a point or a comma: 5 is not 5.99 or 5,000,
    // and it is 5.00. An amount with a point of its own ends where it ends, so
    // that "Version 1.4" is still found on "Version 1.4.2".
    const goesOn = /(?:^|[^\d.,])\d+(?:[,.]\d{3})*$/.test(needle) ? /^[.,](\d+)/.exec(haystack.slice(end)) : null;
    if (goesOn && !/^0{1,2}$/.test(goesOn[1]!)) continue;
    // And in front of one: 000 is not in 5,000.
    if (/^\d/.test(needle) && /\d[.,]$/.test(haystack.slice(Math.max(0, at - 2), at))) continue;
    return true;
  }
  return false;
}

/** standsInstead is what the page shows where a quoted string was expected, when
 *  it begins the same way: "Total 15.00" for "Total 12.00". */
function standsInstead(exact: string, text: string): string | undefined {
  const flat = text.replace(/\s+/g, ' ');
  const words = exact.trim().split(/\s+/);
  for (let n = words.length - 1; n > 0; n--) {
    const start = words.slice(0, n).join(' ');
    if (!/\p{L}{3}/u.test(start)) return undefined;
    const at = flat.toLowerCase().indexOf(start.toLowerCase());
    // Whole or not at all. What is reported is scrubbed of secrets later, and half
    // a secret is one the scrub does not know.
    const there = at < 0 ? '' : flat.slice(at).split(' ').slice(0, words.length).join(' ').trim();
    if (at >= 0) return there.length <= 200 ? there : undefined;
  }
  return undefined;
}

/** amounts are the numbers in a text by their value, however the page writes
 *  them: 1200, 1,200, 1.200,00, 1 200 and $1,200.00 are one amount. One that can
 *  be read in two ways, as 1.200 can, counts as both. A digit inside a word, as
 *  in http2 or 2fa, is a part of the word. */
function amounts(text: string): Set<number>[] {
  const found = text.replace(/[\u00a0\u202f\u2009]/g, ' ').matchAll(/(?<![\p{L}\d_])\d+(?:[.,'\u2019 ]\d+)*(?![\p{L}\d_])/gu);
  return [...found].map(([raw]) => {
    const out = new Set<number>();
    const add = (whole: string, part = '') => out.add(Number(`${whole.replace(/\D/g, '')}.${part || 0}`));
    const last = /^(.*)[.,](\d+)$/.exec(raw);
    if (!last) add(raw);
    else {
      add(last[1]!, last[2]);
      if (/^\d{1,3}(?:[.,'\u2019 ]\d{3})+$/.test(raw)) add(raw);
    }
    // Numbers that only a space parts can be neighbours: "3 200" in a table.
    if (raw.includes(' ')) for (const one of raw.split(' ')) for (const inner of amounts(one)) for (const v of inner) out.add(v);
    return out;
  });
}

export function missingAmount(sentence: string, text: string): boolean {
  const asked = amounts(sentence);
  if (!asked.length) return false;
  const there = amounts(text);
  return asked.some((amount) => !there.some((shown) => [...amount].some((v) => shown.has(v))));
}

/** A sentence that says what is missing. "no. 12" is a number and no such word. */
const DENIES = /\b(?:not|never|without|cannot|hidden|gone|disappears?|disappeared|vanish(?:es|ed)?|no(?!\.? ?\d))\b|n['\u2019]t\b/i;
/** A sentence about what somebody typed, which is no part of a page's text. */
const TYPED = /\b(?:fields?|inputs?|placeholder|(?:text|search|input|combo|check) ?box)\b/i;

/** undecided is why the quoted part of an expectation cannot decide it, or
 *  undefined when it can.
 *
 * WHY A DENIAL IS NOT READ. `The page does not show "Payment failed"` holds when
 * the quoted text is absent, and taking its absence as a miss failed the healthy
 * page. Turning the answer round is no way out either: `"Saved" is shown and the
 * form is not` denies something else. So it is said, and nobody is blamed. */
export function undecided(expectation: string, text: string): 'denies' | 'typed' | undefined {
  const quoted = quotedParts(expectation);
  if (quoted.length === 0) return undefined;
  const whole = verbatim(expectation);
  const rest = whole !== undefined && !whole.includes('"') ? '' : expectation.replace(QUOTED, ' ');
  if (DENIES.test(rest)) return 'denies';
  if (TYPED.test(rest) && quoted.some((q) => !shows(text, q))) return 'typed';
  return undefined;
}

/** undecidedAdvice says it to the person who wrote the line, the line first. */
export function undecidedAdvice(expectations: readonly string[], text: string, where: 'page' | 'terminal'): string | undefined {
  for (const e of expectations) {
    const why = undecided(e, text);
    if (why === 'denies') {
      return `${quoteExpectation(e)} says what should be missing, and expect only confirms what is there. `
        + (where === 'page' ? 'Quote what the page shows instead.' : 'Put the text under never, or quote what is shown instead.');
    }
    if (why === 'typed') return `${quoteExpectation(e)} asks what a field holds, which is not in the text that was read. Quote something that is shown as text.`;
  }
  return undefined;
}

const ARTICLE = /\b(?:the|an|a)\s+/gi;
const FILLER = /^(?:the|an|a|page|screen|and|is|are|on|in|of|to|for|with|shows?|says?|reads?|displays?|contains?|mentions?)$/i;

export function expectsFailure(sentence: string): boolean {
  if (DENIES.test(sentence)) return false;
  return /\b(?:error|errors|failed|failure|declined)\b/i.test(sentence)
    || FAILURE_SIGNALS.some((pattern) => pattern.test(sentence));
}

/** judge decides one expectation against the page. */
export function judge(expectation: string, text: string, exploration = false): Judgement {
  const quoted = quotedParts(expectation);
  if (quoted.some((q) => !q.trim())) return 'unclear';
  if (undecided(expectation, text) !== undefined) return 'unclear';
  // Never `unclear`. The whole point of quoting a sentence is that its absence
  // is an answer, and the run that found this needed exactly that: "Could not
  // reach the server" is on the page instead, and reporting the careers form as
  // UNVERIFIED over it exits zero.
  if (quoted.some((q) => !shows(text, q))) return 'unmet';
  const rest = expectation.replace(QUOTED, ' ');
  if (!exploration) {
    const error = !expectsFailure(expectation) && FAILURE_SIGNALS.some((p) => p.test(text));
    if (quoted.length) {
      const words = rest.split(/\s+/).map(trimPunctuation).filter((w) => w && !FILLER.test(w));
      if (words.length && error) return 'unclear';
      return words.every((word) => shows(text, word)) && !missingAmount(rest, text) ? 'met' : 'unclear';
    }
    const literal = expectation.trim().replace(/^\(+|[).,!?:;]+$/g, '').replace(ARTICLE, '').trim();
    const there = literal && shows(text.replace(ARTICLE, ''), literal) && !missingAmount(literal, text);
    // An old failed payment can stand under the heading that was asked for.
    if (error) return there ? 'unclear' : 'unmet';
    return there ? 'met' : 'unclear';
  }
  // Only exploratory goals use partial word overlap.
  const haystack = normalize(text);
  // The quoted words count as well, as they always did. "The page says" only
  // leads up to the quote, and no page has those words on it.
  const words = keywords(expectation).filter((w) => quoted.length === 0 || !LEADS_UP.has(w));
  if (words.length === 0) return quoted.length > 0 ? 'met' : 'unclear';

  const hits = words.filter((w) => haystack.includes(w)).length;
  const ratio = hits / words.length;

  // Sure enough to call it met. Not all of them, because an expectation
  // carries connective words no page repeats, and requiring all would mean
  // writing expectations for the matcher instead of for a person.
  if (ratio >= 0.66) {
    // Never with a number missing. It is one word of many to the ratio, and the
    // one that says whether the total is right. Not `unmet` either: "shows 3
    // rows" is true on a page that shows three rows and no 3.
    return missingAmount(rest, text) ? 'unclear' : 'met';
  }

  // The page is showing a failure, which is a real answer rather than an
  // absence of one.
  if (FAILURE_SIGNALS.some((p) => p.test(text))) return 'unmet';

  return 'unclear';
}

/** judgeAll combines the expectations.
 *
 * One unmet expectation decides the whole thing, because a workflow that half
 * worked did not work. One unclear expectation makes the whole thing unclear,
 * because a result that rests on a guess is not a result.
 */
export function judgeAll(expectations: readonly string[], text: string): Judgement {
  if (expectations.length === 0) return 'unclear';
  const judgements = expectations.map((e) => judge(e, text));
  if (judgements.includes('unmet')) return 'unmet';
  if (judgements.includes('unclear')) return 'unclear';
  return 'met';
}

/** firstShown returns the first of `never` that the text shows, or undefined.
 *
 * A thing a program must NEVER show is matched character for character, up to
 * case and runs of whitespace, exactly as a quoted expectation is, and the
 * quotes are optional because there is no other form to tell it apart from.
 *
 * A forbidden prefix also counts inside a longer word. */
export function firstShown(never: readonly string[] | undefined, text: string): string | undefined {
  if (!never || never.length === 0) return undefined;
  const haystack = normalize(text);
  return never.find((n) => {
    const needle = normalize(verbatim(n) ?? n).trim();
    return needle !== '' && haystack.includes(needle);
  });
}

/** meetsAll reports whether every expectation is definitely satisfied. */
export function meetsAll(expectations: readonly string[], text: string): boolean {
  return judgeAll(expectations, text) === 'met';
}

/** What a sentence says in front of a quote, about where to look. */
const LEADS_UP = new Set(['page', 'screen', 'says', 'say', 'reads', 'read', 'text', 'displays', 'display', 'contains', 'appears', 'visible', 'message', 'words', 'there']);

const STOP_WORDS = new Set([
  'the', 'a', 'an', 'is', 'are', 'was', 'were', 'be', 'been', 'and', 'or', 'that', 'this',
  'it', 'its', 'on', 'in', 'at', 'to', 'of', 'for', 'with', 'as', 'after', 'before',
  'then', 'not', 'no', 'shows', 'show', 'should', 'must', 'will', 'can', 'confirm',
  'rather', 'than', 'back', 'you', 'your', 'completes', 'complete', 'arrives',
]);

/** keywords pulls the words that carry meaning out of an expectation.
 *
 * THE RULE, and it is the whole of this function's correctness: a keyword may
 * be NARROWED to a substring of the word it came from, and may never be
 * REWRITTEN into a different string. The page is compared against it with
 * `includes`, and the page is only lowercased and whitespace-collapsed, so a
 * keyword that is not a substring of what the author wrote is a keyword no page
 * can ever contain.
 *
 * THE FAILURE. This used to strip every character that is not a letter or a
 * digit, from anywhere in the word: `word = raw.replace(/[^a-z0-9]/g, '')`.
 * That is a rewrite rather than a narrowing, and it made an ordinary
 * expectation permanently unmeetable. `total_cents` was searched for as
 * `totalcents`, `order_id` as `orderid`, `v1.2.3` as `v123`, `application/json`
 * as `applicationjson`. None of those appear on any page that shows the string
 * the author actually wrote, so the keyword scored zero for the life of the
 * manifest and `judge` answered `unclear`, which is reported as UNVERIFIED and
 * exits zero. The expectation could neither pass nor fail, and nothing said so.
 *
 * THIS REPOSITORY WAS ITSELF AN INSTANCE. The dogfood workflow
 * `a-visitor-finds-the-operator-door` expects "Operator sign-in" against the
 * operator portal, whose title is the words "Operator sign-in". `sign-in`
 * became `signin`, one of its two keywords could never hit, and the workflow
 * read `unclear` on the page it was written for.
 *
 * WHY THE TRIMMING STAYS. The stripping was there for prose, so that
 * "Welcome back!" matches a page saying "Welcome back" and a sentence's final
 * full stop does not cost a word. In prose the punctuation that gets in the way
 * is at the EDGES of a word, so trimming the edges keeps all of that and gives
 * up nothing: `credentials.` still becomes `credentials`, which is a substring
 * of what was written. Only the inner separators, the ones that carry meaning
 * in an identifier, are kept.
 *
 * Letters and digits in any script count, so an accented word narrows to itself
 * rather than to the ASCII fragment in the middle of it.
 */
export function keywords(expectation: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of normalize(expectation).split(/\s+/)) {
    const word = trimPunctuation(raw);
    if (word.length < 3 || STOP_WORDS.has(word) || seen.has(word)) continue;
    seen.add(word);
    out.push(word);
  }
  return out;
}

/** trimPunctuation removes the punctuation wrapped around a word and leaves the
 *  word itself alone, so the result is always a substring of the input. */
function trimPunctuation(word: string): string {
  return word.replace(/^[^\p{L}\p{N}]+/u, '').replace(/[^\p{L}\p{N}]+$/u, '');
}

/** unmatchable names the expectations that no page could ever have satisfied.
 *
 * An expectation reaches the word-ratio path with nothing to look for when
 * every word in it is a stop word or shorter than three characters: `judge`
 * answers `unclear` forever, whatever the application does. That is the same
 * silent shape the separator bug had, and the answer to it is the same one:
 * say it, rather than let a reader conclude from an unverified row that the
 * page was at fault.
 *
 * Quoted expectations are never listed. A quoted string is required exactly and
 * its absence is `unmet`, which is an answer.
 */
export function unmatchable(expectations: readonly string[]): string[] {
  return expectations.filter((e) => quotedParts(e).length === 0 && keywords(e).length === 0);
}

function normalize(s: string): string {
  return s.toLowerCase().replace(/\s+/g, ' ');
}

/** Re-exported so a caller does not need two imports to drive a page. */
export type { Page };
