// The one list of words for what a press cannot take back.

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
const DESTRUCTIVE: readonly RegExp[] = [
  /^(sign out|log out|logout|sign off)$/i,
  /\b(delete|destroy|erase|wipe)\b/i,
  /\b(deactivate|close|cancel) (account|subscription|plan|workspace|organisation|organization)\b/i,
  /\bremove\b/i,
  /\brevoke\b/i,
];

/** destructive reports whether a control should be left alone. */
export function destructive(control: string): boolean {
  return DESTRUCTIVE.some((p) => p.test(control));
}

/** What a question or a window can be about to do, by the start of the word, so that
 *  "deleted" and "deleting" are the same thing. */
const DOES = /\b(delet|destroy|eras|wip(?:e|ing)|deactivat|remov|revok|discard|overwrit|reset|los[et]|pay|paid|buy|purchas|charg|order|subscrib|publish|invit|send|sent|transfer|cancel|archiv|clos(?:e|ing) (?:your |the )?(?:account|plan|workspace)|sign(?:ed|ing)? (?:out|off)|log(?:ged|ging)? ?(?:out|off))\w*/gi;

/** consequences are the things a text says will happen, each by its stem. "Cancel" as the
 *  name of the button that does nothing is not one. */
export function consequences(text: string): string[] {
  const plain = text.replace(/\b(?:press|click|choose|or|and)\s+["']?cancel\b["']?/gi, ' ');
  return [...new Set([...plain.matchAll(DOES)].map((m) => m[1]!.toLowerCase()))];
}

/** Whole names of buttons that decide nothing. */
export const NOTHING: readonly RegExp[] = [
  /^(?:close|dismiss|x|\u00d7|\u2715|\u2716|\u2573)(?: (?:this|the|dialog|window|banner|message|popup|pop-up))*$/i,
  /^(?:no|no,? thanks|not now|maybe later|later|remind me later|go back|back|keep\b.*|stay\b.*)$/i,
  /^cancel$/i,
];
