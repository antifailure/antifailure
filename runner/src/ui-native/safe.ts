// What an inspection presses, and why it left the rest alone.
//
// It uses an application in ways nobody wrote down, so it presses what is known
// to do no harm and nothing else. A list of dangerous words can never be
// complete; a control this file does not know is left, and the report names it.
//
// Three things make a control known. Where it is: a tab, a link and a row of a
// list only lead somewhere. What it is: a switch or a tick can be put back. Or
// what it says, in words from the list below. A dangerous word anywhere in the
// name outweighs all three.

import { front, inside, placed, roleOf, spoken, type Control } from './tree.ts';
import type { Screen } from './types.ts';

/** split takes a name apart the way it was put together: deleteAccount,
 *  btn_delete, confirm-payment and settings.reset are words as well. */
export function split(name: string): string[] {
  return name.replace(/([a-z0-9])([A-Z])/g, '$1 $2').replace(/([A-Z]+)([A-Z][a-z])/g, '$1 $2').toLowerCase().replace(/[\u2019']/g, '').split(/[^\p{L}\p{N}$\u00a3\u20ac]+/u).filter(Boolean);
}

const HARM: Readonly<Record<string, string>> = {
  ...of('it deletes something', 'delete deletes deleting remove removes removing destroy erase erases wipe purge trash discard uninstall unlink revoke deactivate terminate reset clear empty drop forget disconnect'),
  ...of('it publishes', 'publish publishing post tweet deploy release broadcast'),
  ...of('it may pay', 'pay paying buy purchase checkout donate refund charge transfer withdraw topup subscribe unsubscribe upgrade downgrade invoice payout pledge bid'),
  ...of('it ends the session', 'logout signout logoff signoff'),
  ...of('it cannot be taken back', 'block ban report leave quit exit shutdown reboot restart factory format permanently forever irreversible'),
};
function of(why: string, list: string): Record<string, string> { return Object.fromEntries(list.split(' ').map((w) => [w, why])); }

/** harm is the dangerous thing a name says, whatever else it says. */
export function harm(name: string): string | undefined {
  // btn_ and icon- are what a developer calls the thing, and no part of the name.
  const all = split(name).filter((w) => !/^(?:btn|button|ic|icon|img|image)$/.test(w)); const text = all.join(' ');
  if (/\b(?:log|sign) ?(?:me )?(?:out|off)\b/.test(text)) return 'it ends the session';
  if (/\b(?!details|history|methods?|settings|info)\w+ payment\b(?! (?:details|history|methods?|settings|info))/.test(text) || /[$\u00a3\u20ac] ?\d/.test(name)) return 'it may pay';
  if (/\bplace (?:\w+ )?order\b|\border now\b|\bgo live\b|\bsend (?:\w+ )?(?:money|payment|funds)\b|\bconfirm (?:and )?(?:payment|purchase|order)\b/.test(text)) return 'it may pay';
  if (/^(?:yes )?cancel (?!and\b|changes?\b|edit(?:ing)?\b)/.test(text)) return 'it calls something off';
  if (/\bclose (?:\w+ )?account\b|\bopt out\b|\bmove to (?:bin|trash)\b/.test(text)) return 'it deletes something';
  // A report is mostly something to read, and only as an order an accusation.
  for (const [i, w] of all.entries()) { const why = Object.hasOwn(HARM, w) ? HARM[w] : undefined; if (why && !(w === 'report' && !/^(?:abuse|user|this|spam|as)$/.test(all[i + 1] ?? '')) && !(w === 'block' && i > 0) && !(w === 'post' && /^(?:office|code|box)$/.test(all[i + 1] ?? '')) && !(w === 'clear' && /^(?:search|filters?|selection)$/.test(all[i + 1] ?? ''))) return why; }
  return undefined;
}

/** SAFE are the words that say what a control does or where it leads, and that
 *  do no harm in a simulator or beside a copy. */
const SAFE: ReadonlySet<string> = new Set((
  // Looking and moving about.
  'open show view see read browse look search find filter sort hide expand collapse toggle switch choose select pick set go next previous back close done cancel dismiss more less menu home start begin continue skip explore preview zoom refresh reload sync retry try again undo redo play pause mute unmute scroll top up down today tomorrow yesterday now all none other '
  // Making and changing things that belong to the copy.
  + 'add new create edit change rename save update apply submit send write compose draft copy duplicate share export import download print log record track check mark tick untick complete finish count star favourite favorite like pin book reserve request register schedule invite join assign move reorder reply comment note attach plus minus increase decrease increment decrement confirm ok yes no keep agree accept allow got it lets '
  // Places nearly every application has.
  + 'settings preferences options profile account about help support faq guide tips tour details detail info information overview summary dashboard history activity statistics stats insights report reports analytics calendar week month day year date time list lists grid map inbox messages message notifications alerts reminders reminder orders items item products product categories category tags tag labels label notes tasks projects contacts people members team friends groups group rooms room bookings booking files documents photos camera gallery library recipes recipe shopping cart basket bag wishlist favourites favorites saved recent archive bookmarks news feed events event tickets ticket trips workouts habits habit expenses expense budget accounts cards payments terms privacy total totals website site page pages posts comments deliveries parcels licence license licenses licences version language theme appearance dark light sound units '
  // Getting in, with a person made up or given for it.
  + 'sign login in log get started enter'
).split(' '));
/** Small words that say nothing by themselves. */
const FILLER = new Set('a an the to of for on in my your this that and or with from by as at it is me our its btn button ic icon img image link tab item cell row view label one'.split(' '));
/** AGREE are answers. What they do is what the screen asks. */
const AGREE = /^(?:ok(?:ay)?|yes|confirm|continue|proceed|agree|accept|allow|do it|got it|submit|send|save|done|next|finish|apply|go|start|retry|try again|reload|try|again)$/;
const DECLINES = /^(?:no|cancel|close|back|dismiss|keep(?: it| \w+)?|not now|no thanks|go back|\u00d7|x)$/;
const LEADS: ReadonlySet<string> = new Set(['tab', 'link', 'cell', 'row', 'menubaritem', 'disclosuretriangle']);
const IN_LIST: ReadonlySet<string> = new Set(['cell', 'row', 'listitem']);

/** asksForHarm is a dangerous thing the screen is about. How much of the screen is
 *  asked depends on how little the control says: its heading and its questions
 *  for one that agrees to something, and every text for a picture or for another
 *  try at something that failed. */
function asksForHarm(s: Screen, how: 'agrees' | 'silent' | 'again'): string | undefined {
  const open = front(s); const over = open !== s.root;
  const heads = over ? [open.name] : [s.title, ...[...placed(s.root)].filter((p) => roleOf(p.node) === 'heading').map((p) => p.node.name)];
  const UNDONE = /\b(?:cannot|can ?not|can['\u2019]?t) be undone\b/i;
  for (const line of [...heads, ...plainText(s).filter((t) => over || how !== 'agrees' || t.includes('?') || UNDONE.test(t))]) {
    if (UNDONE.test(line)) return 'it cannot be taken back';
    // A price or the number of an order is on many screens that ask for nothing.
    if (/\d|\border\b/i.test(line) && !/\b(?:pay|delete|remove|erase|publish)\b/i.test(line)) continue;
    const why = harm(line) ?? (how === 'again' && /\b(?:payment|purchase|transaction|deletion|refund)\b/i.test(line) ? 'it may pay' : undefined);
    if (why) return why;
  }
  return undefined;
}
/** plainText is what is said apart from the names of other controls. A delete
 *  button beside a save button does not make saving dangerous. */
function plainText(s: Screen): string[] {
  const names = new Set([...placed(front(s))].filter((p) => ['button', 'link', 'menuitem', 'tab', 'switch', 'checkbox'].includes(roleOf(p.node))).flatMap((p) => [p.node.name.trim(), ...spoken(p.node)]));
  return spoken(front(s)).filter((t) => !names.has(t));
}

/** leaveAlone is why a control is not pressed on this screen, or undefined when
 *  it may be. Everything that presses asks here first. */
export function leaveAlone(c: Pick<Control, 'role' | 'name' | 'node' | 'parents'>, s: Screen): string | undefined {
  const bad = harm(c.name) ?? harm(c.node.identifier ?? '');
  if (bad) return bad;
  const all = split(c.name); const text = all.join(' ');
  if (DECLINES.test(text)) return undefined;
  const known = all.filter((w) => SAFE.has(w) || SAFE.has(w.replace(/s$/, ''))); const rest = all.filter((w) => !FILLER.has(w) && !/^\d+$/.test(w));
  const silent = rest.length === 0 || c.node.onlyIdentifier === true;
  // An answer means what was asked, and a picture means nobody knows what.
  if (AGREE.test(text) || silent) { const why = asksForHarm(s, silent ? 'silent' : /^(?:retry|try|again|reload)/.test(text) ? 'again' : 'agrees'); if (why) return `the screen says that ${why}`; if (rest.length > 0 && known.length > 0) return undefined; }
  // The first button of a navigation bar carries the name of the screen before.
  const first = inside(c, new Set(['navigationbar'])) !== undefined && (c.node.bounds?.x ?? 99) < 40;
  if (first || LEADS.has(c.role) || inside(c, IN_LIST) || inside(c, new Set(['tabbar', 'tablist']))) return undefined;
  if (['switch', 'checkbox', 'radio'].includes(c.role) || c.node.selected !== undefined) { const why = asksForHarm(s, 'agrees'); return why ? `the screen says that ${why}` : undefined; }
  if (silent) return undefined;
  return known.length > 0 ? undefined : 'nothing says that it is safe';
}
