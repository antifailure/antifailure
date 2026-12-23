// What an inspection never presses, and why it says it left it alone.
//
// The application runs in a simulator or beside a copy, and it is still pressed
// by something that reads only names. So whatever deletes, publishes, pays or
// ends the session is left, and the report lists it.

import { destructive } from '../explore.ts';

const RULES: readonly (readonly [RegExp, string])[] = [
  [/\b(?:sign|log)[ -]?(?:out|off)\b|\blogout\b/i, 'it ends the session'],
  [/\b(?:pay|buy|purchase|donate|check ?out|top up|upgrade|subscribe)\b|\bplace (?:the |my |your )?order\b|\bsend (?:money|payment)\b|^(?:transfer|withdraw)(?: |$)|[$£€]\s?\d/i, 'it may pay'],
  [/\bpublish\b|^(?:post|tweet|go live)$|\bpost (?:now|it|this|comment|reply|update)\b/i, 'it publishes'],
  [/\b(?:reset|uninstall|format|factory|unlink|clear all|empty trash|move to trash|discard all)\b/i, 'it throws something away'],
];

/** leaveAlone is why a control is not pressed, or undefined when it may be. */
export function leaveAlone(name: string): string | undefined {
  const rule = RULES.find(([p]) => p.test(name));
  if (rule) return rule[1];
  return destructive(name) ? 'it deletes something' : undefined;
}
