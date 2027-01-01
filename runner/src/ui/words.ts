// What a page is telling somebody, read from its words. Each question has two
// ways to be wrong, so every pattern here is tested on text it must not match.

const FAILURE = /\b(?:could ?n[o']t|could not|can(?:no|')t|unable to|failed(?: to)?|failure|went wrong|try(?:ing)? again|retry|unavailable|not available|offline|no (?:internet )?connection|connection (?:lost|failed|problem)|timed out|an? (?:unexpected )?error|error (?:loading|occurred|\d{3})|(?:network|server|unexpected|unknown) error|problem (?:loading|saving|sending)|not (?:saved|sent|loaded|placed)|did(?: not|n't) (?:save|send|load|work|go through|answer|respond|reply|arrive|change)|(?:is |are |was |were )?not (?:yet )?(?:confirmed|been (?:saved|sent|changed|confirmed))|(?:has|have)(?: not|n't) (?:changed|been \w+)|nothing (?:has |was )?(?:changed|been (?:saved|sent))|took too long|too long to (?:answer|respond)|no (?:answer|response) from|safe to (?:try|send|press|ask)\b[^.\n]{0,24}\bagain)\b/i;
const NOT_FAILURE = /\b(?:no|zero|0|without) (?:errors?|failures?)\b|\bfailed (?:payments|jobs|runs|builds|tests|checks)\b/gi;
export function saysFailure(text: string): boolean {
  return FAILURE.test(text.replace(/\u2019/g, "'").replace(NOT_FAILURE, ' '));
}

/** saysItBroke is the part of saysFailure that nobody writes on purpose: something did not
 *  load, or there was an error. "We couldn't find any" is an answer, and "You can't see
 *  invoices" is a rule. */
const BROKE = /\b(?:failed to (?:load|fetch|get|retrieve)|(?:load|fetch)(?:ing)? failed|(?:could ?n[o']t|could not|can(?:no|')t|unable to|did(?: not|n't)) (?:be )?(?:load|fetch|retrieve)(?:ed|d)?|problem (?:loading|fetching)|went wrong|error)\b/i;
export const saysItBroke = (text: string): boolean => BROKE.test(text.replace(/\u2019/g, "'").replace(NOT_FAILURE, ' '));

/** saysRefused is a page turning down what somebody entered, which is not the
 *  application failing: the person is asked to change something. */
const REFUSED = /\b(?:invalid|not (?:valid|allowed|right|correct|recogni[sz]ed)|incorrect|must (?:be|begin|start|contain|have|only|not)|only (?:letters|numbers|digits)|is required|please (?:enter|provide|check|use)|does ?n[o']t match|do not match|don't match|unsupported characters?)\b/i;
export function saysRefused(text: string): boolean {
  const t = text.replace(/\u2019/g, "'");
  return REFUSED.test(t) || saysFailure(t);
}

/** LENGTH is a refusal in the words of a single field. */
const LENGTH = /\b(?:(?:enter|provide|use|choose|type|give|specify|select) (?:a |an |your |the )?(?:valid|real|correct)|too (?:short|long|small|large|low|high|many characters)|at (?:least|most) \d+|(?:can(?:no|')t|can not|must not|may not|should not) be (?:empty|blank|negative|left)|(?:is|are) (?:missing|not a (?:valid|real)))\b/i;
/** saysInvalid is a page turning down what was entered and nothing else. A page that says
 *  that something went wrong has not looked at the answer, so that is not enough here. */
export function saysInvalid(text: string): boolean {
  const t = text.replace(/\u2019/g, "'");
  return REFUSED.test(t) || LENGTH.test(t);
}

const SUCCESS = /(?<!\b(?:not|never|un|be|been|isn't|wasn't|yet) ?)\b(?:saved|sent|submitted|created|updated|placed|added|completed|confirmed|success(?:ful(?:ly)?)?|thank you|thanks|all set|done|you're in)\b/i;
export function saysSuccess(text: string): boolean {
  return SUCCESS.test(text.replace(/\u2019/g, "'")) && !saysFailure(text);
}

/** Loading as a state, not as a word: it stands at the start of a line and ends
 *  it, or trails off. "Loading dock hours" is about a dock. */
const LOADING = /(?:^|\n)\s*(?:(?:loading|fetching|saving|sending|submitting|processing|please wait|just a moment|one moment)(?:[^\n.]{0,30}(?:\.\.\.|\u2026)|\s*\.?)|[^\n]{0,40}\bplease wait\b[^\n]{0,10})\s*(?=\n|$)/i;
export function saysLoading(text: string): boolean {
  return LOADING.test(text);
}

const EMPTY = /\b(?:no|0|zero) (?:\w+ ){0,3}?(?:yet|found|to show|to display|results?|items?|records?|match(?:es|ing)?|entries|data|activity)\b|\bnothing (?:here|to (?:show|see|display)|yet|found)\b|\byou (?:have no|don't have any|haven't)\b|\b(?:list|inbox|cart) is empty\b/i;
export function saysEmpty(text: string): boolean {
  return EMPTY.test(text.replace(/\u2019/g, "'"));
}

/** newLines is what appeared, so a claim is judged on what the action changed
 *  and not on what the page always said. */
export function newLines(before: string, after: string): string {
  const had = new Map<string, number>();
  const split = (t: string) => t.split('\n').map((l) => l.trim()).filter(Boolean);
  for (const l of split(before)) had.set(l, (had.get(l) ?? 0) + 1);
  return split(after).filter((l) => { const n = had.get(l) ?? 0; if (n > 0) { had.set(l, n - 1); return false; } return true; }).join('\n');
}

/** withoutOthers leaves out the lines on which a page says that somebody else changed
 *  the same thing. "Your changes are not saved" is part of that answer, and the page is
 *  doing what it should. */
const OTHERS = /\b(?:somebody|someone|another (?:person|user|member|admin))(?: else)?(?: (?:has|just|already|also)){0,2} (?:changed|edited|updated|saved|removed|deleted|renamed)\b/i;
export const withoutOthers = (text: string): string => text.split('\n').filter((l) => !OTHERS.test(l)).join('\n');

/** saysItCannot is a page telling somebody that what a button does cannot be done
 *  here. "This installation cannot store a key" is why "Store" is disabled. */
export const saysItCannot = (text: string, button: string): boolean => {
  const verb = /^[a-z]{3,}/i.exec(button)?.[0];
  return verb !== undefined && new RegExp(`\\b(?:cannot|can not|can['\u2019]t|unable to|not (?:able|allowed) to) ${verb}\\b`, 'i').test(text);
};

/** saysASettingIsMissing is a page naming a setting that whoever runs the application has
 *  not made: "Whoever runs it has to set MAIL_KEY." No visitor can enable what waits for
 *  it. The name has to be there as a setting is written, in capitals with a line between.
 *  "Set MAIL_KEY in your build" is advice to the visitor, and no reason. */
const SETTING = '[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+';
const MISSING = new RegExp(`\\b(?:(?:has|have|needs?) to (?:set|configure|define|provide)|must (?:set|configure|define|provide)|missing|without)\\b[^.\\n]{0,30}\\b${SETTING}\\b|\\b${SETTING}\\b[^.\\n]{0,20}\\b(?:not set|missing|not configured|unset)\\b`);
export const saysASettingIsMissing = (text: string): boolean => MISSING.test(text);

/** saysWhatIsMissing is a page telling somebody what to do before they go on. */
export const saysWhatIsMissing = (text: string): boolean =>
  /\b(?:tick|check|choose|select|pick|enter|add|fill(?: in)?|accept|agree)\b[^.\n]{0,60}\b(?:to (?:continue|go on|proceed|carry on|save|send|finish)|first|before you)\b|\b(?:to continue|to go on)\b[^.\n]{0,40}\b(?:tick|choose|select|pick|enter|add|fill)\b/i.test(text);
