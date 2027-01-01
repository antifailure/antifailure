import assert from 'node:assert/strict';
import type { Outcome } from '../src/verdict.ts';
import { cases, checkOutcome, rounds } from './platform-cases.ts';

// Keep one history per platform run, including results that failed the expectation.
export function shopRoundCheck(platform: string) {
  const previous = new Map<string, { round: number; result: string }>();
  return (round: typeof rounds[number], item: typeof cases[number], outcome: Outcome) => {
    const result = `${outcome.verdict} (${outcome.cause})`;
    const last = previous.get(item.name);
    previous.set(item.name, { round, result });
    if (last) {
      assert.equal(result, last.result, `${platform} ${item.name} changed from round ${last.round}: ${last.result} to round ${round}: ${result}. ${outcome.detail}`);
    }
    checkOutcome(item.verdict, outcome);
  };
}
