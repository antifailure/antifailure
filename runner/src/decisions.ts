import { createHash } from 'node:crypto';
import { looksMinted, reduceURL } from './observe.ts';
import { anchored, answerFor, meetsAll, namedControls, quotedParts, uniqueControl, type Action, type Planner, type Snapshot, type Workflow } from './workflow.ts';
import { verdictFor, type Cause, type Verdict } from './verdict.ts';
import { serviceForChoices } from './choice-service.ts';

export interface NestedControls {
  readonly after: string;
  readonly controls: readonly string[];
}

interface Control {
  readonly label: string;
  readonly menuSize: number;
  resolve<T extends { label: string }>(visible: readonly T[]): T | undefined;
}

export interface ApprovedChoice extends Control {
  readonly next?: Control;
  readonly ordinal: number;
  readonly count: number;
}

function valid(labels: readonly string[], minimum = 2): boolean {
  return Array.isArray(labels) && labels.length >= minimum && labels.length <= 8 &&
    new Set(labels).size === labels.length &&
    labels.every(label => typeof label === 'string' && label.trim() && [...label].length <= 128);
}

function target(label: string, labels: readonly string[]): Control {
  return {
    label, menuSize: labels.length,
    resolve(visible) {
      if (labels.some(name => visible.filter(item => item.label === name).length !== 1)) return;
      return visible.find(item => item.label === label);
    },
  };
}

export interface ControlLeaf {
  readonly labels: readonly string[];
  status: Verdict | 'changed' | 'not-run';
}

export interface Observation {
  readonly stop?: boolean;
  readonly cause: Cause;
  readonly detail: string;
  readonly output: string;
}

// Each driver opens a fresh session, checks its own safety rules, resolves
// against live controls and guards the action with DecisionPath before input.
// Siblings are required checks, not retries: a pass cannot undo a failure.
export async function exploreControls(
  surface: string, labels: readonly string[], deadline: number, path: DecisionPath | undefined,
  drive: (choice: ApprovedChoice, remainingMs: number) => Promise<Observation>,
  nested?: NestedControls,
): Promise<{ outcome: Observation; controlVerdicts: Verdict[]; leaves: ControlLeaf[] }> {
  const leaves: ControlLeaf[] = [];
  const controlVerdicts: Verdict[] = [];
  const blocked = (detail: string, cause: Cause = 'environment-incomplete'): Observation => ({ cause, detail, output: '' });
  if (!valid(labels, nested ? 1 : 2) || (nested !== undefined &&
      (!nested || !labels.includes(nested.after) || !valid(nested.controls) ||
       labels.length - 1 + nested.controls.length > 8))) {
    return { outcome: blocked('Expected two to eight distinct approved paths.'), controlVerdicts, leaves };
  }
  for (const label of labels) {
    if (nested && label === nested.after) {
      for (const child of nested.controls) leaves.push({ status: 'not-run', labels: [label, child] });
    } else leaves.push({ status: 'not-run', labels: [label] });
  }
  let worst: Observation | undefined;
  const service = serviceForChoices(surface, deadline, path);
  for (const leaf of leaves) {
    if (path?.different) break;
    const remaining = deadline - Date.now();
    const label = leaf.labels[0]!;
    const child = leaf.labels[1];
    const choice: ApprovedChoice = {
      ...target(label, labels), count: leaves.length, ordinal: controlVerdicts.length + 1,
      ...(child && nested ? { next: target(child, nested.controls) } : {}),
    };
    const result = remaining <= 0 ? blocked('The shared time budget ran out.', 'budget-exhausted')
      : await service(choice, drive) ?? blocked(path?.different
        ? 'Replay stopped at a changed observation. Run again without replay to check the new result.'
        : 'Could not verify a fresh service copy and its effects for this choice.');
    path?.platform(surface, 'result', ...leaf.labels, result.cause, result.output);
    if (nested && path?.different) {
      leaf.status = 'changed';
      if (!worst || verdictFor(worst.cause) !== 'fail') worst = blocked('Replay changed at ' + leaf.labels.join(' > ') + '.');
      break;
    }
    const verdict = verdictFor(result.cause);
    leaf.status = verdict;
    controlVerdicts.push(verdict);
    if (!worst || verdict === 'fail' || verdictFor(worst.cause) === 'pass' ||
        (verdict === 'blocked' && verdictFor(worst.cause) !== 'fail')) {
      worst = { ...result, detail: leaf.labels.join(' > ') + ': ' + result.detail };
    }
    if (result.stop || path?.different || verdict === 'blocked') break;
  }
  if (!worst || (controlVerdicts.length < leaves.length && worst.cause === 'succeeded')) {
    worst = blocked('Replay stopped before every approved choice was checked.');
  }
  return { outcome: worst, controlVerdicts, leaves };
}

// Local to one workflow and agent. Keep neither page text nor answers. A
// retry can repeat a choice, never a typed identity or a previous verdict.
export class ActionTree {
  readonly #choices: { state: string; control?: RegExp }[] = [];

  readonly alternatives = new Set<string>();

  readonly #copy?: string;
  constructor(base?: string) {
    if (base) this.#copy = new URL(base).origin;
  }

  async next(
    task: Workflow, page: Snapshot, history: readonly Action[], rules: Planner, adviser?: Planner,
  ): Promise<Action> {
    const state = createHash('sha256').update(JSON.stringify(page)).digest('hex');
    const index = history.length;
    if (index === 0) this.alternatives.clear();
    const prior = this.#choices[index];
    if (prior?.state !== state) this.#choices.length = index;
    const previous = this.#choices[index - 1];
    if (previous?.state === state && previous.control &&
        page.submits.some((name) => previous.control!.test(name))) {
      return { kind: 'stuck', reason: 'unchanged-form', why: 'The form did not change after submission. Do not send it twice.' };
    }

    const choice = await rules.next(task, page, history);
    if (choice.kind === 'stuck' && choice.missingControl) {
      this.alternatives.clear();
      return choice;
    }
    const recovery = (page.status ?? 0) >= 500;
    const named = namedControls(task, page, recovery);
    if (recovery) {
      const excluded = task.description.split(/[.!?;]/)
        .filter((sentence) => /\b(?:not|never|without|avoid|skip|except|\w+n['’]t)\b/i.test(sentence))
        .flatMap((description) => namedControls({ description }, page, true));
      const link = named.find((name) =>
        (!choice.openingAction || (choice.kind === 'click' && choice.control.test(name))) &&
        page.recoveryLinks?.includes(name) && !excluded.includes(name) &&
        !this.#choices.slice(0, index).some((step) => step.state === state && step.control?.test(name)));
      if (link && !meetsAll(task.expect, page.text)) {
        const control = anchored(link);
        this.#choices[index] = { state, control };
        return { kind: 'click', control, linkOnly: true, reason: 'named-control', why: 'Follow the link named in the task.' };
      }
      return { kind: 'stuck', reason: 'server-error', why: 'The server returned an error and there is no clear link to follow.' };
    }
    let action = choice;
    if (choice.kind !== 'done' && prior?.state === state && prior.control &&
        page.controls.filter((name) => prior.control!.test(name)).length === 1) {
      action = { kind: 'click', control: prior.control, reason: 'retry', why: 'The same page and control appeared on this retry.' };
    } else if (adviser && !decided(task, page, choice, named)) {
      const suggestion = await adviser.next(task, page, history);
      if (!choice.openingAction) {
        action = suggestion;
      } else if (choice.kind === 'fill' && suggestion.kind === 'fill' && page.fields.some(field =>
        field.formIndex === choice.formIndex && choice.field.test(field.name) && suggestion.field.test(field.name))) {
        // Accept an answer without letting the adviser change form or skip submission.
        action = { ...choice, value: suggestion.value };
      }
    }
    if (this.#copy && page.url.startsWith(this.#copy + '/') && page.navigation && (page.status ?? 200) < 400) {
      // Only a section explicitly marked safe may contribute unnamed views.
      const candidates = new Set(named);
      if (task.discoverViews) {
        for (const link of page.navigation) candidates.add(link.name);
      }
      for (const name of candidates) {
        if (this.alternatives.size >= (task.discoverViews ? 32 : 8)) break;
        const exact = anchored(name);
        if (page.controls.filter(label => exact.test(label)).length !== 1 ||
            page.ambiguous?.some(label => exact.test(label)) || page.submits.some(label => exact.test(label))) continue;
        if (action.kind === 'click' && action.control.test(name)) continue;
        const slug = name.trim().toLowerCase().replace(/ +/g, '-');
        const links = page.navigation.filter((link) => link.name === name);
        if (links.length === 1 && /^[a-z][a-z-]{2,39}$/.test(slug) &&
            links[0]!.path === (task.startPath ?? '/').replace(/\/$/, '') + '/' + slug) {
          this.alternatives.add(slug);
        }
      }
    }
    const control = action.kind === 'click' ? action.control : undefined;
    if (prior?.control?.source !== control?.source) this.#choices.length = index;
    this.#choices[index] = control ? { state, control } : { state };
    return action;
  }
}

function decided(task: Workflow, page: Snapshot, action: Action, named: readonly string[]): boolean {
  if (action.openingAction && action.kind === 'click') return true;
  switch (action.kind) {
    case 'done': return task.expect.every((e) => quotedParts(e).length > 0);
    case 'fill': return page.fields.some((f) =>
      action.field.source === anchored(f.name).source && answerFor(task, f.name) !== undefined);
    case 'check': return page.fields.some((f) => f.required && (f.type === 'checkbox' || f.type === 'radio') && action.field.test(f.name));
    case 'click': {
      if (named.length !== 1 || !action.control.test(named[0]!)) return false;
      const instruction = task.description.trim().split(/[.!?]/, 1)[0]!.toLowerCase();
      return ['press', 'click', 'tap'].some((verb) => instruction === verb + ' ' + named[0]!.toLowerCase());
    }
    default: return false;
  }
}

type Link = { name: string; path: string };

// Only the operator can authorize a link. Neither task prose nor a recorded
// event can add a destination. Invalid settings must not enable a fallback.
export function approvedLinks(raw: string | undefined, task: Workflow): Link[] | undefined {
  if (raw === undefined) return undefined;
  try {
    const settings = JSON.parse(raw);
    if (!settings || typeof settings !== 'object' || Array.isArray(settings)) return [];
    if (!Object.hasOwn(settings, task.name)) return undefined;
    const links: unknown = settings[task.name];
    if (!Array.isArray(links) || links.length > 32) return [];
    const seen = new Set<string>();
    const result: Link[] = [];
    for (const entry of links) {
      const { name, path } = entry;
      if (Object.keys(entry).length !== 2 || typeof name !== 'string' || !name.trim() || name.length >= 60 ||
          typeof path !== 'string' || !/^\/[a-z/-]{1,80}$/.test(path) || path.startsWith('//') ||
          seen.has(name.toLowerCase())) return [];
      seen.add(name.toLowerCase());
      result.push({ name, path });
    }
    return result;
  } catch {
    return [];
  }
}

// Keep comparison data separate from the report, which can quote the page.
// A saved event can veto a choice, but cannot supply an action or an answer.
export class DecisionPath {
  readonly observed: string[] = [];
  readonly #events: string[] = [];
  readonly #reads: string[] = [];
  #batch = 0;

  get events(): string[] {
    this.#flush();
    return this.#events;
  }

  #flush(): void {
    for (const event of this.#reads.sort()) {
      if (!this.#compare(event)) break;
    }
    this.#reads.length = 0;
  }

  readonly #expected: readonly string[] | undefined;
  different = false;

  constructor(expected?: readonly string[]) {
    this.#expected = expected;
  }

  get expectsAdvice(): boolean {
    if (!this.#expected) return false;
    for (let i = this.#events.length; i < this.#expected.length; i++) {
      const event = this.#expected[i]!;
      if (event.startsWith('task ')) break;
      if (event.startsWith('click advised ')) return true;
    }
    return false;
  }

  async advisedLink(
    task: Workflow, page: Snapshot, links: Link[], ask: (names: string[]) => Promise<string | undefined>, required?: RegExp,
  ): Promise<Link | undefined> {
    this.#flush();
    if (this.different || !links.length || (page.status ?? 200) >= 400 ||
        /\b(?:not|never|without|avoid|skip|except|\w+n['’]t)\b/i.test(task.description)) return;
    const offered = links.filter(({ name, path }) =>
      (!required || required.test(name)) && uniqueControl(page, anchored(name)) &&
      page.controls.includes(name) && !page.submits.includes(name) &&
      page.navigation?.some(link => link.name === name && link.path === path));
    if (!offered.length) return;
    const event = (link: Link) => 'click advised ' + fingerprint(JSON.stringify([
      task.name, task.description, task.expect, task.persona, task.personas, links, offered, link,
    ]));
    let choice: Link | undefined;
    if (this.#expected) {
      const expected = this.#expected[this.#events.length];
      choice = offered.find(link => event(link) === expected);
    } else {
      const target = await ask(offered.map(link => link.name));
      choice = offered.find(link => link.name === target);
    }
    return choice && this.#note(event(choice)) ? choice : undefined;
  }

  #note(event: string, legacy?: string): boolean {
    this.#flush();
    if (this.different) return false;
    // Older recordings can only check the evidence they actually stored.
    // Accept their exact fingerprint at this position, including the route.
    if (legacy && this.#expected?.[this.#events.length] === legacy) event = legacy;
    this.observed.push(event);
    return this.#compare(event);
  }

  #compare(event: string): boolean {
    if (this.different) return false;
    if (this.#events.length >= 2048) {
      this.#events.push('overflow');
      this.different = true;
      return false;
    }
    this.#events.push(event);
    this.different = !!this.#expected && this.#expected[this.#events.length - 1] !== event;
    return !this.different;
  }

  begin(task: Workflow, attempt: number): boolean {
    return this.#note(`task ${fingerprint(task.name)} attempt ${attempt}`)
      && this.#note(`open ${fingerprint(task.startPath ?? '/')}`);
  }

  readonly reply = (method: string, url: string, status: number, from?: string, batch = 0, filled?: readonly boolean[]): void => {
    const verb = /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)$/.test(method) ? method : 'OTHER';
    if (this.different || this.observed.length > 2048) return;
    const routes = [from ? route(from) : null, route(url)];
    const prefix = `reply ${verb} ${status} `;
    const routeEvent = prefix + fingerprint(JSON.stringify(routes));
    let event = routeEvent;
    if (verb === 'POST') {
      this.#flush();
      const expected = this.#expected?.[this.#events.length];
      // Only legacy recordings omit the presence marker altogether.
      if (expected && filled && expected === prefix + fingerprint(JSON.stringify([...routes, filled]))) {
        event = expected;
      } else if (expected !== routeEvent) {
        event += ' presence ' + (filled ? fingerprint(JSON.stringify(filled)) : 'unavailable');
      }
    }
    // Only reads started before any response in this group can commute.
    if (verb !== 'GET' || from || (status >= 300 && status < 400)) {
      this.#note(event);
      return;
    }
    if (batch !== this.#batch) this.#flush();
    if (this.different) return;
    this.#batch = batch;
    this.observed.push(event);
    this.#reads.push(event);
  };

  readonly option = (value: string, label = '', unique = true): boolean => {
    const stable = unique && label && looksMinted(value) ? null : value;
    return this.#note(`option ${fingerprint(JSON.stringify([stable, label]))}`);
  };

  platform(surface: string, stage: 'goal' | 'choice' | 'result' | 'setup' | 'appium-unavailable' | 'missing-control', ...observation: unknown[]): boolean {
    // Older traces stored only the fingerprint. Preserve their comparison
    // while labelling new events with a bounded, non-sensitive stage.
    const legacy = this.#expected?.some(event => /^platform [a-f0-9]{64}$/.test(event));
    const digest = fingerprint(JSON.stringify([surface, ...observation]));
    if (stage === 'appium-unavailable' || stage === 'missing-control') {
      const oldStage = stage === 'missing-control' ? 'result' : 'goal';
      const prior = this.#expected?.[this.#events.length];
      if (prior === `platform ${digest}` || prior === `platform ${oldStage} ${digest}`) return this.#note(prior);
      return this.#note(`platform ${stage} ${digest}`);
    }
    const prefix = legacy ? 'platform' : `platform ${stage}`;
    return this.#note(`${prefix} ${digest}`);
  }

  platformStep(surface: string, page: Snapshot, action: Action): boolean {
    const target = action.kind === 'click' ? action.control.source
      : action.kind === 'fill' || action.kind === 'check' ? action.field.source
      : action.kind === 'goto' ? route(action.url) : '';
    const stage = action.kind === 'stuck' && action.missingControl ? 'missing-control'
      : action.kind === 'done' || action.kind === 'stuck' ? 'result' : 'choice';
    return this.platform(surface, stage, page.title, page.text, page.controls, page.fields, action.kind, target);
  }

  goal(name: string, seed: string, description: string): boolean {
    return this.#note(`goal ${fingerprint(JSON.stringify([name, seed, description]))}`);
  }

  discover(kind: 'click' | 'goto' | 'fill', target: string): boolean {
    return this.#note(`discover ${kind} ${fingerprint(kind === 'goto' ? route(target) : target)}`);
  }

  screen(page: Snapshot): boolean {
    // Keep the full screen out of the trace, including URLs and form values.
    const state = [route(page.url), page.title, page.text];
    if (page.ambiguous?.length) state.push(JSON.stringify(page.ambiguous));
    return this.#note(`screen ${fingerprint(JSON.stringify(state))}`);
  }

  choose(action: Action, page?: Snapshot): boolean {
    let target = action.kind === 'click' ? action.control.source
      : action.kind === 'fill' || action.kind === 'check' ? action.field.source : '';
    const event = (value: string) => `${action.kind} ${action.reason ?? 'unknown'}${value ? ' ' + fingerprint(value) : ''}`;
    let previous: string | undefined;
    if ((action.kind === 'fill' || action.kind === 'check') && action.formIndex !== undefined) {
      this.#flush();
      if (this.#expected?.[this.#events.length] === event(target)) {
        return this.#note('ownership-unrecorded');
      }
      const form = Object.values(page?.submitForms ?? {}).find(entry => entry.index === action.formIndex);
      target = JSON.stringify([target, page?.formOwners?.[action.formIndex] ?? form?.owner ?? action.formIndex]);
    }
    if (action.kind === 'click' && page?.submissions) {
      const name = page.controls.find(label => action.control.test(label));
      if (name && Object.hasOwn(page.submissions, name)) {
        const owner = page.submitForms?.[name];
        previous = JSON.stringify([target, page.submissions[name]]);
        target = JSON.stringify(owner ? [target, page.submissions[name], owner.owner ?? owner.index, owner.skipsValidation]
          : [target, page.submissions[name]]);
      }
    }
    return this.#note(event(target), this.#expected && previous && target !== previous ? event(previous) : undefined);
  }
}

function fingerprint(value: string): string {
  return createHash('sha256').update(value).digest('hex');
}

function route(url: string): string {
  const address = new URL(url, 'http://copy.invalid');
  address.search = '';
  address.hash = '';
  return reduceURL(address.href, []);
}
