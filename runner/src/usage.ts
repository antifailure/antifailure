// Token usage reported for one model call, exactly as a provider sends it.
export interface CallUsage {
  readonly inputTokens: number;
  readonly outputTokens: number;
}

/** What one span of running spent on the model, and how honestly it can say so.
 *
 * calls is every completed model call, reported or not. unreportedCalls is
 * the ones that came back with no usage figures at all: a provider that
 * omitted them, or a cassette recording made before usage was recorded.
 * They contribute zero tokens and are counted separately, because zero tokens
 * must never be mistaken for a free call.
 *
 * source says where the calls came from: provider, cassette, or mixed when a
 * single span did both. A record run that hit some recordings on disk and
 * asked the model for the rest is mixed, and the reader learns that its
 * numbers come from two different places rather than assuming one.
 */
export interface Usage {
  readonly inputTokens: number;
  readonly outputTokens: number;
  readonly calls: number;
  readonly unreportedCalls: number;
  readonly source: 'provider' | 'cassette' | 'mixed';
}

/** UsageMeter accumulates what one workflow, across all of its attempts,
 *  spent on the model. The usage on a result is therefore the workflow's
 *  total, not the last attempt's.
 *
 * A call that threw is never recorded: the model never answered, so there is
 *  nothing to charge and nothing to reconcile.
 */
export class UsageMeter {
  #inputTokens = 0;
  #outputTokens = 0;
  #calls = 0;
  #unreportedCalls = 0;
  #source: 'provider' | 'cassette' | 'mixed' | undefined = undefined;

  /** Record one completed call.
   *
   * u is undefined when the answer carried no usage figures. The call still
   *  happened: it is counted in calls and in unreportedCalls, with zero
   *  tokens, so an unreported call reads as unknown rather than as free.
   * from says who answered, and it decides source together with every other
   *  call this meter saw.
   */
  record(u: CallUsage | undefined, from: 'provider' | 'cassette'): void {
    this.#calls += 1;
    if (u === undefined) {
      this.#unreportedCalls += 1;
    } else {
      this.#inputTokens += u.inputTokens;
      this.#outputTokens += u.outputTokens;
    }
    if (this.#source === undefined) {
      this.#source = from;
    } else if (this.#source !== from) {
      this.#source = 'mixed';
    }
  }

  /** The usage so far, or undefined when nothing was ever called.
   *
   * Undefined rather than zeros, so a workflow with no model calls has no
   *  usage field at all instead of looking like a call that cost nothing.
   */
  snapshot(): Usage | undefined {
    if (this.#calls === 0) return undefined;
    return {
      inputTokens: this.#inputTokens,
      outputTokens: this.#outputTokens,
      calls: this.#calls,
      unreportedCalls: this.#unreportedCalls,
      source: this.#source ?? 'provider',
    };
  }
}

/** addUsage sums two usages, for the document the engine reads back.
 *
 * Undefined is treated as nothing, so summing a run's results skips the
 *  workflows that never called the model. When both sides carry a source and
 *  they differ, the sum is mixed: a run that replayed some answers and asked
 *  the model for others carries both stories honestly.
 */
export function addUsage(
  a: Usage | undefined, b: Usage | undefined,
): Usage | undefined {
  if (a === undefined) return b;
  if (b === undefined) return a;
  const source = a.source === b.source ? a.source : 'mixed';
  return {
    inputTokens: a.inputTokens + b.inputTokens,
    outputTokens: a.outputTokens + b.outputTokens,
    calls: a.calls + b.calls,
    unreportedCalls: a.unreportedCalls + b.unreportedCalls,
    source,
  };
}
