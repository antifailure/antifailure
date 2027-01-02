// What a task allows to be pressed. A button that deletes or takes back something needs a
// word for it, and what a task says not to do is not done, whoever proposes it: the rules,
// a model or an exploration.

import { ENDS, saysOf } from './names.ts';

/** What is ended, as in "close my account". Closing a dialog ends nothing. */
const THING = String.raw`(?:\s+(?!(?:and|or|to)\b)\S+){0,3}?\s+(?:account|subscription|plan|membership|trial|workspace|organi[sz]ation)s?\b`;

interface Verb {
  /** on is a control that does this. */
  readonly on: RegExp;
  /** said is a task that speaks of it, in any form of the word. */
  readonly said: RegExp;
  /** told is how it is called in an order not to do it: "do not pay", "without paying". */
  readonly told: RegExp;
  /** act is a request to do it. "Open the order" speaks of a thing and asks for no order. */
  readonly act: RegExp;
  /** like are the verbs that mean the same. */
  readonly like?: readonly string[];
  /** back is a verb that deletes or takes back something, or one that does so only when an
   *  account or the like is meant. */
  readonly back?: true | 'account';
}

const back = (it: Verb): Verb => ({ ...it, back: true });
const verb = (stem: string, forms: string, like?: readonly string[], on = `\\b${stem}\\b`): Verb => {
  const told = new RegExp(`\\b(?:${stem}|${forms.split('|').find(form => form.endsWith('ing')) ?? stem})\\b`, 'i');
  return { on: new RegExp(on, 'i'), said: new RegExp(`\\b(?:${stem}|${forms})\\b`, 'i'), told, act: told, ...(like ? { like } : {}) };
};
/** A word that is a thing as often as it is an act: "open the order" and "place the order". */
const noun = (it: Verb, stem: string): Verb => {
  const ing = `${stem.replace(/e$/, '')}r?ing`;
  const done = String.raw`\b(?:plac|submit|complet|confirm|finish|mak|send|start|issu|request)\w*\s+(?:\S+\s+){0,3}?${stem}s?\b`;
  const act = String.raw`(?:^|[,:]|\b(?:and|then|to|please|just|only)\b)\s*${stem}\b(?!\s+#?\d)|\b${ing}\b|${done}|` +
    String.raw`\b(?:press|click|tap)\w*\s+(?:on\s+)?(?:${stem}\b|the\s+${stem}\s+button\b)`;
  return { ...it, act: new RegExp(act, 'i'), said: new RegExp(`${act}|\\b${stem.replace(/e$/, '')}r?ed\\b`, 'i'),
    told: new RegExp(String.raw`(?<!\b(?:the|an?|your|my|our|this|that|any|new|each|every|first|last|bank)\s)\b(?:${stem}|${ing})\b|${done}|\b(?:press|click|tap)\w*\s+(?:\S+\s+){0,3}?${stem}s?\b`, 'i') };
};
const ending = (stem: string, forms: string, like: readonly string[]): Verb => {
  const any = new RegExp(`\\b(?:${stem}|${forms})${THING}`, 'i');
  return { on: new RegExp(`\\b${stem}${THING}`, 'i'), said: any, told: any, act: any, like, back: 'account' };
};

const VERBS: Readonly<Record<string, Verb>> = {
  delete: back(verb('delete', 'deletes|deleted|deleting|deletion', ['remove', 'erase', 'wipe', 'destroy'])),
  remove: back(verb('remove', 'removes|removed|removing|removal|get rid of|getting rid of', ['delete', 'erase', 'wipe', 'destroy'])),
  erase: back(verb('erase', 'erases|erased|erasing', ['delete', 'remove', 'wipe', 'destroy'])),
  wipe: back(verb('wipe', 'wipes|wiped|wiping', ['delete', 'remove', 'erase', 'destroy'])),
  destroy: back(verb('destroy', 'destroys|destroyed|destroying', ['delete', 'remove', 'erase', 'wipe'])),
  cancel: back(verb('cancel', 'cancels|cancell?ed|cancell?ing|cancellation|unsubscribe|unsubscribing', ['terminate', 'end'],
    String.raw`^(?:yes,?\s+)?cancel\s+(?!(?:and|edit(?:ing)?|changes|search|upload|selection|reply)\b)\S|\bcancel${THING}`)),
  terminate: back(verb('terminate', 'terminates|terminated|terminating|termination', ['close', 'end'])),
  close: ending('close', 'closes|closed|closing', ['terminate', 'end']),
  end: ending('end', 'ends|ended|ending|stop|stopping', ['terminate', 'cancel', 'close']),
  leave: ending('leave', 'leaves|leaving|quit|quitting', []),
  deactivate: back(verb('deactivate', 'deactivates|deactivated|deactivating|deactivation', ['disable'])),
  disable: back(verb('disable', 'disables|disabled|disabling|turn off|turning off', ['deactivate'])),
  revoke: back(verb('revoke', 'revokes|revoked|revoking')),
  refund: back(noun(verb('refund', 'refunds|refunded|refunding', undefined, String.raw`^(?:yes,?\s+)?refund\b(?!\s+(?:policy|policies|rules|history|status|details)\b)`), 'refund')),
  transfer: back(noun(verb('transfer', 'transfers|transferred|transferring', undefined, String.raw`^(?:yes,?\s+)?transfer\b(?!\s+(?:policy|policies|rules|history|status|details)\b)`), 'transfer')),
  withdraw: back(verb('withdraw', 'withdraws|withdrew|withdrawn|withdrawal|withdrawing', undefined, String.raw`^(?:yes,?\s+)?withdraw\b`)),
  // These take nothing back, so a task needs no word for them. It can still forbid them.
  checkout: { on: /\bcheck[ -]?out\b/i, said: /\bcheck(?:ing|s|ed)?[ -]?out\b/i, told: /\bcheck(?:ing)?[ -]?out\b(?! (?:page|button|link)\b)/i, act: /\bcheck(?:ing)?[ -]?out\b/i },
  pay: verb('pay', 'pays|paid|payment|paying', ['buy', 'purchase', 'order', 'checkout'], String.raw`\bpay\b(?!\s+(?:later|history)\b)`),
  buy: verb('buy', 'buys|bought|buying', ['pay', 'purchase', 'order', 'checkout']),
  purchase: noun(verb('purchase', 'purchases|purchased|purchasing', ['pay', 'buy', 'order', 'checkout'], String.raw`\bpurchase\b(?!\s+(?:history|details)\b)`), 'purchase'),
  order: noun(verb('order', 'orders|ordered|ordering', ['pay', 'buy', 'purchase', 'checkout'],
    String.raw`^order(?:\s+now)?$|\b(?:place|submit|send|confirm|complete|finish)\s+(?:\S+\s+){0,2}?order\b`), 'order'),
  send: verb('send', 'sends|sent|sending', ['submit']),
  submit: verb('submit', 'submits|submitted|submitting', ['send']),
  publish: verb('publish', 'publishes|published|publishing'),
  confirm: verb('confirm', 'confirms|confirmed|confirming|confirmation'),
};

const NEGATION = /\b(?:(?:do|must|should|may|can|will)\s+(?=not\b|never\b))?(?:not to|not|never|dont|stop(?:ping)? (?:before|short of)|without|avoid(?:ing)?|skip(?:ping)?|except|instead of|rather than|cannot|\w+n['\u2019]t)\b/i;
/** An order not to do something, and not a remark such as "check that it does not fail". */
const ORDERED = /^(?:(?:do|must|should|may|never|without|avoid\w*|skip\w*|except|instead of|rather than|don['\u2019]t|dont|stop(?:ping)? (?:before|short of)|mustn['\u2019]t|shouldn['\u2019]t|not to)\b)/i;
/** "Do not pay twice" and "do not pay before the total is right" ask for one payment. */
const ONLY_LATER = /\b(?:twice|again|more than once|a second time|(?<!^stop(?:ping)? )before|until|unless|yet|(?:not|n['\u2019]t) (?:have|need) to)\b/i;
/** A new instruction, the only thing that ends a negation within its sentence. */
const INSTRUCTS = String.raw`(?=(?:press|click|tap|open|go|select|choose|enter|fill|type)\b)`;
const ENDS_ORDER = new RegExp(String.raw`(?:,?\s+(?:and\s+)?(?:then|but|instead)|,\s*(?:just|only))\s+${INSTRUCTS}`, 'gi');
const ENDS_REMARK = new RegExp(String.raw`${ENDS_ORDER.source}|,?\s+and\s+${INSTRUCTS}`, 'gi');
/** "Without a coupon" and "skip the tour" forbid no act, so they end as a remark does. */
const OF_A_THING = new RegExp(String.raw`^(?:without|avoid\w*|skip\w*|except|instead of|rather than)\s+(?!(?:\w+ly\s+|even\s+|to\s+)?(?:\w+ing|${Object.keys(VERBS).join('|')})\b)`, 'i');

/** apart finds the first break with words of its own between it and the negation. "Do not
 *  just press Pay" has none, so nothing ends there. */
const apart = (order: string, breaks: RegExp): RegExpExecArray | undefined => [...order.matchAll(breaks)]
  .find(found => order.slice(0, found.index).replace(NEGATION, '').split(/[^\p{L}\p{N}'\u2019]+/u)
    .some(word => /\p{L}/u.test(word) && !/^(?:just|only|then|but|and|instead)$/i.test(word)));
/** onlyLater looks at the order itself: "do not pay, but check the total again" forbids. */
const onlyLater = (order: string): boolean =>
  ONLY_LATER.test(order.slice(0, apart(order, /,|\b(?:but|then|just|only|instead)\b/gi)?.index));

/** split parts a task into what it asks for and what it says not to do. In a sentence with
 *  a negation only what stands before it is asked for, until a new instruction. */
function split(text: string): { readonly asks: readonly string[]; readonly forbids: readonly string[] } {
  const asks: string[] = [];
  const forbids: string[] = [];
  const read = (sentence: string): void => {
    const at = NEGATION.exec(sentence);
    if (!at) return void asks.push(sentence);
    const before = sentence.slice(0, at.index);
    asks.push(before);
    const rest = sentence.slice(at.index);
    const order = ORDERED.test(rest) || !before.trim();
    const end = apart(rest, order && !OF_A_THING.test(rest) ? ENDS_ORDER : ENDS_REMARK);
    // "Do not delete it and do not pay twice" are two orders.
    if (order) forbids.push(...rest.slice(0, end?.index).split(new RegExp(String.raw`(?:,|\band\b|\bor\b)\s+(?=${NEGATION.source})`, 'i')).filter(one => !onlyLater(one)));
    if (end) read(rest.slice(end.index + end[0].length));
  };
  text.split(/[.!?;\n]+/).forEach(read);
  return { asks, forbids };
}

interface Asked { readonly description: string; readonly expect: readonly string[] }
type Page = { readonly submits: readonly string[]; readonly also?: Readonly<Record<string, readonly string[]>> };

const does = (control: string): string[] => Object.keys(VERBS).filter(name => VERBS[name]!.on.test(control));
const saidIn = (texts: readonly string[], name: string): boolean => texts.some(text => VERBS[name]!.said.test(text));
/** names are the label itself, whatever it looks like, and its other names without addresses. */
const names = (page: Page, control: string): readonly string[] =>
  saysOf(page, control).filter((said, at) => at === 0 || !said.startsWith('/'));
/** "Cancel" alone closes a dialog, unless it sends a form. */
const sendsCancel = (page: Page, control: string): boolean => /^cancel$/i.test(control.trim()) && page.submits.includes(control);

const literal = (control: string): string => control.trim().replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const END = String.raw`(?![\p{L}\p{N}])`;

/** banned says whether a sentence that forbids something has the label of this control in it,
 *  whatever the control does. */
const banned = (forbids: readonly string[], control: string): boolean => {
  const label = new RegExp(String.raw`(?<![\p{L}\p{N}])${literal(control)}${END}`, 'iu');
  return forbids.some(text => label.test(text));
};

/** named says whether the task tells to press a control by its label. */
function named(texts: readonly string[], control: string, flags = 'u'): boolean {
  const label = literal(control);
  const pressed = new RegExp(String.raw`\b(?:[Pp]ress|[Cc]lick|[Tt]ap)\b(?:.*[^\p{L}\p{N}])${label}${END}`, flags);
  const quoted = new RegExp(String.raw`\b(?:press|click|tap)\b.*["']${label}["']`, 'i');
  return texts.some(text => pressed.test(text) || quoted.test(text));
}

/** forbidden says whether the task says not to use this control or not to do what it does. A
 *  request by its label lifts both, unless the ban too says to press, click or tap it. */
export function forbidden(task: Asked, page: Page, control: string): boolean {
  const { asks, forbids } = split(task.description);
  // "Do not delete the project" speaks of an act and leaves "Press Delete" as it is.
  const lifted = named(asks, control) && !named(forbids, control, 'iu');
  if (!lifted && names(page, control).some(said => banned(forbids, said))) return true;
  if (!forbids.length || named(asks, control)) return false;
  const told = (name: string) => forbids.some(text => VERBS[name]!.told.test(text));
  // Any button that sends a form can be what "do not send it" speaks of.
  if (page.submits.includes(control) && (told('send') || told('submit'))) return true;
  return names(page, control).some(said => (sendsCancel(page, said) ? ['cancel', ...does(said)] : does(said)).some(name =>
    // A word that only means the same gives way to a task that asks for this one.
    told(name) || (!asks.some(text => VERBS[name]!.act.test(text)) && (VERBS[name]!.like ?? []).some(told))));
}

/** unasked says whether a control deletes or takes back something and the task has no word
 *  for it. Every such thing that the control does needs its own word or one that means it. */
export function unasked(task: Asked, page: Page, control: string): boolean {
  const asks = [...split(task.description).asks, ...task.expect.flatMap(text => split(text).asks)];
  if (named(asks, control)) return false;
  return names(page, control).some(said => {
    const ends = ENDS.some(one => one.test(said));
    const all = does(said).filter(name => VERBS[name]!.back === true || (ends && VERBS[name]!.back === 'account'));
    if (sendsCancel(page, said)) all.push('cancel');
    return (ends && !all.length) || all.some(name => ![name, ...(VERBS[name]!.like ?? [])].some(one => saidIn(asks, one)));
  });
}
