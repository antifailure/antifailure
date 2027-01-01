import { createHash } from 'node:crypto';
import { anchored, answerFor, namedControls, quotedParts, type Action, type Planner, type Snapshot, type Workflow } from './workflow.ts';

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
    const prior = this.#choices[index];
    if (prior?.state !== state) this.#choices.length = index;
    const previous = this.#choices[index - 1];
    if (previous?.state === state && previous.control &&
        page.submits.some((name) => previous.control!.test(name))) {
      return { kind: 'stuck', why: 'The form did not change after submission. Do not send it twice.' };
    }

    const choice = await rules.next(task, page, history);
    const named = namedControls(task, page);
    if ((page.status ?? 0) >= 500) {
      if (choice.kind === 'click' && named.some((name) =>
        page.recoveryLinks?.includes(name) && choice.control.test(name))) return choice;
      return { kind: 'stuck', why: 'The server returned an error and there is no clear link to follow.' };
    }
    let action = choice;
    if (choice.kind !== 'done' && prior?.state === state && prior.control &&
        page.controls.filter((name) => prior.control!.test(name)).length === 1) {
      action = { kind: 'click', control: prior.control, why: 'The same page and control appeared on this retry.' };
    } else if (adviser && !decided(task, page, choice, named)) {
      action = await adviser.next(task, page, history);
    }
    if (index === 0) this.alternatives.clear();
    if (this.#copy && page.url.startsWith(this.#copy + '/') && page.navigation && (page.status ?? 200) < 400) {
      for (const name of named) {
        if (this.alternatives.size >= 8) break;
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
