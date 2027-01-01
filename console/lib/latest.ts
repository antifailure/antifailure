// Which answer a list hook is still allowed to show.
//
// A hook that fetches more than once can have two requests in flight: a filter
// change, a poll or a reload starting a new one while an older one has not
// answered. The network does not promise that they answer in the order they
// were asked, so "is this component still mounted" is not enough to decide
// whether a result may be applied. An older answer landing last would put the
// previous filter's rows, or the previous run, on screen under the new one and
// leave it there.
//
// This holds that decision in one place, free of React, so it can be tested.
// `begin` is for a request that replaces whatever was asked before it: every
// earlier request is stale from then on. `watch` is for a request that adds to
// the current answer, such as a next page: it does not make anything stale,
// and it is stale itself as soon as a replacing request begins, because the
// answer it would add to is gone.

export interface Latest {
  /** Starts a request that replaces every earlier one. */
  begin(): () => boolean;
  /** Starts a request that builds on the current answer without replacing it. */
  watch(): () => boolean;
}

export function latestWins(): Latest {
  let generation = 0;
  const at = (mine: number) => () => mine === generation;
  return {
    begin: () => at(++generation),
    watch: () => at(generation),
  };
}

/**
 * Whether a list hook's state is still about what is being asked.
 *
 * A hook can only reset its state from an effect, and React renders once
 * between a dependency changing and that effect. So each hook keeps the
 * dependencies its state belongs to and compares them while rendering: without
 * that, the old filter's answer is drawn under the new filter for that render.
 */
export function sameDeps(a: unknown[], b: unknown[]): boolean {
  return a.length === b.length && a.every((v, i) => Object.is(v, b[i]));
}
