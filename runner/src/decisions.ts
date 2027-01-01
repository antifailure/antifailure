import { createHash } from 'node:crypto';
import { looksMinted, reduceURL } from './observe.ts';
import { anchored, answerFor, meetsAll, namedControls, quotedParts, type Action, type Planner, type Snapshot, type Workflow } from './workflow.ts';

// Local to one workflow and agent. Keep neither page text nor answers. A
// retry can repeat a choice, never a typed identity or a previous verdict.
export class ActionTree {
  readonly #choices: { state: string; control?: RegExp }[] = [];

  async next(
    task: Workflow, page: Snapshot, history: readonly Action[], rules: Planner, adviser?: Planner,
  ): Promise<Action> {
    const state = createHash('sha256').update(JSON.stringify(page)).digest('hex');
    const index = history.length;
    const prior = this.#choices[index];
    if (prior?.state !== state) this.#choices.length = index;
    const previous = this.#choices[index - 1];
    if (previous?.state === state && previous.control &&
        page.submits.some((name) => previous.control!.test(name))) {
      return { kind: 'stuck', reason: 'unchanged-form', why: 'The form did not change after submission. Do not send it twice.' };
    }

    const recovery = (page.status ?? 0) >= 500;
    const named = namedControls(task, page, recovery);
    if (recovery) {
      const excluded = task.description.split(/[.!?;]/)
        .filter((sentence) => /\b(?:not|never|without|avoid|skip|except|\w+n['’]t)\b/i.test(sentence))
        .flatMap((description) => namedControls({ description }, page, true));
      const link = named.find((name) => page.recoveryLinks?.includes(name) && !excluded.includes(name) &&
        !this.#choices.slice(0, index).some((step) => step.state === state && step.control?.test(name)));
      if (link && !meetsAll(task.expect, page.text)) {
        const control = anchored(link);
        this.#choices[index] = { state, control };
        return { kind: 'click', control, linkOnly: true, reason: 'named-control', why: 'Follow the link named in the task.' };
      }
      return { kind: 'stuck', reason: 'server-error', why: 'The server returned an error and there is no clear link to follow.' };
    }
    const choice = await rules.next(task, page, history);
    let action = choice;
    if (choice.kind !== 'done' && prior?.state === state && prior.control &&
        page.controls.filter((name) => prior.control!.test(name)).length === 1) {
      action = { kind: 'click', control: prior.control, reason: 'retry', why: 'The same page and control appeared on this retry.' };
    } else if (adviser && !decided(task, page, choice, named)) {
      action = await adviser.next(task, page, history);
    }
    const control = action.kind === 'click' ? action.control : undefined;
    if (prior?.control?.source !== control?.source) this.#choices.length = index;
    this.#choices[index] = control ? { state, control } : { state };
    return action;
  }
}

function decided(task: Workflow, page: Snapshot, action: Action, named: readonly string[]): boolean {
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

// Keep comparison data separate from the report, which can quote the page.
// A saved event can veto a choice, but cannot supply an action or an answer.
export class DecisionPath {
  readonly #events: string[] = [];
  readonly #replies: string[] = [];

  get events(): string[] {
    this.#flush();
    return this.#events;
  }

  // Parallel requests can finish in either order between two choices.
  #flush(): void {
    for (const event of this.#replies.sort()) {
      if (!this.#note(event)) break;
    }
    this.#replies.length = 0;
  }
  readonly #expected: readonly string[] | undefined;
  different = false;

  constructor(expected?: readonly string[]) {
    this.#expected = expected;
  }

  #note(event: string): boolean {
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
    this.#flush();
    return this.#note(`task ${fingerprint(task.name)} attempt ${attempt}`)
      && this.#note(`open ${fingerprint(task.startPath ?? '/')}`);
  }

  readonly reply = (method: string, url: string, status: number, from?: string): void => {
    const verb = /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)$/.test(method) ? method : 'OTHER';
    if (this.different || this.#replies.length > 2048) return;
    this.#replies.push(`reply ${verb} ${status} ${fingerprint(JSON.stringify([from ? route(from) : null, route(url)]))}`);
  };

  readonly option = (value: string, label = '', unique = true): boolean => {
    this.#flush();
    const stable = unique && label && looksMinted(value) ? null : value;
    return this.#note(`option ${fingerprint(JSON.stringify([stable, label]))}`);
  };

  choose(action: Action): boolean {
    this.#flush();
    const target = action.kind === 'click' ? action.control.source
      : action.kind === 'fill' || action.kind === 'check' ? action.field.source : '';
    return this.#note(`${action.kind} ${action.reason ?? 'unknown'}${target ? ' ' + fingerprint(target) : ''}`);
  }
}

function fingerprint(value: string): string {
  return createHash('sha256').update(value).digest('hex');
}

function route(url: string): string {
  const address = new URL(url);
  address.search = '';
  address.hash = '';
  return reduceURL(address.href, []);
}
